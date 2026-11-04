// Package web serves the page for managing searches.
package web

import (
	"cmp"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Omar-Alodwan/kleinanzeigen-scraper/internal/scheduler"
	"github.com/Omar-Alodwan/kleinanzeigen-scraper/internal/store"
	"github.com/Omar-Alodwan/kleinanzeigen-scraper/internal/watch"
	"github.com/Omar-Alodwan/kleinanzeigen-scraper/ka"
)

//go:embed templates static
var assets embed.FS

// Notifier sends a plain Telegram message, for the test button.
type Notifier interface {
	Send(ctx context.Context, text, buttonURL string) error
}

// Server is the web interface and JSON API.
type Server struct {
	Store         *store.Store
	API           *ka.Client
	MD            watch.Searcher
	Sched         *scheduler.Scheduler
	Loc           *time.Location
	Bot           Notifier
	TelegramReady bool
	Live          *watch.Progress // the running search, for the progress bar
	tmpl          *template.Template
}

// New wires the web interface to its dependencies.
func New(st *store.Store, api *ka.Client, md watch.Searcher, sched *scheduler.Scheduler, loc *time.Location, bot Notifier, telegramReady bool) *Server {
	s := &Server{Store: st, API: api, MD: md, Sched: sched, Loc: loc, Bot: bot, TelegramReady: telegramReady}
	s.tmpl = template.Must(template.New("").Funcs(template.FuncMap{
		"site":     site,
		"when":     s.when,
		"price":    price,
		"chips":    chips,
		"ageLabel": ageLabel,
		// actions lets one template block draw the Run now / Pause buttons for both pages.
		"actions": func(s any, runClass string) map[string]any { return map[string]any{"S": s, "RunClass": runClass} },
		"hours": func() []int {
			h := make([]int, 24)
			for i := range h {
				h[i] = i
			}
			return h
		},
		"radii": func() []int { return []int{0, 5, 10, 20, 30, 50, 100, 150, 200} },
		// ages always offers the search's own value, so an unusual one (set through the API) isn't silently replaced on save.
		"ages": func(current int) []int {
			out := []int{1, 3, 7, 14, 30, 60, 90}
			if current > 0 && !slices.Contains(out, current) {
				out = append(out, current)
				slices.Sort(out)
			}
			return out
		},
		"div":  func(a, b int) int { return a / b },
		"json": func(v any) string { b, _ := json.Marshal(v); return string(b) },
		"date": func(t int64) string {
			if t == 0 {
				return ""
			}
			// ends_at is midnight after the chosen day
			return time.Unix(t, 0).In(s.Loc).AddDate(0, 0, -1).Format("2006-01-02")
		},
		"due":   func(t int64) bool { return t <= time.Now().Unix() },
		"clock": s.clock,
		"adMeta": func(v any) string {
			switch a := v.(type) {
			case store.Find:
				return a.SearchName + " · " + s.when(a.NotifiedAt)
			case store.StoredAd:
				return "Seen " + s.when(a.FirstSeen)
			case liveAd:
				meta := a.Site
				if !a.Posted.IsZero() {
					meta += " · posted " + s.when(a.Posted.Unix())
				}
				if a.Hidden != "" {
					meta += " · hidden: " + strings.ToLower(a.Hidden)
				}
				return meta
			}
			return ""
		},
	}).ParseFS(assets, "templates/*.html"))
	return s
}

func (s *Server) when(t int64) string {
	if t == 0 {
		return "never"
	}
	at, now := time.Unix(t, 0).In(s.Loc), time.Now().In(s.Loc)
	// Rounded because a day is 23 or 25 hours when the clocks change.
	switch int(math.Round(dayStart(at).Sub(dayStart(now)).Hours() / 24)) {
	case 0:
		return at.Format("Today 15:04")
	case 1:
		return at.Format("Tomorrow 15:04")
	case -1:
		return at.Format("Yesterday 15:04")
	}
	return at.Format("Mon 02 Jan 15:04")
}

