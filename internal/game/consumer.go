package game

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/game/gamedb"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub"
)

// messageTimeout bounds one message, also after shutdown has begun.
const messageTimeout = 5 * time.Second

// Message outcomes, as logged.
const (
	outcomeCredited  = "credited"
	outcomeDuplicate = "duplicate"
	outcomeRejected  = "rejected"
	outcomeFailed    = "failed"
)

// Consume pays the calculation bonuses from sub until ctx is done, then
// waits for the message in flight.
func (s *Service) Consume(ctx context.Context, sub *pubsub.Subscriber) error {
	s.subscribed.Store(true)
	defer s.subscribed.Store(false)
	return sub.Receive(ctx, func(ctx context.Context, m *pubsub.Message) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), messageTimeout)
		defer cancel()
		outcome, err := s.credit(ctx, m.Attributes, m.Data)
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

// credit pays the event's bonus to its user, within the bonus allowance,
// and records the achievements it earns, with its id, in one transaction;
// a known id changes nothing. A calculation beyond the allowance pays
// nothing but still counts. The order of events does not matter: the bonus
// and the allowance use the player's state and the consumer's clock when it
// arrives, as ADR 0008 has it, and each achievement depends only on the
// event and the calculation count. It settles but is not presence.
func (s *Service) credit(ctx context.Context, attrs map[string]string, data []byte) (string, error) {
	eventID, ev, err := events.Decode(attrs, data)
	if err != nil {
		return outcomeRejected, err
	}
	c, ok := ev.(events.CalculationPerformed)
	if !ok {
		return outcomeRejected, events.ErrUnknownType
	}
	outcome := outcomeCredited
	now := s.clock()
	_, _, err = s.change(ctx, s.rules(), c.UserID, "", now, func(q *gamedb.Queries, k *calc, p *Player) error {
		n, err := q.InsertProcessedEvent(ctx, eventID)
		if err != nil {
			return err
		}
		if n == 0 {
			outcome = outcomeDuplicate
			return nil
		}
		k.settle(p, now)
		if k.bonusAllowed(p, now) {
			k.earn(p, k.bonus(p, c))
		}
		p.Calculations++
		for _, id := range earnedBy(p, c) {
			if err := q.InsertAchievement(ctx, gamedb.InsertAchievementParams{
				UserID: p.UserID, Achievement: id, EventID: eventID, EarnedAt: now,
			}); err != nil {
				return fmt.Errorf("insert achievement: %w", err)
			}
		}
		return nil
	})
	switch {
	case errors.Is(err, ErrArithmetic):
		// No redelivery computes it differently: it goes to the dead-letter topic.
		return outcomeRejected, fmt.Errorf("credit event: %w", err)
	case err != nil:
		return outcomeFailed, fmt.Errorf("credit event: %w", err)
	}
	return outcome, nil
}
