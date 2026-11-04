package scheduler

import (
	"context"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Omar-Alodwan/kleinanzeigen-scraper/internal/store"
	"github.com/Omar-Alodwan/kleinanzeigen-scraper/ka"
)

var berlin = func() *time.Location {
	l, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		panic(err)
	}
	return l
}()

type fakeRunner struct {
	clock *time.Time
	runs  []time.Time
	ids   []int64
	err   error
}

func (f *fakeRunner) Run(_ context.Context, s store.Search) error {
	f.runs = append(f.runs, *f.clock)
	f.ids = append(f.ids, s.ID)
	return f.err
}

type fakeNotify struct{ texts []string }

func (n *fakeNotify) Send(_ context.Context, text, _ string) error {
	n.texts = append(n.texts, text)
	return nil
}

func setup(t *testing.T, searches int, start time.Time) (*Scheduler, *fakeRunner, *fakeNotify, *time.Time) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	for range searches {
		if _, err := st.Create(store.Search{Name: "s", Keyword: "k", IntervalMin: 300, Attrs: map[string]string{}}, start.Unix()); err != nil {
			t.Fatal(err)
		}
	}
	clock := start
	r, n := &fakeRunner{clock: &clock}, &fakeNotify{}
	rng := rand.New(rand.NewPCG(1, 2))
	return &Scheduler{Store: st, Runner: r, Notify: n, Loc: berlin, Now: func() time.Time { return clock }, Rand: rng.Int64N}, r, n, &clock
}

// simulate advances the clock in 20 second steps, the same as the real loop.
func simulate(s *Scheduler, clock *time.Time, d time.Duration) {
	for end := clock.Add(d); clock.Before(end); *clock = clock.Add(20 * time.Second) {
		s.Tick(context.Background())
	}
}

func TestSameIntervalSearchesNeverBunchOrRunAtNight(t *testing.T) {
	start := time.Date(2026, 11, 2, 8, 0, 0, 0, berlin)
	s, r, _, clock := setup(t, 8, start)
	simulate(s, clock, 7*24*time.Hour)

	if len(r.runs) < 100 {
		t.Fatalf("only %d runs in a week", len(r.runs))
	}
	for i, at := range r.runs {
		if h := at.In(berlin).Hour(); h < 7 {
			t.Fatalf("run at night: %v", at)
		}
		if i > 0 && at.Sub(r.runs[i-1]) < Gap {
			t.Fatalf("runs %v apart at %v", at.Sub(r.runs[i-1]), at)
		}
	}
	// Each search keeps running: nothing starves behind the others.
	for id := int64(1); id <= 8; id++ {
		if !slices.Contains(r.ids, id) {
			t.Fatalf("search %d never ran", id)
		}
	}
}

func TestOverdueAfterRestartStaysSpaced(t *testing.T) {
	start := time.Date(2026, 11, 2, 12, 0, 0, 0, berlin)
	s, r, _, clock := setup(t, 4, start.Add(-48*time.Hour))
	simulate(s, clock, 0)
	*clock = start
	simulate(s, clock, 40*time.Minute)
	if len(r.runs) != 3 {
		t.Fatalf("want 3 runs in 40 min at 15 min spacing, got %d", len(r.runs))
	}
}

func TestNextRespectsJitterGapAndNight(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	now := time.Date(2026, 11, 2, 10, 0, 0, 0, berlin)
	interval := 5 * time.Hour
	q := Quiet{0, 7}
	for range 500 {
		other := now.Add(4*time.Hour + time.Duration(rng.Int64N(int64(2*time.Hour)))).Unix()
		got := Next(now, interval, q, []int64{other}, rng.Int64N)
		if d := got.Sub(now); d < 4*time.Hour || d > 6*time.Hour+Gap {
			t.Fatalf("outside jitter: %v", d)
		}
		if d := got.Sub(time.Unix(other, 0)).Abs(); d < Gap {
			t.Fatalf("too close to other run: %v", d)
		}
	}
	late := time.Date(2026, 11, 2, 22, 0, 0, 0, berlin)
	got := Next(late, interval, q, nil, rng.Int64N)
	if q.In(got) || got.Hour() >= 8 {
		t.Fatalf("night run should move to 07:00-08:00, got %v", got)
	}
}

func TestQuietWrapsMidnight(t *testing.T) {
	q := Quiet{22, 6}
	for h, want := range map[int]bool{21: false, 22: true, 23: true, 0: true, 5: true, 6: false} {
		if q.In(time.Date(2026, 1, 1, h, 0, 0, 0, time.UTC)) != want {
			t.Fatalf("hour %d want %v", h, want)
		}
	}
	if (Quiet{5, 5}).In(time.Date(2026, 1, 1, 5, 0, 0, 0, time.UTC)) {
		t.Fatal("equal start and end disables the window")
	}
}

