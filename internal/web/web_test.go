package web

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Omar-Alodwan/kleinanzeigen-scraper/internal/scheduler"
	"github.com/Omar-Alodwan/kleinanzeigen-scraper/internal/store"
	"github.com/Omar-Alodwan/kleinanzeigen-scraper/ka"
	"github.com/Omar-Alodwan/kleinanzeigen-scraper/md"
)

type noopRunner struct{}

func (noopRunner) Run(context.Context, store.Search) error { return nil }

type noopNotify struct{}

func (noopNotify) Send(context.Context, string, string) error { return nil }

func server(t *testing.T) (*httptest.Server, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	loc := time.UTC
	srv := httptest.NewServer(New(st, ka.New("1"), md.New(), scheduler.New(st, noopRunner{}, noopNotify{}, loc), loc, noopNotify{}, true).Handler())
	t.Cleanup(srv.Close)
	return srv, st
}

func page(t *testing.T, u string) string {
	t.Helper()
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("%s: HTTP %d %s", u, resp.StatusCode, b)
	}
	return string(b)
}

func TestPagesRenderWithAdsAndWithout(t *testing.T) {
	srv, st := server(t)
	if !strings.Contains(page(t, srv.URL+"/"), "Add your first search") {
		t.Fatal("empty board missing")
	}
	page(t, srv.URL+"/new")

	id, err := st.Create(store.Search{Name: "<Desk>", Keyword: "desk", IntervalMin: 300, Attrs: map[string]string{"x.condition": "new,ok"}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, price := range []int{50, 40} {
		if _, err := st.UpsertAd(id, ka.Ad{ID: "1", Title: "Tisch <b>", Price: price, URL: "https://e.test/1"}, 2); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.MarkNotified(id, "1", 40); err != nil {
		t.Fatal(err)
	}
	base := srv.URL + "/searches/1"
	index := page(t, srv.URL+"/")
	for _, want := range []string{"&lt;Desk&gt;", "Tisch &lt;b&gt;", "<s>50 €</s>", "Queued"} {
		if !strings.Contains(index, want) {
			t.Fatalf("index missing %q", want)
		}
	}
	if !strings.Contains(page(t, base+"?show=drops"), "Tisch &lt;b&gt;") {
		t.Fatal("drop missing from the drops tab")
	}
	page(t, base+"?show=latest")
	if !strings.Contains(page(t, base+"/edit"), "Edit search") {
		t.Fatal("edit form missing")
	}
}

func TestSeveralConditionsAreCommaJoined(t *testing.T) {
	srv, st := server(t)
	form := url.Values{"keyword": {"desk"}, "interval_hours": {"5"}, "attr.x.condition": {"new", "", "ok"}, "attr.x.color": {""}}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	// No outside calls: the match count is only asked for after saving, and failures there are ignored.
	resp, err := client.PostForm(srv.URL+"/searches", form)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	s, err := st.Search(1)
	if err != nil {
		t.Fatal(err)
	}
	if s.Attrs["x.condition"] != "new,ok" || len(s.Attrs) != 1 {
		t.Fatalf("%v", s.Attrs)
	}
}

func TestBothIsOneSearchWithAPricePerSite(t *testing.T) {
	srv, st := server(t)
	form := url.Values{"keyword": {"airpods"}, "interval_hours": {"5"}, "source": {"both"}, "category_id": {"5"},
		"max_price": {"100"}, "md_max_price": {"150"}, "attr.x.condition": {"new"}}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.PostForm(srv.URL+"/searches", form)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	all, err := st.Searches()
	if err != nil || len(all) != 1 {
		t.Fatalf("%v %+v", err, all)
	}
	s := all[0]
	if s.Source != "both" || s.MaxPrice != 100 || s.MDMaxPrice != 150 || s.CategoryID != "5" {
		t.Fatalf("%+v", s)
	}
	sites := s.PerSite()
	if len(sites) != 2 || sites[0].Source != "ka" || sites[0].MaxPrice != 100 ||
		sites[1].Source != "md" || sites[1].MaxPrice != 150 || sites[1].CategoryID != "" || len(sites[1].Attrs) != 0 {
		t.Fatalf("%+v", sites)
	}
	if !strings.Contains(page(t, srv.URL+fmt.Sprintf("/searches/%d/edit", s.ID)), `value="150"`) {
		t.Fatal("edit form lost the mydealz price")
	}
	// Switching to mydealz only drops the Kleinanzeigen filters.
	form.Set("source", "md")
	if resp, err = client.PostForm(srv.URL+fmt.Sprintf("/searches/%d", s.ID), form); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if s, _ := st.Search(s.ID); s.Source != "md" || s.CategoryID != "" || s.MaxPrice != 100 {
		t.Fatalf("%+v", s)
	}
}

func TestStripPlacesRunsAndNight(t *testing.T) {
	now := time.Date(2026, 11, 2, 18, 0, 0, 0, time.UTC)
	searches := []store.Search{
		{Name: "a", NextRunAt: now.Add(6 * time.Hour).Unix()},
		{Name: "paused", Paused: true, NextRunAt: now.Add(time.Hour).Unix()},
		{Name: "far", NextRunAt: now.Add(48 * time.Hour).Unix()},
		{Name: "overdue", NextRunAt: now.Add(-time.Hour).Unix()},
	}
	marks, nights, ticks := strip(now, searches, scheduler.Quiet{Start: 0, End: 7}, func(int64) string { return "" })
	if len(marks) != 2 || marks[0].Left != "25.00%" || marks[1].Left != "0.00%" {
		t.Fatalf("%+v", marks)
	}
	if len(nights) != 1 || nights[0].Left != "25.00%" || nights[0].Width != "29.17%" {
		t.Fatalf("%+v", nights)
	}
	if len(ticks) != 5 || ticks[0] != "18:00" || ticks[4] != "18:00" {
		t.Fatalf("%v", ticks)
	}
}

func TestEditKeepsOddAgeAndExpiredEndDate(t *testing.T) {
	srv, st := server(t)
	id, err := st.Create(store.Search{Name: "d", Keyword: "desk", IntervalMin: 300, MaxAgeDays: 10, EndsAt: 86400, Attrs: map[string]string{}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	edit := page(t, srv.URL+fmt.Sprintf("/searches/%d/edit", id))
	if !strings.Contains(edit, `value="10" selected`) {
		t.Fatal("max age 10 not kept in the form")
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	form := url.Values{"keyword": {"desk"}, "name": {"renamed"}, "interval_hours": {"5"}, "max_age_days": {"10"}, "ends_on": {"1970-01-01"}}
	resp, err := client.PostForm(srv.URL+fmt.Sprintf("/searches/%d", id), form)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if s, _ := st.Search(id); resp.StatusCode != http.StatusSeeOther || s.Name != "renamed" {
		t.Fatalf("expired search not saved: %d %+v", resp.StatusCode, s)
	}
	// A bad value shows the form again with what was typed.
	form.Set("interval_hours", "1")
	resp, err = client.PostForm(srv.URL+"/searches", form)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 400 || !strings.Contains(string(b), "interval must be") || !strings.Contains(string(b), `value="desk"`) {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
}
