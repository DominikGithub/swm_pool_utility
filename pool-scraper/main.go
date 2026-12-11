/*
Pool scraper — collects live occupancy data from the SWM website.
*/
package main

import (
	"database/sql"
	"fmt"
	"log"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

var db *sql.DB

// poolIDs caches the pools.id for each pool name so every insert only needs
// a map lookup rather than a DB round-trip.  Populated at startup and updated
// on the rare occasion a previously-unseen pool name appears.
var poolIDs = map[string]int64{}

// minPoolCount is the fewest pools a valid scrape must contain before data is
// written.  SWM runs 9 year-round indoor pools (plus up to 8 seasonal outdoor
// pools), so a scrape with fewer readings is almost certainly a partial render
// (anti-bot wall, renamed section, truncated DOM).  Override via MIN_POOLS when
// the page legitimately shrinks (e.g. several simultaneous long-term closures).
var minPoolCount = 6

// spikeFloor is the highest previous reading from which a sudden drop to 0%
// capacity remaining is still believable.  SWM's widget intermittently serves
// 0% for pools that are plainly not full (see validatePoolStats); when only
// SOME pools are affected the all-zero guard cannot see it, so every 0 is also
// checked against that pool's own recent history.  A pool sitting above 60%
// free capacity cannot fill completely inside one 10-minute interval, so such
// a 0 is discarded.  A genuine fill-up is approached gradually
// (93 → … → 20 → 5 → 1 → 0) and its 0 is kept — hence a threshold well above
// the single-digit readings that precede real full-capacity events.
// Override via SPIKE_FLOOR; set to 0 to disable the guard.
var spikeFloor = 60

// spikeLookbackMinutes bounds how stale the comparison reading may be.  After a
// scraper outage the last stored value says nothing about the pool's present
// state, so the guard stands down rather than discard good data.
const spikeLookbackMinutes = 60

// dbTimeLayout is the UTC format every dtime column uses.
const dbTimeLayout = "2006-01-02 15:04:05"

// --- false-empty correction -------------------------------------------------
//
// The same SWM glitch that serves a raw 0% also reaches pools whose 0 means
// "closed": normalizePoolStats maps it to 100, so instead of a visible zero the
// history gets a false "pool empty" reading.  dropImplausibleZeros cannot judge
// it, because at write time a 100 is genuinely ambiguous — closing time and a
// glitch look identical.
//
// What separates them is what happens NEXT: a real closure persists until the
// pool reopens hours later, whereas a glitch recovers within a sample or two.
// So the call is deferred — once the pool reports a busy value again, a short
// island of 100s bracketed by busy readings is recognised as the glitch it was
// and removed.  The correction therefore lands one interval (~10 min) late,
// which is the price of not having to guess in the moment.
//
// Observed examples (all bracketed by clearly-busy readings):
//
//	Müller'sches Volksbad  2026-10-05 10:10   76 → 100 → 62
//	Südbad                 2026-05-03 14:50    2 → 100 →  2   (packed, "empty", packed)
//
// This applies to every pool, not just the inverted-convention ones: a lone
// "closed" between two busy readings is implausible either way, and pools
// outside the set show the same signature (Bad Giesing-Harlaching, Nordbad,
// Cosimawellenbad).

// falseEmptyBusyMax is the highest reading that still counts as "clearly in
// use" when bracketing a suspect 100.  At 80 the pool has at least a fifth of
// its capacity taken, and it neither empties completely for ten minutes nor
// refills straight after.
//
// The threshold is deliberately not higher.  Readings in the 80–90 band (only
// 10–20% utilized) are the one place where a brief genuine closure is an
// equally good explanation, and raising the bar to 90 would have swept up 87
// further historical samples on that guess — most of them Bad Giesing-Harlaching,
// which legitimately shows a closed notice often.  Override via
// FALSE_EMPTY_BUSY_MAX; set to 0 to disable the correction entirely.
var falseEmptyBusyMax = 80

// falseEmptyMaxRun caps how long an island may be before it is taken at face
// value.  Two samples is 20 minutes; a genuine closure lasts hours.
const falseEmptyMaxRun = 2

// falseEmptyMaxStepMinutes keeps the island contiguous.  A larger step means a
// scraper gap sits between the samples, so they are not consecutive readings
// and nothing can be concluded from them.
const falseEmptyMaxStepMinutes = 20

func init() {
	if v := os.Getenv("MIN_POOLS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			minPoolCount = n
			log.Printf("MIN_POOLS override: %d", n)
		}
	}
	if v := os.Getenv("SPIKE_FLOOR"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 && n <= 100 {
			spikeFloor = n
			log.Printf("SPIKE_FLOOR override: %d", n)
		}
	}
	if v := os.Getenv("FALSE_EMPTY_BUSY_MAX"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 && n < 100 {
			falseEmptyBusyMax = n
			log.Printf("FALSE_EMPTY_BUSY_MAX override: %d", n)
		}
	}
}

