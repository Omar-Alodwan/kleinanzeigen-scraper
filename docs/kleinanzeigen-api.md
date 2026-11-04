# Unofficial Kleinanzeigen API reference

> **Disclaimer:** unofficial and not affiliated with or endorsed by the site operator. Documented for interoperability and personal use. Respect the site's terms of service. If you represent the operator and want something removed, open an issue and it will be handled promptly.

How the Kleinanzeigen (formerly eBay Kleinanzeigen) Android app talks to its backend, as used by the [`ka`](../ka) Go package. This is not an official or stable API; it can change with any app release. Checked against the live API in November 2026.

## Hosts

| Host | Used for |
| --- | --- |
| `https://api.kleinanzeigen.de` | Ad search, places, category search filters |
| `https://gateway.kleinanzeigen.de` | Category suggestions |

## Headers

Every request sends the app's built-in client credentials (no user account) and identifies as the Android app:

```http
Authorization: Basic YW5kcm9pZDpUYVI2MHBFdHRZ
User-Agent: Kleinanzeigen/2026.44.1 (Android 14; Pixel 8)
X-ECG-USER-AGENT: ebayk-android-app-2026.44.1
X-ECG-USER-VERSION: 2026.44.1
Accept: application/json
```

When the version is too old the API answers **HTTP 426 Upgrade Required**. Put the current Android app version in all three places.

## Search ads

```http
GET /api/ads.json?q=schreibtisch&sortType=DATE_DESCENDING&page=0&size=30&_in=...
```

| Parameter | Meaning |
| --- | --- |
| `q` | Keyword |
| `sortType` | `DATE_DESCENDING` for newest first |
| `page`, `size` | Zero-based page and page size |
| `_in` | Comma-separated list of fields to return, e.g. `id,title,description,start-date-time,category.id,ad-address.state,ad-address.zip-code,price,pictures,link,search-distance,poster-type` |
| `categoryId` | Category ID (see suggestions) |
| `locationId` | Place ID (see places) |
| `distance` | Radius in km around `locationId` |
| `minPrice`, `maxPrice` | Whole euros |
| `posterType` | `PRIVATE` for private sellers only |
| `adType` | `OFFERED` to hide "Gesuch" (wanted) ads |
| `attr[<name>]` | Category filter, e.g. `attr[bueromoebel.condition]=like_new`. Several values comma-separated mean "any of". The brackets must be URL-encoded. |

The response wraps everything in namespaced keys, and most values are `{"value": ...}` objects:

```json
{"{http://www.ebayclassifiedsgroup.com/schema/ad/v1}ads": {"value": {
  "paging": {"numFound": "1345", "link": [{"rel": "self-public-website", "href": "https://www.kleinanzeigen.de/..."}]},
  "ad": [{
    "id": "3012345678",
    "title": {"value": "Schreibtisch"},
    "start-date-time": {"value": "2026-11-01T18:04:12.000+0100"},
    "price": {"amount": {"value": 40}, "price-type": {"value": "PLEASE_CONTACT"}},
    "ad-address": {"state": {"value": "Berlin"}, "zip-code": {"value": "10115"}},
    "search-distance": {"display-distance": {"value": "16 km"}},
    "link": [{"rel": "self-public-website", "href": "https://www.kleinanzeigen.de/s-anzeige/..."}],
    "pictures": {"picture": [{"link": [{"rel": "extraLarge", "href": "https://img.kleinanzeigen.de/..."}]}]}
  }]
}}}
```

Notes:

- `price-type` is for example `PLEASE_CONTACT` (VB, negotiable) or `FREE`. `amount` is missing when there is no price.
- Titles may contain HTML entities (`&#x2F;`).
- `numFound` sometimes counts ads that are not returned; a short page is the real end.

## Places

```http
GET /api/locations.json?depth=1&q=Berlin
```

Returns `{http://www.ebayclassifiedsgroup.com/schema/location/v1}locations.value.location[]` with `id`, `localized-name.value` and `regions.region[].localized-name.value`.

## Category suggestions

```http
GET https://gateway.kleinanzeigen.de/postad/api/v1/suggestions/category-suggestions?title=iphone%2015
```

Returns `data.categorySuggestionResponse.categorySuggestionList[]` with `categoryId`, `title` (parent), `subtitle` (category) and `attributes` (pre-filled filter values).

## Category filters

```http
GET /api/ads/search-metadata/{categoryId}.json
```

Returns `{http://www.ebayclassifiedsgroup.com/schema/ad/v1}ads-search-options.value.attributes.attribute[]`. Attributes with `search-param: "optional"` and a `supported-value` list can be used as `attr[<name>]` in a search.

## Being polite

Space requests (the `ka` package waits at least 500 ms between calls), read only the first few pages, and back off on errors. Heavy use gets blocked.
