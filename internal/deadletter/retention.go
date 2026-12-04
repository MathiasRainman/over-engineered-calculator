package deadletter

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MathiasRainman/over-engineered-calculator/internal/deadletter/deadletterdb"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
)

// RetentionInterval is how often Retain deletes expired dead letters.
const RetentionInterval = time.Hour

// Retain deletes the dead letters past retention (ADR 0011: 30 days after a
// replay, 90 days after arrival when never replayed) at once and then every
// interval until ctx is done.
func Retain(ctx context.Context, pool *pgxpool.Pool, interval time.Duration, logger *slog.Logger) {
	queries := deadletterdb.New(pool)
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		count, err := queries.DeleteExpired(ctx)
		switch {
		case err != nil && ctx.Err() == nil:
			logger.ErrorContext(ctx, "retention failed; retrying at the next run", logging.KeyError, err.Error())
		case err == nil && count > 0:
			logger.InfoContext(ctx, "dead letters deleted after retention", "deleted", count)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