// invertedConventionPools lists the pools that report 0% capacity remaining
// when CLOSED instead of 100%.  Outdoor pools (Freibäder) all use this
// convention and — since the 2026-05 redesign — some indoor pools too
// (Michaelibad, Südbad, Müller'sches Volksbad).  Two call sites share the set:
// normalizePoolStats maps their 0 → 100, and dropImplausibleZeros skips them
// because for these pools a raw 0 is ambiguous (closed vs. glitch) and the
// mapping already renders it harmlessly as 0% utilization.
//
// Hallenbäder like Cosimawellenbad are deliberately absent: their 0% during
// operating hours can be genuine (pool at full capacity), which is exactly why
// they are the pools a site-wide 0% glitch leaves visible in history.
var invertedConventionPools = map[string]bool{
	"Dantebad":                 true,
	"Freibad West":             true,
	"Michaeli-Freibad":         true,
	"Michaelibad":              true,
	"Müller'sches Volksbad":    true,
	"Naturbad Georgenschwaige": true,
	"Naturbad Maria Einsiedel": true,
	"Prinzregentenbad":         true,
	"Schyrenbad":               true,
	"Südbad":                   true,
	"Ungererbad":               true,
}

var poolNameReplacer = strings.NewReplacer(
	"\u2018", "'",
	"\u2019", "'",
)

// canonicalPoolName keeps harmless typography changes on the SWM page from
// creating separate database identities for the same pool.
func canonicalPoolName(name string) string {
	return poolNameReplacer.Replace(strings.TrimSpace(name))
}

// canonicalPoolNameSQL is canonicalPoolName as an SQL expression over
// pools.name (char(8216) = ‘, char(8217) = ’), so a lookup also matches rows
// stored under an older spelling.  Keep both in sync.
const canonicalPoolNameSQL = "replace(replace(trim(name), char(8216), ''''), char(8217), '''')"

func initDB() {
	dbPath := os.Getenv("DB_PATH")
	if dbPath == "" {
		dbPath = "/data/swm_pool_utility.db"
	}

	// Wait for a briefly locked database instead of failing at once.
	var err error
	db, err = sql.Open("sqlite3", dbPath+"?_busy_timeout=5000")
	if err != nil {
		log.Fatal(err)
	}

	if err := loadPoolIDs(); err != nil {
		log.Fatalf("could not load pool IDs: %v", err)
	}
}

// loadPoolIDs reads all existing pools into the in-memory cache.
//
// A failure is returned instead of carrying on with an empty cache: on
// 2026-11-21 that let getOrCreatePoolID insert "Müller'sches Volksbad" next
// to the stored "Müller’sches Volksbad", and every later run then wrote the
// readings to the new, empty pool (since repaired in the database).
func loadPoolIDs() error {
	rows, err := db.Query("SELECT id, name FROM pools ORDER BY id")
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			// Brand-new DB before db-init has run: nothing to cache yet.
			log.Printf("warning: pools table not found, starting with no pool IDs")
			return nil
		}
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return err
		}
		// Rows differing only in typography share one key: keep the oldest,
		// which holds the history.
		key := canonicalPoolName(name)
		if _, seen := poolIDs[key]; !seen {
			poolIDs[key] = id
		}
	}
	return rows.Err()
}

