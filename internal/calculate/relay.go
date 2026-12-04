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
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry"
)

const (
	pollInterval = 500 * time.Millisecond
	batchSize    = 100
)

// Relay publishes the outbox to pub every 500 ms until ctx is done. At each
// poll it records the outbox gauges first, when telemetry is on.
func Relay(ctx context.Context, pool *pgxpool.Pool, pub *pubsub.Publisher, logger *slog.Logger) {
	box := telemetry.NewOutbox()
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if err := measure(ctx, pool, box); err != nil && ctx.Err() == nil {
			logger.WarnContext(ctx, "outbox gauges not read", logging.KeyError, err.Error())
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
		spanCtx, span := telemetry.StartPublish(ctx, pub.Topic(), row.ID.String(), row.Traceparent)
		attrs := events.WithTraceparent(events.Attributes(row.ID, row.Type), row.Traceparent)
		_, err := pub.Publish(spanCtx, row.Payload, attrs)
		telemetry.End(span, "", err)
		if err != nil {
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

// measure records the outbox's size and the age of its oldest row.
func measure(ctx context.Context, pool *pgxpool.Pool, box *telemetry.Outbox) error {
	if !box.Enabled(ctx) {
		return nil
	}
	backlog, err := calculatedb.New(pool).OutboxBacklog(ctx)
	if err != nil {
		return fmt.Errorf("read outbox backlog: %w", err)
	}
	box.Record(ctx, backlog.Rows, time.Duration(backlog.OldestSeconds*float64(time.Second)))
	return nil
}