func dayStart(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

// clock is a time as HH:MM.
func (s *Server) clock(t int64) string {
	if t == 0 {
		return "--:--"
	}
	return time.Unix(t, 0).In(s.Loc).Format("15:04")
}

func price(p int, priceType string) string {
	switch {
	case priceType == "FREE":
		return "Free"
	case p < 0:
		return "VB"
	case priceType == "PLEASE_CONTACT":
		return fmt.Sprintf("%d € VB", p)
	}
	return fmt.Sprintf("%d €", p)
}

func site(s store.Search) string {
	switch s.Source {
	case "md":
		return "mydealz"
	case "both":
		return "Kleinanzeigen + mydealz"
	}
	return "Kleinanzeigen"
}

func (s *Server) searcher(src string) watch.Searcher {
	if src == "md" {
		return s.MD
	}
	return s.API
}

func priceRange(min, max int) string {
	switch {
	case min > 0 && max > 0:
		return fmt.Sprintf("%d to %d €", min, max)
	case max > 0:
		return fmt.Sprintf("up to %d €", max)
	case min > 0:
		return fmt.Sprintf("from %d €", min)
	}
	return "any price"
}

// chips describes a search's filters in short phrases.
func chips(s store.Search) []string {
	out := []string{"All categories"}
	if s.Source == "md" {
		out[0] = "mydealz"
	} else if s.CategoryName != "" {
		out[0] = s.CategoryName
	}
	if n := len(s.Keywords()) - 1; n > 0 {
		out = append(out, fmt.Sprintf("+%d spellings", n))
	}
	if s.LocationName != "" {
		where := s.LocationName
		if s.DistanceKm > 0 {
			where += fmt.Sprintf(" +%d km", s.DistanceKm)
		}
		out = append(out, where)
	}
	if s.Source == "both" {
		out = append(out, "Kleinanzeigen "+priceRange(s.MinPrice, s.MaxPrice), "mydealz "+priceRange(s.MDMinPrice, s.MDMaxPrice))
	} else if p := priceRange(s.MinPrice, s.MaxPrice); p != "any price" {
		out = append(out, p)
	}
	if s.PrivateOnly {
		out = append(out, "Private sellers")
	}
	if s.MaxAgeDays > 0 {
		out = append(out, "Max "+ageLabel(s.MaxAgeDays))
	}
	if s.Require != "" {
		out = append(out, "Must contain: "+s.Require)
	}
	if s.Exclude != "" {
		out = append(out, "Excludes: "+s.Exclude)
	}
	if n := len(s.Attrs); n == 1 {
		out = append(out, "1 category filter")
	} else if n > 1 {
		out = append(out, fmt.Sprintf("%d category filters", n))
	}
	return out
}

func ageLabel(days int) string {
	switch {
	case days == 1:
		return "1 day"
	case days == 30:
		return "1 month"
	case days%30 == 0:
		return fmt.Sprintf("%d months", days/30)
	}
	return fmt.Sprintf("%d days", days)
}

// Handler returns all routes, with cross-site POSTs rejected: there is no login, so another site must not be able to change searches.
func (s *Server) Handler() http.Handler {
	static, err := fs.Sub(assets, "static")
	if err != nil {
		panic(err)
	}
	mux := http.NewServeMux()
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))
	mux.HandleFunc("GET /{$}", s.index)
	mux.HandleFunc("GET /new", s.newForm)
	mux.HandleFunc("GET /searches/{id}", s.detail)
	mux.HandleFunc("GET /searches/{id}/edit", s.editForm)
	mux.HandleFunc("POST /searches", s.create)
	mux.HandleFunc("POST /searches/{id}", s.update)
	mux.HandleFunc("POST /searches/{id}/pause", s.pause)
	mux.HandleFunc("POST /searches/{id}/resume", s.resume)
	mux.HandleFunc("POST /searches/{id}/run", s.run)
	mux.HandleFunc("POST /searches/{id}/delete", s.delete)
	mux.HandleFunc("POST /settings", s.settings)
	mux.HandleFunc("POST /telegram/test", s.telegramTest)
	mux.HandleFunc("GET /api/searches", s.apiSearches)
	mux.HandleFunc("GET /api/suggest", s.apiSuggest)
	mux.HandleFunc("GET /api/locations", s.apiLocations)
	mux.HandleFunc("GET /api/filters", s.apiFilters)
	mux.HandleFunc("POST /api/count", s.apiCount)
	mux.HandleFunc("POST /api/look", s.apiLook)
	mux.HandleFunc("GET /api/status", s.apiStatus)
	return http.NewCrossOriginProtection().Handler(mux)
}

