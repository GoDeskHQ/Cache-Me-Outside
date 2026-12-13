// Command cmod is the Cache Me Outside control plane.
//
//	cmod serve     run the API (runs migrations first)
//	cmod migrate   apply database migrations and exit
//	cmod version   print the build version
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/api"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/billing"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/config"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/encryption"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/mail"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/store"
)

var version = "dev"

func main() {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	if err := run(cmd, log); err != nil {
		log.Error("cmod failed", "err", err)
		os.Exit(1)
	}
}

func run(cmd string, log *slog.Logger) error {
	switch cmd {
	case "version":
		fmt.Println(version)
		return nil
	case "healthcheck":
		return healthcheck()
	case "serve", "migrate":
	default:
		return fmt.Errorf("unknown command %q (serve, migrate, healthcheck, version)", cmd)
	}
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	if cfg.ReleaseVersion == "" {
		cfg.ReleaseVersion = version
	}
	db, err := store.Open(cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	applied, err := db.Migrate(ctx)
	if err != nil {
		return err
	}
	if cmd == "migrate" {
		log.Info("migrations applied", "applied", applied)
		return nil
	}

	s := api.Server{Cfg: cfg, DB: db, Log: log, WebDir: cfg.WebDir}
	if cfg.SMTPHost != "" {
		s.Mailer = mail.SMTP{Host: cfg.SMTPHost, Port: cfg.SMTPPort, User: cfg.SMTPUser, Password: cfg.SMTPPassword, From: cfg.MailFrom}
	}
	if cfg.StripeSecretKey != "" {
		s.Stripe = &billing.StripeHTTP{SecretKey: cfg.StripeSecretKey}
	}
	if cfg.NMIEnabled() {
		s.NMI = &billing.NMIHTTP{SecurityKey: cfg.NMISecurityKey}
	}
	if cfg.EncryptoglyphURL != "" {
		s.Enc = &encryption.Encryptoglyph{BaseURL: cfg.EncryptoglyphURL, Token: cfg.EncryptoglyphToken}
	}
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           api.New(s).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	errc := make(chan error, 1)
	go func() {
		log.Info("cmod listening", "addr", cfg.Listen)
		errc <- srv.ListenAndServe()
	}()
	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		log.Info("shutting down")
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

// healthcheck is the container health probe: distroless images have no curl.
func healthcheck() error {
	addr := os.Getenv("CMO_HEALTH_URL")
	if addr == "" {
		addr = "http://127.0.0.1:8080/api/health"
	}
	c := &http.Client{Timeout: 4 * time.Second}
	resp, err := c.Get(addr)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("health returned HTTP %d", resp.StatusCode)
	}
	return nil
}
