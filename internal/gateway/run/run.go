// SPDX-License-Identifier: Apache-2.0

// Package run wires configuration, the ledger and the chosen modules into a server.
package run

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/teamnexuspay/source-gateway/internal/gateway/core"
	"github.com/teamnexuspay/source-gateway/internal/gateway/destination"
	"github.com/teamnexuspay/source-gateway/internal/gateway/fabric"
	"github.com/teamnexuspay/source-gateway/internal/gateway/source"
	"github.com/teamnexuspay/source-gateway/internal/operationalstore"
)

// Modules selects what a binary runs.
type Modules int

const (
	Source Modules = 1 << iota
	Destination
)

// Main runs the gateway until SIGINT or SIGTERM.
func Main(mods Modules) {
	cfgPath := flag.String("config", envOr("GATEWAY_CONFIG", "/etc/nexuspay/gateway.json"), "configuration file")
	plainHTTP := flag.Bool("plain-http", false, "serve plain HTTP for CI smoke tests (not allowed in prod)")
	flag.Parse()
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := serve(*cfgPath, mods, log, *plainHTTP); err != nil {
		log.Error("gateway stopped", "err", err)
		os.Exit(1)
	}
}

func serve(path string, mods Modules, log *slog.Logger, plainHTTP bool) error {
	profile := envOr("NEXUSPAY_PROFILE", "demo")
	switch profile {
	case "local", "mock", "demo", "prod":
	default:
		return errors.New("NEXUSPAY_PROFILE must be local, mock, demo or prod")
	}
	if plainHTTP && profile == "prod" {
		return errors.New("plain HTTP is forbidden in the prod profile")
	}
	cfg, err := core.LoadConfig(path)
	if err != nil {
		return err
	}
	startupCtx, startupCancel := context.WithTimeout(context.Background(), 30*time.Second)
	opsStore, err := operationalstore.Open(startupCtx, profile)
	startupCancel()
	if err != nil {
		return err
	}
	defer opsStore.Close()
	var ledger core.Ledger
	var closeLedger func()
	if profile == "mock" {
		ledger = core.NewMemLedger()
		closeLedger = func() {}
	} else {
		fabricLedger, err := fabric.Open(cfg, opsStore)
		if err != nil {
			return err
		}
		ledger = fabricLedger
		closeLedger = fabricLedger.Close
	}
	defer closeLedger()
	var del *core.Deliverer
	if mods != 0 || (mods == 0 && cfg.TimerOwner == "platform" && profile != "mock") {
		del, err = core.NewDeliverer(cfg, log)
		if err != nil {
			return err
		}
	}
	dir := core.NewDirectory(cfg.Orgs)
	mux := http.NewServeMux()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	eventsMSP := cfg.Fabric.EventsMSP
	if eventsMSP == "" && len(cfg.Orgs) > 0 {
		eventsMSP = cfg.Orgs[0].MSP
	}
	secret := []byte(os.Getenv(cfg.Reports.SecretEnv))
	if len(secret) == 0 {
		if profile == "demo" || profile == "prod" {
			return errors.New("REPORT_LINK_SECRET must be set in demo and prod profiles")
		}
		secret = make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return err
		}
		log.Warn("no report link secret configured: using a random one (links work only on this replica)")
	}
	(&core.Shared{L: ledger, Dir: dir, Log: log, DBPing: opsStore.Ping, OpsStore: opsStore,
		EventsMSP: eventsMSP, OperatorMSP: platformOperator(mods, cfg), LinkSecret: secret, BaseURL: cfg.Reports.BaseURL}).Routes(mux)
	if mods&Source != 0 {
		m := &source.Module{L: ledger, Dir: dir, Deliver: del, Log: log.With("module", "source"), Now: time.Now}
		m.Routes(mux)
		go m.Run(ctx, "source")
	}
	if mods&Destination != 0 {
		if cfg.TimerOwner == "" || cfg.TimerOwner == "destination" {
			m := &destination.Module{L: ledger, Dir: dir, Deliver: del, Log: log.With("module", "destination"), Interval: time.Duration(cfg.TimerInterval)}
			if cfg.Hub != nil {
				m.HubMSP = cfg.Hub.MSP
			}
			m.Routes(mux)
			go m.Run(ctx, "destination")
		}
	}
	if mods == 0 && cfg.TimerOwner == "platform" && profile != "mock" {
		if cfg.Hub == nil {
			return errors.New("timerOwner platform requires hub identity configuration")
		}
		m := &destination.Module{L: ledger, Dir: dir, Deliver: del, Log: log.With("module", "platform-timer"), Interval: time.Duration(cfg.TimerInterval), HubMSP: cfg.Hub.MSP, ReadAsMSP: cfg.Hub.MSP}
		go m.Run(ctx, "platform-timer")
	}
	if cfg.TimerOwner != "" && cfg.TimerOwner != "platform" && cfg.TimerOwner != "destination" && cfg.TimerOwner != "none" {
		return errors.New("timerOwner must be platform, destination or none")
	}

	handler := securityHeaders(recoverPanics(log, mux))
	srv := &http.Server{Addr: cfg.Listen, Handler: handler, ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout: 30 * time.Second, WriteTimeout: 60 * time.Second}
	var tc *tls.Config
	if !plainHTTP {
		tc = &tls.Config{MinVersion: tls.VersionTLS12, ClientAuth: tls.VerifyClientCertIfGiven}
		ca, err := os.ReadFile(cfg.TLS.ClientCA)
		if err != nil {
			return err
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(ca) {
			return errors.New("tls.clientCa holds no certificates")
		}
		tc.ClientCAs = pool
		srv.TLSConfig = tc
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	log.Info("platform API listening", "addr", cfg.Listen, "profile", profile, "plainHttp", plainHTTP)
	var serveErr error
	if plainHTTP {
		serveErr = srv.ListenAndServe()
	} else {
		serveErr = srv.ListenAndServeTLS(cfg.TLS.Cert, cfg.TLS.Key)
	}
	if !errors.Is(serveErr, http.ErrServerClosed) {
		return serveErr
	}
	return nil
}

func platformOperator(mods Modules, cfg *core.Config) string {
	if mods == 0 && cfg.Hub != nil {
		return cfg.Hub.MSP
	}
	return ""
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'none'")
		w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		next.ServeHTTP(w, r)
	})
}

func recoverPanics(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if recovered := recover(); recovered != nil {
				log.Error("HTTP handler panic", "panic", core.SafeLogValue(fmt.Sprint(recovered)), "path", core.SafeLogValue(r.URL.Path))
				http.Error(w, "internal server error", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}
