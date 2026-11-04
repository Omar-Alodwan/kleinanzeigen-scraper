// Package md is a Go client for the unofficial mydealz mobile REST API, signed the way the Android app
// signs it (OAuth 1.0a plus the X-ATOL header). It returns the newest deals for a keyword and price range
// as ka.Ad values, so they can be handled like Kleinanzeigen ads. No account or login is needed.
package md

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Omar-Alodwan/kleinanzeigen-scraper/ka"
)

// The official app's public client identifiers. No user account is used.
const (
	base           = "https://www.mydealz.de"
	consumerKey    = "83561944886fdab16690e78a1f5f5559846dd86d"
	consumerSecret = "f0561bf4d666c1cfe942390bc2761a9ce02cedb8"
	atolSecret     = "9bf6878a75b81e79df0f2c2fa6cbf2bd"
	userAgent      = "com.tippingcanoe.mydealz ANDROID [v8.21.01] [82101 | Pixel 8] [@2.75x]"
	jsonFormat     = "thread=list,group=ids,type=light,event=list,user=list,formatted_text=html,message=with_code"
	minSpacing     = 500 * time.Millisecond
	pageSize       = 50
)

// Client fetches deals from the mydealz app API. Use New; requests are signed and throttled automatically.
type Client struct {
	HTTP *http.Client
	Base string
	Now  func() time.Time

	throttle ka.Throttle
}

// New returns a Client for www.mydealz.de.
func New() *Client {
	return &Client{HTTP: &http.Client{Timeout: 30 * time.Second}, Base: base, Now: time.Now}
}

func statusText(code int) string {
	if code == http.StatusUnauthorized || code == http.StatusForbidden {
		return "signing rejected (app keys may have changed)"
	}
	return http.StatusText(code)
}

func esc(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }

// oauth builds a two-legged OAuth 1.0a HMAC-SHA1 Authorization header (RFC 5849, no token).
func oauth(method, rawURL string, ts int64, nonce string) string {
	u, _ := url.Parse(rawURL)
	params := u.Query()
	o := map[string]string{
		"oauth_consumer_key":     consumerKey,
		"oauth_nonce":            nonce,
		"oauth_signature_method": "HMAC-SHA1",
		"oauth_timestamp":        strconv.FormatInt(ts, 10),
		"oauth_version":          "1.0",
	}
	for k, v := range o {
		params.Set(k, v)
	}
	var pairs []string
	for k, vs := range params {
		for _, v := range vs {
			pairs = append(pairs, esc(k)+"="+esc(v))
		}
	}
	sort.Strings(pairs)
	baseURL := u.Scheme + "://" + u.Host + u.EscapedPath()
	baseString := method + "&" + esc(baseURL) + "&" + esc(strings.Join(pairs, "&"))
	mac := hmac.New(sha1.New, []byte(esc(consumerSecret)+"&"))
	mac.Write([]byte(baseString))
	o["oauth_signature"] = base64.StdEncoding.EncodeToString(mac.Sum(nil))

	keys := make([]string, 0, len(o))
	for k := range o {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + `="` + esc(o[k]) + `"`
	}
	return "OAuth " + strings.Join(parts, ", ")
}

// atol is a header the app sends: HMAC-SHA256 over path+timestamp.
func atol(path string, ts int64) string {
	t := strconv.FormatInt(ts, 10)
	mac := hmac.New(sha256.New, []byte(atolSecret))
	mac.Write([]byte(path + t))
	return path + "?v=" + t + "-" + url.QueryEscape(base64.StdEncoding.EncodeToString(mac.Sum(nil)))
}

func (c *Client) get(ctx context.Context, path string, q url.Values, out any) error {
	if err := c.throttle.Wait(ctx); err != nil {
		return err
	}
	rawURL := c.Base + path + "?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	ts := c.Now().Unix()
	nb := make([]byte, 16)
	rand.Read(nb)
	req.Header.Set("Authorization", oauth(http.MethodGet, rawURL, ts, hex.EncodeToString(nb)))
	req.Header.Set("X-ATOL", atol(path, ts))
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept-Language", "de-DE")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Pepper-JSON-Format", jsonFormat)
	return ka.Do(c.HTTP, req, "mydealz", statusText, out)
}

type thread struct {
	ID          json.Number `json:"thread_id"`
	Title       string      `json:"title"`
	Description string      `json:"html_stripped_description"`
	Price       *float64    `json:"price"`
	Submitted   int64       `json:"submitted"`
	Temperature float64     `json:"temperature_rating"`
	DealURI     string      `json:"deal_uri"`
	Image       string      `json:"icon_detail_url"`
	Expired     bool        `json:"expired"`
	Merchant    *struct {
		Name string `json:"name"`
	} `json:"merchant"`
}

func (t thread) ad() ka.Ad {
	a := ka.Ad{ID: t.ID.String(), Title: html.UnescapeString(t.Title), Description: t.Description,
		Price: -1, URL: t.DealURI, Image: t.Image, Distance: fmt.Sprintf("%.0f°", t.Temperature)}
	if a.URL == "" {
		a.URL = base + "/deals/" + a.ID
	}
	if t.Price != nil {
		a.Price = int(*t.Price + 0.5)
	}
	if t.Merchant != nil {
		a.City = t.Merchant.Name
	}
	if t.Submitted > 0 {
		a.Posted = time.Unix(t.Submitted, 0).Format("2006-01-02T15:04:05.000-0700") // same layout as Kleinanzeigen, for the age filter
	}
	return a
}

func criteria(q ka.Query) string {
	c := map[string]any{"sort_by": "new", "only_non_expired": true}
	if q.Keyword != "" {
		c["query"] = q.Keyword
	}
	if q.MinPrice > 0 {
		c["min_price"] = q.MinPrice
	}
	if q.MaxPrice > 0 {
		c["max_price"] = q.MaxPrice
	}
	b, _ := json.Marshal(c)
	return string(b)
}

// Search returns the newest matching deals. Only keyword and price apply on mydealz.
// Deals come back as ka.Ad: Distance holds the deal temperature (e.g. "312°") and City the merchant.
// shortcut: page 0 only (newest 50); later pages are empty. Use the `after` cursor if a run ever needs more.
func (c *Client) Search(ctx context.Context, q ka.Query, page, size int) (ka.Result, error) {
	res := ka.Result{WebURL: base + "/search?q=" + url.QueryEscape(q.Keyword)}
	if page > 0 {
		return res, nil
	}
	var r struct {
		Data []thread `json:"data"`
	}
	if err := c.get(ctx, "/rest_api/v2/thread", url.Values{"criteria": {criteria(q)}, "limit": {strconv.Itoa(pageSize)}}, &r); err != nil {
		return ka.Result{}, err
	}
	for _, t := range r.Data {
		if !t.Expired {
			res.Ads = append(res.Ads, t.ad())
		}
	}
	res.Total = len(res.Ads)
	return res, nil
}
