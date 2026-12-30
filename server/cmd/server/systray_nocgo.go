//go:build !windows || !cgo

package main

import (
	"log/slog"

	"github.com/localmediahub/server/internal/config"
)

func runDesktop(cfg *config.Config) {
	slog.Warn("System tray requires Windows with CGO enabled, falling back to headless mode")
	runHeadless(cfg)
}
