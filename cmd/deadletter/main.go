// Command deadletter stores the messages Pub/Sub dead-letters, lists them to
// an operator and replays one to the topic it came from (ADR 0011).
package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/MathiasRainman/over-engineered-calculator/api/deadletterapi"
	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/deadletter"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/healthprobe"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/httpserver"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/postgres"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/process"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/settings"
)

const (
	serviceName     = "deadletter"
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
	opts := logging.Options{Level: cfg.level, Service: serviceName, Version: process.Version(buildVersion), Environment: cfg.Environment}
	os.Exit(process.Start(opts, err, func(ctx context.Context, logger *slog.Logger) error {
		return run(ctx, cfg, logger, nil)
	}))
}

// run serves, consumes, relays and deletes expired rows until ctx is done,
// then drains HTTP and the consumers before it stops the relay; ready, when
// not nil, receives the listen address.
func run(ctx context.Context, cfg config, logger *slog.Logger, ready func(net.Addr)) error {
	cctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	provider, err := auth.Provider(cctx, cfg.Auth)
	if err != nil {
		return err
	}
	verifier := auth.NewVerifier(provider, cfg.Auth.Audience)
	pool, err := postgres.Open(cctx, cfg.DatabaseURL, logger, time.Second)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := postgres.Migrate(cctx, pool, deadletter.Migrations(), deadletter.Schema, logger); err != nil {
		return err
	}
	// The client outlives ctx: the relay publishes until HTTP has drained.
	ps, err := pubsub.Open(context.WithoutCancel(ctx), cfg.PubSubProjectID)
	if err != nil {
		return err
	}
	defer func() { _ = ps.Close() }()
	var subs []deadletter.Subscription
	for _, s := range []struct{ source, sub string }{
		{events.HistorySubscription, events.HistoryDeadLetterSubscription},
		{events.GameSubscription, events.GameDeadLetterSubscription},
	} {
		sub, err := ps.Subscriber(cctx, s.sub)
		if err != nil {
			return err
		}
		subs = append(subs, deadletter.Subscription{Source: s.source, Subscriber: sub})
	}
	// A replay goes back to the topic the dead letters came from.
	pub, err := ps.Publisher(cctx, events.Topic)
	if err != nil {
		return err
	}
	defer pub.Stop()
	runtime, err := settings.Start(ctx, settings.Options{URL: cfg.ConfigURL, Service: serviceName, Level: cfg.level, StartTimeout: cfg.settingsStart}, ps, logger)
	if err != nil {
		return err
	}
	defer runtime.Background(ctx)()

	relayCtx, stopRelay := context.WithCancel(context.WithoutCancel(ctx))
	relayDone := make(chan struct{})
	go func() {
		defer close(relayDone)
		deadletter.Relay(relayCtx, pool, pub, logger)
	}()
	defer func() {
		stopRelay()
		<-relayDone
	}()

	svc := deadletter.New(pool, logger)
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	retained := make(chan struct{})
	go func() {
		defer close(retained)
		deadletter.Retain(ctx, pool, deadletter.RetentionInterval, logger)
	}()
	consumed := make(chan error, 1)
	go func() {
		consumed <- svc.Consume(ctx, subs)
		stop() // a consumer that fails stops the server too
	}()
	err = httpserver.Run(ctx, httpserver.New(cfg.Addr, newHandler(svc, verifier, logger), logger), logger, shutdownTimeout, ready)
	stop()
	<-retained
	return errors.Join(err, <-consumed)
}

func newHandler(svc *deadletter.Service, verifier *auth.Verifier, logger *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	deadletterapi.Register(mux, svc, logger)
	mux.Handle("/", httpserver.Fallback(mux))
	return httpserver.Chain(mux,
		httpserver.RequestID(),
		httpserver.AccessLog(logger, func(r *http.Request) string {
			_, pattern := mux.Handler(r)
			return pattern
		}),
		httpserver.Recover(logger),
		httpserver.Deadline(),
		httpserver.LimitBody(maxBodyBytes),
		verifier.Middleware,
	)
}
