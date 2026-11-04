// Package telegram sends alerts through the Telegram Bot API.
package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Omar-Alodwan/kleinanzeigen-scraper/internal/watch"
)

const (
	apiBase     = "https://api.telegram.org"
	sendSpacing = 1100 * time.Millisecond // Telegram allows about one message per second per chat
	maxRetries  = 3
)

// ErrNotConfigured is returned when the bot token or chat ID is missing.
var ErrNotConfigured = errors.New("TELEGRAM_BOT_TOKEN or TELEGRAM_CHAT_ID not set")

// badRequest is a rejected message, as opposed to a network or rate problem.
type badRequest struct{ desc string }

func (e badRequest) Error() string { return e.desc }

func (e badRequest) Is(target error) bool { return target == watch.ErrRejected }

// Bot sends alerts through the Telegram Bot API.
type Bot struct {
	Token, ChatID string
	Base          string
	HTTP          *http.Client
	Spacing       time.Duration
}

// New returns a Bot for the given token and chat ID.
func New(token, chatID string) *Bot {
	return &Bot{Token: token, ChatID: chatID, Base: apiBase, HTTP: &http.Client{Timeout: 30 * time.Second}, Spacing: sendSpacing}
}

func button(u string) any {
	if u == "" {
		return nil
	}
	return map[string]any{"inline_keyboard": [][]map[string]string{{{"text": "Open ad", "url": u}}}}
}

// Caption formats an alert as Telegram HTML. Ad text is escaped.
func Caption(a watch.Alert) string {
	var b strings.Builder
	if a.OldPrice != nil {
		fmt.Fprintf(&b, "📉 <b>Price drop: %s → %s</b>\n", formatPrice(*a.OldPrice, ""), formatPrice(a.Ad.Price, a.Ad.PriceType))
	} else {
		fmt.Fprintf(&b, "🆕 <b>%s</b>\n", formatPrice(a.Ad.Price, a.Ad.PriceType))
	}
	fmt.Fprintf(&b, "%s\n", html.EscapeString(a.Ad.Title))
	place := html.EscapeString(a.Ad.City)
	if a.Ad.Distance != "" {
		place += " · " + html.EscapeString(a.Ad.Distance)
	}
	if place != "" {
		fmt.Fprintf(&b, "📍 %s\n", place)
	}
	fmt.Fprintf(&b, "🔎 %s", html.EscapeString(a.SearchName))
	return b.String()
}

func formatPrice(price int, priceType string) string {
	switch {
	case priceType == "FREE":
		return "Free"
	case price < 0:
		return "Price on request"
	case priceType == "PLEASE_CONTACT":
		return fmt.Sprintf("%d € VB", price)
	}
	return fmt.Sprintf("%d €", price)
}

// SendAd sends the photo with details and a link, falling back to text if Telegram rejects the photo.
func (b *Bot) SendAd(ctx context.Context, a watch.Alert) error {
	text, markup := Caption(a), button(a.Ad.URL)
	if a.Ad.Image != "" {
		err := b.call(ctx, "sendPhoto", map[string]any{"chat_id": b.ChatID, "photo": a.Ad.Image, "caption": text, "parse_mode": "HTML", "reply_markup": markup})
		var bad badRequest
		if !errors.As(err, &bad) {
			return err
		}
	}
	return b.call(ctx, "sendMessage", map[string]any{"chat_id": b.ChatID, "text": text, "parse_mode": "HTML", "reply_markup": markup})
}

// Send posts plain text, with an optional link button.
func (b *Bot) Send(ctx context.Context, text, buttonURL string) error {
	return b.call(ctx, "sendMessage", map[string]any{"chat_id": b.ChatID, "text": text, "reply_markup": button(buttonURL)})
}

func (b *Bot) call(ctx context.Context, method string, payload map[string]any) error {
	if b.Token == "" || b.ChatID == "" {
		return ErrNotConfigured
	}
	if payload["reply_markup"] == nil {
		delete(payload, "reply_markup")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	for try := 0; ; try++ {
		wait, err := b.post(ctx, method, body)
		if wait == 0 || try == maxRetries {
			if err == nil {
				sleep(ctx, b.Spacing) // already delivered: a cancelled wait must not report a failure and cause a resend
			}
			return err
		}
		if err := sleep(ctx, wait); err != nil {
			return err
		}
	}
}

// post returns how long to wait before retrying, or 0 if the call is finished.
func (b *Bot) post(ctx context.Context, method string, body []byte) (time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.Base+"/bot"+b.Token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return 0, errors.New("could not build request") // the raw error would contain the token
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.HTTP.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // url.Error prints the URL, which contains the token
		}
		return 0, err
	}
	defer resp.Body.Close()
	var r struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return 0, fmt.Errorf("HTTP %d: unreadable response", resp.StatusCode)
	}
	switch {
	case r.OK:
		return 0, nil
	case resp.StatusCode == http.StatusTooManyRequests:
		return max(time.Duration(r.Parameters.RetryAfter)*time.Second, time.Second), errors.New(r.Description)
	case resp.StatusCode == http.StatusBadRequest:
		return 0, badRequest{r.Description}
	}
	return 0, fmt.Errorf("HTTP %d: %s", resp.StatusCode, r.Description)
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
