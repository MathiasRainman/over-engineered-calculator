package settings

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MathiasRainman/over-engineered-calculator/api/configapi"
	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry"
)

// The timings of ADR 0010.
const (
	// DefaultStartTimeout is how long Start retries the config service.
	DefaultStartTimeout = 30 * time.Second
	// DefaultRefetchEvery covers a lost message, and the replicas that did
	// not receive an event of a shared subscription.
	DefaultRefetchEvery = 5 * time.Minute

	retryEvery     = time.Second
	requestTimeout = 5 * time.Second
	messageTimeout = 5 * time.Second
)

// Options configure a Client.
type Options struct {
	// URL is the config service, CONFIG_URL.
	URL string
	// Service names the subscription; it is the service's name.
	Service string
	// Level, when not nil, is set to log_level on every snapshot applied.
	Level *slog.LevelVar
	// StartTimeout and RefetchEvery default to the ADR's timings when zero.
	StartTimeout time.Duration
	RefetchEvery time.Duration
}

// Client holds a service's current snapshot. Read it with Snapshot on each
// use; never keep a value across requests.
type Client struct {
	opts   Options
	api    *configapi.ClientWithResponses
	sub    *pubsub.Subscriber
	logger *slog.Logger
	gauge  *telemetry.SettingsVersion

	cur      atomic.Pointer[Snapshot]
	mu       sync.Mutex // serialises apply
	rejected int64      // the last version refused, so it is logged once
}

// noVersion is the rejected version before any was refused; versions start at 0.
const noVersion = -1

// Start opens the service's subscription to the config-changed topic, then
// fetches the snapshot from the config service, retrying; StartTimeout
// bounds both, so pass a context without a shorter deadline. The
// subscription is made by infrastructure, never here. Start fails when it is
// missing, when the config service does not answer in time, when ctx ends
// first, or when the snapshot holds a wrong value. Call Run next.
//
// The subscription comes first so that no change made during the fetch is
// missed; an event for a version already held is ignored.
func Start(ctx context.Context, opts Options, ps *pubsub.Client, logger *slog.Logger) (*Client, error) {
	if opts.StartTimeout == 0 {
		opts.StartTimeout = DefaultStartTimeout
	}
	if opts.RefetchEvery == 0 {
		opts.RefetchEvery = DefaultRefetchEvery
	}
	api, err := configapi.NewClientWithResponses(opts.URL, configapi.WithHTTPClient(&http.Client{Timeout: requestTimeout, Transport: telemetry.Transport(nil)}))
	if err != nil {
		return nil, fmt.Errorf("config client: %w", err)
	}
	client := &Client{opts: opts, api: api, logger: logger, gauge: telemetry.NewSettingsVersion(), rejected: noVersion}
	startCtx, cancel := context.WithTimeout(ctx, opts.StartTimeout)
	defer cancel()
	if client.sub, err = ps.Subscriber(startCtx, events.SettingsSubscription(opts.Service)); err != nil {
		return nil, err
	}
	snap, err := client.fetchAtStart(ctx, startCtx)
	if err != nil {
		return nil, err
	}
	client.apply(ctx, snap, sourceStart, nil)
	return client, nil
}

// Snapshot returns the current snapshot.
func (cli *Client) Snapshot() *Snapshot { return cli.cur.Load() }

// fetchAtStart asks until it gets an answer or ctx, bounded by StartTimeout,
// is done; parent is the caller's context, to tell the two apart.
func (cli *Client) fetchAtStart(parent, ctx context.Context) (*Snapshot, error) {
	for {
		snap, err := cli.fetch(ctx)
		var invalid *invalidError
		switch {
		case err == nil:
			return snap, nil
		case errors.As(err, &invalid):
			return nil, fmt.Errorf("invalid runtime settings, refusing to start: %w", err)
		}
		cli.logger.WarnContext(ctx, "config service not reachable yet", logging.KeyError, err.Error())
		select {
		case <-ctx.Done():
			if parent.Err() != nil {
				return nil, fmt.Errorf("start stopped before runtime settings arrived: %w", err)
			}
			return nil, fmt.Errorf("no runtime settings from the config service within %s: %w", cli.opts.StartTimeout, err)
		case <-time.After(retryEvery):
		}
	}
}

// invalidError is a snapshot the config service sent but the catalogue
// refuses; version is the version it was sent as.
type invalidError struct {
	version int64
	err     error
}

func (err *invalidError) Error() string { return err.err.Error() }
func (err *invalidError) Unwrap() error { return err.err }

func (cli *Client) fetch(ctx context.Context) (*Snapshot, error) {
	resp, err := cli.api.GetSettingsWithResponse(ctx)
	if err != nil {
		return nil, fmt.Errorf("get settings: %w", err)
	}
	if resp.JSON200 == nil {
		return nil, fmt.Errorf("get settings: %s", resp.Status())
	}
	snap, err := NewSnapshot(resp.JSON200.Version, resp.JSON200.Settings)
	if err != nil {
		return nil, &invalidError{version: resp.JSON200.Version, err: err}
	}
	return snap, nil
}

