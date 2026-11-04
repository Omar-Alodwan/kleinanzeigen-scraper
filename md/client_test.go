package md

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Omar-Alodwan/kleinanzeigen-scraper/ka"
)

func TestOAuthMatchesRFC5849(t *testing.T) {
	// Expected value computed independently in Python (RFC 5849 base string, HMAC-SHA1).
	got := oauth("GET", "https://www.mydealz.de/rest_api/v2/thread?limit=2&criteria=%7B%22a%22%3A1%7D", 1700000000, "abc")
	want := `oauth_signature="` + "9Zw8kbAXGjwUVHyzmWhtAlwOCMA%3D" + `"`
	if !strings.Contains(got, want) || !strings.Contains(got, `oauth_consumer_key="`+consumerKey+`"`) {
		t.Fatal(got)
	}
	if a := atol("/rest_api/v2/thread", 1700000000); !strings.HasPrefix(a, "/rest_api/v2/thread?v=1700000000-") {
		t.Fatal(a)
	}
}

func TestSearchMapsThreads(t *testing.T) {
	var gotCriteria string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCriteria = r.URL.Query().Get("criteria")
		if r.Header.Get("X-ATOL") == "" || !strings.HasPrefix(r.Header.Get("Authorization"), "OAuth ") {
			w.WriteHeader(401)
			return
		}
		w.Write([]byte(`{"data":[
			{"thread_id":7,"title":"AirPods &amp; Case","price":158.6,"submitted":1793290978,"temperature_rating":258.4,
			 "deal_uri":"https://www.mydealz.de/deals/x-7","icon_detail_url":"https://i.test/7.jpg","expired":false,"merchant":{"name":"Amazon"}},
			{"thread_id":8,"title":"old","expired":true}]}`))
	}))
	defer srv.Close()
	c := New()
	c.Base = srv.URL
	res, err := c.Search(context.Background(), ka.Query{Keyword: "airpods", MaxPrice: 200}, 0, 30)
	if err != nil {
		t.Fatal(err)
	}
	var crit map[string]any
	json.Unmarshal([]byte(gotCriteria), &crit)
	if crit["query"] != "airpods" || crit["max_price"] != 200.0 || crit["sort_by"] != "new" {
		t.Fatalf("criteria %s", gotCriteria)
	}
	if len(res.Ads) != 1 {
		t.Fatalf("%+v", res.Ads)
	}
	a := res.Ads[0]
	if a.ID != "7" || a.Title != "AirPods & Case" || a.Price != 159 || a.City != "Amazon" || a.Distance != "258°" ||
		a.URL != "https://www.mydealz.de/deals/x-7" || a.Image != "https://i.test/7.jpg" {
		t.Fatalf("%+v", a)
	}
	if _, err := time.Parse("2006-01-02T15:04:05.000-0700", a.Posted); err != nil {
		t.Fatal(err)
	}
	if more, _ := c.Search(context.Background(), ka.Query{}, 1, 30); len(more.Ads) != 0 {
		t.Fatal("page 1 should be empty")
	}
}
