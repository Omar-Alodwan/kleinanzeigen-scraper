# Contributing

Thanks for helping. Bug reports, fixes and small focused features are welcome.

## Before you start

- For anything bigger than a bug fix, open an issue first so we can agree on the approach.
- Dealz talks to two sites that don't offer a public API. Changes must not add load: keep the 500 ms request spacing, the 15 minute gap between runs and the page limits, unless there is a very good reason.

## Setup

```bash
git clone https://github.com/Omar-Alodwan/kleinanzeigen-scraper.git
cd kleinanzeigen-scraper
cp .env.example .env   # Telegram is optional for development
go run ./cmd/dealz
```

The page is on <http://127.0.0.1:8080>. Use `LISTEN=127.0.0.1:8091 go run ./cmd/dealz` if that port is taken.

## Checks

```bash
gofmt -l .        # should print nothing
go vet ./...
go test ./...
```

CI runs the same plus `go test -race`. Tests use `httptest` fakes and a temporary SQLite file; please keep it that way and never call the real sites from a test.

## Code style

- Standard library first. A new dependency needs a strong reason.
- Keep the layout: `ka` and `md` are public site clients (treat their API as stable), the app lives in `cmd/dealz`, and everything else is in `internal/` (`watch` runs a search, `scheduler` decides when, `store` owns SQL, `web` is the UI).
- Schema changes go in `internal/store/schema.sql` **and** the `migrate` list in `internal/store/store.go`, so existing databases upgrade.
- Comments explain why, not what.
- New logic comes with a test.

## Pull requests

Keep them small and describe what changed and why. Update the README when behaviour or configuration changes.
