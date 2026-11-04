package store

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/Omar-Alodwan/kleinanzeigen-scraper/ka"
)

// A database from before the newer filters must upgrade in place and keep its searches.
func TestOpenUpgradesOldDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE searches (id INTEGER PRIMARY KEY, name TEXT NOT NULL, keyword TEXT NOT NULL,
		category_id TEXT NOT NULL DEFAULT '', category_name TEXT NOT NULL DEFAULT '', location_id TEXT NOT NULL DEFAULT '',
		location_name TEXT NOT NULL DEFAULT '', distance_km INTEGER NOT NULL DEFAULT 0, min_price INTEGER NOT NULL DEFAULT 0,
		max_price INTEGER NOT NULL DEFAULT 0, private_only INTEGER NOT NULL DEFAULT 0, exclude TEXT NOT NULL DEFAULT '',
		attrs TEXT NOT NULL DEFAULT '{}', interval_min INTEGER NOT NULL DEFAULT 300, ends_at INTEGER NOT NULL DEFAULT 0,
		paused INTEGER NOT NULL DEFAULT 0, baseline INTEGER NOT NULL DEFAULT 1, next_run_at INTEGER NOT NULL DEFAULT 0,
		last_run_at INTEGER NOT NULL DEFAULT 0, last_error TEXT NOT NULL DEFAULT '', last_total INTEGER NOT NULL DEFAULT 0,
		web_url TEXT NOT NULL DEFAULT '');
		INSERT INTO searches(id,name,keyword) VALUES(7,'Desk','desk');`)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()

	for range 2 { // opening twice proves the upgrade is safe to repeat
		st, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		s, err := st.Search(7)
		st.Close()
		if err != nil {
			t.Fatal(err)
		}
		if s.Name != "Desk" || !s.OffersOnly || s.MaxAgeDays != 30 || s.Require != "" {
			t.Fatalf("%+v", s)
		}
	}
}

// New ads alert once; a price drop alerts again; a rise resets the bar so a later drop from the higher price alerts too.
func TestPriceDropAlerts(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	id, err := st.Create(Search{Name: "Desk", Keyword: "desk"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	pending := func(price int) []StoredAd {
		t.Helper()
		news, err := st.UpsertAds(id, []ka.Ad{{ID: "a", Title: "Desk", Price: price}}, 2)
		if err != nil || len(news) != 1 {
			t.Fatal(news, err)
		}
		p, err := st.PendingAlerts(id)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	notify := func(price int) {
		t.Helper()
		if err := st.MarkNotified(id, "a", price); err != nil {
			t.Fatal(err)
		}
	}

	if p := pending(100); len(p) != 1 {
		t.Fatalf("new ad: %+v", p)
	}
	notify(100)
	if p := pending(100); len(p) != 0 {
		t.Fatalf("same price: %+v", p)
	}
	if p := pending(80); len(p) != 1 || p[0].PrevPrice.Int64 != 100 {
		t.Fatalf("drop: %+v", p)
	}
	notify(80)
	if p := pending(120); len(p) != 0 {
		t.Fatalf("rise: %+v", p)
	}
	if p := pending(110); len(p) != 1 {
		t.Fatalf("drop after rise: %+v", p)
	}
	if n, err := st.CountAds(id); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