// getOrCreatePoolID returns the pools.id for name, inserting a new row if this
// is the first time the pool has been seen.
func getOrCreatePoolID(name string) (int64, error) {
	name = canonicalPoolName(name)
	if id, ok := poolIDs[name]; ok {
		return id, nil
	}
	// Not cached: the pool may still exist under another spelling.  Look it
	// up by canonical name before creating a new identity for it.
	var id int64
	err := db.QueryRow(
		"SELECT id FROM pools WHERE "+canonicalPoolNameSQL+" = ? ORDER BY id LIMIT 1", name,
	).Scan(&id)
	if err == nil {
		poolIDs[name] = id
		return id, nil
	}
	if err != sql.ErrNoRows {
		return 0, fmt.Errorf("lookup pool %q: %w", name, err)
	}
	// INSERT OR IGNORE is safe to call concurrently (single goroutine here, but
	// harmless even if called twice due to restart races).
	if _, err := db.Exec("INSERT OR IGNORE INTO pools(name) VALUES (?)", name); err != nil {
		return 0, fmt.Errorf("insert pool %q: %w", name, err)
	}
	if err := db.QueryRow("SELECT id FROM pools WHERE name = ?", name).Scan(&id); err != nil {
		return 0, fmt.Errorf("lookup pool %q: %w", name, err)
	}
	poolIDs[name] = id
	return id, nil
}

// removeRecentLongTermClosureSamples removes closed observations from every
// selectable history range (up to 30 days) once SWM marks a pool as undergoing
// a long-term closure. Older history remains intact, and a normal percentage
// reading recreates the pool on its first scrape after reopening.
func removeRecentLongTermClosureSamples(name, now string) {
	poolID, ok := poolIDs[canonicalPoolName(name)]
	if !ok {
		return
	}

	result, err := db.Exec(
		"DELETE FROM track_pools WHERE pool_id = ? AND utility = 100 AND dtime >= datetime(?, '-30 days')",
		poolID, now,
	)
	if err != nil {
		log.Printf("failed to remove long-term closure samples for %s: %v", name, err)
		return
	}
	if removed, err := result.RowsAffected(); err == nil && removed > 0 {
		fmt.Printf("Removed %d recent long-term closure samples for %s\n", removed, name)
	}
}

func scrape() error {
	fmt.Println("Starting scrape...")

	configDir := "/tmp/chromium-data"
	os.RemoveAll(configDir)
	os.MkdirAll(configDir, 0755)

	cmd := exec.Command(
		"/usr/bin/chromium",
		"--headless=new",
		"--no-sandbox",
		"--disable-gpu",
		"--disable-dev-shm-usage",
		"--user-data-dir="+configDir,
		"--dump-dom",
		"--virtual-time-budget=20000",
		"https://www.swm.de/baeder/auslastung",
	)

	output, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("chromium failed: %w", err)
	}

	html := string(output)
	fmt.Printf("Got HTML length: %d bytes\n", len(html))

	if len(html) < 1000 {
		return fmt.Errorf("HTML too short: %d bytes", len(html))
	}

	poolStats, unavailablePools := extractPoolData(html)
	fmt.Printf("Found %d pools\n", len(poolStats))

	if err := validatePoolStats(poolStats); err != nil {
		return fmt.Errorf("sanity check failed: %w", err)
	}

	// Explicitly store the current UTC timestamp. All timestamps in the database
	// are UTC ("YYYY-MM-DD HH:MM:SS"). Timezone conversion (e.g. to Europe/Berlin)
	// happens at read time in the API and aggregator.
	now := time.Now().UTC().Format("2006-01-02 15:04:05")

	// Both zero-guards inspect the RAW scrape: validatePoolStats rejects an
	// all-zero page outright, dropImplausibleZeros removes the partial case
	// pool-by-pool, and only afterwards are the 0 → 100 mappings applied.
	if dropped := dropImplausibleZeros(poolStats, now); dropped > 0 {
		fmt.Printf("Discarded %d implausible 0%% reading(s)\n", dropped)
	}
	normalizePoolStats(poolStats)
	for _, name := range unavailablePools {
		removeRecentLongTermClosureSamples(name, now)
	}

	for name, utility := range poolStats {
		poolID, err := getOrCreatePoolID(name)
		if err != nil {
			log.Printf("failed to resolve pool ID for %s: %v", name, err)
			continue
		}
		result, err := db.Exec(
			"INSERT INTO track_pools (pool_id, dtime, utility) VALUES (?, ?, ?) "+
				"ON CONFLICT(pool_id, dtime) DO NOTHING",
			poolID, now, utility,
		)
		if err != nil {
			log.Printf("failed to insert %s: %v", name, err)
			continue
		}
		if affected, _ := result.RowsAffected(); affected == 0 {
			log.Printf("skipped duplicate %s at %s (row already present)", name, now)
			continue
		}
		fmt.Printf("Logged: %s -> %d%%\n", name, utility)
	}

	// Judged only now that this scrape is in: a pool reporting a busy value
	// again proves any short "closed" island just before it was a glitch.
	if corrected := correctFalseEmptySamples(poolStats, now); corrected > 0 {
		fmt.Printf("Removed %d false-empty sample(s) from the preceding interval(s)\n", corrected)
	}

	return nil
}

