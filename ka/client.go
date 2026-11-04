// Package ka is a Go client (SDK) for the unofficial Kleinanzeigen (formerly eBay Kleinanzeigen) mobile API,
// the one the Android app uses. It searches ads with filters (category, place and radius, price, private
// sellers, category attributes), suggests categories for a keyword, looks up places and lists category filters.
// No account or login is needed. Requests are spaced at least 500 ms apart per client.
package ka

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	apiBase     = "https://api.kleinanzeigen.de"
	gatewayBase = "https://gateway.kleinanzeigen.de"
	basicAuth   = "Basic YW5kcm9pZDpUYVI2MHBFdHRZ" // the app's built-in client credentials, no user account
	adFields    = "id,title,description,start-date-time,category.id,ad-address.state,ad-address.zip-code,price,pictures,link,search-distance,poster-type"
	minSpacing  = 500 * time.Millisecond
)

// APIError is any failure reaching a site's API. Status is 0 for network or decode errors.
type APIError struct {
	Site   string // "Kleinanzeigen" or "mydealz"
	Status int
	Err    string
	Cause  error // the network error, if any, so a deadline can be told apart from an outage
}

func (e *APIError) Error() string {
	if e.Status == 0 {
		return strings.ToLower(e.Site) + ": " + e.Err
	}
	return fmt.Sprintf("%s: HTTP %d %s", strings.ToLower(e.Site), e.Status, e.Err)
}

func (e *APIError) Unwrap() error { return e.Cause }

// Throttle spaces out every request to one site, including ones triggered from the web form.
type Throttle struct {
	mu   sync.Mutex
	last time.Time
}

