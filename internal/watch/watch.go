// Package watch runs one saved search and turns its results into alerts.
package watch

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/Omar-Alodwan/kleinanzeigen-scraper/internal/store"
	"github.com/Omar-Alodwan/kleinanzeigen-scraper/ka"
)

// ErrRejected marks an alert Telegram will never accept (e.g. a bad link), so it is skipped instead of retried forever.
var ErrRejected = errors.New("message rejected")

const (
	pageSize  = 30
	maxPages  = 3
	maxAlerts = 10
)

// Searcher is a site client such as ka.Client or md.Client.
type Searcher interface {
	Search(ctx context.Context, q ka.Query, page, size int) (ka.Result, error)
}

// Alert is one ad to announce. OldPrice is set for price drops.
type Alert struct {
	SearchName string
	Ad         store.StoredAd
	OldPrice   *int
}

// Notifier delivers alerts, normally the Telegram bot.
type Notifier interface {
	SendAd(ctx context.Context, a Alert) error
	Send(ctx context.Context, text, buttonURL string) error
}

// Watcher runs saved searches and queues alerts for new ads and price drops.
type Watcher struct {
	API    Searcher // Kleinanzeigen
	MD     Searcher // mydealz
	Store  *store.Store
	Notify Notifier
	Now    func() time.Time
	Live   *Progress // optional, shows the running step on the web page
}

// Run fetches the newest ads, stores them and sends what is pending.
// Unsent alerts stay pending in the database and go out on the next run.
func (w *Watcher) Run(ctx context.Context, s store.Search) error {
	now := w.Now().Unix()
	exclude, require := s.ExcludeWords(), s.RequireWords()
	cutoff := Cutoff(s, w.Now())
	// Every site and keyword fills the same ads table, so an ad found twice is stored and announced once.
	total, thisRun, webURL := 0, map[string]bool{}, ""
	var siteErr error // first site failure; the other site still runs and its alerts still go out
	sites, keywords := s.PerSite(), s.Keywords()
	step := Step{Total: len(sites)*len(keywords) + 1}
	defer w.Live.clear()
	for _, site := range sites {
		var api Searcher
		api, step.Site = w.API, "Kleinanzeigen"
		if site.Source == "md" {
			api, step.Site = w.MD, "mydealz"
		}
	keywords:
		for _, kw := range keywords {
			step.Keyword = kw
			w.Live.set(s.ID, step)
			step.Done++
			q := site.Query()
			q.Keyword = kw
			for page := 0; page < maxPages; page++ {
				res, err := api.Search(ctx, q, page, pageSize)
				if err != nil {
					if siteErr == nil {
						siteErr = err
					}
					step.Done += len(keywords) - 1 - slices.Index(keywords, kw)
					break keywords
				}
				if page == 0 {
					// Kleinanzeigen's count sometimes includes ads it doesn't return; a short page is the real number.
					n := res.Total
					if len(res.Ads) < pageSize {
						n = len(res.Ads)
					}
					total += n // may count an ad found by two keywords twice
					if webURL == "" {
						webURL = res.WebURL
					}
				}
				caughtUp := false
				var keep []ka.Ad
				for _, ad := range res.Ads {
					if site.Source == "md" {
						ad.ID = "md-" + ad.ID // mydealz and Kleinanzeigen IDs are both plain numbers
					}
					if TooOld(ad, cutoff) {
						caughtUp = true
					} else if Wanted(ad, exclude, require) {
						keep = append(keep, ad)
					}
				}
				news, err := w.Store.UpsertAds(s.ID, keep, now)
				if err != nil {
					return err
				}
				for i, ad := range keep {
					// An ad another keyword stored this run says nothing about older ads for this one.
					caughtUp = caughtUp || (!news[i] && !thisRun[ad.ID])
					if news[i] {
						thisRun[ad.ID] = true
					}
				}
				// Results are newest first, so reaching a known or too-old ad means later pages hold nothing new.
				// A page of only filtered-out ads proves nothing, so paging continues past it.
				if caughtUp || len(res.Ads) < pageSize {
					break
				}
			}
		}
	}
	s.WebURL = webURL
	step.Site, step.Keyword = "", ""
	w.Live.set(s.ID, step)
	if siteErr == nil {
		if err := w.Store.SetSearchInfo(s.ID, total, s.WebURL); err != nil {
			return err
		}
	}
	if s.Baseline {
		if siteErr != nil {
			return siteErr // a site we couldn't read must still be baselined, or its whole backlog alerts next run
		}
		return w.Store.FinishBaseline(s.ID)
	}
	if err := w.sendPending(ctx, s); err != nil {
		return errors.Join(siteErr, err)
	}
	return siteErr
}

func (w *Watcher) sendPending(ctx context.Context, s store.Search) error {
	pending, err := w.Store.PendingAlerts(s.ID)
	if err != nil {
		return err
	}
	for i, ad := range pending {
		if i == maxAlerts {
			break
		}
		a := Alert{SearchName: s.Name, Ad: ad}
		if ad.NotifiedPrice.Valid {
			old := int(ad.NotifiedPrice.Int64)
			a.OldPrice = &old
		}
		if err := w.Notify.SendAd(ctx, a); errors.Is(err, ErrRejected) {
			log.Printf("search %d: telegram rejected ad %s, skipping it: %v", s.ID, ad.AdID, err)
		} else if err != nil {
			return fmt.Errorf("telegram: %w", err)
		}
		if err := w.Store.MarkNotified(s.ID, ad.AdID, ad.Price); err != nil {
			return err
		}
	}
	if len(pending) > maxAlerts {
		rest := pending[maxAlerts:]
		text := fmt.Sprintf("➕ %d more matches for %s", len(rest), s.Name)
		if err := w.Notify.Send(ctx, text, s.WebURL); err != nil {
			return fmt.Errorf("telegram: %w", err)
		}
		for _, ad := range rest {
			if err := w.Store.MarkNotified(s.ID, ad.AdID, ad.Price); err != nil {
				return err
			}
		}
	}
	return nil
}

// Wanted applies the word filters: no excluded word, and every required word, in title or description.
func Wanted(ad ka.Ad, exclude, require []string) bool {
	text := strings.ToLower(ad.Title + " " + ad.Description)
	for _, w := range exclude {
		if strings.Contains(text, w) {
			return false
		}
	}
	for _, w := range require {
		if !strings.Contains(text, w) {
			return false
		}
	}
	return true
}

// TooOld reports whether an ad was posted before cutoff. A date we can't read counts as recent, so no deal is lost.
func TooOld(ad ka.Ad, cutoff time.Time) bool {
	posted := Posted(ad)
	return !cutoff.IsZero() && !posted.IsZero() && posted.Before(cutoff)
}

// Posted is when an ad went online, zero when unknown.
func Posted(ad ka.Ad) time.Time {
	t, _ := time.Parse("2006-01-02T15:04:05.000-0700", ad.Posted)
	return t
}

// Cutoff is the oldest posting date a search accepts, zero for no limit.
func Cutoff(s store.Search, now time.Time) time.Time {
	if s.MaxAgeDays <= 0 {
		return time.Time{}
	}
	return now.AddDate(0, 0, -s.MaxAgeDays)
}
