package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/josephferrero/garmin-telemetry/internal/config"
	"github.com/josephferrero/garmin-telemetry/internal/crypto"
	"github.com/josephferrero/garmin-telemetry/internal/db"
	"github.com/josephferrero/garmin-telemetry/internal/sync"
	"github.com/josephferrero/garmin-telemetry/internal/web"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	cfg, err := config.Load(log)
	if err != nil {
		log.Error("load config", "err", err)
		os.Exit(1)
	}

	store, err := db.Open(cfg.DBPath())
	if err != nil {
		log.Error("open sqlite", "err", err)
		os.Exit(1)
	}
	defer store.Close()

	vault, err := crypto.NewVault(cfg.SecretKey)
	if err != nil {
		log.Error("init vault", "err", err)
		os.Exit(1)
	}

	syncer := sync.NewSyncer(store, vault)
	syncer.SetLogger(log)
	webSrv, err := web.NewServer(cfg, log, store, vault, syncer)
	if err != nil {
		log.Error("init web server", "err", err)
		os.Exit(1)
	}

	srv := &http.Server{
		Addr:              cfg.ListenAddr(),
		Handler:           webSrv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		log.Info("garmin-telemetry listening", "addr", cfg.ListenAddr(), "data_dir", cfg.DataDir)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("server failed", "err", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Error("graceful shutdown", "err", err)
	}
}
