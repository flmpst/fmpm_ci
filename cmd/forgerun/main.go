// Command forgerun runs the ForgeCI build runner: it pairs with a control
// server, polls for jobs and executes them in rootless Podman (or Docker)
// containers.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"forgeci/internal/config"
	"forgeci/internal/runner"
)

var version = "dev"

func main() {
	var (
		configPath = flag.String("config", "", "path to runner config TOML")
		controlURL = flag.String("control-url", "", "control server URL (overrides config)")
		pairToken  = flag.String("pair-token", "", "one-time pairing token (first start only)")
		name       = flag.String("name", "", "runner name (registered identity)")
		labels     = flag.String("labels", "", "comma-separated labels the runner provides")
		arch       = flag.String("arch", "", "runner architecture reported to the server")
		workdir    = flag.String("workdir", "", "workspace root for job directories")
		runtime    = flag.String("runtime", "", "OCI runtime: podman (default) or docker")
		parallel   = flag.Int("max-parallel", 0, "maximum concurrent jobs")
		showVer    = flag.Bool("version", false, "print version and exit")
	)
	flag.Parse()
	if *showVer {
		fmt.Printf("forgerun %s\n", version)
		return
	}

	if *controlURL != "" {
		// LoadRunner validates and normalizes control_url, so pass the
		// flag through the same environment override path.
		os.Setenv("FORGERUN_CONTROL_URL", *controlURL)
	}
	cfg, err := config.LoadRunner(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "forgerun: configuration error: %v\n", err)
		os.Exit(1)
	}
	if *pairToken != "" {
		cfg.PairToken = *pairToken
	}
	if *name != "" {
		cfg.Name = *name
	}
	if *labels != "" {
		cfg.Labels = splitList(*labels)
	}
	if *arch != "" {
		cfg.Arch = *arch
	}
	if *workdir != "" {
		// StateFile and CacheDir default to paths under Workdir. Recompute
		// them when the flag changes Workdir so a flag-only start does not
		// try to write to the compiled-in default location.
		oldState := cfg.StateFile
		oldCache := cfg.CacheDir
		cfg.Workdir = *workdir
		if oldState == "" || oldState == filepath.Join(config.DefaultWorkdir, "runner-state.json") {
			cfg.StateFile = filepath.Join(cfg.Workdir, "runner-state.json")
		}
		if oldCache == "" || oldCache == filepath.Join(config.DefaultWorkdir, "cache") {
			cfg.CacheDir = filepath.Join(cfg.Workdir, "cache")
		}
	}
	if *runtime != "" {
		cfg.OCI.Runtime = *runtime
	}
	if *parallel > 0 {
		cfg.MaxParallel = *parallel
	}

	logger := newLogger(cfg.LogLevel)
	slog.SetDefault(logger)

	r, err := runner.New(cfg, logger)
	if err != nil {
		logger.Error("runner initialization failed", "err", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger.Info("ForgeCI runner starting",
		"version", version, "name", cfg.Name, "control", cfg.ControlURL,
		"arch", cfg.Arch, "labels", cfg.Labels, "runtime", cfg.OCI.Runtime,
		"max_parallel", cfg.MaxParallel, "workdir", cfg.Workdir)
	if err := r.Run(ctx); err != nil {
		logger.Error("runner stopped with error", "err", err)
		os.Exit(1)
	}
	logger.Info("runner stopped")
}

func splitList(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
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