func (s *Server) render(w http.ResponseWriter, name string, data any) {
	s.renderStatus(w, http.StatusOK, name, data)
}

func (s *Server) renderStatus(w http.ResponseWriter, status int, name string, data any) {
	var b strings.Builder
	if err := s.tmpl.ExecuteTemplate(&b, name, data); err != nil {
		log.Printf("render %s: %v", name, err)
		http.Error(w, "page error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	w.Write([]byte(b.String()))
}

func fail(w http.ResponseWriter, err error) {
	log.Printf("web: %v", err)
	http.Error(w, "something went wrong, see the server log", http.StatusInternalServerError)
}

// mark is one planned run on the 24-hour strip; span is a shaded night block on it. Positions are percentages.
type mark struct{ Left, Label string }
type span struct{ Left, Width string }

func pct(v float64) string { return fmt.Sprintf("%.2f%%", v) }

// strip lays planned runs and night hours onto the 24 hours from now.
func strip(now time.Time, searches []store.Search, q scheduler.Quiet, clock func(int64) string) (marks []mark, nights []span, ticks []string) {
	const window = 24 * time.Hour
	end := now.Add(window)
	frac := func(t time.Time) float64 { return float64(t.Sub(now)) / float64(window) * 100 }
	for _, sr := range searches {
		at := time.Unix(sr.NextRunAt, 0)
		if sr.Paused || at.After(end) {
			continue
		}
		if at.Before(now) {
			at = now
		}
		marks = append(marks, mark{pct(frac(at)), sr.Name + ", " + clock(at.Unix())})
	}
	if q.Start != q.End {
		for d := -1; d <= 1; d++ {
			day := dayStart(now).AddDate(0, 0, d)
			from := day.Add(time.Duration(q.Start) * time.Hour)
			to := day.Add(time.Duration(q.End) * time.Hour)
			if q.Start > q.End {
				to = to.AddDate(0, 0, 1)
			}
			if from.Before(now) {
				from = now
			}
			if to.After(end) {
				to = end
			}
			if from.Before(to) {
				nights = append(nights, span{pct(frac(from)), pct(frac(to) - frac(from))})
			}
		}
	}
	for h := 0; h <= 24; h += 6 {
		ticks = append(ticks, now.Add(time.Duration(h)*time.Hour).Format("15:04"))
	}
	return marks, nights, ticks
}

// tile is one flip-board character.
type tile struct {
	C     string
	Colon bool
}

// boardRow is a search as drawn on the departure board.
type boardRow struct {
	store.Search
	Tiles []tile
	Day   string
	Chips string
}

func (s *Server) boardRow(sr store.Search, now time.Time) boardRow {
	text, day := s.clock(sr.NextRunAt), ""
	at := time.Unix(sr.NextRunAt, 0).In(s.Loc)
	switch {
	case sr.Paused:
		text, day = "--:--", "Paused"
	case !at.After(now):
		text, day = "--:--", "Queued"
	case dayStart(at).After(dayStart(now)):
		day = strings.TrimSuffix(s.when(sr.NextRunAt), " "+text)
	}
	r := boardRow{Search: sr, Day: day, Chips: strings.Join(chips(sr), " · ")}
	for _, c := range text {
		r.Tiles = append(r.Tiles, tile{string(c), c == ':'})
	}
	return r
}

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	searches, err := s.Store.Searches()
	if err != nil {
		fail(w, err)
		return
	}
	finds, err := s.Store.RecentFinds(8)
	if err != nil {
		fail(w, err)
		return
	}
	now := time.Now().In(s.Loc)
	running, paused := 0, 0
	rows := make([]boardRow, 0, len(searches))
	for _, sr := range searches {
		rows = append(rows, s.boardRow(sr, now))
		if sr.Paused {
			paused++
		} else {
			running++
		}
	}
	quiet := s.Sched.QuietHours()
	marks, nights, ticks := strip(now, searches, quiet, s.clock)
	failures, pauseUntil := s.Sched.Health()
	s.render(w, "index.html", map[string]any{
		"Rows": rows, "Finds": finds, "Running": running, "Paused": paused,
		"Marks": marks, "Nights": nights, "Ticks": ticks,
		"Failures": failures, "PauseUntil": pauseUntil, "Blocked": pauseUntil > now.Unix(),
		"Quiet": quiet, "TelegramReady": s.TelegramReady, "TelegramTest": r.URL.Query().Get("telegram"),
	})
}

func (s *Server) newForm(w http.ResponseWriter, r *http.Request) {
	s.render(w, "form.html", map[string]any{
		"New": true, "S": store.Search{IntervalMin: 300, DistanceKm: 30, PrivateOnly: true, OffersOnly: true, MaxAgeDays: 30, Attrs: map[string]string{}},
	})
}

func (s *Server) editForm(w http.ResponseWriter, r *http.Request) {
	if found, ok := s.load(w, r); ok {
		s.render(w, "form.html", map[string]any{"S": found})
	}
}

// load reads the search named in the path, answering 404 itself when there is none.
func (s *Server) load(w http.ResponseWriter, r *http.Request) (store.Search, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return store.Search{}, false
	}
	found, err := s.Store.Search(id)
	if err != nil {
		http.NotFound(w, r)
		return store.Search{}, false
	}
	return found, true
}

