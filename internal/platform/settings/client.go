package settings

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MathiasRainman/over-engineered-calculator/api/configapi"
	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub"
)

// The timings of ADR 0010.
const (
	// DefaultStartTimeout is how long Start retries the config service.
	DefaultStartTimeout = 30 * time.Second
	// DefaultRefetchEvery covers a lost message or an expired subscription.
	DefaultRefetchEvery = 5 * time.Minute
	// SubscriptionExpiry lets Pub/Sub delete the subscription of a replica
	// that died without deleting it.
	SubscriptionExpiry = 24 * time.Hour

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
	opts    Options
	api     *configapi.ClientWithResponses
	ps      *pubsub.Client
	sub     *pubsub.Subscriber
	subName string
	logger  *slog.Logger

	cur      atomic.Pointer[Snapshot]
	mu       sync.Mutex // serialises apply
	rejected int64      // the last version refused, so it is logged once
}

// noVersion is the rejected version before any was refused; versions start at 0.
const noVersion = -1

// Start creates the replica's own subscription to the config-changed topic,
// then fetches the snapshot from the config service, retrying; StartTimeout
// bounds both, so pass a context without a shorter deadline. It fails when
// the topic is missing, when the config service does not answer in time,
// when ctx ends first, or when the snapshot holds a wrong value; a failed
// start deletes the subscription again, even when ctx is already done. Call
// Run next.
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
	api, err := configapi.NewClientWithResponses(opts.URL, configapi.WithHTTPClient(&http.Client{Timeout: requestTimeout}))
	if err != nil {
		return nil, fmt.Errorf("config client: %w", err)
	}
	c := &Client{opts: opts, api: api, ps: ps, logger: logger, subName: SubscriptionName(opts.Service), rejected: noVersion}
	startCtx, cancel := context.WithTimeout(ctx, opts.StartTimeout)
	defer cancel()
	if c.sub, err = ps.CreateSubscription(startCtx, events.ConfigTopic, c.subName, SubscriptionExpiry); err != nil {
		return nil, err
	}
	snap, err := c.fetchAtStart(ctx, startCtx)
	if err != nil {
		// ctx may be cancelled (SIGTERM) or startCtx expired; the delete
		// gets its own time.
		c.deleteSubscription(context.WithoutCancel(ctx))
		return nil, err
	}
	c.apply(ctx, snap, sourceStart)
	return c, nil
}

// SubscriptionName is a new name per replica: the topic, the service and a
// random part.
func SubscriptionName(service string) string {
	return events.ConfigTopic + "-" + service + "-" + strings.ToLower(rand.Text()[:12])
}

// Snapshot returns the current snapshot.
func (c *Client) Snapshot() *Snapshot { return c.cur.Load() }

