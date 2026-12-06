#!/usr/bin/env python3
"""
ML Training — learns the relationship between time, weather, and pool attendance.
Produces one model file per pool that the prediction service loads for inference.

Usage:
    python train.py                          # train all pools
    python train.py --pool "Michaelibad"     # train single pool
    python train.py --validate-only          # evaluate without saving
    python train.py --daemon                 # retrain daily at RETRAIN_HOUR
"""

import argparse
import os
import sqlite3
import sys
from datetime import datetime, timedelta
from zoneinfo import ZoneInfo

import joblib
import numpy as np
import pandas as pd
from sklearn.ensemble import RandomForestRegressor
from sklearn.metrics import mean_absolute_error, mean_squared_error, r2_score

try:
    import holidays
except ImportError:
    print("Warning: 'holidays' package not found — German holidays disabled")
    holidays = None


DB_PATH = os.environ.get("DB_PATH", "/data/swm_pool_utility.db")
MODEL_DIR = os.environ.get("MODEL_DIR", "/models")
os.makedirs(MODEL_DIR, exist_ok=True)

BERLIN = ZoneInfo("Europe/Berlin")

# Saved with every model; ml-prediction/predict.py only uses models whose
# version matches its own.  Bump it whenever a feature changes meaning.
#   1: temporal features in UTC (model files were bare estimators)
#   2: temporal features in Europe/Berlin local time
FEATURE_VERSION = 2

FEATURE_COLS = [
    "hour", "minute", "day_of_week", "day_of_year", "season",
    "is_weekend", "is_holiday", "days_to_holiday",
    "temperature", "wind_speed", "precipitation", "cloud_cover",
    "util_lag_10m", "util_lag_20m", "util_lag_30m", "util_lag_60m",
    "util_rolling_30m", "util_rolling_1h",
    "util_change_10m", "util_change_30m", "util_momentum",
    "util_accel",
    "avg_weekday_delta",
]

# ── German (Bayern) holidays ─────────────────────────────────────────────────

def get_german_holidays(years):
    if holidays is None:
        return set()
    de = holidays.CountryHoliday("DE", prov="BY", years=years)
    return set(de.keys())


def is_holiday(dt, holiday_set):
    date_str = dt.strftime("%Y-%m-%d")
    dow = dt.weekday()
    # Weekend
    if dow in (5, 6):
        return 1
    # National holiday
    return 1 if date_str in holiday_set else 0


def days_to_nearest_holiday(dt, holiday_set, window=7):
    """Return the number of days to the closest holiday within ±window days.

    Searches past and future holidays, so the model can learn the lead-up
    effect (people visit pools before a holiday) and the tail-off after one.
    """
    distances = [
        abs(d) for d in range(-window, window + 1)
        if d != 0 and (dt + timedelta(days=d)).strftime("%Y-%m-%d") in holiday_set
    ]
    return min(distances) if distances else 0


# ── Temporal feature engineering ─────────────────────────────────────────────

def add_temporal_features(df):
    # dtime is naive UTC.  Calendar features use Berlin wall-clock time (as
    # predict.py does): opening hours and visiting habits follow local time, so
    # a UTC hour would shift the whole daily pattern by one hour at every
    # daylight-saving change.
    local = df["dtime"].dt.tz_localize("UTC").dt.tz_convert(BERLIN)
    df["hour"] = local.dt.hour
    df["minute"] = local.dt.minute
    df["day_of_week"] = local.dt.day_of_week
    df["day_of_year"] = local.dt.day_of_year
    df["is_weekend"] = (df["day_of_week"] >= 5).astype(int)

    def get_season(doy):
        if doy <= 59 or doy > 334: return 0  # winter
        if doy <= 151:             return 1  # spring
        if doy <= 243:             return 2  # summer
        return 3  # autumn
    df["season"] = df["day_of_year"].apply(get_season)

    years = local.dt.year.unique()
    hol_set = get_german_holidays(list(years))
    df["is_holiday"] = local.apply(lambda t: is_holiday(t, hol_set))
    df["days_to_holiday"] = local.apply(lambda t: days_to_nearest_holiday(t, hol_set))
    return df


# ── Weather join ─────────────────────────────────────────────────────────────

def join_weather(df, weather_df):
    wf = weather_df.copy()
    wf["dtime"] = pd.to_datetime(wf["dtime"])
    wf = wf.sort_values("dtime")

    wf_cols = ["temperature", "wind_speed", "precipitation", "cloud_cover", "weather_code"]
    df = df.sort_values(["pool_name", "dtime"])

    df_merged = pd.merge_asof(
        df.sort_values("dtime"),
        wf[wf_cols + ["dtime"]].sort_values("dtime"),
        on="dtime",
        direction="backward",
        tolerance=pd.Timedelta("61min"),
    )
    return df_merged