func (s *Server) detail(w http.ResponseWriter, r *http.Request) {
	found, ok := s.load(w, r)
	if !ok {
		return
	}
	show := r.URL.Query().Get("show")
	data := map[string]any{"S": found, "Show": show, "Matches": r.URL.Query().Get("matches")}
	if show == "unfiltered" {
		s.unfiltered(w, r, found, data)
		return
	}
	ads, err := s.Store.RecentAds(found.ID, show, 100)
	if err != nil {
		fail(w, err)
		return
	}
	total, err := s.Store.CountAds(found.ID)
	if err != nil {
		fail(w, err)
		return
	}
	runs, err := s.Store.Runs(found.ID)
	if err != nil {
		fail(w, err)
		return
	}
	data["Ads"], data["Total"], data["Runs"] = ads, total, runs
	s.render(w, "search.html", data)
}

// liveAd is a live ad drawn with the stored-ad card.
type liveAd struct {
	store.StoredAd
	Posted time.Time
	Site   string
	Hidden string
}

// unfiltered shows what the sites list right now, including ads the search's age and word filters hide.
func (s *Server) unfiltered(w http.ResponseWriter, r *http.Request, found store.Search, data map[string]any) {
	data["Total"] = 1 // not the "nothing found yet" message
	if _, until := s.Sched.Health(); until > time.Now().Unix() {
		data["LiveError"] = "The sites are blocking Dealz right now, so they aren't asked again until " + s.when(until) + "."
		s.render(w, "search.html", data)
		return
	}
	hits, err := s.live(r.Context(), found)
	if err != nil {
		log.Printf("unfiltered: %v", err)
		data["LiveError"] = "Couldn't reach the sites: " + err.Error()
	}
	ads := make([]liveAd, 0, len(hits))
	for _, h := range hits {
		ads = append(ads, liveAd{StoredAd: store.StoredAd{AdID: h.ID, Title: h.Title, PriceType: h.PriceType, City: h.City,
			Distance: h.Distance, URL: h.URL, Image: h.Image, Price: h.Price}, Posted: watch.Posted(h.Ad), Site: h.Site, Hidden: h.Hidden})
	}
	data["Ads"] = ads
	s.render(w, "search.html", data)
}

