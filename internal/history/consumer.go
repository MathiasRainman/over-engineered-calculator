package history

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/history/historydb"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry"
)

// messageTimeout bounds one message, also after shutdown has begun.
const messageTimeout = 5 * time.Second

// ProcessedRetention is how long an event id is kept after its last delivery
// (ADR 0003): longer than a dead letter can wait for its replay.
const ProcessedRetention = 120 * 24 * time.Hour

// PruneInterval is how often Prune deletes old event ids.
const PruneInterval = time.Hour

// Message outcomes, as logged.
const (
	outcomeRecorded  = "recorded"
	outcomeDuplicate = "duplicate"
	outcomeCleared   = "cleared"
	outcomeRejected  = "rejected"
	outcomeFailed    = "failed"
)

// Consume records the events from sub until ctx is done, then waits for the
// message in flight.
func (svc *Service) Consume(ctx context.Context, sub *pubsub.Subscriber) error {
	svc.subscribed.Store(true)
	defer svc.subscribed.Store(false)
	consumed := telemetry.NewConsumed(events.HistorySubscription)
	return sub.Receive(ctx, func(ctx context.Context, msg *pubsub.Message) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), messageTimeout)
		defer cancel()
		ctx, span := telemetry.StartConsumer(ctx, events.HistorySubscription, msg.Attributes)
		outcome, err := svc.record(ctx, msg.Attributes, msg.Data)
		consumed.Record(ctx, outcome, deliveryAttempt(msg))
		attrs := []slog.Attr{
			slog.String(events.AttrEventID, msg.Attributes[events.AttrEventID]),
			slog.String(events.AttrType, msg.Attributes[events.AttrType]),
			slog.String("outcome", outcome),
			// 0 when the subscription has no dead-letter policy, so Pub/Sub does not count.
			slog.Int("delivery_attempt", deliveryAttempt(msg)),
		}
		if err != nil {
			svc.logger.LogAttrs(ctx, slog.LevelError, "message consumed", append(attrs, slog.String(logging.KeyError, err.Error()))...)
		} else {
			svc.logger.LogAttrs(ctx, slog.LevelInfo, "message consumed", attrs...)
		}
		telemetry.End(span, outcome, err)
		// A rejected message is nacked too (ADR 0011): after the fifth
		// delivery Pub/Sub forwards it to the dead-letter topic.
		if outcome == outcomeFailed || outcome == outcomeRejected {
			msg.Nack()
			return
		}
		msg.Ack()
	})
}

// deliveryAttempt is Pub/Sub's count of deliveries of msg, or 0 when it has none.
func deliveryAttempt(msg *pubsub.Message) int {
	if msg.DeliveryAttempt == nil {
		return 0
	}
	return *msg.DeliveryAttempt
}

// record stores the event and its id in one transaction; a known id writes
// nothing, and neither does a calculation made before its user last cleared.
func (svc *Service) record(ctx context.Context, attrs map[string]string, data []byte) (string, error) {
	eventID, ev, err := events.Decode(attrs, data)
	if err != nil {
		return outcomeRejected, err
	}
	event, ok := ev.(events.CalculationPerformed)
	if !ok {
		return outcomeRejected, events.ErrUnknownType
	}
	var steps []byte // NULL when there are none
	if len(event.Steps) > 0 {
		if steps, err = json.Marshal(event.Steps); err != nil {
			return outcomeRejected, fmt.Errorf("encode steps: %w", err)
		}
	}
	outcome := outcomeRecorded
	err = pgx.BeginFunc(ctx, svc.pool, func(tx pgx.Tx) error {
		queries := svc.queries.WithTx(tx)
		count, err := queries.InsertProcessedEvent(ctx, eventID)
		if err != nil {
			return err
		}
		if count == 0 {
			outcome = outcomeDuplicate
			return queries.TouchProcessedEvent(ctx, eventID)
		}
		if err := queries.EnsureClears(ctx, event.UserID); err != nil {
			return err
		}
		cleared, err := queries.ClearedSince(ctx, historydb.ClearedSinceParams{UserID: event.UserID, CreatedAt: event.CreatedAt})
		if err != nil {
			return err
		}
		if cleared {
			outcome = outcomeCleared
			return nil
		}
		return queries.InsertEntry(ctx, historydb.InsertEntryParams{
			ID:         event.ID,
			UserID:     event.UserID,
			Expression: event.Expression,
			Canonical:  event.Canonical,
			Result:     event.Result,
			Exact:      event.Exact,
			AngleUnit:  event.AngleUnit,
			Precision:  event.Precision,
			CreatedAt:  event.CreatedAt,
			Steps:      steps,
		})
	})
	if err != nil {
		return outcomeFailed, fmt.Errorf("record event: %w", err)
	}
	return outcome, nil
}

// Prune deletes the event ids older than ProcessedRetention at once and then
// every interval until ctx is done.
func (svc *Service) Prune(ctx context.Context, interval time.Duration) {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		count, err := svc.queries.DeleteProcessedEventsBefore(ctx, time.Now().Add(-ProcessedRetention))
		switch {
		case err != nil && ctx.Err() == nil:
			svc.logger.ErrorContext(ctx, "pruning processed events failed; retrying at the next run", logging.KeyError, err.Error())
		case err == nil && count > 0:
			svc.logger.InfoContext(ctx, "processed events pruned", "deleted", count)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
