// Package process holds what every service binary does around its run
// function: the version, the logger, telemetry, signals and the exit code.
package process

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry"
)

// flushTimeout bounds the export of the last spans and metrics at exit.
const flushTimeout = 5 * time.Second

// Start logs JSON to stdout with opts, starts telemetry with tel, and
// returns the exit code: 2 when cfgErr is not nil, 1 when run fails or
// telemetry cannot start, 0 after a clean shutdown. run's context is done on
// SIGINT or SIGTERM; telemetry is flushed after run returns.
func Start(opts logging.Options, tel telemetry.Config, cfgErr error, run func(context.Context, *slog.Logger) error) int {
	logger := logging.New(os.Stdout, opts)
	if cfgErr != nil {
		logger.Error("invalid configuration, refusing to start", logging.KeyError, cfgErr.Error())
		return 2
	}
	ctx, stop := InterruptContext()
	defer stop()
	shutdown, err := telemetry.Start(ctx, tel, telemetry.Resource{Service: opts.Service, Version: opts.Version}, logger)
	if err != nil {
		logger.Error("telemetry did not start", logging.KeyError, err.Error())
		return 1
	}
	defer func() {
		flushCtx, cancel := context.WithTimeout(context.Background(), flushTimeout)
		defer cancel()
		if err := shutdown(flushCtx); err != nil {
			logger.Warn("telemetry not flushed", logging.KeyError, err.Error())
		}
	}()
	if err := run(ctx, logger); err != nil {
		logger.Error(opts.Service+" stopped", logging.KeyError, err.Error())
		return 1
	}
	return 0
}

// InterruptContext is done on the first SIGINT or SIGTERM; a second one ends the process at once.
func InterruptContext() (context.Context, context.CancelFunc) {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	// Stopping restores the default action, so the next signal kills the process.
	context.AfterFunc(ctx, stop)
	return ctx, stop
}

// Version is build when set, else the module version or VCS revision.
func Version(build string) string {
	if build != "" {
		return build
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	if val := info.Main.Version; val != "" && val != "(devel)" {
		return val
	}
	for _, setting := range info.Settings {
		if setting.Key == "vcs.revision" {
			return setting.Value
		}
	}
	return "devel"
}