# ── Historical weekday-average trend ─────────────────────────────────────────

SLOTS_PER_WEEK = 1008  # 7 days × 144 ten-minute slots


def load_avg_cache():
    """Load daily_avg_cache into a dict keyed by (pool_name, slot_index)."""
    conn = sqlite3.connect(DB_PATH)
    rows = conn.execute("""
        SELECT p.name, dac.slot_index, dac.mean_utilization
        FROM daily_avg_cache dac JOIN pools p ON dac.pool_id = p.id
    """).fetchall()
    conn.close()
    return {(pool, slot): mean for pool, slot, mean in rows}


def _utc_to_berlin_slot(dtime_utc):
    """Convert a naive-UTC timestamp to its Berlin-local weekly slot index.

    Slot index matches the aggregator: Mon=0..Sun=6, 144 ten-minute slots/day.
    """
    dt_berlin = dtime_utc.tz_localize("UTC").tz_convert(BERLIN)
    dow = dt_berlin.weekday()  # Mon=0..Sun=6, same as aggregator
    return dow * 144 + (dt_berlin.hour * 60 + dt_berlin.minute) // 10


def add_avg_weekday_delta(df, avg_cache, steps_ahead=3):
    """Add avg_weekday_delta: typical utilization change over the next
    `steps_ahead` slots (30 min at 10-min resolution) based on the
    historical weekday averages stored in daily_avg_cache.

    Falls back to 0.0 when cache data is missing (e.g. first deployment
    before the aggregator has populated the table).
    """
    slots = df["dtime"].apply(_utc_to_berlin_slot)
    slots_ahead = (slots + steps_ahead) % SLOTS_PER_WEEK

    def _delta(pool, s, sa):
        cur = avg_cache.get((pool, int(s)))
        ahe = avg_cache.get((pool, int(sa)))
        if cur is not None and ahe is not None:
            return ahe - cur
        return 0.0

    df["avg_weekday_delta"] = [
        _delta(p, s, sa)
        for p, s, sa in zip(df["pool_name"], slots, slots_ahead)
    ]
    return df


# ── Lag features ─────────────────────────────────────────────────────────────
#
# Every lag and rolling window here is resolved BY TIMESTAMP, deliberately
# mirroring ml-prediction/predict.py's build_features.  Two bugs made the
# earlier positional version (shift(1), rolling(3), …) disagree with serving:
#
#  1. shift(n) only equals "n×10 minutes ago" on a flawless grid, and the grid
#     is not flawless.  Over 60 days this database holds 111,102 normal 10-minute
#     intervals but also ~138 gaps, ~220 intervals SHORTER than 10 minutes, and
#     a phase shift after every scraper restart (e.g. 17:10:07 → 17:23:18).  On
#     each of those rows shift(1) silently meant 20 minutes, or 13, not 10 —
#     while predict.py asked for "the reading at or before t−10min" and got it.
#
#  2. rolling(3)/rolling(6) INCLUDED THE CURRENT ROW, so util_rolling_30m
#     carried utilization[t] — one third of the very quantity the target
#     (utilization − util_lag_10m) is built from.  That is target leakage: it
#     flattered validation scores, and it could not be reproduced at serve time,
#     where only past readings exist.  Both windows now end at t−10min, which is
#     exactly the span predict.py sees (3 and 6 samples respectively).
#
# Rows whose lags cannot be resolved within LAG_TOLERANCE are left as NaN and
# dropped downstream, so the model only ever learns from truthful lag features
# rather than from a value borrowed out of the wrong time slot.
#
# The readings are snapped to the 10-minute grid first (snap_to_grid, called by
# load_training_data), exactly as predict.py snaps the live readings.  On raw
# timestamps a few seconds of scrape jitter decided whether the reading at the
# far edge of a rolling window fell inside it, so util_rolling_30m averaged
# 2 or 3 readings and util_rolling_1h 5 or 6 — about a quarter of the rows did
# not match what serving computes.  On the grid every offset is exact.


def snap_to_grid(df):
    """Floor reading timestamps to their 10-minute slot, keeping the last
    reading per pool and slot (mirrors predict.py's snap_to_grid)."""
    df = df.sort_values(["pool_name", "dtime"])
    df = df.assign(dtime=df["dtime"].dt.floor("10min"))
    return df.drop_duplicates(["pool_name", "dtime"], keep="last").reset_index(drop=True)


