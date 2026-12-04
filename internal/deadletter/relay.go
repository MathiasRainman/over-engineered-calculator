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
// for a topic on first use and stops them all on return.
func Relay(ctx context.Context, pool *pgxpool.Pool, open OpenPublisher, logger *slog.Logger) {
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
		if err := relayBatch(ctx, pool, pubs); err != nil && ctx.Err() == nil {
			logger.ErrorContext(ctx, "relay failed; retrying at the next poll", logging.KeyError, err.Error())
		}
	}
}

// relayBatch publishes up to batchSize rows and deletes those Pub/Sub accepted, stopping at the first failure.
func relayBatch(ctx context.Context, pool *pgxpool.Pool, pubs *publishers) error {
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
	var pubErr error
	for _, row := range rows {
		attrs := replayAttributes(row)
		spanCtx, span := telemetry.StartPublish(ctx, row.Topic, attrs[events.AttrEventID], attrs[events.AttrTraceparent])
		pub, err := pubs.get(spanCtx, row.Topic)
		if err == nil {
			_, err = pub.Publish(spanCtx, row.Payload, attrs)
		}
		telemetry.End(span, "", err)
		if err != nil {
			pubErr = fmt.Errorf("publish replay %s to %s: %w", row.ID, row.Topic, err)
			break
		}
		if err := queries.DeleteOutbox(ctx, row.ID); err != nil {
			return fmt.Errorf("delete outbox row: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return pubErr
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