// Wait blocks until the next request may go out, or until ctx is done.
func (t *Throttle) Wait(ctx context.Context) error {
	t.mu.Lock()
	wait := max(time.Until(t.last.Add(minSpacing)), 0)
	t.last = time.Now().Add(wait)
	t.mu.Unlock()
	select {
	case <-time.After(wait):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Do sends req and decodes a 200 JSON body into out. statusText may rename a status for the error message.
func Do(hc *http.Client, req *http.Request, site string, statusText func(int) string, out any) error {
	resp, err := hc.Do(req)
	if err != nil {
		return &APIError{Site: site, Err: err.Error(), Cause: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg := http.StatusText(resp.StatusCode)
		if statusText != nil {
			msg = statusText(resp.StatusCode)
		}
		return &APIError{Site: site, Status: resp.StatusCode, Err: msg}
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return &APIError{Site: site, Err: "unexpected response: " + err.Error()}
	}
	return nil
}

// Client talks to the Kleinanzeigen app API. Use New; requests are throttled automatically.
type Client struct {
	HTTP    *http.Client
	API     string
	Gateway string
	Version string

	throttle Throttle
}

// New returns a Client that identifies as the given Android app version (for example "2026.44.1").
func New(version string) *Client {
	return &Client{HTTP: &http.Client{Timeout: 30 * time.Second}, API: apiBase, Gateway: gatewayBase, Version: version}
}

func (c *Client) get(ctx context.Context, rawURL string, out any) error {
	if err := c.throttle.Wait(ctx); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", basicAuth)
	req.Header.Set("User-Agent", "Kleinanzeigen/"+c.Version+" (Android 14; Pixel 8)")
	req.Header.Set("X-ECG-USER-AGENT", "ebayk-android-app-"+c.Version)
	req.Header.Set("X-ECG-USER-VERSION", c.Version)
	req.Header.Set("Accept", "application/json")
	return Do(c.HTTP, req, "Kleinanzeigen", nil, out)
}

type val struct {
	Value string `json:"value"`
}

type link struct {
	Href string `json:"href"`
	Rel  string `json:"rel"`
}

func href(links []link, rel string) string {
	for _, l := range links {
		if l.Rel == rel {
			return l.Href
		}
	}
	return ""
}

// Ad is one listing, cleaned up from the API's nested format.
type Ad struct {
	ID          string
	Title       string
	Description string
	Price       int // whole euros, -1 when the ad has no price
	PriceType   string
	City        string
	Zip         string
	Distance    string
	URL         string
	Image       string
	Posted      string
}

// Query is what one saved search asks for. Zero values mean "no filter".
type Query struct {
	Keyword     string
	CategoryID  string
	LocationID  string
	DistanceKm  int
	MinPrice    int
	MaxPrice    int
	PrivateOnly bool
	OffersOnly  bool
	Attrs       map[string]string
}

// Values builds the query string. url.Values encodes the attr[...] brackets, which the server requires.
func (q Query) Values(page, size int) url.Values {
	v := url.Values{"_in": {adFields}, "q": {q.Keyword}, "sortType": {"DATE_DESCENDING"},
		"page": {strconv.Itoa(page)}, "size": {strconv.Itoa(size)}}
	if q.CategoryID != "" {
		v.Set("categoryId", q.CategoryID)
	}
	if q.LocationID != "" {
		v.Set("locationId", q.LocationID)
		if q.DistanceKm > 0 {
			v.Set("distance", strconv.Itoa(q.DistanceKm))
		}
	}
	if q.MinPrice > 0 {
		v.Set("minPrice", strconv.Itoa(q.MinPrice))
	}
	if q.MaxPrice > 0 {
		v.Set("maxPrice", strconv.Itoa(q.MaxPrice))
	}
	if q.PrivateOnly {
		v.Set("posterType", "PRIVATE")
	}
	if q.OffersOnly {
		v.Set("adType", "OFFERED")
	}
	for k, a := range q.Attrs {
		v.Set("attr["+k+"]", a)
	}
	return v
}

// Result is one page of search results.
type Result struct {
	Ads    []Ad
	Total  int
	WebURL string
}

type adsResponse struct {
	Ads struct {
		Value struct {
			Ad []struct {
				ID          string `json:"id"`
				Title       val    `json:"title"`
				Description val    `json:"description"`
				Start       val    `json:"start-date-time"`
				Price       struct {
					Amount *struct {
						Value float64 `json:"value"`
					} `json:"amount"`
					Type val `json:"price-type"`
				} `json:"price"`
				Address struct {
					State val `json:"state"`
					Zip   val `json:"zip-code"`
				} `json:"ad-address"`
				Distance struct {
					Display val `json:"display-distance"`
				} `json:"search-distance"`
				Link     []link `json:"link"`
				Pictures struct {
					Picture []struct {
						Link []link `json:"link"`
					} `json:"picture"`
				} `json:"pictures"`
			} `json:"ad"`
			Paging struct {
				NumFound string `json:"numFound"`
				Link     []link `json:"link"`
			} `json:"paging"`
		} `json:"value"`
	} `json:"{http://www.ebayclassifiedsgroup.com/schema/ad/v1}ads"`
}

// Search returns one page of ads for q. page starts at 0; size is ads per page.
func (c *Client) Search(ctx context.Context, q Query, page, size int) (Result, error) {
	var r adsResponse
	if err := c.get(ctx, c.API+"/api/ads.json?"+q.Values(page, size).Encode(), &r); err != nil {
		return Result{}, err
	}
	v := r.Ads.Value
	res := Result{WebURL: href(v.Paging.Link, "self-public-website")}
	res.Total, _ = strconv.Atoi(v.Paging.NumFound)
	for _, a := range v.Ad {
		ad := Ad{
			ID: a.ID, Title: html.UnescapeString(a.Title.Value), Description: html.UnescapeString(a.Description.Value),
			Price: -1, PriceType: a.Price.Type.Value, City: a.Address.State.Value, Zip: a.Address.Zip.Value,
			Distance: a.Distance.Display.Value, URL: href(a.Link, "self-public-website"), Posted: a.Start.Value,
		}
		if a.Price.Amount != nil {
			ad.Price = int(a.Price.Amount.Value)
		} else if ad.PriceType == "FREE" {
			ad.Price = 0
		}
		if len(a.Pictures.Picture) > 0 {
			ad.Image = href(a.Pictures.Picture[0].Link, "extraLarge")
		}
		res.Ads = append(res.Ads, ad)
	}
	return res, nil
}

// Suggestion is one category match for a keyword.
type Suggestion struct {
	CategoryID string            `json:"categoryId"`
	Name       string            `json:"name"`
	Parent     string            `json:"parent"`
	Attrs      map[string]string `json:"attrs"`
}

// Suggest returns the categories Kleinanzeigen proposes for keyword.
func (c *Client) Suggest(ctx context.Context, keyword string) ([]Suggestion, error) {
	var r struct {
		Data struct {
			Resp struct {
				List []struct {
					CategoryID string            `json:"categoryId"`
					Title      string            `json:"title"`
					Subtitle   string            `json:"subtitle"`
					Attributes map[string]string `json:"attributes"`
				} `json:"categorySuggestionList"`
			} `json:"categorySuggestionResponse"`
		} `json:"data"`
	}
	u := c.Gateway + "/postad/api/v1/suggestions/category-suggestions?" + url.Values{"title": {keyword}}.Encode()
	if err := c.get(ctx, u, &r); err != nil {
		return nil, err
	}
	out := []Suggestion{}
	for _, s := range r.Data.Resp.List {
		out = append(out, Suggestion{s.CategoryID, s.Subtitle, s.Title, s.Attributes})
	}
	return out, nil
}

// Location is one place a search can be centred on.
type Location struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Region string `json:"region"`
}

// Locations finds places matching q, for use as a search centre.
func (c *Client) Locations(ctx context.Context, q string) ([]Location, error) {
	var r struct {
		Locations struct {
			Value struct {
				Location []struct {
					ID      string `json:"id"`
					Name    val    `json:"localized-name"`
					Regions struct {
						Region []struct {
							Name val `json:"localized-name"`
						} `json:"region"`
					} `json:"regions"`
				} `json:"location"`
			} `json:"value"`
		} `json:"{http://www.ebayclassifiedsgroup.com/schema/location/v1}locations"`
	}
	if err := c.get(ctx, c.API+"/api/locations.json?"+url.Values{"depth": {"1"}, "q": {q}}.Encode(), &r); err != nil {
		return nil, err
	}
	out := []Location{}
	for _, l := range r.Locations.Value.Location {
		loc := Location{ID: l.ID, Name: l.Name.Value}
		if len(l.Regions.Region) > 0 {
			loc.Region = l.Regions.Region[0].Name.Value
		}
		out = append(out, loc)
	}
	return out, nil
}

// Option is one allowed value of a Filter.
type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// Filter is a category-specific search attribute such as Zustand (condition).
type Filter struct {
	Name    string   `json:"name"`
	Label   string   `json:"label"`
	Options []Option `json:"options"`
}

// Filters lists a category's searchable choices, condition first.
func (c *Client) Filters(ctx context.Context, categoryID string) ([]Filter, error) {
	var r struct {
		Meta struct {
			Value struct {
				Attributes struct {
					Attribute []struct {
						Name   string `json:"name"`
						Label  string `json:"localized-label"`
						Search string `json:"search-param"`
						Values []struct {
							Value string `json:"value"`
							Label string `json:"localized-label"`
						} `json:"supported-value"`
					} `json:"attribute"`
				} `json:"attributes"`
			} `json:"value"`
		} `json:"{http://www.ebayclassifiedsgroup.com/schema/ad/v1}ads-search-options"`
	}
	u := c.API + "/api/ads/search-metadata/" + url.PathEscape(categoryID) + ".json"
	if err := c.get(ctx, u, &r); err != nil {
		return nil, err
	}
	out := []Filter{}
	for _, a := range r.Meta.Value.Attributes.Attribute {
		if a.Search != "optional" || len(a.Values) == 0 || strings.HasSuffix(a.Name, ".versand") {
			continue
		}
		f := Filter{Name: a.Name, Label: a.Label}
		for _, o := range a.Values {
			f.Options = append(f.Options, Option{o.Value, o.Label})
		}
		if strings.HasSuffix(a.Name, ".condition") {
			out = append([]Filter{f}, out...)
		} else {
			out = append(out, f)
		}
	}
	return out, nil
}