// parseForm validates a submitted search. This is the app's trust boundary, so everything is checked here.
// On an error the search still holds everything submitted, so the form can be shown again as typed.
func (s *Server) parseForm(r *http.Request) (store.Search, error) {
	out, err := s.parseOne(r)
	switch out.Source = r.PostForm.Get("source"); out.Source {
	case "", "ka":
		out.Source = "ka"
	case "md":
		out = out.PerSite()[0] // drops the Kleinanzeigen-only filters
	case "both":
		min, max, perr := prices(r.PostForm, "md_min_price", "md_max_price")
		out.MDMinPrice, out.MDMaxPrice, err = min, max, cmp.Or(err, perr)
	default:
		out.Source, err = "ka", cmp.Or(err, errors.New("invalid site"))
	}
	return out, err
}

// formError shows the form again with the user's input and what to fix.
func (s *Server) formError(w http.ResponseWriter, in store.Search, isNew bool, err error) {
	if in.Attrs == nil {
		in.Attrs = map[string]string{}
	}
	s.renderStatus(w, http.StatusBadRequest, "form.html", map[string]any{"New": isNew, "S": in, "Error": err.Error()})
}

// checkEnd rejects an end date in the past, unless it is the one already saved (an expired search must stay editable).
func checkEnd(in store.Search, saved int64) error {
	if in.EndsAt > 0 && in.EndsAt != saved && in.EndsAt <= time.Now().Unix() {
		return errors.New("end date is in the past")
	}
	return nil
}

func num(f url.Values, k string) (int, error) {
	v := strings.TrimSpace(f.Get(k))
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || n > 100_000_000 {
		return 0, fmt.Errorf("%s must be a whole positive number", strings.ReplaceAll(k, "_", " "))
	}
	return n, nil
}

func prices(f url.Values, minKey, maxKey string) (min, max int, err error) {
	if min, err = num(f, minKey); err != nil {
		return
	}
	if max, err = num(f, maxKey); err != nil {
		return
	}
	if max > 0 && min > max {
		err = errors.New("min price is above max price")
	}
	return
}

// parseOne reads every field even after a bad one, and returns the first problem found.
func (s *Server) parseOne(r *http.Request) (store.Search, error) {
	if err := r.ParseForm(); err != nil {
		return store.Search{IntervalMin: 300, Attrs: map[string]string{}}, errors.New("could not read the form")
	}
	f := r.PostForm
	get := func(k string) string { return strings.TrimSpace(f.Get(k)) }
	var first error
	check := func(err error) {
		if first == nil {
			first = err
		}
	}
	num := func(k string) int { n, err := num(f, k); check(err); return n }
	out := store.Search{
		Keyword: get("keyword"), AltKeywords: get("alt_keywords"), Name: get("name"), CategoryID: get("category_id"), CategoryName: get("category_name"),
		LocationID: get("location_id"), LocationName: get("location_name"), Exclude: get("exclude"),
		Require: get("require"), PrivateOnly: f.Get("private_only") != "", OffersOnly: f.Get("offers_only") != "",
		Attrs: map[string]string{},
	}
	if out.Keyword == "" || len(out.Keyword) > 100 {
		check(errors.New("keyword is required (max 100 characters)"))
	}
	if out.Name == "" {
		out.Name = out.Keyword
	}
	if len(out.Name) > 100 || len(out.AltKeywords) > 1000 || len(out.Exclude) > 1000 || len(out.Require) > 1000 {
		check(errors.New("name or word list is too long"))
	}
	for _, id := range []string{out.CategoryID, out.LocationID} {
		if id != "" {
			if _, err := strconv.ParseInt(id, 10, 64); err != nil {
				check(errors.New("invalid category or location"))
			}
		}
	}
	out.DistanceKm = num("distance")
	var err error
	out.MinPrice, out.MaxPrice, err = prices(f, "min_price", "max_price")
	check(err)
	if out.MaxAgeDays = num("max_age_days"); out.MaxAgeDays > 3650 {
		check(errors.New("max age is too large"))
	}
	hours, err := strconv.Atoi(get("interval_hours"))
	if err != nil || hours < 2 || hours > 168 {
		check(errors.New("interval must be 2 to 168 hours"))
		hours = 5
	}
	out.IntervalMin = hours * 60
	if d := get("ends_on"); d != "" {
		if day, err := time.ParseInLocation("2006-01-02", d, s.Loc); err != nil {
			check(errors.New("invalid end date"))
		} else {
			out.EndsAt = day.AddDate(0, 0, 1).Unix()
		}
	}
	for k, v := range f {
		name, ok := strings.CutPrefix(k, "attr.")
		if !ok {
			continue
		}
		// Several values of one filter go to the API comma separated, meaning "any of these".
		var vals []string
		for _, one := range v {
			if one != "" {
				vals = append(vals, one)
			}
		}
		if len(vals) > 0 {
			out.Attrs[name] = strings.Join(vals, ",")
		}
	}
	return out, first
}

