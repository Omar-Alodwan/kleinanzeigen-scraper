package md_test

import (
	"context"
	"fmt"
	"log"

	"github.com/Omar-Alodwan/kleinanzeigen-scraper/ka"
	"github.com/Omar-Alodwan/kleinanzeigen-scraper/md"
)

// List the newest mydealz deals for AirPods up to 150 €.
func Example() {
	res, err := md.New().Search(context.Background(), ka.Query{Keyword: "airpods", MaxPrice: 150}, 0, 50)
	if err != nil {
		log.Fatal(err)
	}
	for _, d := range res.Ads {
		fmt.Println(d.Price, "€", d.Title, d.Distance, d.URL) // Distance holds the deal temperature, e.g. "512°"
	}
}
