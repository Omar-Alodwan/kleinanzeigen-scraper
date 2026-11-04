package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Omar-Alodwan/kleinanzeigen-scraper/internal/store"
	"github.com/Omar-Alodwan/kleinanzeigen-scraper/internal/watch"
)

func TestCaptionEscapesAdText(t *testing.T) {
	old := 50
	got := Caption(watch.Alert{SearchName: "A&B", OldPrice: &old, Ad: store.StoredAd{Title: "<b>Tisch</b>", Price: 40, City: "Berlin", Distance: "7 km"}})
	for _, want := range []string{"50 € → 40 €", "&lt;b&gt;Tisch&lt;/b&gt;", "Berlin · 7 km", "A&amp;B"} {
		if !strings.Contains(got, want) {
			t.Fatalf("%q missing in %q", want, got)
		}
	}
}

func bot(t *testing.T, h http.HandlerFunc) *Bot {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	b := New("tok", "1")
	b.Base, b.Spacing = srv.URL, 0
	return b
}

func TestRetriesAfter429(t *testing.T) {
	calls := 0
	b := bot(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(429)
			json.NewEncoder(w).Encode(map[string]any{"ok": false, "description": "slow", "parameters": map[string]int{"retry_after": 0}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	if err := b.Send(context.Background(), "hi", ""); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("calls=%d", calls)
	}
}

func TestRejectedPhotoFallsBackToText(t *testing.T) {
	var paths []string
	b := bot(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if strings.HasSuffix(r.URL.Path, "sendPhoto") {
			w.WriteHeader(400)
			json.NewEncoder(w).Encode(map[string]any{"ok": false, "description": "bad photo"})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	err := b.SendAd(context.Background(), watch.Alert{Ad: store.StoredAd{Image: "x", URL: "https://e.test", Title: "t"}})
	if err != nil || len(paths) != 2 {
		t.Fatalf("err=%v paths=%v", err, paths)
	}
}

func TestNetworkErrorHidesToken(t *testing.T) {
	b := New("SECRET", "1")
	b.Base = "http://127.0.0.1:1"
	err := b.Send(context.Background(), "hi", "")
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("err=%v", err)
	}
}

func TestNotConfigured(t *testing.T) {
	if err := New("", "").Send(context.Background(), "hi", ""); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("err=%v", err)
	}
}
