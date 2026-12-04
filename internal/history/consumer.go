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
)

// messageTimeout bounds one message, also after shutdown has begun.
const messageTimeout = 5 * time.Second

// Message outcomes, as logged.
const (
	outcomeRecorded  = "recorded"
	outcomeDuplicate = "duplicate"
	outcomeRejected  = "rejected"
	outcomeFailed    = "failed"
)

// Consume records the events from sub until ctx is done, then waits for the
// message in flight.
func (s *Service) Consume(ctx context.Context, sub *pubsub.Subscriber) error {
	s.subscribed.Store(true)
	defer s.subscribed.Store(false)
	return sub.Receive(ctx, func(ctx context.Context, m *pubsub.Message) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), messageTimeout)
		defer cancel()
		outcome, err := s.record(ctx, m.Attributes, m.Data)
		attrs := []slog.Attr{
			slog.String(events.AttrEventID, m.Attributes[events.AttrEventID]),
			slog.String(events.AttrType, m.Attributes[events.AttrType]),
			slog.String("outcome", outcome),
			// 0 when the subscription has no dead-letter policy, so Pub/Sub does not count.
			slog.Int("delivery_attempt", deliveryAttempt(m)),
		}
		if err != nil {
			s.logger.LogAttrs(ctx, slog.LevelError, "message consumed", append(attrs, slog.String(logging.KeyError, err.Error()))...)
		} else {
			s.logger.LogAttrs(ctx, slog.LevelInfo, "message consumed", attrs...)
		}
		// A rejected message is nacked too (ADR 0011): after the fifth
		// delivery Pub/Sub forwards it to the dead-letter topic.
		if outcome == outcomeFailed || outcome == outcomeRejected {
			m.Nack()
			return
		}
		m.Ack()
	})
}

// deliveryAttempt is Pub/Sub's count of deliveries of m, or 0 when it has none.
func deliveryAttempt(m *pubsub.Message) int {
	if m.DeliveryAttempt == nil {
		return 0
	}
	return *m.DeliveryAttempt
}

// record stores the event and its id in one transaction; a known id writes nothing.
func (s *Service) record(ctx context.Context, attrs map[string]string, data []byte) (string, error) {
	eventID, ev, err := events.Decode(attrs, data)
	if err != nil {
		return outcomeRejected, err
	}
	c, ok := ev.(events.CalculationPerformed)
	if !ok {
		return outcomeRejected, events.ErrUnknownType
	}
	var steps []byte // NULL when there are none
	if len(c.Steps) > 0 {
		if steps, err = json.Marshal(c.Steps); err != nil {
			return outcomeRejected, fmt.Errorf("encode steps: %w", err)
		}
	}
	outcome := outcomeRecorded
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		n, err := q.InsertProcessedEvent(ctx, eventID)
		if err != nil {
			return err
		}
		if n == 0 {
			outcome = outcomeDuplicate
			return nil
		}
		return q.InsertEntry(ctx, historydb.InsertEntryParams{
			ID:         c.ID,
			UserID:     c.UserID,
			Expression: c.Expression,
			Canonical:  c.Canonical,
			Result:     c.Result,
			Exact:      c.Exact,
			AngleUnit:  c.AngleUnit,
			Precision:  c.Precision,
			CreatedAt:  c.CreatedAt,
			Steps:      steps,
		})
	})
	if err != nil {
		return outcomeFailed, fmt.Errorf("record event: %w", err)
	}
	return outcome, nil
}
