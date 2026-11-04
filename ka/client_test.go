package ka

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestQueryEncodesAttrBrackets(t *testing.T) {
	q := Query{Keyword: "tisch", CategoryID: "93", LocationID: "3331", DistanceKm: 20, MaxPrice: 100, PrivateOnly: true,
		Attrs: map[string]string{"bueromoebel.condition": "like_new"}}
	got := q.Values(0, 30).Encode()
	for _, want := range []string{"attr%5Bbueromoebel.condition%5D=like_new", "categoryId=93", "locationId=3331", "distance=20", "maxPrice=100", "posterType=PRIVATE", "sortType=DATE_DESCENDING"} {
		if !strings.Contains(got, want) {
			t.Fatalf("%q missing in %q", want, got)
		}
	}
	if strings.Contains(got, "minPrice") {
		t.Fatalf("empty filter sent: %q", got)
	}
}

// Shape copied from a real response on 2026-11-01.
const searchBody = `{"{http://www.ebayclassifiedsgroup.com/schema/ad/v1}ads":{"value":{"paging":{"numFound":"1345","link":[{"href":"https://w.test/s","rel":"self-public-website"}]},
"ad":[{"id":"1","title":{"value":"Schreibtisch&#x2F;Esstisch"},"price":{"amount":{"value":40},"price-type":{"value":"PLEASE_CONTACT"}},"ad-address":{"state":{"value":"Mitte"},"zip-code":{"value":"10115"}},
"search-distance":{"display-distance":{"value":"16 km"}},"link":[{"href":"https://w.test/ad","rel":"self-public-website"}],"pictures":{"picture":[{"link":[{"href":"https://i.test/x","rel":"extraLarge"}]}]}},
{"id":"2","title":{"value":"Free"},"price":{"price-type":{"value":"FREE"}}},{"id":"3","title":{"value":"None"},"price":{}}]}}}`

func TestSearchParsesResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			t.Error("missing auth")
		}
		w.Write([]byte(searchBody))
	}))
	defer srv.Close()
	c := New("1")
	c.API = srv.URL
	res, err := c.Search(context.Background(), Query{Keyword: "x"}, 0, 30)
	if err != nil {
		t.Fatal(err)
	}
	if res.Total != 1345 || res.WebURL != "https://w.test/s" || len(res.Ads) != 3 {
		t.Fatalf("%+v", res)
	}
	a := res.Ads[0]
	if a.Title != "Schreibtisch/Esstisch" || a.Price != 40 || a.City != "Mitte" || a.Distance != "16 km" || a.URL != "https://w.test/ad" || a.Image != "https://i.test/x" {
		t.Fatalf("%+v", a)
	}
	if res.Ads[1].Price != 0 || res.Ads[2].Price != -1 {
		t.Fatalf("free=%d none=%d", res.Ads[1].Price, res.Ads[2].Price)
	}
}

func TestErrorsCarryStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) }))
	defer srv.Close()
	c := New("1")
	c.API = srv.URL
	_, err := c.Search(context.Background(), Query{}, 0, 1)
	api, ok := err.(*APIError)
	if !ok || api.Status != 403 {
		t.Fatalf("err=%v", err)
	}
}
