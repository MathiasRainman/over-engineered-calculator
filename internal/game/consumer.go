package game

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/game/gamedb"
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
	outcomeCredited  = "credited"
	outcomeDuplicate = "duplicate"
	outcomeRemoved   = "removed"
	outcomeRejected  = "rejected"
	outcomeFailed    = "failed"
)

// Consume pays the calculation bonuses from sub until ctx is done, then
// waits for the message in flight.
func (svc *Service) Consume(ctx context.Context, sub *pubsub.Subscriber) error {
	svc.subscribed.Store(true)
	defer svc.subscribed.Store(false)
	consumed := telemetry.NewConsumed(events.GameSubscription)
	return sub.Receive(ctx, func(ctx context.Context, msg *pubsub.Message) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), messageTimeout)
		defer cancel()
		ctx, span := telemetry.StartConsumer(ctx, events.GameSubscription, msg.Attributes)
		outcome, err := svc.credit(ctx, msg.Attributes, msg.Data)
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

// credit pays the event's bonus to its user, within the bonus allowance,
// and records the achievements it earns, with its id, in one transaction;
// a known id changes nothing. A calculation beyond the allowance pays
// nothing but still counts. The order of events does not matter: the bonus
// and the allowance use the player's state and the consumer's clock when it
// arrives, as ADR 0008 has it, and each achievement depends only on the
// event and the calculation count. It settles but is not presence. A
// calculation made at or before its user last removed their game pays
// nothing and makes no player; its id is still recorded.
func (svc *Service) credit(ctx context.Context, attrs map[string]string, data []byte) (string, error) {
	eventID, ev, err := events.Decode(attrs, data)
	if err != nil {
		return outcomeRejected, err
	}
	performed, ok := ev.(events.CalculationPerformed)
	if !ok {
		return outcomeRejected, events.ErrUnknownType
	}
	outcome := outcomeCredited
	now := svc.clock()
	rule := svc.rules()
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
		if err := queries.EnsureRemovals(ctx, performed.UserID); err != nil {
			return err
		}
		removed, err := queries.RemovedSince(ctx, gamedb.RemovedSinceParams{UserID: performed.UserID, CreatedAt: performed.CreatedAt})
		if err != nil {
			return err
		}
		if removed {
			outcome = outcomeRemoved
			return nil
		}
		_, _, err = svc.changeIn(ctx, queries, rule, performed.UserID, "", now, creditFn(ctx, eventID, performed, now))
		return err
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

// creditFn pays the bonus within the allowance, counts the calculation and
// records the achievements it earns.
func creditFn(ctx context.Context, eventID uuid.UUID, performed events.CalculationPerformed, now time.Time) func(*gamedb.Queries, *calc, *Player) error {
	return func(queries *gamedb.Queries, engine *calc, player *Player) error {
		engine.settle(player, now)
		if engine.bonusAllowed(player, now) {
			engine.earn(player, engine.bonus(player, performed))
		}
		player.Calculations++
		for _, id := range earnedBy(player, performed) {
			if err := queries.InsertAchievement(ctx, gamedb.InsertAchievementParams{
				UserID: player.UserID, Achievement: id, EventID: eventID, EarnedAt: now,
			}); err != nil {
				return fmt.Errorf("insert achievement: %w", err)
			}
		}
		return nil
	}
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
