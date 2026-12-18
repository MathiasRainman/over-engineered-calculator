// Command gateway serves the public API and the web pages by calling calculate, history and game,
// and config for the settings page and deadletter for the dead-letters page and removing a user's data.
package main

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/api/calculateapi"
	"github.com/MathiasRainman/over-engineered-calculator/api/configapi"
	"github.com/MathiasRainman/over-engineered-calculator/api/deadletterapi"
	"github.com/MathiasRainman/over-engineered-calculator/api/gameapi"
	"github.com/MathiasRainman/over-engineered-calculator/api/historyapi"
	"github.com/MathiasRainman/over-engineered-calculator/internal/gateway"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/healthprobe"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/httpserver"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/postgres"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/process"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/settings"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry"
	"github.com/MathiasRainman/over-engineered-calculator/internal/web"
)

const (
	serviceName     = "gateway"
	maxBodyBytes    = 64 << 10
	shutdownTimeout = 10 * time.Second
	// clientTimeout is below the 10 s request deadline, so a slow service still gets a 503 problem written.
	clientTimeout = 5 * time.Second
	// connectTimeout bounds the database at startup.
	connectTimeout = 60 * time.Second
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

// run serves until ctx is done; ready, when not nil, receives the listen address.
func run(ctx context.Context, cfg config, logger *slog.Logger, ready func(net.Addr)) error {
	// The issuer gets its own, longer wait (ADR 0007).
	provider, err := auth.Provider(ctx, cfg.Auth)
	if err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	pool, err := postgres.Open(cctx, cfg.DatabaseURL, logger, time.Second)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := postgres.Migrate(cctx, pool, web.Migrations(), web.Schema, logger); err != nil {
		return err
	}
	sessions, err := web.NewSessions(pool, provider, cfg.Session, logger)
	if err != nil {
		return err
	}
	sweepCtx, stopSweep := context.WithCancel(ctx)
	swept := make(chan struct{})
	go func() {
		defer close(swept)
		sessions.Sweep(sweepCtx, web.SweepInterval)
	}()
	defer func() {
		stopSweep()
		<-swept
	}()
	ps, err := pubsub.Open(ctx, cfg.PubSubProjectID)
	if err != nil {
		return err
	}
	defer func() { _ = ps.Close() }()
	runtime, err := settings.Start(ctx, settings.Options{URL: cfg.ConfigURL, Service: serviceName, Level: cfg.level, StartTimeout: cfg.settingsStart}, ps, logger)
	if err != nil {
		return err
	}
	defer runtime.Background(ctx)()

	hc := &http.Client{Timeout: clientTimeout, Transport: telemetry.Transport(nil)}
	calc, err := calculateapi.NewClientWithResponses(cfg.CalculateURL, calculateapi.WithHTTPClient(hc),
		calculateapi.WithRequestEditorFn(forwardRequestID), calculateapi.WithRequestEditorFn(auth.Forward))
	if err != nil {
		return err
	}
	hist, err := historyapi.NewClientWithResponses(cfg.HistoryURL, historyapi.WithHTTPClient(hc),
		historyapi.WithRequestEditorFn(forwardRequestID), historyapi.WithRequestEditorFn(auth.Forward))
	if err != nil {
		return err
	}
	game, err := gameapi.NewClientWithResponses(cfg.GameURL, gameapi.WithHTTPClient(hc),
		gameapi.WithRequestEditorFn(forwardRequestID), gameapi.WithRequestEditorFn(auth.Forward))
	if err != nil {
		return err
	}

	// The settings page reaches config over its contract with the user's token (ADR 0010).
	cfgClient, err := configapi.NewClientWithResponses(cfg.ConfigURL, configapi.WithHTTPClient(hc),
		configapi.WithRequestEditorFn(forwardRequestID), configapi.WithRequestEditorFn(auth.Forward))
	if err != nil {
		return err
	}
	// The dead-letters page reaches deadletter the same way; deadletter checks the role (ADR 0011).
	dlClient, err := deadletterapi.NewClientWithResponses(cfg.DeadletterURL, deadletterapi.WithHTTPClient(hc),
		deadletterapi.WithRequestEditorFn(forwardRequestID), deadletterapi.WithRequestEditorFn(auth.Forward))
	if err != nil {
		return err
	}

	mux := http.NewServeMux()
	// Removing a user's data fans out with their token and ends their sessions.
	gate := gateway.New(calc, hist, game, pool, logger).WithRemoval(dlClient, sessions)
	api.Register(mux, gate, logger)
	web.NewHandler(calc, hist, game, sessions, logger).WithSettings(cfgClient).WithDeadLetters(dlClient).WithRemover(gate).WithRuntime(runtime).Register(mux)
	mux.Handle("/", httpserver.Fallback(mux))
	route := func(req *http.Request) string {
		_, pattern := mux.Handler(req)
		return pattern
	}
	handler := httpserver.Chain(mux,
		telemetry.Middleware(route),
		httpserver.RequestID(),
		httpserver.AccessLog(logger, route),
		httpserver.Recover(logger),
		httpserver.Deadline(),
		httpserver.LimitBody(maxBodyBytes),
		auth.NewVerifier(provider, cfg.Auth.Audience).Middleware,
	)
	srv := httpserver.New(cfg.Addr, handler, logger)
	if cfg.listener != nil {
		return httpserver.Serve(ctx, srv, cfg.listener, logger, shutdownTimeout, ready)
	}
	return httpserver.Run(ctx, srv, logger, shutdownTimeout, ready)
}

func forwardRequestID(ctx context.Context, req *http.Request) error {
	req.Header.Set(httpserver.RequestIDHeader, logging.RequestID(ctx))
	return nil
}
