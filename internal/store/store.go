// Package store keeps searches, seen ads and settings in SQLite.
package store

import (
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/Omar-Alodwan/kleinanzeigen-scraper/ka"
)

//go:embed schema.sql
var schema string

// Store is the SQLite database holding searches, seen ads and settings.
type Store struct{ db *sql.DB }

// Open opens (or creates) the database at path and applies the schema.
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db}, nil
}

// migrate adds columns newer than an existing database, all or nothing. Keep in sync with schema.sql.
func migrate(sqlDB *sql.DB) error {
	db, err := sqlDB.Begin()
	if err != nil {
		return err
	}
	defer db.Rollback()
	for _, c := range []struct{ table, name, def string }{
		{"searches", "require", `TEXT NOT NULL DEFAULT ''`},
		{"searches", "offers_only", `INTEGER NOT NULL DEFAULT 1`},
		{"searches", "max_age_days", `INTEGER NOT NULL DEFAULT 30`},
		{"searches", "source", `TEXT NOT NULL DEFAULT 'ka'`},
		{"searches", "alt_keywords", `TEXT NOT NULL DEFAULT ''`},
		{"searches", "md_min_price", `INTEGER NOT NULL DEFAULT 0`},
		{"searches", "md_max_price", `INTEGER NOT NULL DEFAULT 0`},
		{"ads", "prev_price", `INTEGER`},
		{"ads", "notified_at", `INTEGER NOT NULL DEFAULT 0`},
	} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name=?`, c.table, c.name).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			if _, err := db.Exec(`ALTER TABLE ` + c.table + ` ADD COLUMN ` + c.name + ` ` + c.def); err != nil {
				return err
			}
			// mydealz ad IDs became "md-" prefixed with "both", so they can't clash with Kleinanzeigen IDs.
			if c.name == "md_min_price" {
				if _, err := db.Exec(`UPDATE ads SET ad_id='md-'||ad_id WHERE search_id IN (SELECT id FROM searches WHERE source='md')`); err != nil {
					return err
				}
			}
		}
	}
	return db.Commit()
}

func (s *Store) Close() error { return s.db.Close() }

// Search is one saved search. Times are unix seconds, 0 meaning unset.
type Search struct {
	ID                       int64
	Source                   string // "ka", "md" or "both"
	Name, Keyword            string
	AltKeywords              string // comma separated, each searched as well
	CategoryID, CategoryName string
	LocationID, LocationName string
	DistanceKm               int
	MinPrice, MaxPrice       int
	MDMinPrice, MDMaxPrice   int // mydealz prices when Source is "both"
	PrivateOnly              bool
	Exclude                  string // comma separated words
	Require                  string // comma separated words, all must appear
	OffersOnly               bool   // hide "Suche" ads
	MaxAgeDays               int    // 0 means no limit
	Attrs                    map[string]string
	IntervalMin              int
	EndsAt                   int64
	Paused, Baseline         bool
	NextRunAt, LastRunAt     int64
	LastError                string
	LastTotal                int
	WebURL                   string
}

// Query converts a saved search into an API query.
func (s Search) Query() ka.Query {
	return ka.Query{Keyword: s.Keyword, CategoryID: s.CategoryID, LocationID: s.LocationID, DistanceKm: s.DistanceKm,
		MinPrice: s.MinPrice, MaxPrice: s.MaxPrice, PrivateOnly: s.PrivateOnly, OffersOnly: s.OffersOnly, Attrs: s.Attrs}
}

// SourceOrKA is the search's source, Kleinanzeigen when unset.
func (s Search) SourceOrKA() string {
	if s.Source == "md" || s.Source == "both" {
		return s.Source
	}
	return "ka"
}

// PerSite splits a search into one search per site, each with Source "ka" or "md" and that site's prices.
func (s Search) PerSite() []Search {
	md := s
	md.Source = "md"
	// Category, place and seller filters only exist on Kleinanzeigen.
	md.CategoryID, md.CategoryName, md.LocationID, md.LocationName = "", "", "", ""
	md.DistanceKm, md.PrivateOnly, md.OffersOnly, md.Attrs = 0, false, false, map[string]string{}
	switch s.SourceOrKA() {
	case "md":
		return []Search{md}
	case "both":
		md.MinPrice, md.MaxPrice = s.MDMinPrice, s.MDMaxPrice
		ka := s
		ka.Source = "ka"
		return []Search{ka, md}
	}
	return []Search{s}
}

// Keywords returns the main keyword followed by the alternatives.
func (s Search) Keywords() []string {
	out, seen := []string{s.Keyword}, map[string]bool{strings.ToLower(s.Keyword): true}
	for _, k := range strings.Split(s.AltKeywords, ",") {
		if k = strings.TrimSpace(k); k != "" && !seen[strings.ToLower(k)] {
			seen[strings.ToLower(k)] = true
			out = append(out, k)
		}
	}
	return out
}

// ExcludeWords returns the lowercase words that disqualify an ad.
func (s Search) ExcludeWords() []string { return splitWords(s.Exclude) }

// RequireWords returns the lowercase words an ad must contain.
func (s Search) RequireWords() []string { return splitWords(s.Require) }

func splitWords(list string) []string {
	var out []string
	for _, w := range strings.Split(list, ",") {
		if w = strings.ToLower(strings.TrimSpace(w)); w != "" {
			out = append(out, w)
		}
	}
	return out
}

// SameFilters reports whether two searches would return the same ads.
func (s Search) SameFilters(o Search) bool {
	a, _ := json.Marshal(s.Attrs) // Marshal sorts map keys
	b, _ := json.Marshal(o.Attrs)
	return s.SourceOrKA() == o.SourceOrKA() && s.MDMinPrice == o.MDMinPrice && s.MDMaxPrice == o.MDMaxPrice &&
		s.Keyword == o.Keyword && strings.EqualFold(s.AltKeywords, o.AltKeywords) && s.CategoryID == o.CategoryID && s.LocationID == o.LocationID &&
		s.DistanceKm == o.DistanceKm && s.MinPrice == o.MinPrice && s.MaxPrice == o.MaxPrice &&
		s.PrivateOnly == o.PrivateOnly && strings.EqualFold(s.Exclude, o.Exclude) && string(a) == string(b) &&
		strings.EqualFold(s.Require, o.Require) && s.OffersOnly == o.OffersOnly && s.MaxAgeDays == o.MaxAgeDays
}

const searchCols = `id,name,keyword,category_id,category_name,location_id,location_name,distance_km,min_price,max_price,
	private_only,exclude,attrs,interval_min,ends_at,paused,baseline,next_run_at,last_run_at,last_error,last_total,web_url,require,offers_only,max_age_days,source,alt_keywords,md_min_price,md_max_price`

func scanSearch(row interface{ Scan(...any) error }) (Search, error) {
	var s Search
	var attrs string
	err := row.Scan(&s.ID, &s.Name, &s.Keyword, &s.CategoryID, &s.CategoryName, &s.LocationID, &s.LocationName,
		&s.DistanceKm, &s.MinPrice, &s.MaxPrice, &s.PrivateOnly, &s.Exclude, &attrs, &s.IntervalMin, &s.EndsAt,
		&s.Paused, &s.Baseline, &s.NextRunAt, &s.LastRunAt, &s.LastError, &s.LastTotal, &s.WebURL, &s.Require, &s.OffersOnly, &s.MaxAgeDays, &s.Source, &s.AltKeywords, &s.MDMinPrice, &s.MDMaxPrice)
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal([]byte(attrs), &s.Attrs)
}

func (st *Store) Searches() ([]Search, error) {
	rows, err := st.db.Query(`SELECT ` + searchCols + ` FROM searches ORDER BY paused, name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Search
	for rows.Next() {
		s, err := scanSearch(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (st *Store) Search(id int64) (Search, error) {
	return scanSearch(st.db.QueryRow(`SELECT `+searchCols+` FROM searches WHERE id=?`, id))
}

// Create saves a new search, due immediately so its silent first run happens soon.
func (st *Store) Create(s Search, now int64) (int64, error) {
	attrs, _ := json.Marshal(s.Attrs)
	r, err := st.db.Exec(`INSERT INTO searches(name,keyword,category_id,category_name,location_id,location_name,distance_km,
		min_price,max_price,private_only,exclude,attrs,interval_min,ends_at,next_run_at,require,offers_only,max_age_days,source,alt_keywords,md_min_price,md_max_price) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		s.Name, s.Keyword, s.CategoryID, s.CategoryName, s.LocationID, s.LocationName, s.DistanceKm,
		s.MinPrice, s.MaxPrice, s.PrivateOnly, s.Exclude, string(attrs), s.IntervalMin, s.EndsAt, now, s.Require, s.OffersOnly, s.MaxAgeDays, s.SourceOrKA(), s.AltKeywords,
		s.MDMinPrice, s.MDMaxPrice)
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

// Update saves edits. Changed filters forget the old ads and make the next run silent, so edits cause no flood of alerts.
func (st *Store) Update(s Search, now int64) error {
	old, err := st.Search(s.ID)
	if err != nil {
		return err
	}
	attrs, _ := json.Marshal(s.Attrs)
	tx, err := st.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`UPDATE searches SET name=?,keyword=?,category_id=?,category_name=?,location_id=?,location_name=?,distance_km=?,
		min_price=?,max_price=?,private_only=?,exclude=?,attrs=?,interval_min=?,ends_at=?,require=?,offers_only=?,max_age_days=?,alt_keywords=?,source=?,md_min_price=?,md_max_price=? WHERE id=?`,
		s.Name, s.Keyword, s.CategoryID, s.CategoryName, s.LocationID, s.LocationName, s.DistanceKm,
		s.MinPrice, s.MaxPrice, s.PrivateOnly, s.Exclude, string(attrs), s.IntervalMin, s.EndsAt, s.Require, s.OffersOnly, s.MaxAgeDays, s.AltKeywords,
		s.SourceOrKA(), s.MDMinPrice, s.MDMaxPrice, s.ID)
	if err != nil {
		return err
	}
	if !old.SameFilters(s) {
		if _, err = tx.Exec(`DELETE FROM ads WHERE search_id=?`, s.ID); err != nil {
			return err
		}
		if _, err = tx.Exec(`UPDATE searches SET baseline=1,next_run_at=?,web_url='',last_total=0 WHERE id=?`, now, s.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (st *Store) Delete(id int64) error {
	_, err := st.db.Exec(`DELETE FROM searches WHERE id=?`, id)
	return err
}

func (st *Store) SetPaused(id int64, paused bool, nextRun int64) error {
	_, err := st.db.Exec(`UPDATE searches SET paused=?,next_run_at=? WHERE id=?`, paused, nextRun, id)
	return err
}

// Queue makes a search due now. The scheduler still applies the spacing rules.
func (st *Store) Queue(id int64, now int64) error {
	_, err := st.db.Exec(`UPDATE searches SET next_run_at=? WHERE id=? AND paused=0`, now, id)
	return err
}

// NextDue returns the active search that has waited longest, or false.
func (st *Store) NextDue(now int64) (Search, bool, error) {
	s, err := scanSearch(st.db.QueryRow(`SELECT `+searchCols+` FROM searches WHERE paused=0 AND next_run_at<=? ORDER BY next_run_at, id LIMIT 1`, now))
	if errors.Is(err, sql.ErrNoRows) {
		return s, false, nil
	}
	return s, err == nil, err
}

// OtherRuns returns upcoming run times of all other active searches.
func (st *Store) OtherRuns(id int64) ([]int64, error) {
	rows, err := st.db.Query(`SELECT next_run_at FROM searches WHERE paused=0 AND id<>?`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var t int64
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ExpireEnded pauses searches past their end date and returns them.
func (st *Store) ExpireEnded(now int64) ([]Search, error) {
	rows, err := st.db.Query(`UPDATE searches SET paused=1 WHERE paused=0 AND ends_at>0 AND ends_at<=? RETURNING `+searchCols, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Search
	for rows.Next() {
		s, err := scanSearch(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// RunResult records the outcome of a run, and adds it to the run history. A zero NextRunAt keeps the search due.
func (st *Store) RunResult(id, ranAt, nextRunAt int64, errMsg string) error {
	tx, err := st.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`UPDATE searches SET last_run_at=?,last_error=?,next_run_at=CASE WHEN ?>0 THEN ? ELSE next_run_at END WHERE id=?`,
		ranAt, errMsg, nextRunAt, nextRunAt, id); err != nil {
		return err
	}
	// Ads stored by this run have first_seen at or after ranAt, which is taken before the run starts.
	if _, err = tx.Exec(`INSERT INTO runs(search_id,at,total,new_ads,error) SELECT id,?,last_total,
		(SELECT COUNT(*) FROM ads WHERE search_id=? AND first_seen>=?),? FROM searches WHERE id=?`, ranAt, id, ranAt, errMsg, id); err != nil {
		return err
	}
	if _, err = tx.Exec(`DELETE FROM runs WHERE search_id=? AND rowid NOT IN (SELECT rowid FROM runs WHERE search_id=? ORDER BY at DESC LIMIT 20)`, id, id); err != nil {
		return err
	}
	return tx.Commit()
}

// Run is one past run of a search.
type Run struct {
	At, Total, New int64
	Error          string
}

// Runs lists a search's latest runs, newest first.
func (st *Store) Runs(searchID int64) ([]Run, error) {
	rows, err := st.db.Query(`SELECT at,total,new_ads,error FROM runs WHERE search_id=? ORDER BY at DESC, rowid DESC`, searchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		var r Run
		if err := rows.Scan(&r.At, &r.Total, &r.New, &r.Error); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SetSearchInfo stores the latest match count and website link.
func (st *Store) SetSearchInfo(id int64, total int, webURL string) error {
	_, err := st.db.Exec(`UPDATE searches SET last_total=?,web_url=? WHERE id=?`, total, webURL, id)
	return err
}

// StoredAd is an ad as remembered for one search.
type StoredAd struct {
	AdID, Title, PriceType, City, Distance, URL, Image string
	Price                                              int
	FirstSeen, LastSeen                                int64
	NotifiedPrice, PrevPrice                           sql.NullInt64
	NotifiedAt                                         int64
}

// Find is an announced ad with the search that found it.
type Find struct {
	StoredAd
	SearchID   int64
	SearchName string
}

const adCols = `ad_id,title,price_type,city,distance,url,image,price,first_seen,last_seen,notified_price,prev_price,notified_at`

// RecentFinds lists the ads most recently sent to Telegram, across all searches.
func (st *Store) RecentFinds(limit int) ([]Find, error) {
	rows, err := st.db.Query(`SELECT `+adCols+`,searches.id,searches.name FROM ads JOIN searches ON searches.id=ads.search_id
		WHERE notified_at>0 ORDER BY notified_at DESC, ads.rowid DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Find
	for rows.Next() {
		var f Find
		if err := rows.Scan(append(f.adDest(), &f.SearchID, &f.SearchName)...); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (a *StoredAd) adDest() []any {
	return []any{&a.AdID, &a.Title, &a.PriceType, &a.City, &a.Distance, &a.URL, &a.Image, &a.Price, &a.FirstSeen, &a.LastSeen, &a.NotifiedPrice, &a.PrevPrice, &a.NotifiedAt}
}

// UpsertAd records an ad as seen and reports whether it was unknown.
// A price rise moves notified_price up, so a later drop from the higher price alerts again.
func (st *Store) UpsertAd(searchID int64, a ka.Ad, now int64) (isNew bool, err error) {
	news, err := st.UpsertAds(searchID, []ka.Ad{a}, now)
	return err == nil && news[0], err
}

// UpsertAds is UpsertAd for a whole page in one transaction, so a page costs one disk sync instead of one per ad.
func (st *Store) UpsertAds(searchID int64, ads []ka.Ad, now int64) (isNew []bool, err error) {
	tx, err := st.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	for _, a := range ads {
		n, err := upsertAd(tx, searchID, a, now)
		if err != nil {
			return nil, err
		}
		isNew = append(isNew, n)
	}
	return isNew, tx.Commit()
}

func upsertAd(tx *sql.Tx, searchID int64, a ka.Ad, now int64) (isNew bool, err error) {
	var exists int
	err = tx.QueryRow(`SELECT 1 FROM ads WHERE search_id=? AND ad_id=?`, searchID, a.ID).Scan(&exists)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	isNew = errors.Is(err, sql.ErrNoRows)
	_, err = tx.Exec(`INSERT INTO ads(search_id,ad_id,title,price,price_type,city,distance,url,image,first_seen,last_seen)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(search_id,ad_id) DO UPDATE SET
			prev_price=CASE WHEN excluded.price>=0 AND ads.price>excluded.price THEN ads.price
				WHEN excluded.price>ads.price THEN NULL ELSE prev_price END,
			title=excluded.title,price=excluded.price,price_type=excluded.price_type,
			city=excluded.city,distance=excluded.distance,url=excluded.url,image=excluded.image,last_seen=excluded.last_seen,
			notified_price=CASE WHEN notified_price IS NOT NULL AND excluded.price>notified_price THEN excluded.price ELSE notified_price END`,
		searchID, a.ID, a.Title, a.Price, a.PriceType, a.City, a.Distance, a.URL, a.Image, now, now)
	return isNew, err
}

// PendingAlerts lists ads never announced, plus real price drops, newest first.
func (st *Store) PendingAlerts(searchID int64) ([]StoredAd, error) {
	rows, err := st.db.Query(`SELECT `+adCols+` FROM ads
		WHERE search_id=? AND (notified_price IS NULL OR (price>=0 AND notified_price>=0 AND price<notified_price))
		ORDER BY first_seen DESC, rowid DESC`, searchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanAds(rows)
}

func scanAds(rows *sql.Rows) ([]StoredAd, error) {
	var out []StoredAd
	for rows.Next() {
		var a StoredAd
		if err := rows.Scan(a.adDest()...); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// RecentAds lists what a search has found, newest first. show "drops" keeps price drops only,
// "latest" keeps the ads first seen in the most recent run.
func (st *Store) RecentAds(searchID int64, show string, limit int) ([]StoredAd, error) {
	filter := ""
	switch show {
	case "drops":
		filter = ` AND prev_price IS NOT NULL`
	case "latest":
		filter = ` AND first_seen>=(SELECT last_run_at FROM searches WHERE searches.id=ads.search_id)`
	}
	rows, err := st.db.Query(`SELECT `+adCols+` FROM ads
		WHERE search_id=?`+filter+` ORDER BY first_seen DESC, rowid DESC LIMIT ?`, searchID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanAds(rows)
}

// CountAds is how many ads a search remembers.
func (st *Store) CountAds(searchID int64) (n int, err error) {
	err = st.db.QueryRow(`SELECT COUNT(*) FROM ads WHERE search_id=?`, searchID).Scan(&n)
	return n, err
}

// MarkNotified records that an ad was announced at price.
func (st *Store) MarkNotified(searchID int64, adID string, price int) error {
	_, err := st.db.Exec(`UPDATE ads SET notified_price=?,notified_at=unixepoch() WHERE search_id=? AND ad_id=?`, price, searchID, adID)
	return err
}

// FinishBaseline marks everything found as already announced and ends the silent phase.
func (st *Store) FinishBaseline(searchID int64) error {
	tx, err := st.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`UPDATE ads SET notified_price=price WHERE search_id=?`, searchID); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE searches SET baseline=0 WHERE id=?`, searchID); err != nil {
		return err
	}
	return tx.Commit()
}

// PruneAds forgets ads not seen for a long time, keeping the database small.
func (st *Store) PruneAds(olderThan time.Time) error {
	_, err := st.db.Exec(`DELETE FROM ads WHERE last_seen<?`, olderThan.Unix())
	return err
}

// Setting returns a stored value or the fallback.
func (st *Store) Setting(key, fallback string) string {
	var v string
	if err := st.db.QueryRow(`SELECT value FROM settings WHERE key=?`, key).Scan(&v); err != nil {
		return fallback
	}
	return v
}

func (st *Store) SettingInt(key string, fallback int64) int64 {
	n, err := strconv.ParseInt(st.Setting(key, ""), 10, 64)
	if err != nil {
		return fallback
	}
	return n
}

func (st *Store) SetSetting(key string, value any) error {
	_, err := st.db.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}