// extractPoolData returns remaining capacity by pool plus named pools that are
// unavailable due to long-term closures. An ordinary closed pool is stored as
// 100, which the dashboard renders as 0% utilization.
//
// Parsing strategy (current, 2026-06+):
//
//	The SWM page renders each pool as a <li class="bath-capacity-item">
//	element that contains BOTH the pool name (<h3 class="headline-s">)
//	and its utilisation percentage (either a progress bar with
//	style="width: XX%" or a "closed-msg" block).  We parse each <li>
//	as an atomic unit — name, percentage, and closure status all
//	come from the same element, so a closed pool can NEVER borrow its
//	neighbour's number.
//
//	Legacy fallback: if no <li class="bath-capacity-item"> elements are
//	found (pre-2026-05 page design), we fall back to searching for
//	<h3 class="headline-s"> headings and the first following % value,
//	bounded by the next heading.
//
// Values are returned RAW: a closed pool is stored as 100 — or, for pools
// using SWM's inverted convention, as 0 — and the caller applies
// normalizePoolStats after validatePoolStats has inspected the un-mapped
// scrape (so a site-wide 0% glitch stays visible to the guard).
func extractPoolData(html string) (map[string]int, []string) {
	poolStats := make(map[string]int)
	unavailablePools := make([]string, 0)

	poolsSection := extractPoolsSection(html)
	if poolsSection == "" {
		fmt.Println("Could not find pools section")
		return poolStats, unavailablePools
	}

	fmt.Printf("Pools section length: %d bytes\n", len(poolsSection))

	// --- Parse <li class="bath-capacity-item"> elements (current design) ---
	// Each <li> is a self-contained pool card: name + progress bar (or closure msg).
	reItem := regexp.MustCompile(`<li class="bath-capacity-item">`)
	itemLocs := reItem.FindAllStringIndex(poolsSection, -1)

	if len(itemLocs) > 0 {
		reHeadline := regexp.MustCompile(`class="headline-s">([^<]+)</h3>`)
		rePctBar := regexp.MustCompile(`style="width:\s*(\d+)\s*%`)
		reClosed := regexp.MustCompile(`closed-msg`)

		matched := 0
		skipped := 0
		for i, loc := range itemLocs {
			// Section from this <li> to the next (or end of pools section)
			start := loc[0]
			end := len(poolsSection)
			if i+1 < len(itemLocs) {
				end = itemLocs[i+1][0]
			}
			block := poolsSection[start:end]

			// Extract pool name from the first <h3> in this block
			nameMatch := reHeadline.FindStringSubmatch(block)
			if nameMatch == nil {
				continue
			}
			name := strings.TrimSpace(nameMatch[1])

			// Status headings are not pool names. A named pool with a closed-msg,
			// however, is a valid zero-utilization observation and must be stored.
			if isClosureNotice(name) {
				fmt.Printf("  Skipping closure notice: %q\n", name)
				skipped++
				continue
			}
			name = canonicalPoolName(name)
			if reClosed.MatchString(block) {
				if isLongTermClosure(block) {
					unavailablePools = append(unavailablePools, name)
					fmt.Printf("  Unavailable due to long-term closure: %s\n", name)
					skipped++
					continue
				}
				poolStats[name] = 100
				fmt.Printf("  Found closed: %s -> 100%%\n", name)
				skipped++
				continue
			}

			// Extract percentage from the progress bar style attribute
			pctMatch := rePctBar.FindStringSubmatch(block)
			if pctMatch == nil {
				fmt.Printf("  No %% for: %s (closed / no data)\n", name)
				continue
			}
			pct, err := strconv.Atoi(pctMatch[1])
			if err != nil || pct < 0 || pct > 100 {
				continue
			}

			poolStats[name] = pct
			fmt.Printf("  Found: %s -> %d%%\n", name, pct)
			matched++
		}
		fmt.Printf("  Parsed %d pool cards (%d with %%, %d closed)\n",
			len(itemLocs), matched, skipped)
	}

	// --- Legacy fallback: headline-s headings with bounded search ---
	if len(poolStats) == 0 {
		fmt.Println("  No bath-capacity-item elements — trying legacy fallback")
		type headline struct {
			name  string
			start int
		}
		var headlines []headline
		reHeadline := regexp.MustCompile(`class="headline-s">([^<]+)</h3>`)
		for _, m := range reHeadline.FindAllStringSubmatchIndex(poolsSection, -1) {
			if len(m) >= 4 {
				if name := strings.TrimSpace(poolsSection[m[2]:m[3]]); name != "" {
					headlines = append(headlines, headline{name, m[1]})
				}
			}
		}
		if len(headlines) == 0 {
			snippet := poolsSection
			if len(snippet) > 800 {
				snippet = snippet[:800]
			}
			fmt.Printf("  No pool name candidates found. Snippet:\n%s\n", snippet)
			return poolStats, unavailablePools
		}
		rePercent := regexp.MustCompile(`(\d+)\s*%`)
		nextStart := func(i int) int {
			if i+1 < len(headlines) {
				return headlines[i+1].start
			}
			return len(poolsSection)
		}
		skipped := 0
		matched := 0
		for i, h := range headlines {
			if isClosureNotice(h.name) {
				fmt.Printf("  Skipping closure notice: %q\n", h.name)
				skipped++
				continue
			}
			name := canonicalPoolName(h.name)
			searchArea := poolsSection[h.start:nextStart(i)]
			found := false
			for _, pctMatch := range rePercent.FindAllStringSubmatch(searchArea, 1) {
				if len(pctMatch) >= 2 {
					pct, err := strconv.Atoi(pctMatch[1])
					if err == nil && pct >= 0 && pct <= 100 {
						poolStats[name] = pct
						fmt.Printf("  Found: %s -> %d%%\n", name, pct)
						found = true
						matched++
						break
					}
				}
			}
			if !found {
				fmt.Printf("  No %% for: %s (closed / no data)\n", h.name)
			}
		}
		fmt.Printf("  Legacy parse: %d names (%d with %%, %d closure notices)\n",
			len(headlines), matched, skipped)
	}

	return poolStats, unavailablePools
}

