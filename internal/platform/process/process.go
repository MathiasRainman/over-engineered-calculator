// Package process holds what every service binary does around its run
// function: the version, the logger, signals and the exit code.
package process

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
)

// Start logs JSON to stdout with opts and returns the exit code: 2 when
// cfgErr is not nil, 1 when run fails, 0 after a clean shutdown. run's
// context is done on SIGINT or SIGTERM.
func Start(opts logging.Options, cfgErr error, run func(context.Context, *slog.Logger) error) int {
	logger := logging.New(os.Stdout, opts)
	if cfgErr != nil {
		logger.Error("invalid configuration, refusing to start", logging.KeyError, cfgErr.Error())
		return 2
	}
	ctx, stop := InterruptContext()
	defer stop()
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
