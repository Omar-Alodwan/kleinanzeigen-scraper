package ka_test

import (
	"context"
	"fmt"
	"log"

	"github.com/Omar-Alodwan/kleinanzeigen-scraper/ka"
)

// Search Kleinanzeigen for used desks under 100 € within 20 km of a place.
func Example() {
	ctx := context.Background()
	c := ka.New("2026.44.1") // the Kleinanzeigen Android app version to identify as

	places, err := c.Locations(ctx, "Berlin")
	if err != nil || len(places) == 0 {
		log.Fatal("no place found: ", err)
	}
	res, err := c.Search(ctx, ka.Query{
		Keyword:     "schreibtisch",
		LocationID:  places[0].ID,
		DistanceKm:  20,
		MaxPrice:    100,
		PrivateOnly: true,
		OffersOnly:  true,
	}, 0, 30)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(res.Total, "ads listed")
	for _, ad := range res.Ads {
		fmt.Println(ad.Price, "€", ad.Title, ad.City, ad.URL)
	}
}

// Find the best category for a keyword, then its filters such as condition.
func ExampleClient_Suggest() {
	ctx := context.Background()
	c := ka.New("2026.44.1")

	cats, err := c.Suggest(ctx, "iphone 15")
	if err != nil || len(cats) == 0 {
		log.Fatal("no category: ", err)
	}
	filters, err := c.Filters(ctx, cats[0].CategoryID)
	if err != nil {
		log.Fatal(err)
	}
	for _, f := range filters {
		fmt.Println(f.Name, f.Label, len(f.Options), "options")
	}
}