// validatePoolStats rejects scrapes that are almost certainly wrong before
// they reach the database, so a broken or half-rendered page cannot poison
// history.  It runs on the RAW values (before normalizePoolStats): the raw 0%
// signal is unambiguous, whereas the inverted-convention mapping below would
// otherwise hide it.  Two failure modes are guarded:
//
//  1. Too few pools — a partial load (anti-bot wall, renamed section, truncated
//     DOM dump) yields only a handful of readings.
//  2. Every pool at 0% — the documented site-wide glitch (Apr 2026).  A
//     genuine "all pools at full capacity in the same instant" never happens.
//
// An all-100 scrape is deliberately accepted: that is the normal overnight
// state when every pool is closed, and the honest reading for a full-site
// closure.
func validatePoolStats(poolStats map[string]int) error {
	if len(poolStats) == 0 {
		return fmt.Errorf("no pools found in HTML")
	}
	if len(poolStats) < minPoolCount {
		return fmt.Errorf("only %d pools found (minimum %d) — page likely partial or broken", len(poolStats), minPoolCount)
	}
	for _, utility := range poolStats {
		if utility != 0 {
			return nil
		}
	}
	return fmt.Errorf("all %d pools report 0%% capacity remaining — site-wide glitch, discarding", len(poolStats))
}

