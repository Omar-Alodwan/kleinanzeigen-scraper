// Package scheduler decides when each search runs, so runs never overlap or bunch up.
package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/Omar-Alodwan/kleinanzeigen-scraper/internal/store"
	"github.com/Omar-Alodwan/kleinanzeigen-scraper/ka"
)

const (
	Gap    = 15 * time.Minute
	Jitter = time.Hour

	keyLastRun    = "sched_last_run"
	keyFailures   = "sched_failures"
	keyPauseUntil = "sched_pause_until"
	keyWarned     = "sched_warned"

	KeyQuietStart = "quiet_start"
	KeyQuietEnd   = "quiet_end"
)

// Quiet is the nightly no-search window in whole local hours. Start == End disables it.
type Quiet struct{ Start, End int }

// In reports whether t falls inside the window, which may wrap past midnight.
func (q Quiet) In(t time.Time) bool {
	h := t.Hour()
	if q.Start == q.End {
		return false
	}
	if q.Start < q.End {
		return h >= q.Start && h < q.End
	}
	return h >= q.Start || h < q.End
}

// after returns the first moment after t at which the window ends.
func (q Quiet) after(t time.Time) time.Time {
	end := time.Date(t.Year(), t.Month(), t.Day(), q.End, 0, 0, 0, t.Location())
	if !end.After(t) {
		end = end.AddDate(0, 0, 1)
	}
	return end
}

// Next picks a search's next run: interval ±jitter, outside the quiet window, and at least Gap from every other run.
func Next(now time.Time, interval time.Duration, q Quiet, others []int64, rnd func(int64) int64) time.Time {
	t := now.Add(interval + time.Duration(rnd(int64(2*Jitter))) - Jitter)
	for {
		moved := false
		if q.In(t) {
			t = q.after(t).Add(time.Duration(rnd(int64(Jitter))))
			moved = true
		}
		for _, o := range others {
			other := time.Unix(o, 0).In(t.Location())
			if d := t.Sub(other); d > -Gap && d < Gap {
				t = other.Add(Gap)
				moved = true
			}
		}
		if !moved {
			return t
		}
	}
}

// Runner executes one search.
type Runner interface {
	Run(ctx context.Context, s store.Search) error
}

// Notifier sends status messages to Telegram.
type Notifier interface {
	Send(ctx context.Context, text, buttonURL string) error
}

// Scheduler decides when each saved search runs next and runs it.
type Scheduler struct {
	Store   *store.Store
	Runner  Runner
	Notify  Notifier
	Loc     *time.Location
	Now     func() time.Time
	Rand    func(int64) int64
	wake    chan struct{}
	mu      sync.Mutex
	manual  []int64 // searches whose Run now was pressed, oldest first
	running int64   // search being run right now, 0 when idle
}

// New returns a Scheduler using the real clock and random source.
func New(st *store.Store, r Runner, n Notifier, loc *time.Location) *Scheduler {
	return &Scheduler{Store: st, Runner: r, Notify: n, Loc: loc, Now: time.Now, Rand: rand.Int64N, wake: make(chan struct{}, 1)}
}

// RunNow starts a search as soon as the current run (if any) ends, skipping the gap and night rules.
// It lives in memory only; after a restart the search is simply due and waits its turn.
func (s *Scheduler) RunNow(id int64) {
	s.mu.Lock()
	if id != s.running && !slices.Contains(s.manual, id) {
		s.manual = append(s.manual, id)
	}
	s.mu.Unlock()
	s.Wake()
}

func (s *Scheduler) setRunning(id int64) {
	s.mu.Lock()
	s.running = id
	s.mu.Unlock()
}

// IsManual reports whether a search is waiting to run because Run now was pressed.
func (s *Scheduler) IsManual(id int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Contains(s.manual, id)
}

func (s *Scheduler) popManual() (int64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.manual) == 0 {
		return 0, false
	}
	id := s.manual[0]
	s.manual = s.manual[1:]
	return id, true
}

