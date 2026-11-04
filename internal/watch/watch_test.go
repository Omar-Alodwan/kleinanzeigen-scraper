package watch

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/Omar-Alodwan/kleinanzeigen-scraper/internal/store"
	"github.com/Omar-Alodwan/kleinanzeigen-scraper/ka"
)

type fakeAPI struct {
	ads   []ka.Ad
	calls int
}

func (f *fakeAPI) Search(_ context.Context, _ ka.Query, page, size int) (ka.Result, error) {
	f.calls++
	r := ka.Result{Total: len(f.ads), WebURL: "https://example.test/search"}
	from, to := page*size, (page+1)*size
	if from < len(f.ads) {
		if to > len(f.ads) {
			to = len(f.ads)
		}
		r.Ads = f.ads[from:to]
	}
	return r, nil
}

type fakeNotify struct {
	ads     []Alert
	texts   []string
	failAds int // fail once this many ads were sent, -1 never
}

func (n *fakeNotify) SendAd(_ context.Context, a Alert) error {
	if n.failAds >= 0 && len(n.ads) >= n.failAds {
		return errors.New("send failed")
	}
	n.ads = append(n.ads, a)
	return nil
}

func (n *fakeNotify) Send(_ context.Context, text, _ string) error {
	n.texts = append(n.texts, text)
	return nil
}

func ad(id string, price int) ka.Ad {
	return ka.Ad{ID: id, Title: "Schreibtisch " + id, Price: price, URL: "https://example.test/" + id}
}

