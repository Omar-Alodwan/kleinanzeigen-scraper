# Unofficial mydealz API reference

> **Disclaimer:** unofficial and not affiliated with or endorsed by the site operator. Documented for interoperability and personal use. Respect the site's terms of service. If you represent the operator and want something removed, open an issue and it will be handled promptly.

How the mydealz Android app (`com.tippingcanoe.mydealz`, Pepper platform) fetches deals, as used by the [`md`](../md) Go package. Not official or stable. Checked in November 2026.

## Request

```http
GET https://www.mydealz.de/rest_api/v2/thread?criteria={"sort_by":"new","only_non_expired":true,"query":"airpods","max_price":150}&limit=50
Authorization: OAuth oauth_consumer_key="...", oauth_nonce="...", oauth_signature="...", oauth_signature_method="HMAC-SHA1", oauth_timestamp="...", oauth_version="1.0"
X-ATOL: /rest_api/v2/thread?v=<timestamp>-<signature>
Pepper-JSON-Format: thread=list,group=ids,type=light,event=list,user=list,formatted_text=html,message=with_code
User-Agent: com.tippingcanoe.mydealz ANDROID [v8.21.01] [82101 | Pixel 8] [@2.75x]
Accept-Language: de-DE
```

`criteria` is JSON. Useful keys: `query`, `sort_by` (`new`), `only_non_expired`, `min_price`, `max_price`.

## Signing

- **Authorization** is two-legged OAuth 1.0a with HMAC-SHA1 ([RFC 5849](https://www.rfc-editor.org/rfc/rfc5849)): the app's consumer key and secret, no token, so the signing key is `<secret>&`. Query parameters are part of the signature base string.
- **X-ATOL** is `path + "?v=" + timestamp + "-" + base64(HMAC-SHA256(atolSecret, path + timestamp))`, URL-encoded. It uses the same Unix timestamp as the OAuth header.

The key values live in [`md/client.go`](../md/client.go). HTTP 401/403 usually means the app keys changed in a newer app release.

## Response

`data[]` holds threads with `thread_id`, `title`, `html_stripped_description`, `price`, `submitted` (Unix time), `temperature_rating`, `deal_uri`, `icon_detail_url`, `expired` and `merchant.name`.

Only the first page is used; later pages need the cursor the API returns.
