package main

import (
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/localmediahub/server/internal/config"
	localmdns "github.com/localmediahub/server/internal/mdns"
	"github.com/localmediahub/server/internal/server"
)

var (
	headless        bool
	autoDetectRoots bool
	debugPprof      bool
)

func main() {
	flag.BoolVar(&headless, "headless", false, "Run without GUI (system tray)")
	flag.BoolVar(&autoDetectRoots, "auto-detect-roots", false,
		"Force-enable auto-detection of all drives as scan roots (one-shot override; "+
			"also achievable via scan.auto_detect_roots in config.yaml)")
	flag.BoolVar(&debugPprof, "debug-pprof", false,
		"enable /debug/pprof/* routes (overrides config.debug.pprof)")
	flag.Parse()

	cfg, err := config.Load("config.yaml")
	if err != nil {
		slog.Error("Failed to load config", "error", err)
		os.Exit(1)
	}

	// Round 32 S3: --debug-pprof flag overrides config.debug.pprof. The flag
	// is OR-ed into the config field so server.New sees a single source of
	// truth. Without this, /debug/pprof/* routes are not registered at all
	// (defense-in-depth: off by default, opt-in only).
	if debugPprof {
		cfg.Debug.Pprof = true
	}

	// Phase 3: validate config after Load, incorporating CLI override flags.
	if err := cfg.Validate(autoDetectRoots); err != nil {
		slog.Error("Invalid config", "error", err)
		os.Exit(1)
	}

	// Phase 3: log security warnings BEFORE any side effects (mDNS, server).
	// Centralized in config.LogSecurityWarnings so the config layer owns
	// "what is risky"; main.go owns the timing.
	config.LogSecurityWarnings(cfg, autoDetectRoots)

	// Phase 3: tighten config.yaml permissions to owner-only.
	// Non-fatal on failure (read-only fs, Windows ACL quirks) — warn and continue.
	if err := os.Chmod("config.yaml", 0600); err != nil {
		slog.Warn("Failed to tighten config.yaml permissions to 0600", "error", err)
	}

	// Start mDNS
	mdnsSvc, err := localmdns.NewService()
	if err != nil {
		slog.Warn("Failed to create mDNS service", "error", err)
	} else {
		if err := mdnsSvc.Start(cfg.Server.Host, cfg.Server.Port); err != nil {
			slog.Warn("Failed to start mDNS", "error", err)
		}
	}

	if headless {
		runHeadless(cfg)
	} else {
		runDesktop(cfg)
	}
}

func runHeadless(cfg *config.Config) {
	s, err := server.New(cfg)
	if err != nil {
		slog.Error("Failed to create server", "error", err)
		os.Exit(1)
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	slog.Info("LocalMediaHub Server Initialized", "ip", s.IP)
	slog.Info("Starting LocalMediaHub (headless)", "host", cfg.Server.Host, "port", cfg.Server.Port)
	if err := serveHeadless(s, sigCh); err != nil {
		slog.Error("Server error", "error", err)
		os.Exit(1)
	}
}

type headlessServer interface {
	Start() error
	Stop() error
}

// ListenAndServe returns as soon as Shutdown closes the listener. Keep the
// main goroutine alive until Stop has drained HTTP and waited for FFmpeg.
func serveHeadless(s headlessServer, signals <-chan os.Signal) error {
	done := make(chan error, 1)
	go func() { done <- s.Start() }()
	var listenErr, stopErr error
	select {
	case <-signals:
		slog.Info("Shutdown signal received, stopping server...")
		stopErr = s.Stop()
		listenErr = <-done
	case listenErr = <-done:
		// Startup failure still owns the services created by server.New.
		stopErr = s.Stop()
	}
	if errors.Is(listenErr, http.ErrServerClosed) {
		listenErr = nil
	}
	return errors.Join(listenErr, stopErr)
}
