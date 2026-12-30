//go:build windows && cgo

package main

import (
	"log/slog"

	"github.com/localmediahub/server/internal/config"
	"github.com/localmediahub/server/internal/gui"
)

func runDesktop(cfg *config.Config) {
	if !isInteractiveSession() {
		slog.Warn("Non-interactive session, falling back to headless mode")
		runHeadless(cfg)
		return
	}
	gui.Run(cfg)
}