// fetchAtStart asks until it gets an answer or ctx, bounded by StartTimeout,
// is done; parent is the caller's context, to tell the two apart.
func (c *Client) fetchAtStart(parent, ctx context.Context) (*Snapshot, error) {
	for {
		snap, err := c.fetch(ctx)
		var invalid *invalidError
		switch {
		case err == nil:
			return snap, nil
		case errors.As(err, &invalid):
			return nil, fmt.Errorf("invalid runtime settings, refusing to start: %w", err)
		}
		c.logger.WarnContext(ctx, "config service not reachable yet", logging.KeyError, err.Error())
		select {
		case <-ctx.Done():
			if parent.Err() != nil {
				return nil, fmt.Errorf("start stopped before runtime settings arrived: %w", err)
			}
			return nil, fmt.Errorf("no runtime settings from the config service within %s: %w", c.opts.StartTimeout, err)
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

func (e *invalidError) Error() string { return e.err.Error() }
func (e *invalidError) Unwrap() error { return e.err }

func (c *Client) fetch(ctx context.Context) (*Snapshot, error) {
	resp, err := c.api.GetSettingsWithResponse(ctx)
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
// schema was restored) is applied too, with a warning.
func (c *Client) apply(ctx context.Context, snap *Snapshot, source string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cur := c.cur.Load(); cur != nil && snap.Version() <= cur.Version() {
		if source != sourceRefetch || snap.Version() == cur.Version() {
			return
		}
		c.logger.WarnContext(ctx, "config service holds an older settings version than this replica; applying it",
			"settings_version", snap.Version(), "held_settings_version", cur.Version())
	}
	c.cur.Store(snap)
	if c.opts.Level != nil {
		c.opts.Level.Set(snap.Level())
	}
	c.logger.InfoContext(ctx, "settings applied", "settings_version", snap.Version(), "source", source)
}

// The sources of a snapshot, as logged.
const (
	sourceStart   = "start"
	sourceRefetch = "refetch"
	sourceEvent   = "event"
)

// reject logs a refused version once and keeps the current snapshot.
func (c *Client) reject(ctx context.Context, version int64, source string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if version == c.rejected {
		return
	}
	c.rejected = version
	c.logger.ErrorContext(ctx, "settings rejected; keeping the last good snapshot",
		"settings_version", version, "source", source, "kept_settings_version", c.cur.Load().Version(), logging.KeyError, err.Error())
}

// Run applies events from the subscription and refetches every RefetchEvery
// until ctx is done, then deletes the subscription. It never fails: when the
// config service or Pub/Sub is away the last good snapshot stays.
func (c *Client) Run(ctx context.Context) {
	defer c.deleteSubscription(context.WithoutCancel(ctx))
	received := make(chan error, 1)
	go func() { received <- c.sub.Receive(ctx, c.handle) }()
	t := time.NewTicker(c.opts.RefetchEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			if received != nil {
				if err := <-received; err != nil {
					c.logger.WarnContext(context.WithoutCancel(ctx), "config events ended with an error", logging.KeyError, err.Error())
				}
			}
			return
		case err := <-received:
			received = nil
			if err != nil && ctx.Err() == nil {
				c.logger.ErrorContext(ctx, "config events stopped; only refetching from now on", logging.KeyError, err.Error())
			}
		case <-t.C:
			c.refetch(ctx)
		}
	}
}

// Background runs Run until stop is called; stop waits until the
// subscription is deleted. Call stop before closing the Pub/Sub client.
func (c *Client) Background(ctx context.Context) (stop func()) {
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Run(ctx)
	}()
	return func() {
		cancel()
		<-done
	}
}

func (c *Client) refetch(ctx context.Context) {
	snap, err := c.fetch(ctx)
	var invalid *invalidError
	switch {
	case errors.As(err, &invalid):
		c.reject(ctx, invalid.version, sourceRefetch, err)
	case err != nil:
		// Expected while config is down; the snapshot stays.
		c.logger.WarnContext(ctx, "settings refetch failed; keeping the current snapshot", logging.KeyError, err.Error())
	default:
		c.apply(ctx, snap, sourceRefetch)
	}
}

// handle applies one ConfigChanged. Every message is acked: one that cannot
// be used now never can.
func (c *Client) handle(ctx context.Context, m *pubsub.Message) {
	defer m.Ack()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), messageTimeout)
	defer cancel()
	_, ev, err := events.Decode(m.Attributes, m.Data)
	if err == nil {
		if _, ok := ev.(events.ConfigChanged); !ok {
			err = fmt.Errorf("%w: %s", events.ErrUnknownType, ev.EventType())
		}
	}
	if err != nil {
		// No version to dedupe on, and the message is acked: log each one.
		c.logger.ErrorContext(ctx, "config event malformed; keeping the current snapshot",
			"message_id", m.ID, "kept_settings_version", c.cur.Load().Version(), logging.KeyError, err.Error())
		return
	}
	cc := ev.(events.ConfigChanged)
	snap, err := NewSnapshot(cc.Version, cc.Settings)
	if err != nil {
		c.reject(ctx, cc.Version, sourceEvent, err)
		return
	}
	c.apply(ctx, snap, sourceEvent)
}

func (c *Client) deleteSubscription(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	if err := c.ps.DeleteSubscription(ctx, c.subName); err != nil {
		// Pub/Sub deletes it after its expiry; the emulator ignores expiry
		// and keeps it until it restarts.
		c.logger.WarnContext(ctx, "config subscription not deleted; Pub/Sub expires it after 24 h unused, the emulator keeps it until restarted",
			"subscription", c.subName, logging.KeyError, err.Error())
	}
}