// apply makes snap current when it is newer than the current one. A refetch
// is from the source of truth, so one with a lower version (the config
// schema was restored) is applied too, with a warning, but only while asked,
// the snapshot held when the refetch asked, is still current: an answer
// never undoes a newer snapshot applied while it was on its way.
func (cli *Client) apply(ctx context.Context, snap *Snapshot, source string, asked *Snapshot) {
	cli.mu.Lock()
	defer cli.mu.Unlock()
	if cur := cli.cur.Load(); cur != nil && snap.Version() <= cur.Version() {
		if source != sourceRefetch || snap.Version() == cur.Version() || cur != asked {
			return
		}
		cli.logger.WarnContext(ctx, "config service holds an older settings version than this replica; applying it",
			"settings_version", snap.Version(), "held_settings_version", cur.Version())
	}
	cli.cur.Store(snap)
	cli.gauge.Record(ctx, snap.Version())
	if cli.opts.Level != nil {
		cli.opts.Level.Set(snap.Level())
	}
	cli.logger.InfoContext(ctx, "settings applied", "settings_version", snap.Version(), "source", source)
}

// The sources of a snapshot, as logged.
const (
	sourceStart   = "start"
	sourceRefetch = "refetch"
	sourceEvent   = "event"
)

// reject logs a refused version once and keeps the current snapshot.
func (cli *Client) reject(ctx context.Context, version int64, source string, err error) {
	cli.mu.Lock()
	defer cli.mu.Unlock()
	if version == cli.rejected {
		return
	}
	cli.rejected = version
	cli.logger.ErrorContext(ctx, "settings rejected; keeping the last good snapshot",
		"settings_version", version, "source", source, "kept_settings_version", cli.cur.Load().Version(), logging.KeyError, err.Error())
}

// Run applies events from the subscription and refetches every RefetchEvery
// until ctx is done. It never fails: when the
// config service or Pub/Sub is away the last good snapshot stays.
func (cli *Client) Run(ctx context.Context) {
	received := make(chan error, 1)
	go func() { received <- cli.sub.Receive(ctx, cli.handle) }()
	ticker := time.NewTicker(cli.opts.RefetchEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			if received != nil {
				if err := <-received; err != nil {
					cli.logger.WarnContext(context.WithoutCancel(ctx), "config events ended with an error", logging.KeyError, err.Error())
				}
			}
			return
		case err := <-received:
			received = nil
			if err != nil && ctx.Err() == nil {
				cli.logger.ErrorContext(ctx, "config events stopped; only refetching from now on", logging.KeyError, err.Error())
			}
		case <-ticker.C:
			cli.refetch(ctx)
		}
	}
}

// Background runs Run until stop is called; stop waits until it has ended.
// Call stop before closing the Pub/Sub client.
func (cli *Client) Background(ctx context.Context) (stop func()) {
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan struct{})
	go func() {
		defer close(done)
		cli.Run(ctx)
	}()
	return func() {
		cancel()
		<-done
	}
}

func (cli *Client) refetch(ctx context.Context) {
	asked := cli.cur.Load()
	snap, err := cli.fetch(ctx)
	var invalid *invalidError
	switch {
	case errors.As(err, &invalid):
		cli.reject(ctx, invalid.version, sourceRefetch, err)
	case err != nil:
		// Expected while config is down; the snapshot stays.
		cli.logger.WarnContext(ctx, "settings refetch failed; keeping the current snapshot", logging.KeyError, err.Error())
	default:
		cli.apply(ctx, snap, sourceRefetch, asked)
	}
}

// handle applies one ConfigChanged. Every message is acked: one that cannot
// be used now never can.
func (cli *Client) handle(ctx context.Context, msg *pubsub.Message) {
	defer msg.Ack()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), messageTimeout)
	defer cancel()
	ctx, span := telemetry.StartConsumer(ctx, events.SettingsSubscription(cli.opts.Service), msg.Attributes)
	defer span.End()
	_, ev, err := events.Decode(msg.Attributes, msg.Data)
	if err == nil {
		if _, ok := ev.(events.ConfigChanged); !ok {
			err = fmt.Errorf("%w: %s", events.ErrUnknownType, ev.EventType())
		}
	}
	if err != nil {
		// No version to dedupe on, and the message is acked: log each one.
		cli.logger.ErrorContext(ctx, "config event malformed; keeping the current snapshot",
			"message_id", msg.ID, "kept_settings_version", cli.cur.Load().Version(), logging.KeyError, err.Error())
		return
	}
	cc := ev.(events.ConfigChanged)
	snap, err := NewSnapshot(cc.Version, cc.Settings)
	if err != nil {
		cli.reject(ctx, cc.Version, sourceEvent, err)
		return
	}
	cli.apply(ctx, snap, sourceEvent, nil)
}
