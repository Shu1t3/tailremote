package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 1 && args[0] == "healthcheck" {
		c := http.Client{Timeout: 2 * time.Second}
		res, err := c.Get("http://127.0.0.1:8080/readyz")
		if err != nil {
			return err
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			return errors.New("server is not ready")
		}
		return nil
	}
	dir := os.Getenv("TAILREMOTE_DATA_DIR")
	if dir == "" {
		dir = "data"
	}
	path := filepath.Join(dir, "server.db")
	if (len(args) == 2 && (args[0] == "reset-pin" || args[0] == "revoke" || args[0] == "allow-replacement")) || (len(args) == 4 && args[0] == "approve-address") {
		db, err := openDB(path, false)
		if err != nil {
			return err
		}
		defer db.Close()
		return administer(ctx, db, args, time.Now().Unix())
	}
	if (len(args) == 2 && args[0] == "backup") || (len(args) == 1 && args[0] == "diagnostics") {
		db, err := openDB(path, false)
		if err != nil {
			return err
		}
		defer db.Close()
		if args[0] == "diagnostics" {
			return diagnostics(ctx, db, time.Now().Unix(), os.Stdout)
		}
		return backup(ctx, db, args[1])
	}
	if (len(args) == 2 && args[0] == "transition") || (len(args) == 3 && args[0] == "rollback") {
		return transition(ctx, path, args[1:], os.Getenv("TAILREMOTE_SERVER_SECRET"), os.Stdout)
	}
	if len(args) == 2 && args[0] == "restore" {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		return restore(ctx, args[1], path)
	}
	if len(args) > 0 && (len(args) != 1 || args[0] != "serve") {
		return errors.New("usage: server [serve | healthcheck | diagnostics | backup FILE | restore FILE | transition BEFORE | rollback BEFORE LATEST | reset-pin ID | revoke ID | allow-replacement ID | approve-address ID HOST PORT]")
	}
	secret, origin := os.Getenv("TAILREMOTE_SERVER_SECRET"), os.Getenv("TAILREMOTE_ORIGIN")
	if strings.TrimSpace(secret) == "" || len(secret) > 1024 {
		return errors.New("TAILREMOTE_SERVER_SECRET is required (max 1024 bytes)")
	}
	if origin != "" {
		u, err := url.Parse(origin)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || origin != "https://"+u.Host {
			return errors.New("TAILREMOTE_ORIGIN must be an HTTPS origin without path")
		}
	}
	proxy, err := proxyConfig(os.Getenv("TAILREMOTE_TRUSTED_PROXY"), origin, secret)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	var hub *signalHub
	if proxy.IsValid() {
		ice, err := loadSignalICE()
		if err != nil {
			return err
		}
		hub = newSignalHub(ice)
	}
	db, err := openDB(path, true)
	if err != nil {
		return err
	}
	defer db.Close()
	if err = migrate(ctx, db, secret, time.Now().Unix()); err != nil {
		return fmt.Errorf("database initialization: %w", err)
	}
	return serve(ctx, db, &api{
		signals: hub, db: db, trustedProxy: proxy, origin: origin, secret: digest(secret), now: time.Now,
		disableCache: os.Getenv("TAILREMOTE_DISABLE_BOOK_CACHE") == "1",
	})
}

func serve(ctx context.Context, db *sql.DB, handler http.Handler) error {
	addr := ":8080"
	if os.Getenv("TAILREMOTE_LOOPBACK_ONLY") == "1" {
		addr = "127.0.0.1:8080"
	}
	srv := http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384}
	done := make(chan error, 1)
	go func() { done <- srv.ListenAndServe() }()
	var sweep <-chan time.Time
	a, _ := handler.(*api)
	if a != nil && a.signals != nil {
		timer := time.NewTicker(time.Second)
		defer timer.Stop()
		defer a.sweepSignals(true)
		sweep = timer.C
	}
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			return err
		case <-sweep:
			a.sweepSignals(false)
		case now := <-tick.C:
			if err := cleanup(ctx, db, now.Unix()); err != nil {
				log.Print("database cleanup failed")
			}
		case <-ctx.Done():
			stop, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			return srv.Shutdown(stop)
		}
	}
}