func TestBackoffWarnsOnceAfterThreeThenRecovers(t *testing.T) {
	start := time.Date(2026, 11, 2, 8, 0, 0, 0, berlin)
	s, r, n, clock := setup(t, 1, start)
	r.err = &ka.APIError{Status: 403, Err: "Forbidden"}

	s.Tick(context.Background())
	simulate(s, clock, 59*time.Minute)
	if len(r.runs) != 1 {
		t.Fatalf("must wait 1h, got %d runs", len(r.runs))
	}
	simulate(s, clock, 2*time.Minute) // second failure, 2h wait
	if len(r.runs) != 2 || len(n.texts) != 0 {
		t.Fatalf("runs=%d texts=%v", len(r.runs), n.texts)
	}
	simulate(s, clock, 2*time.Hour+time.Minute) // third failure warns
	if len(r.runs) != 3 || len(n.texts) != 1 {
		t.Fatalf("runs=%d texts=%v", len(r.runs), n.texts)
	}
	simulate(s, clock, 4*time.Hour+time.Minute) // fourth failure, no second warning
	if len(r.runs) != 4 || len(n.texts) != 1 {
		t.Fatalf("runs=%d texts=%v", len(r.runs), n.texts)
	}
	r.err = nil
	simulate(s, clock, 4*time.Hour+time.Minute)
	if len(n.texts) != 2 {
		t.Fatalf("want recovery message, got %v", n.texts)
	}
	if f, p := s.Health(); f != 0 || p != 0 {
		t.Fatalf("health not reset: %d %d", f, p)
	}
}

func TestBadRequestOnlyAffectsThatSearch(t *testing.T) {
	start := time.Date(2026, 11, 2, 8, 0, 0, 0, berlin)
	s, r, _, clock := setup(t, 2, start)
	r.err = &ka.APIError{Status: 400, Err: "Bad Request"}
	simulate(s, clock, 16*time.Minute)
	if len(r.runs) != 2 {
		t.Fatalf("second search should still run, got %d runs", len(r.runs))
	}
	if f, _ := s.Health(); f != 0 {
		t.Fatalf("failures=%d", f)
	}
	got, _ := s.Store.Search(1)
	if got.LastError == "" {
		t.Fatal("error should show on the search")
	}
}

func TestEndDatePausesAndNotifiesOnce(t *testing.T) {
	start := time.Date(2026, 11, 2, 8, 0, 0, 0, berlin)
	s, r, n, clock := setup(t, 0, start)
	if _, err := s.Store.Create(store.Search{Name: "x", Keyword: "k", IntervalMin: 300, EndsAt: start.Unix() - 1, Attrs: map[string]string{}}, start.Unix()); err != nil {
		t.Fatal(err)
	}
	simulate(s, clock, time.Hour)
	if len(r.runs) != 0 || len(n.texts) != 1 {
		t.Fatalf("runs=%d texts=%v", len(r.runs), n.texts)
	}
}

func TestRunNowSkipsGapAndNightButNotBackoff(t *testing.T) {
	start := time.Date(2026, 11, 2, 23, 50, 0, 0, berlin)
	s, r, _, clock := setup(t, 2, start)
	s.Tick(context.Background()) // runs search 1; search 2 is due but must wait the gap
	s.Tick(context.Background())
	if len(r.ids) != 1 {
		t.Fatalf("gap not kept: %v", r.ids)
	}
	*clock = start.Add(20 * time.Minute) // 00:10, inside the night window
	s.Tick(context.Background())
	if len(r.ids) != 1 {
		t.Fatalf("ran at night: %v", r.ids)
	}
	s.RunNow(1)
	if !s.IsManual(1) {
		t.Fatal("not marked")
	}
	s.Tick(context.Background())
	if len(r.ids) != 2 || r.ids[1] != 1 || s.IsManual(1) {
		t.Fatalf("Run now didn't start right away: %v", r.ids)
	}
	s.save(keyPauseUntil, clock.Add(time.Hour).Unix())
	s.RunNow(2)
	s.Tick(context.Background())
	if len(r.ids) != 2 {
		t.Fatalf("ran during backoff: %v", r.ids)
	}
}

func TestMydealzOutageBacksOffButSlowRunDoesNot(t *testing.T) {
	for _, tc := range []struct {
		err    error
		global bool
	}{
		{&ka.APIError{Site: "mydealz", Status: 429}, true},
		{&ka.APIError{Site: "mydealz", Status: 404}, false},
		{&ka.APIError{Site: "Kleinanzeigen", Err: "timeout", Cause: context.DeadlineExceeded}, false},
	} {
		if got := isGlobal(tc.err); got != tc.global {
			t.Errorf("isGlobal(%v) = %v", tc.err, got)
		}
	}
}

func TestRunNowDuringItsOwnRunIsIgnored(t *testing.T) {
	s, _, _, _ := setup(t, 1, time.Date(2026, 11, 2, 12, 0, 0, 0, berlin))
	s.setRunning(1)
	s.RunNow(1)
	s.setRunning(0)
	if s.IsManual(1) {
		t.Fatal("search queued again while it was running")
	}
}