// normalizePoolStats applies the SWM "inverted convention": certain pools
// report 0% capacity remaining when closed instead of 100%.  Stored as 100
// they render as 0% utilization, matching the Hallenbad convention.  This runs
// AFTER validatePoolStats so the guard sees the un-mapped scrape.
//
// Outdoor pools (Freibäder) all use the inverted convention and — since the
// 2026-05 redesign — some indoor pools too (Michaelibad, Südbad, Müller'sches
// Volksbad).  Hallenbäder like Cosimawellenbad are NOT in the set: their 0%
// during operating hours can be genuine (pool at full capacity).
func normalizePoolStats(poolStats map[string]int) {
	for name, utility := range poolStats {
		if utility == 0 && invertedConventionPools[name] {
			poolStats[name] = 100
			fmt.Printf("  Normalized closed pool: %s 0%% → 100%%\n", name)
		}
	}
}

// dropImplausibleZeros removes 0% readings that this pool cannot physically
// have reached since its previous sample, and returns how many it discarded.
//
// It complements validatePoolStats: that guard only fires when EVERY pool
// reads 0, but SWM's glitch is frequently partial (observed Oct 2026: 11 of 30
// affected scrapes had only some pools at 0).  A partial glitch therefore
// reaches history as a one-sample cliff from ~93% straight to 0% and back,
// which is what makes the dashboard graphs spiky and drags the daily averages
// and ML training targets down.
//
// Only pools outside invertedConventionPools are examined — for the others a
// raw 0 legitimately means "closed" and normalizePoolStats maps it to 100.
//
// A discarded reading is simply not written, leaving a single-interval gap.
// That is the honest representation: the site did not tell us the real value.
// Charts bridge one missing 10-minute point invisibly, whereas a 0 would be
// read as "completely full".  Because nothing is stored, the comparison value
// for the next scrape stays the pre-glitch reading, so a glitch lasting half an
// hour is rejected for its whole duration rather than only on its first sample.
func dropImplausibleZeros(poolStats map[string]int, now string) int {
	if spikeFloor <= 0 {
		return 0
	}
	dropped := 0
	for name, utility := range poolStats {
		if utility != 0 || invertedConventionPools[name] {
			continue
		}
		poolID, ok := poolIDs[canonicalPoolName(name)]
		if !ok {
			continue // first time we have seen this pool: no history to judge against
		}
		prev, ok := lastRecentUtility(poolID, now)
		if !ok || prev <= spikeFloor {
			continue // no recent reading, or 0 was approached gradually — believable
		}
		delete(poolStats, name)
		dropped++
		log.Printf("discarded implausible 0%% for %s (previous reading %d%% within %dmin) — partial site-wide glitch",
			name, prev, spikeLookbackMinutes)
	}
	return dropped
}