# Half a scrape interval.  Matching is NEAREST within this tolerance, not
# backward-only: the cadence jitters either side of ten minutes (April 2026
# averaged 8.8 minutes between scrapes, July 16.0), and a backward-only lookup
# from t−10min skips to the sample two steps back whenever the interval ran
# short, discarding 61% of the training rows.  Nearest matching tolerates
# jitter in both directions while staying leak-free: the accepted window is
# [t−15min, t−5min], which is strictly in the past, so no candidate can ever
# carry the current row's value.
LAG_TOLERANCE = pd.Timedelta(minutes=5)

# feature name → how far before the row's own timestamp to read
LAG_OFFSETS = {
    "util_lag_10m": 10,
    "util_lag_20m": 20,
    "util_lag_30m": 30,
    "util_lag_60m": 60,
}

# feature name → span of the averaging window.  The window ENDS at
# ROLLING_END_OFFSET before the row, so "util_rolling_30m" averages
# [t−30min, t−10min] (3 samples) and "util_rolling_1h" [t−60min, t−10min] (6).
# The names describe the lookback from t and are kept as-is: they are part of
# FEATURE_COLS and of every model already on disk.
ROLLING_SPANS = {
    "util_rolling_30m": 20,
    "util_rolling_1h": 50,
}
ROLLING_END_OFFSET = 10


def _as_of(series, offset_minutes):
    """series' value as of offset_minutes before each of its own timestamps.

    Nearest-match lookup: the value closest to the requested instant, or NaN
    when even the closest is further away than LAG_TOLERANCE — in which case
    the row is dropped rather than trained on a borrowed value.
    """
    shifted = series.reindex(
        series.index - pd.Timedelta(minutes=offset_minutes),
        method="nearest",
        tolerance=LAG_TOLERANCE,
    )
    shifted.index = series.index
    return shifted


def add_lag_features(df):
    df = df.sort_values(["pool_name", "dtime"])

    pieces = []
    for _, grp in df.groupby("pool_name", sort=False):
        grp = grp.sort_values("dtime").copy()

        # reindex/rolling need a unique, monotonic DatetimeIndex.  track_pools
        # has UNIQUE(pool_id, dtime) since migration 015, so this only guards
        # against a pre-migration database.
        series = grp.set_index("dtime")["utilization"]
        series = series[~series.index.duplicated(keep="first")]

        for col, minutes in LAG_OFFSETS.items():
            grp[col] = _as_of(series, minutes).reindex(grp["dtime"]).to_numpy()

        for col, span in ROLLING_SPANS.items():
            # value at instant u = mean over [u − span, u]
            rolled = series.rolling(f"{span}min", min_periods=1, closed="both").mean()
            grp[col] = _as_of(rolled, ROLLING_END_OFFSET).reindex(grp["dtime"]).to_numpy()

        pieces.append(grp)

    df = pd.concat(pieces, ignore_index=True) if pieces else df

    # Identical formulas to predict.py's build_features.
    df["util_change_10m"] = df["util_lag_10m"] - df["util_lag_20m"]  # immediate 10-min delta
    df["util_change_30m"] = df["util_lag_10m"] - df["util_lag_30m"]  # 20-min window
    df["util_momentum"]   = df["util_lag_10m"] - df["util_rolling_1h"]
    df["util_accel"]      = df["util_change_10m"] - (df["util_lag_20m"] - df["util_lag_30m"])  # 2nd derivative
    return df


# ── Main loading pipeline ────────────────────────────────────────────────────

