// Command mzinbox runs the MZInbox self-hosted disposable inbox server:
// receive-only SMTP, public web UI, JSON API, connected IMAP mailboxes, and
// automatic message expiration in a single static binary.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/crypto/bcrypt"

	"mzinbox/internal/app"
	"mzinbox/internal/config"
	"mzinbox/internal/httpapi"
	"mzinbox/internal/smtp"
	"mzinbox/internal/store"
)

var version = "0.26.0"

func main() {
	_ = mime.AddExtensionType(".webmanifest", "application/manifest+json")
	cfg := config.Load()
	_ = os.MkdirAll(filepath.Dir(cfg.DBPath), 0o750)
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		slog.Error("open db", "err", err)
		os.Exit(1)
	}
	defer st.Close()
	if len(os.Args) > 1 && os.Args[1] == "reset-admin" {
		os.Exit(resetAdmin(st))
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	a, err := app.New(ctx, cfg, st)
	if err != nil {
		slog.Error("init", "err", err)
		os.Exit(1)
	}
	if len(a.Domains()) == 0 {
		slog.Error("no domains: set MZINBOX_DOMAINS (comma-separated) for the first start")
		os.Exit(2)
	}

	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for i := 0; ; i++ {
			if n, err := st.Expire(ctx, a.S().Retention()); err != nil {
				slog.Error("expire", "err", err)
			} else if n > 0 {
				slog.Info("expired", "messages", n)
			}
			if i%60 == 0 {
				st.PruneLog(ctx)
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()

	smtpSrv := smtp.NewServer(a)
	go func() {
		slog.Info("smtp listening", "addr", cfg.SMTPAddr, "domains", len(a.Domains()))
		if err := smtpSrv.ListenAndServe(); err != nil && ctx.Err() == nil {
			slog.Error("smtp", "err", err)
			stop()
		}
	}()

	srv := httpapi.New(a, version)
	go srv.MigrateWorkers(ctx)
	a.Sync.Start(ctx)
	a.Backup.SetVersion(version)
	a.Backup.StartScheduler(ctx)
	webSrv := &http.Server{
		Addr: cfg.HTTPAddr, Handler: srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 60 * time.Second,
	}
	go func() {
		slog.Info("http listening", "addr", cfg.HTTPAddr, "version", version)
		if err := webSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("http", "err", err)
			stop()
		}
	}()

	<-ctx.Done()
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = webSrv.Shutdown(sctx)
	_ = smtpSrv.Close()
	slog.Info("stopped")
}

// resetAdmin handles `mzinbox reset-admin`: generates a new random admin
// password and prints it so the operator can regain access.
func resetAdmin(st *store.Store) int {
	ctx := context.Background()
	pw := store.RandHex(9)
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		fmt.Fprintln(os.Stderr, "reset-admin:", err)
		return 1
	}
	email := "admin"
	if u, ferr := st.FirstAdmin(ctx); ferr == nil {
		email = u.Email
		err = st.SetUserPassword(ctx, u.ID, string(h))
	} else {
		_, err = st.CreateUser(ctx, email, "Admin", string(h), "admin")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "reset-admin:", err)
		return 1
	}
	fmt.Println("Admin account:", email)
	fmt.Println("New password:", pw)
	fmt.Println("Sign in at /admin and change it under Account. Other browsers are signed out.")
	return 0
}
