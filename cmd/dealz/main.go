// Dealz watches saved Kleinanzeigen and mydealz searches and sends new deals to Telegram.
package main

import (
	"bufio"
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata" // the server may not ship timezone data

	"github.com/Omar-Alodwan/kleinanzeigen-scraper/internal/scheduler"
	"github.com/Omar-Alodwan/kleinanzeigen-scraper/internal/store"
	"github.com/Omar-Alodwan/kleinanzeigen-scraper/internal/telegram"
	"github.com/Omar-Alodwan/kleinanzeigen-scraper/internal/watch"
	"github.com/Omar-Alodwan/kleinanzeigen-scraper/internal/web"
	"github.com/Omar-Alodwan/kleinanzeigen-scraper/ka"
	"github.com/Omar-Alodwan/kleinanzeigen-scraper/md"
)

// version is set at release time with -ldflags "-X main.version=v1.2.3".
var version = "dev"

func main() {
	loadEnv(".env")
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		log.Fatal(err)
	}
	st, err := store.Open(env("DB_PATH", "dealz.db"))
	if err != nil {
		log.Fatal(err)
	}
	defer st.Close()

	api := ka.New(env("KA_APP_VERSION", "2026.44.1"))
	bot := telegram.New(os.Getenv("TELEGRAM_BOT_TOKEN"), os.Getenv("TELEGRAM_CHAT_ID"))
	if bot.Token == "" || bot.ChatID == "" {
		log.Print("warning: Telegram isn't configured, so alerts stay pending until it is")
	}
	deals := md.New()
	live := &watch.Progress{}
	sched := scheduler.New(st, &watch.Watcher{API: api, MD: deals, Store: st, Notify: bot, Now: time.Now, Live: live}, bot, loc)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// The store closes only after the scheduler stops, so a run never loses its database mid-alert.
	var bg sync.WaitGroup
	bg.Go(func() { sched.Loop(ctx) })
	bg.Go(func() { pruneLoop(ctx, st) })
	defer bg.Wait()

	site := web.New(st, api, deals, sched, loc, bot, bot.Token != "" && bot.ChatID != "")
	site.Live = live
	srv := &http.Server{
		Addr:              env("LISTEN", "127.0.0.1:8080"),
		Handler:           site.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      60 * time.Second,
	}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shutdown)
	}()
	log.Printf("Dealz %s listening on http://%s", version, srv.Addr)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Print(err)
		stop()
	}
	<-stopped // ListenAndServe returns as soon as Shutdown starts; wait for open requests to finish
}

func pruneLoop(ctx context.Context, st *store.Store) {
	for {
		if err := st.PruneAds(time.Now().AddDate(0, 0, -90)); err != nil {
			log.Printf("prune: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(24 * time.Hour):
		}
	}
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// loadEnv reads KEY=VALUE lines. Real environment variables win, and a missing file is fine.
func loadEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	for sc := bufio.NewScanner(f); sc.Scan(); {
		line := strings.TrimSpace(sc.Text())
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.HasPrefix(line, "#") {
			continue
		}
		if k = strings.TrimSpace(k); os.Getenv(k) == "" {
			os.Setenv(k, strings.Trim(strings.TrimSpace(v), `"'`))
		}
	}
}