def load_training_data(pool_name=None):
    conn = sqlite3.connect(DB_PATH)

    # Note: the pool filter uses a parameterised query to avoid SQL injection.
    # Previously the AND clause was appended after ORDER BY (invalid SQL) — fixed here.
    if pool_name:
        query = """
            SELECT p.name, tp.dtime, tp.utility
            FROM track_pools tp JOIN pools p ON tp.pool_id = p.id
            WHERE p.name = ?
            ORDER BY tp.dtime
        """
        df = pd.read_sql_query(query, conn, params=[pool_name], parse_dates=["dtime"])
    else:
        query = """
            SELECT p.name, tp.dtime, tp.utility
            FROM track_pools tp JOIN pools p ON tp.pool_id = p.id
            ORDER BY p.name, tp.dtime
        """
        df = pd.read_sql_query(query, conn, parse_dates=["dtime"])
    conn.close()

    if df.empty:
        print(f"No data found{' for pool: ' + pool_name if pool_name else ''}")
        return None

    df["utilization"] = 100 - df["utility"]
    df = df.rename(columns={"name": "pool_name"})
    df = snap_to_grid(df)

    pool_names = df["pool_name"].unique()
    print(f"Loaded {len(df)} rows for {len(pool_names)} pool(s): {list(pool_names)}")

    conn = sqlite3.connect(DB_PATH)
    weather_query = "SELECT dtime, temperature, wind_speed, precipitation, cloud_cover, weather_code FROM weather ORDER BY dtime"
    weather_df = pd.read_sql_query(weather_query, conn, parse_dates=["dtime"])
    conn.close()

    print(f"Loaded {len(weather_df)} weather rows")

    df = join_weather(df, weather_df)
    df = add_temporal_features(df)
    df = add_lag_features(df)

    avg_cache = load_avg_cache()
    print(f"Loaded {len(avg_cache)} daily-avg cache entries")
    df = add_avg_weekday_delta(df, avg_cache)

    weather_features = ["temperature", "wind_speed", "precipitation", "cloud_cover", "weather_code"]
    for col in weather_features:
        if col in df.columns:
            df[col] = df[col].fillna(df[col].median())

    df = df.dropna()
    print(f"After feature engineering: {len(df)} rows")
    return df

def split_train_val(df, val_fraction=0.20):
    """Chronological 80/20 train/val split.

    Splits by iloc position (not by timestamp comparison) so the ratio is
    always exact regardless of duplicate timestamps in the data.  Temporal
    order is preserved — validation always covers the most recent 20%.
    """
    df = df.sort_values("dtime").reset_index(drop=True)
    cutoff_idx = int(len(df) * (1 - val_fraction))
    train = df.iloc[:cutoff_idx].copy()
    val   = df.iloc[cutoff_idx:].copy()
    pct = 100 * len(train) / len(df)
    print(f"  Train: {len(train)} rows, Val: {len(val)} rows  ({pct:.0f}/{100-pct:.0f} split)")
    return train, val


def fit_model(df):
    """Fit one RandomForest on df: delta target, recency weights anchored at
    df's newest row."""
    X = df[FEATURE_COLS].values

    # Target: change from the most recent reading (delta), not absolute utilization.
    #
    # Predicting the delta instead of the absolute value:
    #   - Forces the model to learn WHEN and HOW FAST utilization changes,
    #     not just what its typical absolute level is.
    #   - Prevents util_lag_10m from dominating as a trivial anchor (the
    #     absolute model just learns "stay near the last reading" → everything
    #     looks stable → no directional arrows visible in the frontend).
    #   - Makes hour/minute/day_of_week directly predictive of the target:
    #     "at 11am on Mondays, utilization rises ~3%/10min" rather than
    #     "at 11am on Mondays, utilization is ~70%".
    #   - avg_weekday_delta is already a delta feature, so it aligns exactly
    #     with the new target and becomes especially informative.
    #
    # At inference, predicted_delta + current_util = predicted_absolute_util,
    # so the external API/frontend contract is unchanged.
    y = (df["utilization"] - df["util_lag_10m"]).fillna(0).values

    # Recency weighting: exponential decay with a 1-hour half-life so the model
    # fits the most recent measured trend much more tightly than historical averages.
    #
    # weight = max(floor, 2^(-hours_old))
    #
    #   0 min ago  → 1.00   (most recent scrape)
    #  60 min ago  → 0.50
    # 120 min ago  → 0.25
    # 4.3 h ago    → 0.05   (floor — older data still contributes but at 1/20th weight)
    # 1 week ago   → 0.05   (same floor)
    #
    # The floor keeps enough historical samples for the model to learn the broad
    # daily/weekly patterns; the steep decay ensures the live trend dominates.
    # "Now" is df's newest row, so for the saved model (fitted on all data)
    # the weights favour the latest readings.
    WEIGHT_FLOOR = 0.05
    max_dtime = df["dtime"].max()
    hours_old = (max_dtime - df["dtime"]).dt.total_seconds() / 3600
    sample_weights = np.maximum(WEIGHT_FLOOR, np.power(2.0, -hours_old.values))

    model = RandomForestRegressor(
        n_estimators=100,
        max_depth=10,
        min_samples_split=10,
        min_samples_leaf=5,
        n_jobs=-1,
        random_state=42,
    )
    model.fit(X, y, sample_weight=sample_weights)
    return model


