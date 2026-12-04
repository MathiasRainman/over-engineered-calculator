package calculate

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/calculate/calculatedb"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub"
)

const (
	pollInterval = 500 * time.Millisecond
	batchSize    = 100
)

// Relay publishes the outbox to pub every 500 ms until ctx is done.
func Relay(ctx context.Context, pool *pgxpool.Pool, pub *pubsub.Publisher, logger *slog.Logger) {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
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
	queries := calculatedb.New(tx)
	rows, err := queries.LockOutboxBatch(ctx, batchSize)
	if err != nil {
		return fmt.Errorf("lock outbox: %w", err)
	}
	var pubErr error
	for _, row := range rows {
		if _, err := pub.Publish(ctx, row.Payload, events.Attributes(row.ID, row.Type)); err != nil {
			pubErr = fmt.Errorf("publish event %s: %w", row.ID, err)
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
