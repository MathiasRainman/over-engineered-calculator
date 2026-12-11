// Command game keeps the score of the idle game and consumes the calculation
// events (ADR 0008).
package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/api/gameapi"
	"github.com/MathiasRainman/over-engineered-calculator/internal/game"
	"github.com/MathiasRainman/over-engineered-calculator/internal/game/magwasm"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/healthprobe"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/httpserver"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/postgres"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/process"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/settings"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry"
)

const (
	serviceName     = "game"
	maxBodyBytes    = 64 << 10
	shutdownTimeout = 10 * time.Second
	connectTimeout  = 60 * time.Second
)

func main() {
	if healthprobe.Requested(os.Args) {
		if healthprobe.Run(os.LookupEnv, os.Stderr) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	cfg, err := loadConfig(os.LookupEnv)
	cfg.level = new(slog.LevelVar)
	cfg.level.Set(cfg.LogLevel)
	opts := logging.Options{Level: cfg.level, Service: serviceName, Version: process.Version(buildVersion), Environment: cfg.Environment, TraceProject: cfg.LogTraceProject}
	os.Exit(process.Start(opts, cfg.Telemetry, err, func(ctx context.Context, logger *slog.Logger) error {
		return run(ctx, cfg, logger, nil)
	}))
}

// run serves and consumes until ctx is done. ready, when not nil, receives the listen address.
func run(ctx context.Context, cfg config, logger *slog.Logger, ready func(net.Addr)) error {
	// The issuer gets its own, longer wait (ADR 0007).
	provider, err := auth.Provider(ctx, cfg.Auth)
	if err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	verifier := auth.NewVerifier(provider, cfg.Auth.Audience)
	pool, err := postgres.Open(cctx, cfg.DatabaseURL, logger, time.Second)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := postgres.Migrate(cctx, pool, game.Migrations(), game.Schema, logger); err != nil {
		return err
	}
	ps, err := pubsub.Open(ctx, cfg.PubSubProjectID)
	if err != nil {
		return err
	}
	defer func() { _ = ps.Close() }()
	sub, err := ps.Subscriber(cctx, events.GameSubscription)
	if err != nil {
		return err
	}
	runtime, err := settings.Start(ctx, settings.Options{URL: cfg.ConfigURL, Service: serviceName, Level: cfg.level, StartTimeout: cfg.settingsStart}, ps, logger)
	if err != nil {
		return err
	}
	defer runtime.Background(ctx)()

	mag, err := magwasm.New(cctx)
	if err != nil {
		return err
	}
	defer func() { _ = mag.Close(context.WithoutCancel(ctx)) }()
	svc := game.New(pool, mag, runtime, logger)
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	pruned := make(chan struct{})
	go func() {
		defer close(pruned)
		svc.Prune(ctx, game.PruneInterval)
	}()
	consumed := make(chan error, 1)
	go func() {
		consumed <- svc.Consume(ctx, sub)
		stop() // a consumer that fails stops the server too
	}()
	err = httpserver.Run(ctx, httpserver.New(cfg.Addr, newHandler(svc, verifier, logger), logger), logger, shutdownTimeout, ready)
	stop()
	<-pruned
	return errors.Join(err, <-consumed)
}

func newHandler(svc *game.Service, verifier *auth.Verifier, logger *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	gameapi.Register(mux, svc, logger)
	mux.Handle("/", httpserver.Fallback(mux))
	route := func(req *http.Request) string {
		_, pattern := mux.Handler(req)
		return pattern
	}
	return httpserver.Chain(mux,
		telemetry.Middleware(route),
		httpserver.RequestID(),
		httpserver.AccessLog(logger, route),
		httpserver.Recover(logger),
		httpserver.Deadline(),
		httpserver.LimitBody(maxBodyBytes),
		verifier.Middleware,
	)
}