func setup(t *testing.T, exclude string) (*Watcher, *fakeAPI, *fakeNotify, int64) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	id, err := st.Create(store.Search{Name: "Desk", Keyword: "desk", Exclude: exclude, IntervalMin: 300, Attrs: map[string]string{}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	api, n := &fakeAPI{}, &fakeNotify{failAds: -1}
	return &Watcher{API: api, Store: st, Notify: n, Now: time.Now}, api, n, id
}

func run(t *testing.T, w *Watcher, id int64) error {
	t.Helper()
	s, err := w.Store.Search(id)
	if err != nil {
		t.Fatal(err)
	}
	return w.Run(context.Background(), s)
}

func TestFirstRunIsSilentThenOnlyNewAds(t *testing.T) {
	w, api, n, id := setup(t, "")
	api.ads = []ka.Ad{ad("1", 50), ad("2", 60)}
	if err := run(t, w, id); err != nil {
		t.Fatal(err)
	}
	if len(n.ads) != 0 {
		t.Fatalf("first run sent %d alerts", len(n.ads))
	}
	if err := run(t, w, id); err != nil {
		t.Fatal(err)
	}
	if len(n.ads) != 0 {
		t.Fatalf("known ads re-sent: %d", len(n.ads))
	}
	api.ads = append([]ka.Ad{ad("3", 40)}, api.ads...)
	for range 2 {
		if err := run(t, w, id); err != nil {
			t.Fatal(err)
		}
	}
	if len(n.ads) != 1 || n.ads[0].Ad.AdID != "3" || n.ads[0].OldPrice != nil {
		t.Fatalf("want one new-ad alert for 3, got %+v", n.ads)
	}
}

func TestPriceDropSentOnceAndRiseThenDropAlerts(t *testing.T) {
	w, api, n, id := setup(t, "")
	api.ads = []ka.Ad{ad("1", 50)}
	run(t, w, id)

	api.ads = []ka.Ad{ad("1", 40)}
	for range 2 {
		if err := run(t, w, id); err != nil {
			t.Fatal(err)
		}
	}
	if len(n.ads) != 1 || *n.ads[0].OldPrice != 50 || n.ads[0].Ad.Price != 40 {
		t.Fatalf("want one drop 50->40, got %+v", n.ads)
	}

	api.ads = []ka.Ad{ad("1", 70)}
	run(t, w, id)
	if len(n.ads) != 1 {
		t.Fatalf("price rise must not alert, got %d", len(n.ads))
	}
	api.ads = []ka.Ad{ad("1", 60)}
	run(t, w, id)
	if len(n.ads) != 2 || *n.ads[1].OldPrice != 70 {
		t.Fatalf("want drop from 70, got %+v", n.ads)
	}
}

func TestOldPriceAndFindsFeed(t *testing.T) {
	w, api, _, id := setup(t, "")
	api.ads = []ka.Ad{ad("1", 50), ad("2", 30)}
	run(t, w, id)
	if f, _ := w.Store.RecentFinds(10); len(f) != 0 {
		t.Fatalf("silent first run must not appear as finds: %+v", f)
	}
	api.ads = []ka.Ad{ad("1", 40), ad("2", 30)}
	run(t, w, id)
	f, err := w.Store.RecentFinds(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(f) != 1 || f[0].AdID != "1" || f[0].PrevPrice.Int64 != 50 || f[0].SearchName != "Desk" {
		t.Fatalf("%+v", f)
	}
	api.ads = []ka.Ad{ad("1", 45), ad("2", 30)}
	run(t, w, id)
	all, _ := w.Store.RecentAds(id, "", 10)
	for _, a := range all {
		if a.AdID == "1" && a.PrevPrice.Valid {
			t.Fatalf("a price rise clears the old price: %+v", a)
		}
	}
}

func TestExcludeWordsCaseInsensitiveOnDescription(t *testing.T) {
	w, api, n, id := setup(t, "defekt, Bastler")
	run(t, w, id)
	bad := ad("1", 10)
	bad.Description = "leider DEFEKT"
	api.ads = []ka.Ad{bad, ad("2", 20)}
	run(t, w, id)
	if len(n.ads) != 1 || n.ads[0].Ad.AdID != "2" {
		t.Fatalf("got %+v", n.ads)
	}
}

func TestCapTenThenSummaryNothingResent(t *testing.T) {
	w, api, n, id := setup(t, "")
	run(t, w, id)
	for i := range 14 {
		api.ads = append(api.ads, ad(fmt.Sprint(100+i), 10))
	}
	run(t, w, id)
	if len(n.ads) != 10 || len(n.texts) != 1 {
		t.Fatalf("ads=%d texts=%d", len(n.ads), len(n.texts))
	}
	run(t, w, id)
	if len(n.ads) != 10 || len(n.texts) != 1 {
		t.Fatalf("resent: ads=%d texts=%d", len(n.ads), len(n.texts))
	}
}

func TestFailedSendRetriesWithoutDuplicates(t *testing.T) {
	w, api, n, id := setup(t, "")
	run(t, w, id)
	api.ads = []ka.Ad{ad("1", 10), ad("2", 20), ad("3", 30)}
	n.failAds = 1
	if err := run(t, w, id); err == nil {
		t.Fatal("want send error")
	}
	n.failAds = -1
	if err := run(t, w, id); err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for _, a := range n.ads {
		seen[a.Ad.AdID]++
	}
	if len(seen) != 3 || seen["1"] != 1 || seen["2"] != 1 || seen["3"] != 1 {
		t.Fatalf("got %v", seen)
	}
}

func TestEditingFiltersGoesSilentButRenameDoesNot(t *testing.T) {
	w, api, n, id := setup(t, "")
	api.ads = []ka.Ad{ad("1", 50)}
	run(t, w, id)

	s, _ := w.Store.Search(id)
	s.Name = "Renamed"
	w.Store.Update(s, 5)
	s, _ = w.Store.Search(id)
	if s.Baseline {
		t.Fatal("rename must not reset")
	}

	s.MaxPrice = 100
	w.Store.Update(s, 5)
	api.ads = []ka.Ad{ad("1", 50), ad("2", 60)}
	run(t, w, id)
	if len(n.ads) != 0 {
		t.Fatalf("filter edit caused alerts: %+v", n.ads)
	}
}

func TestRequireWordsAllMustMatch(t *testing.T) {
	w, api, n, id := setup(t, "")
	s, _ := w.Store.Search(id)
	s.Require = "Höhenverstellbar, 160"
	w.Store.Update(s, 5)
	run(t, w, id)
	both, one := ad("1", 10), ad("2", 20)
	both.Description, one.Description = "höhenverstellbar, 160 cm", "höhenverstellbar"
	api.ads = []ka.Ad{both, one}
	run(t, w, id)
	if len(n.ads) != 1 || n.ads[0].Ad.AdID != "1" {
		t.Fatalf("got %+v", n.ads)
	}
}

func TestMaxAgeSkipsOldAdsAndStopsPaging(t *testing.T) {
	w, api, n, id := setup(t, "")
	s, _ := w.Store.Search(id)
	s.MaxAgeDays = 30
	w.Store.Update(s, 5)
	run(t, w, id)

	const layout = "2006-01-02T15:04:05.000-0700"
	fresh, old, unreadable := ad("1", 10), ad("2", 20), ad("3", 30)
	fresh.Posted = time.Now().AddDate(0, 0, -29).Format(layout)
	old.Posted = time.Now().AddDate(0, 0, -31).Format(layout)
	unreadable.Posted = "unknown"
	api.ads = []ka.Ad{unreadable, fresh, old}
	for len(api.ads) < 90 {
		api.ads = append(api.ads, old)
	}
	api.calls = 0
	run(t, w, id)
	if api.calls != 1 {
		t.Fatalf("pages=%d, want 1", api.calls)
	}
	if len(n.ads) != 2 {
		t.Fatalf("want fresh and unreadable, got %+v", n.ads)
	}
}

func TestPagesPastOnlyFilteredAds(t *testing.T) {
	w, api, n, id := setup(t, "")
	s, _ := w.Store.Search(id)
	s.Require = "rare"
	w.Store.Update(s, 5)
	run(t, w, id)
	for i := range 40 {
		api.ads = append(api.ads, ad(fmt.Sprint(i), 10))
	}
	match := ad("99", 10)
	match.Title = "rare desk"
	api.ads = append(api.ads, match)
	run(t, w, id)
	if len(n.ads) != 1 || n.ads[0].Ad.AdID != "99" {
		t.Fatalf("got %+v", n.ads)
	}
}

func TestStopsPagingWhenCaughtUp(t *testing.T) {
	w, api, _, id := setup(t, "")
	for i := range 90 {
		api.ads = append(api.ads, ad(fmt.Sprint(i), 10))
	}
	run(t, w, id)
	if api.calls != 3 {
		t.Fatalf("baseline pages=%d, want 3", api.calls)
	}
	api.calls = 0
	run(t, w, id)
	if api.calls != 1 {
		t.Fatalf("caught-up pages=%d, want 1", api.calls)
	}
}

type keywordAPI map[string][]ka.Ad

func (k keywordAPI) Search(_ context.Context, q ka.Query, page, _ int) (ka.Result, error) {
	if page > 0 {
		return ka.Result{}, nil
	}
	return ka.Result{Total: len(k[q.Keyword]), Ads: k[q.Keyword]}, nil
}

func TestAltKeywordsAreSearchedAndSentOnce(t *testing.T) {
	w, _, n, id := setup(t, "")
	s, _ := w.Store.Search(id)
	s.AltKeywords = "tisch, desk, ,schreibtisch"
	if err := w.Store.Update(s, 1); err != nil {
		t.Fatal(err)
	}
	api := keywordAPI{"desk": {ad("1", 50)}, "tisch": {ad("1", 50)}}
	w.API = api
	if err := run(t, w, id); err != nil { // silent first run
		t.Fatal(err)
	}
	// "2" sits behind the known "1" for "tisch"; it must not be missed because "desk" stored "1" first.
	api["desk"] = []ka.Ad{ad("3", 10), ad("1", 50)}
	api["tisch"] = []ka.Ad{ad("3", 10), ad("2", 20), ad("1", 50)}
	api["schreibtisch"] = []ka.Ad{ad("4", 30)}
	if err := run(t, w, id); err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, a := range n.ads {
		got[a.Ad.AdID]++
	}
	if len(n.ads) != 3 || got["2"] != 1 || got["3"] != 1 || got["4"] != 1 {
		t.Fatalf("%v", got)
	}
}

func TestBothSearchesEachSiteWithItsPrice(t *testing.T) {
	w, _, n, id := setup(t, "")
	s, _ := w.Store.Search(id)
	s.Source, s.MaxPrice, s.MDMaxPrice = "both", 100, 150
	if err := w.Store.Update(s, 1); err != nil {
		t.Fatal(err)
	}
	var prices []int
	kaAPI, mdAPI := keywordAPI{}, keywordAPI{}
	w.API, w.MD = priceSpy{kaAPI, &prices}, priceSpy{mdAPI, &prices}
	if err := run(t, w, id); err != nil {
		t.Fatal(err)
	}
	kaAPI["desk"] = []ka.Ad{ad("7", 50)}
	mdAPI["desk"] = []ka.Ad{ad("7", 60)} // same number on the other site is a different ad
	if err := run(t, w, id); err != nil {
		t.Fatal(err)
	}
	if len(n.ads) != 2 || n.ads[0].Ad.AdID == n.ads[1].Ad.AdID {
		t.Fatalf("%+v", n.ads)
	}
	if fmt.Sprint(prices[:2]) != "[100 150]" {
		t.Fatalf("max prices sent: %v", prices)
	}
}

type priceSpy struct {
	keywordAPI
	prices *[]int
}

func (p priceSpy) Search(ctx context.Context, q ka.Query, page, size int) (ka.Result, error) {
	*p.prices = append(*p.prices, q.MaxPrice)
	return p.keywordAPI.Search(ctx, q, page, size)
}

type failAPI struct{ err error }

func (f failAPI) Search(context.Context, ka.Query, int, int) (ka.Result, error) {
	return ka.Result{}, f.err
}

func TestOneSiteFailingStillSendsTheOthersAlerts(t *testing.T) {
	w, api, n, id := setup(t, "")
	s, _ := w.Store.Search(id)
	s.Source = "both"
	w.Store.Update(s, 5)
	w.MD = &fakeAPI{}
	run(t, w, id) // baseline
	down := &ka.APIError{Site: "mydealz", Status: 503}
	w.MD = failAPI{down}
	api.ads = []ka.Ad{ad("7", 10)}
	if err := run(t, w, id); !errors.Is(err, down) {
		t.Fatalf("want the mydealz error back, got %v", err)
	}
	if len(n.ads) != 1 || n.ads[0].Ad.AdID != "7" {
		t.Fatalf("Kleinanzeigen alert lost: %+v", n.ads)
	}
}

type rejectFirst struct{ fakeNotify }

func (r *rejectFirst) SendAd(ctx context.Context, a Alert) error {
	if a.Ad.AdID == "2" {
		return fmt.Errorf("bad button: %w", ErrRejected)
	}
	return r.fakeNotify.SendAd(ctx, a)
}

func TestRejectedAlertIsSkippedNotRetriedForever(t *testing.T) {
	w, api, _, id := setup(t, "")
	n := &rejectFirst{fakeNotify{failAds: -1}}
	w.Notify = n
	run(t, w, id)
	api.ads = []ka.Ad{ad("3", 10), ad("2", 10), ad("1", 10)}
	if err := run(t, w, id); err != nil {
		t.Fatal(err)
	}
	if len(n.ads) != 2 {
		t.Fatalf("want ads 3 and 1 sent past the rejected one, got %+v", n.ads)
	}
	if pending, _ := w.Store.PendingAlerts(id); len(pending) != 0 {
		t.Fatalf("rejected ad still pending: %+v", pending)
	}
}