// Wake makes the loop check for due work now instead of at its next tick.
func (s *Scheduler) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Loop checks for due work until ctx ends. It runs searches one at a time on this goroutine.
func (s *Scheduler) Loop(ctx context.Context) {
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	for {
		s.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-s.wake:
		}
	}
}

// StartTimes estimates when each due search will start: after the gap, the night window, any backoff,
// and one gap for each due search ahead of it in the queue. Settings are read once for all of them.
func (s *Scheduler) StartTimes(all []store.Search) map[int64]time.Time {
	now := s.Now().In(s.Loc)
	t := time.Unix(max(now.Unix(), s.Store.SettingInt(keyLastRun, 0)+int64(Gap/time.Second), s.Store.SettingInt(keyPauseUntil, 0)), 0).In(s.Loc)
	q := s.quiet()
	if q.In(t) {
		t = q.after(t)
	}
	var due []store.Search
	for _, o := range all {
		if !o.Paused && o.NextRunAt <= now.Unix() {
			due = append(due, o)
		}
	}
	slices.SortFunc(due, func(a, b store.Search) int {
		return cmp.Or(cmp.Compare(a.NextRunAt, b.NextRunAt), cmp.Compare(a.ID, b.ID))
	})
	out := make(map[int64]time.Time, len(due))
	for _, o := range due {
		out[o.ID] = t
		if t = t.Add(Gap); q.In(t) {
			t = q.after(t)
		}
	}
	return out
}

func (s *Scheduler) quiet() Quiet {
	return Quiet{int(s.Store.SettingInt(KeyQuietStart, 0)), int(s.Store.SettingInt(KeyQuietEnd, 7))}
}

// Tick runs at most one due search, if the spacing, night and backoff rules allow it.
func (s *Scheduler) Tick(ctx context.Context) {
	now := s.Now().In(s.Loc)
	ended, err := s.Store.ExpireEnded(now.Unix())
	if err != nil {
		log.Printf("expire: %v", err)
	}
	for _, e := range ended {
		s.send(ctx, fmt.Sprintf("🏁 Search %q reached its end date and is now paused.", e.Name))
	}
	// A backoff pause means the API is blocking us, so it holds even manual runs.
	if now.Unix() < s.Store.SettingInt(keyPauseUntil, 0) {
		return
	}
	due, ok := s.nextManual()
	if !ok {
		if s.quiet().In(now) || now.Before(time.Unix(s.Store.SettingInt(keyLastRun, 0), 0).Add(Gap)) {
			return
		}
		if due, ok, err = s.Store.NextDue(now.Unix()); err != nil {
			log.Printf("next due: %v", err)
			return
		}
		if !ok {
			return
		}
	}
	// Recorded before running, so a crash mid-run still keeps the gap.
	if err := s.Store.SetSetting(keyLastRun, now.Unix()); err != nil {
		log.Printf("save last run: %v", err)
		return
	}
	// Each site × keyword step can take up to 3 throttled pages, so the limit grows with the search.
	steps := len(due.PerSite()) * len(due.Keywords())
	runCtx, cancel := context.WithTimeout(ctx, max(2*time.Minute, time.Duration(steps)*45*time.Second))
	defer cancel()
	log.Printf("run search %d %q", due.ID, due.Name)
	s.setRunning(due.ID)
	err = s.Runner.Run(runCtx, due)
	s.setRunning(0)
	s.finish(ctx, due, now, err)
}

// nextManual returns the oldest Run now search that still exists and isn't paused.
func (s *Scheduler) nextManual() (store.Search, bool) {
	for {
		id, ok := s.popManual()
		if !ok {
			return store.Search{}, false
		}
		if found, err := s.Store.Search(id); err == nil && !found.Paused {
			return found, true
		}
	}
}

func (s *Scheduler) finish(ctx context.Context, due store.Search, now time.Time, runErr error) {
	if runErr != nil && ctx.Err() != nil {
		return // shutting down: the search stays due
	}
	if isGlobal(runErr) {
		s.failed(ctx, due, now, runErr)
		return
	}
	msg := ""
	if runErr != nil {
		msg = runErr.Error()
		log.Printf("search %d: %v", due.ID, runErr)
	}
	s.recovered(ctx)
	others, err := s.Store.OtherRuns(due.ID)
	if err != nil {
		log.Printf("other runs: %v", err)
	}
	next := Next(now, time.Duration(due.IntervalMin)*time.Minute, s.quiet(), others, s.Rand)
	if err := s.Store.RunResult(due.ID, now.Unix(), next.Unix(), msg); err != nil {
		log.Printf("save result: %v", err)
	}
}