// lastRecentUtility returns the pool's most recent reading strictly before now
// and no older than spikeLookbackMinutes, reporting false when there is none.
func lastRecentUtility(poolID int64, now string) (int, bool) {
	var utility int
	err := db.QueryRow(
		"SELECT utility FROM track_pools WHERE pool_id = ? AND dtime < ? "+
			"AND dtime >= datetime(?, ?) ORDER BY dtime DESC LIMIT 1",
		poolID, now, now, fmt.Sprintf("-%d minutes", spikeLookbackMinutes),
	).Scan(&utility)
	if err != nil {
		if err != sql.ErrNoRows {
			log.Printf("failed to read previous utility for pool %d: %v", poolID, err)
		}
		return 0, false
	}
	return utility, true
}

// correctFalseEmptySamples re-examines the samples just before this scrape and
// removes a short island of "closed" (100) readings that the pool evidently did
// not have, returning how many rows it deleted.  See the false-empty notes
// above for why this can only be decided in hindsight.
//
// Deleting rather than rewriting keeps the table free of invented observations:
// the site never reported a usable value for that interval, and one missing
// ten-minute point is bridged invisibly by the charts, whereas a false "empty"
// drags the averages down and teaches the predictor that the pool emptied.
func correctFalseEmptySamples(poolStats map[string]int, now string) int {
	if falseEmptyBusyMax <= 0 {
		return 0
	}
	nowT, err := time.Parse(dbTimeLayout, now)
	if err != nil {
		return 0
	}

	corrected := 0
	for name, utility := range poolStats {
		// Only a pool that is clearly in use again proves the island was wrong.
		if utility > falseEmptyBusyMax {
			continue
		}
		poolID, ok := poolIDs[canonicalPoolName(name)]
		if !ok {
			continue
		}
		island := falseEmptyIslandIDs(poolID, now, nowT)
		for _, id := range island {
			if _, err := db.Exec("DELETE FROM track_pools WHERE id = ?", id); err != nil {
				log.Printf("failed to remove false-empty sample %d for %s: %v", id, name, err)
				continue
			}
			corrected++
		}
		if len(island) > 0 {
			log.Printf("removed %d false-empty sample(s) for %s (pool busy again at %d%% capacity remaining)",
				len(island), name, utility)
		}
	}
	return corrected
}

// falseEmptyIslandIDs returns the ids of a contiguous run of 100s immediately
// preceding now, but only when that run is short AND the reading just before it
// shows the pool clearly in use.  Anything else — a long run, a non-contiguous
// one, or a run reaching back to another closed reading (the normal overnight
// case, where the pool reopens after hours at 100) — yields nothing.
func falseEmptyIslandIDs(poolID int64, now string, nowT time.Time) []int64 {
	rows, err := db.Query(
		"SELECT id, dtime, utility FROM track_pools WHERE pool_id = ? AND dtime < ? "+
			"ORDER BY dtime DESC LIMIT ?",
		poolID, now, falseEmptyMaxRun+1,
	)
	if err != nil {
		log.Printf("failed to inspect recent samples for pool %d: %v", poolID, err)
		return nil
	}
	defer rows.Close()

	var island []int64
	follower := nowT // timestamp of the sample after the one being examined

	for rows.Next() {
		var id int64
		var at time.Time // go-sqlite3 parses DATETIME columns into time.Time (UTC)
		var utility int
		if err := rows.Scan(&id, &at, &utility); err != nil {
			log.Printf("failed to scan recent sample for pool %d: %v", poolID, err)
			return nil
		}
		if follower.Sub(at) > falseEmptyMaxStepMinutes*time.Minute {
			return nil // a gap sits here: these are not consecutive readings
		}

		if utility == 100 {
			if len(island) >= falseEmptyMaxRun {
				return nil // long enough to be a real closure
			}
			island = append(island, id)
			follower = at
			continue
		}

		// First non-closed reading below the island decides it.
		if len(island) > 0 && utility <= falseEmptyBusyMax {
			return island
		}
		return nil
	}
	return nil // ran out of history before the bracket was confirmed
}

