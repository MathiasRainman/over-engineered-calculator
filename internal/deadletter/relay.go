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
)

const (
	pollInterval = 500 * time.Millisecond
	batchSize    = 100
)

// Relay publishes the outbox to pub, the topic the dead letters came from,
// every 500 ms until ctx is done.
func Relay(ctx context.Context, pool *pgxpool.Pool, pub *pubsub.Publisher, logger *slog.Logger) {
	t := time.NewTicker(pollInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if err := relayBatch(ctx, pool, pub); err != nil && ctx.Err() == nil {
			logger.ErrorContext(ctx, "relay failed; retrying at the next poll", logging.KeyError, err.Error())
		}
	}
}

// relayBatch publishes up to batchSize rows and deletes those Pub/Sub accepted, stopping at the first failure.
func relayBatch(ctx context.Context, pool *pgxpool.Pool, pub *pubsub.Publisher) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := deadletterdb.New(tx)
	rows, err := q.LockOutboxBatch(ctx, batchSize)
	if err != nil {
		return fmt.Errorf("lock outbox: %w", err)
	}
	var pubErr error
	for _, row := range rows {
		if _, err := pub.Publish(ctx, row.Payload, replayAttributes(row)); err != nil {
			pubErr = fmt.Errorf("publish replay %s: %w", row.ID, err)
			break
		}
		if err := q.DeleteOutbox(ctx, row.ID); err != nil {
			return fmt.Errorf("delete outbox row: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return pubErr
}

// replayAttributes are the original event id and type, each only when the
// dead letter had it, so a replay is the message as first published.
func replayAttributes(row deadletterdb.LockOutboxBatchRow) map[string]string {
	attrs := map[string]string{}
	if row.EventID != nil {
		attrs[events.AttrEventID] = *row.EventID
	}
	if row.Type != nil {
		attrs[events.AttrType] = *row.Type
	}
	return attrs
}
