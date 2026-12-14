// Command forgecid runs the ForgeCI control server: HTTP API, embedded web
// UI, runner coordination, scheduling and artifact storage.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"forgeci/internal/api"
	"forgeci/internal/config"
	"forgeci/internal/db"
	"forgeci/internal/scheduler"
	"forgeci/internal/storage"
	"forgeci/web"
)

var version = "dev"

func main() {
	var (
		configPath  = flag.String("config", "", "path to server config TOML")
		showVersion = flag.Bool("version", false, "print version and exit")
		migrateOnly = flag.Bool("migrate-only", false, "apply database migrations and exit")
	)
	flag.Parse()

	if *showVersion {
		fmt.Printf("forgecid %s\n", version)
		return
	}
	api.Version = version

	cfg, err := config.LoadServer(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "forgecid: configuration error: %v\n", err)
		os.Exit(1)
	}
	logger := newLogger(cfg.LogLevel)
	slog.SetDefault(logger)

	dsn := cfg.Database.Path
	if cfg.Database.Driver == "postgres" {
		dsn = cfg.Database.DSN
	}
	database, err := db.Open(cfg.Database.Driver, dsn)
	if err != nil {
		logger.Error("database open failed", "err", err)
		os.Exit(1)
	}
	defer database.Close()
	if *migrateOnly {
		logger.Info("migrations applied", "driver", cfg.Database.Driver)
		return
	}
	store := db.NewStore(database)

	artifacts, err := storage.FromConfig(&cfg.Artifacts, logger)
	if err != nil {
		logger.Error("artifact storage configuration failed", "err", err)
		os.Exit(1)
	}
	webFS, err := web.FS()
	if err != nil {
		logger.Warn("embedded web UI unavailable; API only", "err", err)
		webFS = nil
	}

	apiServer, err := api.New(cfg, store, artifacts, webFS, logger)
	if err != nil {
		logger.Error("server initialization failed", "err", err)
		os.Exit(1)
	}

	sched := scheduler.New(store, cfg, logger,
		func(p *db.Pipeline) error {
			job, err := apiServer.TriggerPipeline(p, "cron")
			if err == nil {
				logger.Info("cron build queued", "pipeline", p.Name, "job", job.ID)
			}
			return err
		},
		apiServer.HandleRunnerOffline,
	)
	sched.Start()
	defer sched.Stop()

	httpSrv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           apiServer.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
		// No WriteTimeout: SSE log streams are long-lived.
		IdleTimeout: 120 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		logger.Info("ForgeCI control server listening",
			"addr", cfg.Addr, "version", version,
			"database", cfg.Database.Driver, "artifacts", artifacts.Name(),
			"public_url", cfg.PublicURL)
		if cfg.TLS.Enabled {
			errCh <- httpSrv.ListenAndServeTLS(cfg.TLS.CertFile, cfg.TLS.KeyFile)
			return
		}
		errCh <- httpSrv.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		logger.Info("shutting down")
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("http server failed", "err", err)
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		logger.Warn("graceful shutdown incomplete", "err", err)
	}
}

func newLogger(level string) *slog.Logger {
	var lv slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lv = slog.LevelDebug
	case "warn", "warning":
		lv = slog.LevelWarn
	case "error":
		lv = slog.LevelError
	default:
		lv = slog.LevelInfo
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lv}))
}