// isLongTermClosure identifies renovation and maintenance notices inside a
// named pool card. Unlike normal opening-hours closures, these pools should be
// unavailable until SWM publishes a regular capacity percentage again.
func isLongTermClosure(block string) bool {
	lower := strings.ToLower(block)
	for _, phrase := range []string{
		"sanierungsarbeit",
		"sanierung",
		"renovierung",
		"modernisierung",
		"in revision",
		"instandhaltung",
		"wartungsarbeit",
		"umbau",
	} {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

// isClosureNotice returns true when name looks like a closure/status message
// rather than an actual swimming-pool name.  The SWM website renders these
// headlines for pools that are temporarily out of service (renovation,
// seasonal closure, etc.), e.g. "Geschlossen – in Revision".  Accepting
// such strings as pool names would create phantom pool entries and
// incorrectly assign another pool's utilisation percentage to them.
func isClosureNotice(name string) bool {
	lower := strings.ToLower(name)
	for _, phrase := range []string{
		"geschlossen",
		"closed",
		"ab sofort",
		"in revision",
		"instandhaltung",
		"wartungsarbeit",
		"revision",
	} {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	// If the name is extremely short and not a known pool, it's suspicious.
	if len(strings.TrimSpace(name)) < 4 {
		return true
	}
	return false
}

// extractPoolsSection returns the HTML spanning all swimming-pool sections,
// stopping before the sauna section.  It tries several known section IDs so
// that a future page rename degrades gracefully instead of silently returning
// no data.
//
// Known page structures:
//
//	2026-05+  id="freibad"  (outdoor pools)
//	          id="hallenbad" (indoor pools)
//	          id="sauna"    (saunas — marks the end; excluded)
//
//	~2026-04  id="bad"      (all pools combined)
//	          id="sauna"    (saunas — marks the end; excluded)
func extractPoolsSection(html string) string {
	// IDs that mark the start of a pools section (tried from left-most occurrence).
	poolStartIDs := []string{"freibad", "hallenbad", "bad"}

	reID := func(id string) *regexp.Regexp {
		return regexp.MustCompile(`<div[^>]*\bid="` + regexp.QuoteMeta(id) + `"[^>]*>`)
	}

	// Find the earliest occurrence of any known pool-start section.
	start := -1
	foundID := ""
	for _, id := range poolStartIDs {
		loc := reID(id).FindStringIndex(html)
		if loc != nil && (start == -1 || loc[0] < start) {
			start = loc[0]
			foundID = id
		}
	}

	if start == -1 {
		fmt.Println("Could not find any pool section (tried: freibad, hallenbad, bad)")
		// Diagnostic: list every <div id="..."> seen, to speed up future debugging.
		reDivID := regexp.MustCompile(`<div[^>]*\bid="([^"]+)"`)
		for _, m := range reDivID.FindAllStringSubmatch(html, 40) {
			fmt.Printf("  Saw div id=%q\n", m[1])
		}
		return ""
	}

	fmt.Printf("  Found pool section start: id=%q\n", foundID)
	section := html[start:]

	// Clip at the sauna section (we never want sauna entries).
	if saunaLoc := reID("sauna").FindStringIndex(section); saunaLoc != nil {
		section = section[:saunaLoc[0]]
		fmt.Println("  Clipped section at id=\"sauna\"")
	}

	return section
}

func main() {
	interval := 10
	runOnce := false

	for _, arg := range os.Args[1:] {
		if arg == "--once" || arg == "-o" {
			runOnce = true
		} else if v, err := strconv.Atoi(arg); err == nil {
			interval = v
		}
	}

	initDB()
	defer db.Close()

	if runOnce {
		fmt.Println("SWM Pool Scraper running once...")
		if err := scrape(); err != nil {
			log.Printf("Scrape failed: %v", err)
			os.Exit(1)
		}
		return
	}

	fmt.Printf("SWM Pool Scraper starting (interval: %d min)\n", interval)

	ticker := time.NewTicker(time.Duration(interval) * time.Minute)
	defer ticker.Stop()

	if err := scrape(); err != nil {
		log.Printf("Initial scrape failed: %v", err)
	}

	for range ticker.C {
		if err := scrape(); err != nil {
			log.Printf("Scrape failed: %v", err)
		}
	}
}
