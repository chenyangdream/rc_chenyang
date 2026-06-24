package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/claudechen/rc_chenyang/internal/api"
	"github.com/claudechen/rc_chenyang/internal/config"
	"github.com/claudechen/rc_chenyang/internal/dispatch"
	"github.com/claudechen/rc_chenyang/internal/retry"
	"github.com/claudechen/rc_chenyang/internal/security"
	"github.com/claudechen/rc_chenyang/internal/store"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	st, err := store.OpenSQLite(cfg.DBPath)
	if err != nil {
		log.Fatalf("store: %v", err)
	}
	defer st.Close()

	v := security.NewValidator()
	v.AllowPrivate = cfg.AllowPrivateURLs
	srv := api.NewServer(st, v, cfg.APIKeys, cfg.AdminToken,
		int(cfg.DefaultTimeout.Milliseconds()), cfg.DefaultMaxRetries)

	disp := dispatch.New(st, dispatch.Config{
		Workers: cfg.Workers, PollInterval: cfg.PollInterval, Lease: cfg.LeaseTimeout,
		DeliverTimeout: cfg.DefaultTimeout,
		Backoff:        retry.BackoffConfig{Base: cfg.BackoffBase, Factor: cfg.BackoffFactor, Cap: cfg.BackoffCap},
	})

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go disp.Run(ctx)

	httpSrv := &http.Server{Addr: cfg.Addr, Handler: srv.Handler()}
	go func() {
		<-ctx.Done()
		httpSrv.Close()
	}()
	log.Printf("listening on %s", cfg.Addr)
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("server: %v", err)
	}
	os.Exit(0)
}
