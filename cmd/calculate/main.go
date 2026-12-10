// Command calculate is the calculate service: it evaluates expressions and relays their events to Pub/Sub.
package main

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MathiasRainman/over-engineered-calculator/api/calculateapi"
	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/calculate"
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
	serviceName     = "calculate"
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

// run serves until ctx is done, then drains HTTP before it stops the relay; ready, when not nil, receives the listen address.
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
	if err := postgres.Migrate(cctx, pool, calculate.Migrations(), calculate.Schema, logger); err != nil {
		return err
	}
	// The client outlives ctx: the relay publishes until HTTP has drained.
	client, err := pubsub.Open(context.WithoutCancel(ctx), cfg.PubSubProjectID)
	if err != nil {
		return err
	}
	defer func() { _ = client.Close() }()
	pub, err := client.Publisher(cctx, events.Topic)
	if err != nil {
		return err
	}
	defer pub.Stop()
	runtime, err := settings.Start(ctx, settings.Options{URL: cfg.ConfigURL, Service: serviceName, Level: cfg.level, StartTimeout: cfg.settingsStart}, client, logger)
	if err != nil {
		return err
	}
	defer runtime.Background(ctx)()

	relayCtx, stopRelay := context.WithCancel(context.WithoutCancel(ctx))
	relayDone := make(chan struct{})
	go func() {
		defer close(relayDone)
		calculate.Relay(relayCtx, pool, pub, logger)
	}()
	defer func() {
		stopRelay()
		<-relayDone
	}()

	srv := httpserver.New(cfg.Addr, newHandler(pool, runtime, verifier, logger), logger)
	return httpserver.Run(ctx, srv, logger, shutdownTimeout, ready)
}

func newHandler(pool *pgxpool.Pool, settings calculate.Settings, verifier *auth.Verifier, logger *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	calculateapi.Register(mux, calculate.NewHandler(pool, settings, logger), logger)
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