// counts asks each site of a search for its live match count.
func (s *Server) counts(ctx context.Context, q store.Search) (map[string]int, error) {
	out := map[string]int{}
	for _, one := range q.PerSite() {
		res, err := s.searcher(one.Source).Search(ctx, one.Query(), 0, 1)
		if err != nil {
			return nil, err
		}
		out[one.Source] = res.Total
	}
	return out, nil
}

// matches asks for the live match count shown after saving. It's only informational, so failures are ignored,
// and it is skipped while the sites are blocking us, since that pause exists to stop calling them.
func (s *Server) matches(ctx context.Context, q store.Search) string {
	if _, until := s.Sched.Health(); until > time.Now().Unix() {
		return ""
	}
	totals, err := s.counts(ctx, q)
	if err != nil {
		log.Printf("match count: %v", err)
		return ""
	}
	total := 0
	for _, n := range totals {
		total += n
	}
	return "?matches=" + url.QueryEscape(strconv.Itoa(total))
}

func (s *Server) create(w http.ResponseWriter, r *http.Request) {
	in, err := s.parseForm(r)
	if err = cmp.Or(err, checkEnd(in, 0)); err != nil {
		s.formError(w, in, true, err)
		return
	}
	id, err := s.Store.Create(in, time.Now().Unix())
	if err != nil {
		fail(w, err)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/searches/%d%s", id, s.matches(r.Context(), in)), http.StatusSeeOther)
}

func (s *Server) update(w http.ResponseWriter, r *http.Request) {
	old, ok := s.load(w, r)
	if !ok {
		return
	}
	in, err := s.parseForm(r)
	in.ID, in.Paused, in.Baseline = old.ID, old.Paused, old.Baseline
	if err = cmp.Or(err, checkEnd(in, old.EndsAt)); err != nil {
		s.formError(w, in, false, err)
		return
	}
	if err := s.Store.Update(in, time.Now().Unix()); err != nil {
		fail(w, err)
		return
	}
	if old.IntervalMin != in.IntervalMin && !old.Paused && old.SameFilters(in) {
		next := s.Sched.NextFor(in.ID, time.Duration(in.IntervalMin)*time.Minute)
		if err := s.Store.SetPaused(in.ID, false, next); err != nil {
			fail(w, err)
			return
		}
	}
	to := fmt.Sprintf("/searches/%d", in.ID)
	if !old.SameFilters(in) { // a rename or schedule change finds the same ads, so no need to ask the sites
		to += s.matches(r.Context(), in)
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

func (s *Server) pause(w http.ResponseWriter, r *http.Request) {
	s.withSearch(w, r, func(f store.Search) error { return s.Store.SetPaused(f.ID, true, f.NextRunAt) })
}

func (s *Server) resume(w http.ResponseWriter, r *http.Request) {
	s.withSearch(w, r, func(f store.Search) error {
		if f.EndsAt > 0 && f.EndsAt <= time.Now().Unix() {
			f.EndsAt = 0 // otherwise it would be paused again straight away
			if err := s.Store.Update(f, time.Now().Unix()); err != nil {
				return err
			}
		}
		return s.Store.SetPaused(f.ID, false, s.Sched.NextFor(f.ID, time.Duration(f.IntervalMin)*time.Minute))
	})
}

func (s *Server) run(w http.ResponseWriter, r *http.Request) {
	s.withSearch(w, r, func(f store.Search) error {
		if err := s.Store.Queue(f.ID, time.Now().Unix()); err != nil {
			return err
		}
		if !f.Paused {
			s.Sched.RunNow(f.ID)
		}
		return nil
	})
}

func (s *Server) delete(w http.ResponseWriter, r *http.Request) {
	s.withSearch(w, r, func(f store.Search) error { return s.Store.Delete(f.ID) })
}

// withSearch runs an action, then returns to the search's page if it was pressed there, otherwise the main page.
func (s *Server) withSearch(w http.ResponseWriter, r *http.Request, do func(store.Search) error) {
	found, ok := s.load(w, r)
	if !ok {
		return
	}
	if err := do(found); err != nil {
		fail(w, err)
		return
	}
	to := "/"
	if r.FormValue("back") == "detail" {
		to = fmt.Sprintf("/searches/%d", found.ID)
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// telegramTest sends a test message, so the board can show whether alerts really get through.
func (s *Server) telegramTest(w http.ResponseWriter, r *http.Request) {
	result := "ok"
	if err := s.Bot.Send(r.Context(), "✅ Dealz test message: alerts reach this chat.", ""); err != nil {
		log.Printf("telegram test: %v", err)
		result = err.Error()
	}
	http.Redirect(w, r, "/?telegram="+url.QueryEscape(result), http.StatusSeeOther)
}

func (s *Server) settings(w http.ResponseWriter, r *http.Request) {
	start, err1 := strconv.Atoi(r.FormValue("quiet_start"))
	end, err2 := strconv.Atoi(r.FormValue("quiet_end"))
	if err1 != nil || err2 != nil || start < 0 || start > 23 || end < 0 || end > 23 {
		http.Error(w, "invalid hours", http.StatusBadRequest)
		return
	}
	if err := s.Sched.SetQuiet(scheduler.Quiet{Start: start, End: end}); err != nil {
		fail(w, err)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func writeJSON(w http.ResponseWriter, v any, err error) {
	if err != nil {
		log.Printf("api: %v", err)
		http.Error(w, "the deal site is not responding", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func (s *Server) apiSuggest(w http.ResponseWriter, r *http.Request) {
	v, err := s.API.Suggest(r.Context(), r.URL.Query().Get("q"))
	writeJSON(w, v, err)
}

func (s *Server) apiLocations(w http.ResponseWriter, r *http.Request) {
	v, err := s.API.Locations(r.Context(), r.URL.Query().Get("q"))
	writeJSON(w, v, err)
}

func (s *Server) apiFilters(w http.ResponseWriter, r *http.Request) {
	cat := r.URL.Query().Get("category")
	if _, err := strconv.ParseInt(cat, 10, 64); err != nil {
		http.Error(w, "invalid category", http.StatusBadRequest)
		return
	}
	v, err := s.API.Filters(r.Context(), cat)
	writeJSON(w, v, err)
}

// apiCount gives the side panel its live number for the form as currently filled in.
func (s *Server) apiCount(w http.ResponseWriter, r *http.Request) {
	search, err := s.parseForm(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	totals, err := s.counts(r.Context(), search)
	writeJSON(w, totals, err)
}

// apiSearches lists the saved searches as JSON, for scripts and other API clients.
func (s *Server) apiSearches(w http.ResponseWriter, r *http.Request) {
	all, err := s.Store.Searches()
	if err != nil {
		writeJSON(w, nil, err)
		return
	}
	type item struct {
		ID                         int64
		Name, Site, Keyword, Chips string
		Paused                     bool
		Listed                     int
		LastRun, NextRun           string
		LastError                  string
	}
	out := []item{}
	for _, x := range all {
		out = append(out, item{x.ID, x.Name, site(x), x.Keyword, strings.Join(chips(x), " · "), x.Paused, x.LastTotal,
			s.when(x.LastRunAt), s.when(x.NextRunAt), x.LastError})
	}
	writeJSON(w, out, nil)
}

// apiStatus lists the searches that are running or waiting to run, for the progress bars.
func (s *Server) apiStatus(w http.ResponseWriter, r *http.Request) {
	all, err := s.Store.Searches()
	if err != nil {
		writeJSON(w, nil, err)
		return
	}
	type status struct {
		State       string // "running" or "queued"
		Label       string
		Done, Total int
	}
	out := map[string]status{}
	runID, step, running := s.Live.Current()
	now := time.Now().Unix()
	starts := s.Sched.StartTimes(all)
	// The newest finished run lets an open page refresh its counts even when a run was too short to be seen by polling.
	var lastRun int64
	for _, x := range all {
		lastRun = max(lastRun, x.LastRunAt)
	}
	w.Header().Set("X-Last-Run", strconv.FormatInt(lastRun, 10))
	for _, x := range all {
		key := strconv.FormatInt(x.ID, 10)
		switch {
		case running && x.ID == runID:
			label := "Sending alerts"
			if step.Keyword != "" {
				label = fmt.Sprintf("Scanning %s for “%s”", step.Site, step.Keyword)
			}
			out[key] = status{"running", label, step.Done, step.Total}
		case !x.Paused && x.NextRunAt <= now:
			at := starts[x.ID]
			label := "Starting…"
			if s.Sched.IsManual(x.ID) {
				label = "Starting now…"
			} else if wait := time.Until(at); wait > 30*time.Second {
				label = fmt.Sprintf("Queued, starts around %s (searches stay 15 min apart)", at.In(s.Loc).Format("15:04"))
			}
			out[key] = status{State: "queued", Label: label}
		}
	}
	writeJSON(w, out, nil)
}

// apiLook runs a search once without saving it and returns the newest matching ads from each site.
func (s *Server) apiLook(w http.ResponseWriter, r *http.Request) {
	search, err := s.parseForm(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	all, err := s.live(r.Context(), search)
	out := []hit{}
	for _, h := range all {
		if h.Hidden == "" {
			out = append(out, h)
		}
	}
	writeJSON(w, out, err)
}

// hit is one ad found live on a site. Hidden says which filter of the search would drop it, empty if none.
type hit struct {
	Site string
	ka.Ad
	Hidden string `json:"-"`
}

// live asks every site and spelling of a search for its newest ads, newest first across sites.
func (s *Server) live(ctx context.Context, search store.Search) ([]hit, error) {
	out, seen := []hit{}, map[string]bool{}
	cutoff := watch.Cutoff(search, time.Now())
	for _, one := range search.PerSite() {
		for _, kw := range search.Keywords() {
			q := one.Query()
			q.Keyword = kw
			res, err := s.searcher(one.Source).Search(ctx, q, 0, 30)
			if err != nil {
				return nil, err
			}
			for _, ad := range res.Ads {
				if seen[one.Source+ad.ID] {
					continue
				}
				seen[one.Source+ad.ID] = true
				h := hit{Site: site(one), Ad: ad}
				if watch.TooOld(ad, cutoff) {
					h.Hidden = "Older than " + ageLabel(search.MaxAgeDays)
				} else if !watch.Wanted(ad, search.ExcludeWords(), search.RequireWords()) {
					h.Hidden = "Filtered by your words"
				}
				out = append(out, h)
			}
		}
	}
	// Newest first across both sites, the order a saved search would alert in.
	slices.SortStableFunc(out, func(a, b hit) int { return watch.Posted(b.Ad).Compare(watch.Posted(a.Ad)) })
	return out, nil
}
