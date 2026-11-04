# Dealz: Kleinanzeigen scraper and mydealz deal alerts on Telegram

[![CI](https://github.com/Omar-Alodwan/kleinanzeigen-scraper/actions/workflows/ci.yml/badge.svg)](https://github.com/Omar-Alodwan/kleinanzeigen-scraper/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/Omar-Alodwan/kleinanzeigen-scraper.svg)](https://pkg.go.dev/github.com/Omar-Alodwan/kleinanzeigen-scraper/ka)
[![Go Report Card](https://goreportcard.com/badge/github.com/Omar-Alodwan/kleinanzeigen-scraper)](https://goreportcard.com/report/github.com/Omar-Alodwan/kleinanzeigen-scraper)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

**Dealz** watches **[Kleinanzeigen](https://www.kleinanzeigen.de)** (formerly eBay Kleinanzeigen) and **[mydealz](https://www.mydealz.de)** for you and sends new ads and price drops to **Telegram**, with photo, price, place and a link. It's a self-hosted alternative to the app's saved-search notifications ("Suchaufträge"), with more filters and no account.

![The Dealz board: saved Kleinanzeigen and mydealz searches with their next run times and a 24 hour timeline](docs/images/board.png)

It comes in two parts:

- **A ready-to-run deal alert bot**: a web page to manage searches, a polite scheduler, and Telegram alerts. One Go binary with SQLite, no cloud, no login on either site.
- **A Go SDK for the unofficial Kleinanzeigen and mydealz APIs**: the [`ka`](ka) and [`md`](md) packages, usable in your own scraper or bot. See [Use as a Go library](#use-as-a-go-library) and the [API reference](docs/kleinanzeigen-api.md).

> 🇩🇪 **Kurz auf Deutsch:** Dealz ist ein selbst gehosteter Kleinanzeigen-Bot. Er durchsucht Kleinanzeigen und mydealz regelmäßig nach deinen Suchaufträgen und schickt neue Anzeigen und Preissenkungen per Telegram, mit Filtern für Kategorie, Ort und Umkreis, Preis, Privatanbieter, Zustand und Stichwörter. [Zur deutschen Kurzanleitung](#deutsch).

> [!WARNING]
> Dealz uses the **unofficial** mobile APIs of Kleinanzeigen and mydealz. It is not affiliated with or endorsed by either site, and it may stop working whenever they change their apps. Use it for personal searches only, at a gentle pace, and read [Legal](#legal) before running it.

## Features

- **Kleinanzeigen, mydealz, or both** in one search, with separate price ranges per site.
- **Kleinanzeigen filters**: category (suggested from your keyword), place + radius, price range, private sellers only, offers only, and category filters such as *Zustand*.
- **Extra spellings**: search several keywords at once (`airpods, air pods`), each ad is announced once.
- **Word filters**: drop ads that contain a word, or require words to be present.
- **Max age**: ignore ads older than N days.
- **Price drop alerts** for ads you were already told about.
- **Silent first run**: a new or edited search records what's already listed and only alerts on what comes after, so you don't get flooded.
- **Polite scheduling**: one search at a time, runs at least 15 minutes apart, ±1 h jitter, a nightly quiet window, and automatic back-off (1 h → 2 h → 4 h) when a site blocks or fails, with a Telegram warning.
- **End dates**: a search can pause itself after a given day.
- **Web board**: next run per search, a 24 h timeline, live progress, recent finds, run history, and an *Unfiltered* view showing what your filters hide.
- **Look before you save**: preview live results and match counts while filling in the form.

## Quick start

You need [Go](https://go.dev/dl/) (the version in `go.mod`) and a Telegram bot. Prebuilt binaries for Linux, macOS, Windows and Raspberry Pi are on the [releases page](https://github.com/Omar-Alodwan/kleinanzeigen-scraper/releases), or install with:

```bash
go install github.com/Omar-Alodwan/kleinanzeigen-scraper/cmd/dealz@latest
```

From source:

```bash
git clone https://github.com/Omar-Alodwan/kleinanzeigen-scraper.git
cd kleinanzeigen-scraper
cp .env.example .env   # then fill in the Telegram values
go run ./cmd/dealz
```

Open <http://127.0.0.1:8080> and add your first search.

On Windows you can double-click instead:

- **`run-local.bat`** builds with your local Go and runs Dealz in that window.
- **`run-docker.bat`** builds the Docker image and starts it in the background with Docker Compose.

Both create `.env` from `.env.example` on first run if it's missing.

### Telegram setup

1. Talk to [@BotFather](https://t.me/BotFather), send `/newbot`, and copy the token.
2. Send any message to your new bot.
3. Open `https://api.telegram.org/bot<TOKEN>/getUpdates` and copy `chat.id`.
4. Put both in `.env`, restart Dealz, and press **Test Telegram** on the board.

Without Telegram configured Dealz still runs; alerts stay pending and go out once it is set up.

## Configuration

Settings come from environment variables. A `.env` file in the working directory is read too; real environment variables win.

| Variable | Default | What it does |
| --- | --- | --- |
| `TELEGRAM_BOT_TOKEN` | *(empty)* | Bot token from BotFather. |
| `TELEGRAM_CHAT_ID` | *(empty)* | Chat that receives alerts (a user, group or channel). |
| `LISTEN` | `127.0.0.1:8080` | Address of the web page. Use `0.0.0.0:8080` to reach it from your LAN. |
| `DB_PATH` | `dealz.db` | SQLite file. Created on first start. |
| `KA_APP_VERSION` | `2026.44.1` | Kleinanzeigen app version Dealz identifies as. If Kleinanzeigen answers *HTTP 426 Upgrade Required*, set this to the current Android app version. |

The quiet window (default 00:00 to 07:00, Europe/Berlin) is set on the board.

## Deployment

### Docker

```bash
docker build -t dealz .
docker run -d --name dealz --restart unless-stopped \
  -p 127.0.0.1:8080:8080 \
  -e TELEGRAM_BOT_TOKEN=... -e TELEGRAM_CHAT_ID=... \
  -v dealz-data:/data \
  dealz
```

Or with Compose: put the Telegram values in `.env` and run `docker compose up -d`.

### systemd (Linux)

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dealz ./cmd/dealz
sudo useradd --system --home /opt/dealz --shell /usr/sbin/nologin dealz
sudo install -d -o dealz -g dealz /opt/dealz
sudo install -o dealz -g dealz -m 755 dealz /opt/dealz/dealz
sudo install -o dealz -g dealz -m 600 .env /opt/dealz/.env
sudo cp deploy/dealz.service /etc/systemd/system/
sudo systemctl enable --now dealz
```

The unit in [`deploy/dealz.service`](deploy/dealz.service) listens on `0.0.0.0:8080` and runs sandboxed. Logs: `journalctl -u dealz -f`.

Dealz is a single static binary and runs fine in a small LXC container or on a Raspberry Pi (`GOARCH=arm64`).

## Security

Dealz has **no login**. Anyone who can open the page can add, change and delete searches and send messages to your Telegram chat. Cross-site form posts are rejected, but that is all.

Keep it on `127.0.0.1`, your home LAN, or behind a VPN. If you want it on the internet, put it behind a reverse proxy with authentication. See [SECURITY.md](SECURITY.md).

## How it works

```
web page ──▶ store (SQLite) ◀── scheduler ──▶ watcher ──▶ Kleinanzeigen / mydealz APIs
                                                  └──────▶ Telegram
```

```
cmd/dealz/        the app: main.go wires everything together
ka/               Kleinanzeigen API client (public Go package)
md/               mydealz API client (public Go package)
internal/
  store/          SQLite schema, migrations and queries
  scheduler/      picks the next due search: spacing, quiet hours, back-off
  watch/          runs one search: fetch, filter, store, send pending alerts
  telegram/       Telegram alerts with retry and rate limiting
  web/            the board, the search form and the JSON API (templates and static files embedded)
deploy/           systemd unit
docs/             unofficial API references
```

Only `ka` and `md` are meant to be imported by other projects; everything under `internal/` can change at any time.

Every request to a site is spaced at least 500 ms apart, each search reads at most 3 pages of 30 ads per keyword, and at most 10 alerts go out per run (the rest are summarised in one message).

### JSON API

Handy for scripts; all on the same address as the page.

| Route | Returns |
| --- | --- |
| `GET /api/searches` | Saved searches with status. |
| `GET /api/status` | Searches that are running or queued. |
| `GET /api/suggest?q=` | Kleinanzeigen category suggestions. |
| `GET /api/locations?q=` | Kleinanzeigen places. |
| `GET /api/filters?category=` | Filters for a category. |
| `POST /api/count` | Live match count for a form submission. |
| `POST /api/look` | Newest live matches for a form submission, without saving. |

POST routes take the same form fields as the search form and must come from the same origin.

## Use as a Go library

The site clients are plain Go packages with no dependencies, so you can build your own Kleinanzeigen scraper, price tracker or bot on top of them.

```bash
go get github.com/Omar-Alodwan/kleinanzeigen-scraper@latest
```

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/Omar-Alodwan/kleinanzeigen-scraper/ka"
)

func main() {
	ctx := context.Background()
	c := ka.New("2026.44.1") // Kleinanzeigen Android app version to identify as

	places, err := c.Locations(ctx, "Berlin")
	if err != nil || len(places) == 0 {
		log.Fatal(err)
	}
	res, err := c.Search(ctx, ka.Query{
		Keyword:    "schreibtisch",
		LocationID: places[0].ID,
		DistanceKm: 20,
		MaxPrice:   100,
	}, 0, 30)
	if err != nil {
		log.Fatal(err)
	}
	for _, ad := range res.Ads {
		fmt.Println(ad.Price, "€", ad.Title, ad.City, ad.URL)
	}
}
```

| Package | What you get |
| --- | --- |
| [`ka`](https://pkg.go.dev/github.com/Omar-Alodwan/kleinanzeigen-scraper/ka) | Kleinanzeigen `Search` (keyword, category, place + radius, price, private sellers, offers only, category attributes), `Suggest` categories, `Locations`, `Filters`. |
| [`md`](https://pkg.go.dev/github.com/Omar-Alodwan/kleinanzeigen-scraper/md) | mydealz `Search` for the newest deals by keyword and price, with request signing done for you. |

The raw HTTP endpoints, parameters and response shapes are documented in [docs/kleinanzeigen-api.md](docs/kleinanzeigen-api.md) and [docs/mydealz-api.md](docs/mydealz-api.md), if you want to call them from Python, Node or anything else.

## FAQ

**Is there an official Kleinanzeigen API?**
There is no public API for searching ads. Dealz uses the same API the Android app uses, which needs no login.

**How do I get notified about new Kleinanzeigen ads?**
Run Dealz, add a search with your keyword and filters, and connect a Telegram bot. Each search runs on its own interval (every 2 to 168 hours, default 5), and new matching ads go to Telegram on the next run.

**Is this a scraper? Does it parse HTML?**
No HTML parsing. It reads the JSON the mobile apps get, so it doesn't break when the website layout changes.

**Will I get blocked?**
Dealz is built to stay far below normal app usage: one search at a time, 15 minutes between runs, 500 ms between requests, and automatic back-off on errors. Don't lower these.

**Does it work for eBay Kleinanzeigen?**
Yes, that's the same site; eBay Kleinanzeigen was renamed to Kleinanzeigen in 2023.

**Can it post or manage ads?**
No, Dealz only searches. It never logs in to your account.

## Deutsch

Dealz ist ein selbst gehosteter **Kleinanzeigen-Bot und Deal-Alarm**. Du legst Suchaufträge auf einer Webseite an, Dealz prüft sie alle paar Stunden auf Kleinanzeigen und mydealz und schickt neue Anzeigen und **Preissenkungen per Telegram**, mit Foto, Preis, Ort und Link.

- Filter: Kategorie, Ort und Umkreis, Preisspanne, nur Privatanbieter, nur Angebote (keine Gesuche), Zustand und weitere Kategorie-Filter, Pflicht- und Ausschlusswörter, maximales Alter der Anzeige.
- Mehrere Schreibweisen pro Suche, jede Anzeige wird nur einmal gemeldet.
- Die erste Suche läuft still, damit du nicht mit alten Anzeigen überflutet wirst.
- Nachtruhe, Abstand zwischen Suchen und automatische Pause, falls eine Seite blockiert.
- Kein Konto bei Kleinanzeigen oder mydealz nötig.

**Schnellstart:** [Go installieren](https://go.dev/dl/), Repo klonen, `.env.example` nach `.env` kopieren, Telegram-Bot-Token und Chat-ID eintragen und `go run ./cmd/dealz` starten (unter Windows: `run-local.bat` doppelklicken). Dann <http://127.0.0.1:8080> öffnen. Mit Docker: `run-docker.bat` oder `docker compose up -d`.

## Development

```bash
go vet ./...
go test ./...
```

Tests use fake HTTP servers and a temporary database; they never call the real sites. See [CONTRIBUTING.md](CONTRIBUTING.md).

## Legal

Dealz is an independent hobby project. *Kleinanzeigen* and *mydealz* are trademarks of their respective owners. The client identifiers in `ka/` and `md/` are the public ones built into the official Android apps; no user account or personal login is used.

Automated access may be against the terms of service of these sites. You are responsible for how you use Dealz. Keep the default pacing (it is deliberate), don't run many instances, and don't republish content. If you represent one of these sites and want something changed or removed, open an issue.

## License

[MIT](LICENSE)
