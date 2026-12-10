// Command config is the config service: it owns the runtime settings and relays each change to Pub/Sub.
package main

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MathiasRainman/over-engineered-calculator/api/configapi"
	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	configsvc "github.com/MathiasRainman/over-engineered-calculator/internal/config"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/healthprobe"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/httpserver"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/postgres"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/process"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry"
)

const (
	serviceName     = "config"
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
	opts := logging.Options{Level: cfg.LogLevel, Service: serviceName, Version: process.Version(buildVersion), Environment: cfg.Environment, TraceProject: cfg.LogTraceProject}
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
	if err := postgres.Migrate(cctx, pool, configsvc.Migrations(), configsvc.Schema, logger); err != nil {
		return err
	}
	// The client outlives ctx: the relay publishes until HTTP has drained.
	client, err := pubsub.Open(context.WithoutCancel(ctx), cfg.PubSubProjectID)
	if err != nil {
		return err
	}
	defer func() { _ = client.Close() }()
	pub, err := client.Publisher(cctx, events.ConfigTopic)
	if err != nil {
		return err
	}
	defer pub.Stop()

	relayCtx, stopRelay := context.WithCancel(context.WithoutCancel(ctx))
	relayDone := make(chan struct{})
	go func() {
		defer close(relayDone)
		configsvc.Relay(relayCtx, pool, pub, logger)
	}()
	defer func() {
		stopRelay()
		<-relayDone
	}()

	srv := httpserver.New(cfg.Addr, newHandler(pool, verifier, logger), logger)
	return httpserver.Run(ctx, srv, logger, shutdownTimeout, ready)
}

func newHandler(pool *pgxpool.Pool, verifier *auth.Verifier, logger *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	configapi.Register(mux, configsvc.New(pool, logger), logger)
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