// isGlobal reports whether an error means a site's API itself is unavailable or blocking us.
// 400 and 404 only concern that one search, a run that hit its own time limit was just slow,
// and Telegram errors don't touch the API at all.
func isGlobal(err error) bool {
	var api *ka.APIError
	return errors.As(err, &api) && api.Status != http.StatusBadRequest && api.Status != http.StatusNotFound &&
		!errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled)
}

func backoff(failures int64) time.Duration {
	switch failures {
	case 1:
		return time.Hour
	case 2:
		return 2 * time.Hour
	}
	return 4 * time.Hour
}

func (s *Scheduler) failed(ctx context.Context, due store.Search, now time.Time, runErr error) {
	failures := s.Store.SettingInt(keyFailures, 0) + 1
	pause := now.Add(backoff(failures))
	log.Printf("search %d: %v; failure %d, all searches paused until %s", due.ID, runErr, failures, pause.Format(time.RFC3339))
	s.save(keyFailures, failures)
	s.save(keyPauseUntil, pause.Unix())
	if err := s.Store.RunResult(due.ID, now.Unix(), 0, runErr.Error()); err != nil {
		log.Printf("save result: %v", err)
	}
	if failures >= 3 && s.Store.SettingInt(keyWarned, 0) == 0 {
		var api *ka.APIError
		errors.As(runErr, &api) // isGlobal already proved it is one
		text := fmt.Sprintf("⚠️ Dealz can't reach %s (%v). Searches are paused and retrying every few hours.", api.Site, runErr)
		if api.Site == "Kleinanzeigen" && api.Status == http.StatusUpgradeRequired {
			text += " Update KA_APP_VERSION to the current app version."
		}
		if s.send(ctx, text) {
			s.save(keyWarned, 1)
		}
	}
}

func (s *Scheduler) recovered(ctx context.Context) {
	if s.Store.SettingInt(keyFailures, 0) == 0 {
		return
	}
	if s.Store.SettingInt(keyWarned, 0) == 1 {
		s.send(ctx, "✅ Dealz can reach the sites again. Searches have resumed.")
	}
	s.save(keyFailures, 0)
	s.save(keyPauseUntil, 0)
	s.save(keyWarned, 0)
}

// Health is the current failure state, for the web page.
func (s *Scheduler) Health() (failures, pauseUntil int64) {
	return s.Store.SettingInt(keyFailures, 0), s.Store.SettingInt(keyPauseUntil, 0)
}

// NextFor picks a resumed search's next run time. Used by the web layer.
func (s *Scheduler) NextFor(id int64, interval time.Duration) int64 {
	others, err := s.Store.OtherRuns(id)
	if err != nil {
		log.Printf("other runs: %v", err)
	}
	return Next(s.Now().In(s.Loc), interval, s.quiet(), others, s.Rand).Unix()
}

// SetQuiet stores the night window.
func (s *Scheduler) SetQuiet(q Quiet) error {
	if err := s.Store.SetSetting(KeyQuietStart, strconv.Itoa(q.Start)); err != nil {
		return err
	}
	return s.Store.SetSetting(KeyQuietEnd, strconv.Itoa(q.End))
}

// QuietHours returns the night window.
func (s *Scheduler) QuietHours() Quiet { return s.quiet() }

func (s *Scheduler) send(ctx context.Context, text string) bool {
	if err := s.Notify.Send(ctx, text, ""); err != nil {
		log.Printf("telegram status message: %v", err)
		return false
	}
	return true
}

func (s *Scheduler) save(key string, v int64) {
	if err := s.Store.SetSetting(key, v); err != nil {
		log.Printf("save %s: %v", key, err)
	}
}