def train_pool(df, pool_name, final=True):
    """Validate on a chronological 80/20 split, then (final=True) refit on all
    rows for the model that gets saved.

    The validation model never sees the newest 20 % (about seven weeks after
    eight months of recording).  Saving it would leave the deployed model
    blind to exactly the most recent behaviour, e.g. the hourly arrival
    booking SWM introduced on 2026-09-22, and would anchor its recency
    weights at the end of the split instead of at the latest reading.
    """
    train, val = split_train_val(df)

    print(f"  Training RandomForest for '{pool_name}' on {len(train)} samples...")
    model = fit_model(train)

    X_val = val[FEATURE_COLS].values
    y_val = (val["utilization"] - val["util_lag_10m"]).fillna(0).values
    y_pred = model.predict(X_val)
    mae  = mean_absolute_error(y_val, y_pred)
    rmse = np.sqrt(mean_squared_error(y_val, y_pred))
    r2   = r2_score(y_val, y_pred)

    # Note: MAE/R² now measure delta-prediction quality, not absolute.
    # Expect R² 0.3–0.7 (much harder than absolute) and MAE 1–4pp.
    print(f"  {pool_name} — delta MAE: {mae:.2f}pp, RMSE: {rmse:.2f}pp, R²: {r2:.3f}")

    if final:
        print(f"  Refitting on all {len(df)} rows for the saved model...")
        model = fit_model(df)

    # Feature importances — sorted descending so you can see what the model relies on.
    importances = sorted(zip(FEATURE_COLS, model.feature_importances_), key=lambda x: -x[1])
    print(f"  Feature importances:")
    for fname, imp in importances:
        bar = "█" * max(1, round(imp * 300))
        print(f"    {fname:<25s} {imp:.4f}  {bar}")

    return model, {"mae": mae, "rmse": rmse, "r2": r2}


# ── Entry point ──────────────────────────────────────────────────────────────

def run_training(pool_name=None, validate_only=False):
    """Run one full training cycle. Returns False if no data was found."""
    print(f"[{datetime.now()}] Starting training cycle...")
    df = load_training_data(pool_name=pool_name)
    if df is None:
        print("No training data found — skipping cycle.")
        return False

    pool_names = df["pool_name"].unique()
    results = {}
    for pool in sorted(pool_names):
        pool_df = df[df["pool_name"] == pool].copy()
        model, metrics = train_pool(pool_df, pool, final=not validate_only)
        results[pool] = metrics

        if not validate_only:
            out_path = os.path.join(MODEL_DIR, f"pool_{pool.replace(' ', '_').replace('-', '_')}.joblib")
            joblib.dump({"model": model, "feature_version": FEATURE_VERSION}, out_path)
            print(f"  Saved: {out_path}")

    print("\n=== Summary ===")
    col = max(len(p) for p in results) if results else 0
    for pool, m in results.items():
        print(f"  {pool:<{col}}  MAE={m['mae']:.1f}%   R²={m['r2']:.3f}")

    if validate_only:
        print("\n(validate-only mode — no models saved)")

    print(f"[{datetime.now()}] Training cycle complete.")
    return True


def main():
    import time

    parser = argparse.ArgumentParser(description="Train pool utilization prediction models")
    parser.add_argument("--pool", type=str, default=None, help="Train only a specific pool")
    parser.add_argument("--validate-only", action="store_true", help="Evaluate without saving models")
    parser.add_argument("--daemon", action="store_true",
                        help="Run continuously: retrain immediately then every 24 hours")
    args = parser.parse_args()

    if args.daemon:
        retrain_hour = int(os.environ.get("RETRAIN_HOUR", "2"))  # default 02:00 Berlin

        def seconds_until_next_run():
            now = datetime.now(BERLIN)
            target = now.replace(hour=retrain_hour, minute=0, second=0, microsecond=0)
            if now >= target:
                target += timedelta(days=1)
            return (target - now).total_seconds()

        while True:
            try:
                run_training(pool_name=args.pool, validate_only=args.validate_only)
            except Exception as e:
                print(f"[{datetime.now()}] Training cycle failed: {e}")
            wait = seconds_until_next_run()
            next_run = datetime.now(BERLIN) + timedelta(seconds=wait)
            print(f"[{datetime.now()}] Next retraining at {next_run.strftime('%Y-%m-%d %H:%M')} Europe/Berlin ({wait/3600:.1f}h from now).")
            time.sleep(wait)
    else:
        ok = run_training(pool_name=args.pool, validate_only=args.validate_only)
        if not ok:
            sys.exit(1)


if __name__ == "__main__":
    main()
