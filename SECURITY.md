# Security

## Threat model

Dealz is meant to run for one person on a trusted network. It has **no authentication**:

- Anyone who can reach the web page can read, create, change and delete searches, and make Dealz send messages to your Telegram chat.
- Cross-origin form posts are rejected (Go's `http.CrossOriginProtection`), so a random website you visit can't change your searches through your browser.
- The Telegram bot token is never written to the log or shown on the page.

## Recommended setup

- Keep the default `LISTEN=127.0.0.1:8080`, or bind to a LAN address only.
- For access from outside, use a VPN (WireGuard, Tailscale) or a reverse proxy with authentication (for example Caddy or nginx with basic auth, or an identity-aware proxy). Do not port-forward Dealz directly to the internet.
- Keep `.env` private (`chmod 600 .env`); it holds your bot token.

## Reporting a vulnerability

Please report security problems privately through [GitHub security advisories](https://github.com/Omar-Alodwan/kleinanzeigen-scraper/security/advisories/new) rather than in a public issue. You should get an answer within a week.
