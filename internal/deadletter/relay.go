package deadletter

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/deadletter/deadletterdb"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry"
)

const (
	pollInterval = 500 * time.Millisecond
	batchSize    = 100
)

// OpenPublisher returns a publisher to a topic; it fails when the topic does not exist.
type OpenPublisher func(ctx context.Context, topic string) (*pubsub.Publisher, error)

// publishers holds one publisher per topic, opened on first use.
type publishers struct {
	open OpenPublisher
	by   map[string]*pubsub.Publisher
}

func (pubs *publishers) get(ctx context.Context, topic string) (*pubsub.Publisher, error) {
	if pub, ok := pubs.by[topic]; ok {
		return pub, nil
	}
	pub, err := pubs.open(ctx, topic)
	if err != nil {
		return nil, err
	}
	pubs.by[topic] = pub
	return pub, nil
}

func (pubs *publishers) stop() {
	for _, pub := range pubs.by {
		pub.Stop()
	}
}

// Relay publishes each outbox row to the topic stored in it, the topic the
// dead letter came from, every 500 ms until ctx is done. It opens a publisher
// for a topic on first use and stops them all on return. At each poll it
// records the outbox and dead-letter gauges first, when telemetry is on.
func Relay(ctx context.Context, pool *pgxpool.Pool, open OpenPublisher, logger *slog.Logger) {
	gauges := newGauges()
	pubs := &publishers{open: open, by: map[string]*pubsub.Publisher{}}
	defer pubs.stop()
	tick := time.NewTicker(pollInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if err := gauges.measure(ctx, pool); err != nil && ctx.Err() == nil {
			logger.WarnContext(ctx, "gauges not read", logging.KeyError, err.Error())
		}
		if err := relayBatch(ctx, pool, pubs, logger); err != nil && ctx.Err() == nil {
			logger.ErrorContext(ctx, "relay failed; retrying at the next poll", logging.KeyError, err.Error())
		}
	}
}

// relayBatch publishes up to batchSize rows and deletes those Pub/Sub
// accepted. At the first failure it defers that row, so later rows go first
// from the next poll on, and stops. A row's first failure and its eventual
// publish are logged, as they happen; the failures between are not.
func relayBatch(ctx context.Context, pool *pgxpool.Pool, pubs *publishers, logger *slog.Logger) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	queries := deadletterdb.New(tx)
	rows, err := queries.LockOutboxBatch(ctx, batchSize)
	if err != nil {
		return fmt.Errorf("lock outbox: %w", err)
	}
	for _, row := range rows {
		attrs := replayAttributes(row)
		spanCtx, span := telemetry.StartPublish(ctx, row.Topic, attrs[events.AttrEventID], attrs[events.AttrTraceparent])
		pub, err := pubs.get(spanCtx, row.Topic)
		if err == nil {
			_, err = pub.Publish(spanCtx, row.Payload, attrs)
		}
		telemetry.End(span, "", err)
		if err != nil {
			if err := queries.DeferOutbox(ctx, row.ID); err != nil {
				return fmt.Errorf("defer outbox row: %w", err)
			}
			if row.Attempts == 0 {
				logger.ErrorContext(ctx, "replay failed; the row is retried with backoff while later rows go on",
					"replay_id", row.ID.String(), "topic", row.Topic, logging.KeyError, err.Error())
			}
			break
		}
		if err := queries.DeleteOutbox(ctx, row.ID); err != nil {
			return fmt.Errorf("delete outbox row: %w", err)
		}
		if row.Attempts > 0 {
			logger.InfoContext(ctx, "replay published after failed attempts", "replay_id", row.ID.String(), "topic", row.Topic, "failed_attempts", row.Attempts)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// replayAttributes are the original event id, type and traceparent, each
// only when the dead letter had it, so a replay is the message as first published.
func replayAttributes(row deadletterdb.LockOutboxBatchRow) map[string]string {
	attrs := map[string]string{}
	if row.EventID != nil {
		attrs[events.AttrEventID] = *row.EventID
	}
	if row.Type != nil {
		attrs[events.AttrType] = *row.Type
	}
	if row.Traceparent != nil {
		attrs[events.AttrTraceparent] = *row.Traceparent
	}
	return attrs
}

// gauges are the replays waiting in the outbox and the dead letters waiting for an operator.
type gauges struct {
	box  *telemetry.Outbox
	dead *telemetry.DeadLetters
}

func newGauges() gauges {
	return gauges{box: telemetry.NewOutbox(), dead: telemetry.NewDeadLetters()}
}

// measure records both readings.
func (gau gauges) measure(ctx context.Context, pool *pgxpool.Pool) error {
	if !gau.box.Enabled(ctx) {
		return nil
	}
	queries := deadletterdb.New(pool)
	outbox, err := queries.OutboxBacklog(ctx)
	if err != nil {
		return fmt.Errorf("read outbox backlog: %w", err)
	}
	gau.box.Record(ctx, outbox.Rows, seconds(outbox.OldestSeconds))
	dead, err := queries.DeadBacklog(ctx)
	if err != nil {
		return fmt.Errorf("read dead letters: %w", err)
	}
	gau.dead.Record(ctx, dead.Rows, seconds(dead.OldestSeconds))
	return nil
}

func seconds(secs float64) time.Duration { return time.Duration(secs * float64(time.Second)) }
