# SWM Pool Utilization Monitor

A monitoring application that tracks historical pool utilization from SWM (Stadtwerke München) swimming pools and correlates it with weather conditions. The dashboard provides insights into how weather affects pool attendance.

[![Pool Dashboard](res/pool_dashboard_20260412_1.png)](http://grid.resolve.bar:8086/)

The live view as of Sunday 12 April 2026, 13:40: the last 3 days, dashed 2-hour forecasts and trend arrows in the pool tiles. Below the chart, the time navigator shows one bar per recorded day; drag it to look at an earlier period.

### Heatmap
![Heatmap](res/heatmap.png)

The heatmap view shows the typical weekly utilization in 30 minute intervals, based on all readings since recording began or, switchable, on a recent rolling window (the last 60 days). The screenshot uses the readings up to 15 April 2026 and each pool's own colour range. The pointer is on the Dante winter pool, so its histogram takes the place of its row neighbour and the row's colour keys are open.

### Daily Statistics
![Daily Statistics](res/dashboard_daily_average_michaelibad.png)

The Daily Statistics view derives general per week day statistics from historical data (screenshot: readings up to 5 April 2026).


## Quick Start

```bash
./start.sh
```

This will:
1. Initialize the SQLite database with required tables (via `db-init` service)
2. Build all Docker images
3. Start all services

See the `Backend maintenance` section below for troubleshooting setup. First time setup may require manual data collection and aggregations services manually, to fill gaps in the backend datastore due to delayed scheduled service execution.

## Dashboard

### Chart
- **Pool utilization** — one coloured line per pool showing utilization (%) over time
- **Lately typical utilization** — with a single pool selected, a thin grey dashed line shows how busy the pool has lately been at the same weekday and time, also across the forecast, so you can see whether it is busier or quieter than usual right now
  - **Time horizon:** the readings of the **28 full days before today** (4 weeks, Berlin time, from midnight 28 days ago up to last midnight), i.e. about four readings per weekday and 10-minute slot. Today's own readings are not included, so the current day is compared with earlier days rather than with itself, and the line stays the same all day. The window moves forward by one day at midnight, so the line follows seasonal changes
  - In longer views (last week, last month) the earlier days shown are themselves part of the 28-day window, so the line follows them more closely; the most meaningful comparison is today and the forecast
  - Each point is the median of those readings within a 50-minute window around its 10-minute slot (about 20 readings); days the pool was closed during its opening hours are left out
  - Where a pool had no open readings in those 28 days (e.g. an outdoor pool after the season ended), the line is not drawn
  - Shown in the live view only; next to a past period, what was usual in the last 4 weeks would be the wrong yardstick
- **Time navigator** — a strip under the chart with one bar per day over the whole recorded history (the day's peak: 90th percentile of its readings, so a single spike does not set the bar). The highlighted window is the period the chart shows; its width is the selected range
  - **Drag** the window or **tap** a day to show that period, e.g. one day, a week or a month in July at full 10-minute detail. Past periods cover whole calendar days (Berlin time); the label above the strip names them
  - **↺ Now** (or dragging to the right end) returns to the live view; on a keyboard, ←/→ move one window, Home/End jump to the oldest period/now
  - In a past period the forecast, trend arrows and the lately-typical line are hidden, and the pool cards show a value only while hovering the chart
  - Works with touch: horizontal drags on the strip move the window, vertical swipes still scroll the page
- **Temperature** — subtle amber area chart indicating temperature (normalized to the 0–100% axis, range –10°C to 35°C)
- **Weather icon** — emoji icons, shown at weather-state change points:
  - Clear / ⛅ Partly cloudy / ☁️ Cloudy / 🌧️ Rain / 🌦️ Drizzle / ❄️ Snow / 🌨️ Sleet / ⛈️ Thunderstorm / 🌫️ Fog
  - 💨 Wind spike (≥15 km/h) / 🌬️ Very strong wind (≥30 km/h)

### Weather toggle
The toolbar button (☁️ / 🌤️) toggles weather overlays on/off:
- Enables/disables the temperature area fill in the chart
- Shows/hides weather icons on the chart
- Shows/hides the weather tile in the pool card list

### Daily Statistics
The "Daily Statistics" option shows the **recurring weekly utilization pattern**:
- **Time horizon:** all readings since recording began (the **Coverage** tile shows how many weeks), refreshed hourly. Seasons are not separated, so a quiet or busy season sits below or above this line; for the current season see the lately-typical line in the live chart
- The line is the **median** week; in _single-pool mode_ the band spans the 25th–75th percentile, i.e. the middle half of observed weeks
- Days a pool was closed during its opening hours (season end, maintenance, early closing) are left out, so they do not pull the typical week towards 0%
- Percentiles use a 50-minute window around each 10-minute slot, so the line stays steady with only one reading per week and slot
- A legend above the chart explains the line and the band
- The statistics tile shows data coverage: 
  - **Coverage** (historic time horizon taken into account for the statistics calculation)
  - **Samples** (total measurements)
  - **Last Update** (last cache refresh)

### Heatmap
The heatmap view shows the **weekly utilization pattern** across 30min time slots:
- Each cell is the **median** utilization of the readings in that weekday and 30-minute slot (Berlin time, correct in summer and winter time)
- Two switches next to the view selector, shown only in the heatmap view and remembered per browser; a hover tip on each button explains it, and one small line under the switches says what is shown. On phones the switches and a compact ↻ refresh button share one row
  - **All time / Recent** (time horizon): _All time_ (default) uses every reading since recording began; _Recent_ is a rolling window of the last 60 days up to today, not tied to the pools' opening or closing dates, so the pattern follows the current time of year — the pools are noticeably quieter in autumn than in spring and summer. Outdoor pools that are closed for the season have no readings in the Recent view
  - **Fixed / Per pool** (colour scale), Green (quiet) → Yellow → Red (busy):
    - _Fixed_ (default): the same bands for every pool (<12%, 12–18%, 18–25%, 25–35%, 35–60%, ≥60% full), so a colour means the same crowd in every pool and the pools can be compared; one legend below the heatmap
    - _Per pool_: the six colours span each pool's own usual range, from the 5th to the 95th percentile of its open half-hour cells. The 5% quietest cells (typically the first half hour after opening) and the 5% busiest (typically weekend afternoons) are clipped to the end colours instead of stretching the scale, so the rest of the week keeps its contrast — e.g. Michaelibad: 8–60% instead of 0–80%. Quiet and busy times then also show in a pool that is never crowded, such as the Dante-Winter-Warmfreibad (2–10%). Each pool has its own legend with the range and colour boundaries, e.g. `≤2% … ≥10% full`; it opens for the row of pools under the mouse pointer (tap on touch screens) and is always shown when a single pool is selected (the general legend below the heatmap is then hidden and the Closed swatch moves into the pool's legend)
- **Histogram**: pointing at a pool's heatmap turns the other pool of the same row into that pool's histogram — how its open half-hour slots are distributed over % full, bars in the active colours, with the median and, in _Per pool_ mode, the p5/p95 range and the clipped tails shaded. Moving the pointer to the other side of the row flips it; leaving the row restores both heatmaps. A pool alone in the last row uses the empty slot next to it; with a single pool selected its histogram is always shown below the heatmap. Narrow screens (one pool per row) only show it for a single selected pool
- **Gray cells**: dark gray = closed — outside the opening hours in `frontend/src/data/pool-opening-hours.json`, or at least 90% of the readings show the pool as closed; light gray = fewer than 5 readings (not enough data)
- **Opening hours** (`frontend/src/data/pool-opening-hours.json`, also read by daily-stats): checked against swm.de in 11/2026. Outdoor pools publish only opening times — closing depends on the weather — so 20:00 is used as the latest closing (no outdoor pool had open readings after 20:15 in the 2026 season); the Dantebad's stadium area is open 7:00/7:30–23:00 in summer too
- **Tooltip**: the cell's utilization and number of readings
- **Icon next to the pool name**: orange sun = outdoor pool (Freibad), blue roof over water = indoor pool (Hallenbad). The type is set per pool in `frontend/src/data/pool-opening-hours.json` (`"type": "outdoor"` / `"indoor"`)

### Pool cards
- One card per pool showing the current (or hovered) utilization percentage
- Colour-coded: green < 40%, yellow 40–70%, red > 70%
- Star button to mark a favourite pool

### Weather tile
- Shows four metrics for the current or hovered timestamp: **Temp**, **Wind**, **Clouds**, **Precip**
- Wind speed is highlighted in red when ≥ 15 km/h

## Services

```mermaid
flowchart TD
    subgraph sources["External sources"]
        swm(["SWM Bäder website<br/>swm.de/baeder/auslastung"])
        meteo(["Open-Meteo API"])
    end

    subgraph collectors["Collectors"]
        poolScraper["pool-scraper<br/>Go · every 10 min"]
        weatherScraper["weather-scraper<br/>Go · hourly"]
        forecastScraper["weather-forecast-scraper<br/>Go · hourly"]
    end

    trackPools[("track_pools")]
    weather[("weather")]
    forecast[("weather_forecast")]

    hours[/"pool-opening-hours.json"/]
    dailyStats["daily-stats<br/>Go · hourly"]
    dailyAvg[("daily_avg_cache")]

    training["ml-training<br/>Python · daily 02:00 Berlin"]
    models[("model_data volume<br/>one model per pool")]
    prediction["ml-prediction<br/>Python · every 10 min"]
    predictions[("predictions")]

    subgraph dashboard["Dashboard"]
        api["api<br/>Go/Gin · port 8085"]
        frontend["frontend<br/>Vue.js on nginx · port 8086"]
    end

    browser(["Browser"])

    swm --> poolScraper --> trackPools
    meteo --> weatherScraper --> weather
    meteo --> forecastScraper --> forecast

    trackPools --> dailyStats
    hours -.-> dailyStats
    dailyStats --> dailyAvg

    trackPools & weather & dailyAvg --> training
    training --> models

    trackPools & forecast & dailyAvg & models --> prediction
    prediction --> predictions

    trackPools & weather & dailyAvg & predictions --> api
    api -->|"/api, proxied by nginx"| frontend
    frontend --> browser
```

Arrows show the direction data flows. The cylinders are tables in the one SQLite file on the `db_data` volume, except `model_data`, the volume that holds the trained models. Left out to keep the graph readable: the lookup tables `pools` and `weather_types`, and the one-shot `db-init` service that creates the schema. [DATABASE.md](DATABASE.md#writers-and-readers) lists every table's writers and readers.

| Service | Technology | Description |
|---------|------------|-------------|
| **api** | Go/Gin | REST API serving pool utilization, weather, and prediction data |
| **pool-scraper** | Go | Collects real-time utilization data from the SWM website |
| **weather-scraper** | Go | Collects current weather data from Open-Meteo API |
| **weather-forecast-scraper** | Go | Collects 7-day weather forecast from Open-Meteo API |
| **daily-stats** | Go | Computes and caches daily statistics |
| **ml-prediction** | Python (scikit-learn) | Runs utilization predictions every 10 minutes |
| **ml-training** | Python (scikit-learn) | Retrains prediction models daily (runs as daemon) |
| **frontend** | Vue.js | Dashboard with historical charts and weather overlay |

### Configuration

| Service | Setting | Default | Description |
|---------|---------|---------|-------------|
| db-init | — | once | One-time setup: creates database file, tables, indexes (runs on first `./start.sh`) |
| pool-scraper | interval | 10 min | Pool data fetch frequency |
| weather-scraper | interval | 1 hour | Current weather fetch frequency |
| weather-forecast-scraper | interval | 1 hour | Weather forecast fetch frequency |
| daily-stats | interval | 1 hour | Daily statistics cache refresh frequency |
| ml-prediction | interval | 10 min | Prediction generation frequency |
| ml-training | interval | 24 hours | Model retraining frequency (runs as daemon) |
| api | port | 8085 | REST API port |
| frontend | port | 8086 | Dashboard port |

## Data Sources

### Pool Utilization
Scrapes real-time utilization ("Auslastung") from [SWM Bäder](https://www.swm.de/baeder/auslastung).
- Sampling frequency **10 minutes**
- Collects utilization percentage for each pool

### Weather Data
Fetches current weather conditions from [Open-Meteo API](https://open-meteo.com/) for Munich coordinates (48.1372°N, 11.5755°E).
- Sampling frequency **1 hour**
- Records temperature, wind speed/direction, precipitation, cloud cover, and weather type

### Weather Forecast
Fetches 7-day weather forecast from [Open-Meteo Forecast API](https://open-meteo.com/).
- Sampling frequency **1 hour**
- Stores hourly forecasts for predicting future pool utilization

### Timezone Handling

| Layer | Format | Timezone | Example |
|-------|--------|----------|---------|
| SWM website (source) | — | Europe/Berlin | "10:30" (local wall-clock) |
| Open-Meteo API (source) | ISO 8601 | Europe/Berlin (requested via `&timezone=`) | `2026-04-06T10:30` |
| SQLite storage (`dtime`) | `YYYY-MM-DD HH:MM:SS` | UTC | `2026-04-06 08:30:00` |
| daily-stats (slot computation) | `time.Time` → slot index | UTC → Europe/Berlin via `time.In()` | slot 189 = Mon 07:30 Berlin |
| api heatmap (`/api/hourly-avg`) | `time.Time` → weekday + 30-min slot | UTC → Europe/Berlin via `time.In()` | slot 15 = 07:30–07:59 Berlin, summer and winter |
| REST API output | RFC 3339 | Europe/Berlin (with UTC offset) | `2026-04-06T10:30:00+02:00` |
| Frontend display | `toLocaleString` | Europe/Berlin (pinned via `timeZone`) | `06.04., 10:30` |

## API Endpoints

| Endpoint | Description |
|----------|-------------|
| `GET /api/health` | Health check |
| `GET /api/pools` | List all tracked pools |
| `GET /api/pool-status` | Current utilization status for all pools |
| `GET /api/history?days=1` | Get pool history (default: 24 hours) |
| `GET /api/history?pool=X&days=30` | Filter by specific pool |
| `GET /api/history?pool=X&days=7&end=2026-07-12T00:00:00%2B02:00` | A past period: `days` calendar days (Berlin time) up to `end` (RFC3339, exclusive) |
| `GET /api/weather?days=1` | Get weather history (default: 24 hours); also accepts `end` |
| `GET /api/daily-overview` | Daily peak per pool (90th percentile of the day) since the first reading, for the time navigator; cached for 10 minutes |
| `GET /api/daily-avg` | Get cached daily statistics |
| `GET /api/daily-avg?pool=X` | Get cached daily statistics for a specific pool |
| `GET /api/hourly-avg` | Heatmap data: per pool, Berlin weekday and 30-minute slot, the median utility (% free, field `mean`) of all readings, with the number of readings and the share that read as closed |
| `GET /api/hourly-avg?days=60` | The same for the last 60 calendar days (Berlin time); `days=0` or no `days` = all data |
| `GET /api/hourly-avg?pool=X` | Heatmap data for a specific pool (combinable with `days`) |
| `GET /api/predictions` | Get current predictions for all pools |

## Data Storage

SQLite database stored in a Docker volume (`db_data`). See [DATABASE.md](DATABASE.md) for the full schema and migration instructions.

## Backend Maintenance

The SQLite database is stored in a Docker volume (`db_data`). Use the following commands to back up and restore.

### Backup

```bash
# Copy the database file from the volume to the host
docker cp swm_pool_utility-api-1:/data/swm_pool_utility.db ./backup_2026MMDD.db
```

### Restore

```bash
# Verify host volume mount point
docker volume inspect swm_pool_utility_db_data --format '{{ .Mountpoint }}'

# Stop the containers to ensure file consistency
docker compose stop api pool-scraper weather-scraper daily-stats

# Replace the .db file on the hosts docker volume mount point
cp ./backup_2026MMDD.db $(docker volume inspect swm_pool_utility_db_data --format '{{ .Mountpoint }}')/swm_pool_utility.db

# Restart services
docker compose start api pool-scraper weather-scraper daily-stats
```

### Trigger Average Statistics Update

```bash
# Run backend statistics updater manually
docker compose exec daily-stats /app/daily-stats --once
```

### Model Retraining

The `ml-training` service runs as a daemon: it retrains all pool models on startup, then repeats every 24 hours. The `ml-prediction` service detects updated `.joblib` files at the start of the next 10-minute cycle and hot-reloads them — no restart needed.

Each model file stores the feature version it was trained with (`FEATURE_VERSION` in `train.py` and `predict.py`, currently 2: calendar features in Berlin time). `ml-prediction` only uses models of its own version and logs `Skipping …: feature version …` for the others, so after an update that changes the features it waits (keeping the previous forecasts in the database) until `ml-training` has retrained on startup — a few minutes — instead of feeding new features into old models.

To force an immediate retrain (retrains now, then resumes the daily schedule):

```bash
# Retrain and redeploy now:
docker compose up -d --build ml-training ml-prediction
docker compose run --rm ml-training          # retrain now
docker compose exec ml-prediction python predict.py
```

For targeted runs (single pool, validation):

```bash
# Single pool — overrides the daemon command with an explicit flag
docker compose run --rm ml-training --pool "Michaelibad"

# Validate metrics without saving models
docker compose run --rm ml-training --validate-only
```

> **Note:** The `avg_weekday_delta` feature depends on `daily_avg_cache`. Make sure `daily-stats` has run at least once before the first training cycle (`docker compose exec daily-stats /app/daily-stats --once`).

#### Changing the Prediction Interval

The prediction step size is controlled by `PREDICTION_INTERVAL_MINUTES` in `ml-prediction/predict.py`.

| Constant | Formula | Example (10 min) | Example (30 min) |
|---|---|---|---|
| `PREDICTION_INTERVALS_1H` | `60 // interval` | `6` | `2` |
| `PREDICTION_INTERVALS_2H` | `120 // interval` | `12` | `4` |

After editing `predict.py`, restart the prediction service to apply the new code:

```bash
docker compose restart ml-prediction
```

_The service does **not** hot-reload code changes — only model file changes (`.joblib`) are detected automatically._


## Predictions

### Overview

Each pool tile shows a trend indicator — a circular icon with a directional arrow — giving a short-term forecast of utilization changes. The prediction service runs every 10 minutes and stores one row per pool in the `predictions` table.

### Trend Direction

The arrow indicates whether utilization is expected to **increase**, **decrease**, or remain **stable** in the next hour:

- **Up** — `delta_1h` exceeds +2 pp (`DIRECTION_THRESHOLD = 2.0` in `ml-prediction/predict.py`)
- **Down** — `delta_1h` is below −2 pp
- **Stable** — change is within ±2 pp (arrow hidden)

### Trend Strength

The thin bar below the arrow shows the **magnitude** of the predicted swing. It is proportional to `trend_strength`, which is calculated as:

```
trend_strength = (|delta_1h| + |delta_2h|) / 2
```

Where:
- `delta_1h` = predicted_utilization(1h) − current_utilization
- `delta_2h` = predicted_utilization(2h) − current_utilization

A bar at 50% width means the model expects roughly a 10% swing in either direction over the next two hours. A bar at 20% means only a ~4% change is expected. This helps distinguish a firm signal (large bar) from noise (small bar) even when the direction arrow is the same.

### Prediction Services

| Service | Technology | Interval |
|---------|-----------|----------|
| **weather-forecast-scraper** | Go | hourly — fetches 7-day weather forecast from Open-Meteo |
| **ml-prediction** | Python (scikit-learn) | 10 min — loads RandomForest models, runs inference, upserts to `predictions` |
| **ml-training** | Python (scikit-learn) | manual — retrains models from historical data |

### Model Architecture

Per-pool **RandomForestRegressor** (one model per pool), trained on:
- **Temporal features** — hour, day-of-week, day-of-year, season, is-weekend, is-holiday, days-to-holiday, all in Berlin local time (so the daily pattern does not shift by an hour at the daylight-saving changes)
- **Weather features** — temperature, wind speed, precipitation, cloud cover
- **Lag features** — utilization at 10/20/30/60 minutes ago, 30-minute and 1-hour rolling means, change/momentum, acceleration
- **Seasonality feature** — `avg_weekday_delta`: typical utilization change over the next 30 min at this weekday+time of day, derived from `daily_avg_cache`

Prediction horizon: 2 hours ahead in 10-minute steps (12 steps per cycle). The service extracts step +1h and +2h, computes the delta from current utilization, and stores `delta_1h`, `delta_2h`, and `trend_strength` per pool.

Training and prediction put the readings on the same 10-minute grid (`snap_to_grid` in both scripts: the scraper writes in the first seconds of a slot, e.g. 14:00:09, and is counted as 14:00). Every lag and rolling window therefore means the same in both, and the forecast starts from the newest reading.

### Model Training

Each pool's model is first fitted on the oldest 80 % of its rows and scored on the newest 20 % (the `MAE` / `R²` in the log). The model that is saved is then refitted on **all** rows, so it also knows the most recent weeks.

```
Loaded 368686 rows for 17 pools
Loaded 5093 weather rows
Loaded 17136 daily-avg cache entries
After feature engineering: 363696 rows
  Train: 9042 rows, Val: 2261 rows  (80/20 split)
  Training RandomForest for 'Dante-Winter-Warmfreibad' on 9042 samples...

Example feature distribution:
  Dante-Winter-Warmfreibad — delta MAE: 0.50pp, RMSE: 0.87pp, R²: 0.733
  Refitting on all 11303 rows for the saved model...
  Feature importances:
    minute                    0.2635  ███████████████████████████████████████████████████████████████████████████████
    day_of_year               0.1546  ██████████████████████████████████████████████
    util_momentum             0.1096  █████████████████████████████████
    hour                      0.0881  ██████████████████████████
    avg_weekday_delta         0.0610  ██████████████████
    util_lag_10m              0.0557  █████████████████
    temperature               0.0506  ███████████████
    util_lag_60m              0.0453  ██████████████
    season                    0.0432  █████████████
    util_rolling_30m          0.0271  ████████
    util_rolling_1h           0.0160  █████
    util_change_30m           0.0158  █████
    cloud_cover               0.0135  ████
    util_change_10m           0.0104  ███
    wind_speed                0.0103  ███
    util_accel                0.0103  ███
    util_lag_30m              0.0101  ███
    util_lag_20m              0.0077  ██
    day_of_week               0.0049  █
    is_weekend                0.0014  █
    is_holiday                0.0007  █
    precipitation             0.0002  █
    days_to_holiday           0.0000  █
=== Summary ===
  Bad Giesing-Harlaching    MAE=1.5%   R²=0.187
  Cosimawellenbad           MAE=1.2%   R²=0.202
  Dante-Winter-Warmfreibad  MAE=0.5%   R²=0.733
  Dantebad                  MAE=0.1%   R²=0.094
  Freibad West              MAE=0.1%   R²=0.310
  Michaeli-Freibad          MAE=0.0%   R²=0.380
  Michaelibad               MAE=1.3%   R²=0.384
  Müller’sches Volksbad     MAE=1.6%   R²=0.419
  Naturbad Georgenschwaige  MAE=0.0%   R²=-1.784
  Naturbad Maria Einsiedel  MAE=0.0%   R²=-0.851
  Nordbad                   MAE=2.0%   R²=0.237
  Olympia-Schwimmhalle      MAE=1.1%   R²=0.455
  Prinzregentenbad          MAE=0.1%   R²=0.176
  Schyrenbad                MAE=0.1%   R²=0.233
  Südbad                    MAE=1.6%   R²=0.310
  Ungererbad                MAE=0.0%   R²=-0.349
  Westbad                   MAE=0.9%   R²=0.403
```
