package deadletter

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"
	"uuid"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/deadletter/deadletterdb"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry"
)

// messageTimeout bounds one message, also after shutdown has begun.
const messageTimeout = 5 * time.Second

// AttrDeliveryCount is the attribute in which Pub/Sub tells how often the
// source subscription delivered a message it forwarded to a dead-letter topic.
const AttrDeliveryCount = "CloudPubSubDeadLetterSourceDeliveryCount"

// Message outcomes, as logged.
const (
	outcomeStored    = "stored"
	outcomeDuplicate = "duplicate"
	outcomeFailed    = "failed"
)

// Subscription is one dead-letter subscription, the source subscription whose
// messages reach it and the topic that source reads.
type Subscription struct {
	Source     string
	Topic      string
	Subscriber *pubsub.Subscriber
}

// Consume stores the messages of every subscription until ctx is done, then
// waits for the messages in flight. It returns when the first consumer stops.
func (svc *Service) Consume(ctx context.Context, subs []Subscription) error {
	svc.subscribed.Store(true)
	defer svc.subscribed.Store(false)
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	errs := make([]error, len(subs))
	var wg sync.WaitGroup
	for idx, sub := range subs {
		consumed := telemetry.NewConsumed(events.DeadLetterSubscription(sub.Source))
		wg.Go(func() {
			defer stop() // one consumer that stops stops them all
			errs[idx] = sub.Subscriber.Receive(ctx, func(ctx context.Context, msg *pubsub.Message) {
				ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), messageTimeout)
				defer cancel()
				svc.handle(ctx, sub, consumed, msg)
			})
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

// handle stores msg and acks it, or nacks it when Postgres fails. Dead letters
// are never dead-lettered: the subscriptions have no policy.
func (svc *Service) handle(ctx context.Context, sub Subscription, consumed *telemetry.Consumed, msg *pubsub.Message) {
	source, topic := sub.Source, sub.Topic
	ctx, span := telemetry.StartConsumer(ctx, events.DeadLetterSubscription(source), msg.Attributes)
	attempts := deliveryAttempts(msg.Attributes)
	outcome, err := svc.store(ctx, source, topic, msg.ID, msg.Attributes, attempts, msg.PublishTime, msg.Data)
	telemetry.End(span, outcome, err)
	consumed.Record(ctx, outcome, 0)
	// Metadata only: never the payload, and so never the user id.
	attrs := []slog.Attr{
		slog.String("message_id", msg.ID),
		slog.String(events.AttrEventID, msg.Attributes[events.AttrEventID]),
		slog.String(events.AttrType, msg.Attributes[events.AttrType]),
		slog.String("source_subscription", source),
		slog.String("source_topic", topic),
		slog.String("outcome", outcome),
	}
	if attempts != nil {
		attrs = append(attrs, slog.Int("delivery_attempts", int(*attempts)))
	}
	if err != nil {
		svc.logger.LogAttrs(ctx, slog.LevelError, "dead letter received", append(attrs, slog.String(logging.KeyError, err.Error()))...)
		msg.Nack()
		return
	}
	// A warning: a stored dead letter waits for an operator.
	level := slog.LevelWarn
	if outcome == outcomeDuplicate {
		level = slog.LevelInfo
	}
	svc.logger.LogAttrs(ctx, level, "dead letter received", attrs...)
	msg.Ack()
}

// store inserts the message, with the topic of its source, unless its source
// and message id are stored already.
func (svc *Service) store(ctx context.Context, source, topic, messageID string, attrs map[string]string, attempts *int32, published time.Time, data []byte) (string, error) {
	if data == nil {
		data = []byte{} // the column is NOT NULL; an empty message is still a dead letter
	}
	affected, err := svc.queries.InsertMessage(ctx, deadletterdb.InsertMessageParams{
		ID:                 uuid.NewV7(),
		MessageID:          messageID,
		SourceSubscription: source,
		SourceTopic:        topic,
		EventID:            attr(attrs, events.AttrEventID),
		Type:               attr(attrs, events.AttrType),
		DeliveryAttempts:   attempts,
		PublishedAt:        published,
		Payload:            data,
		Traceparent:        attr(attrs, events.AttrTraceparent),
	})
	if err != nil {
		return outcomeFailed, fmt.Errorf("store dead letter: %w", err)
	}
	if affected == 0 {
		return outcomeDuplicate, nil
	}
	svc.dead.Received(ctx, source, metricType(attrs[events.AttrType]))
	return outcomeStored, nil
}

// attr returns the attribute, or nil when the message has none.
func attr(attrs map[string]string, key string) *string {
	val, ok := attrs[key]
	if !ok {
		return nil
	}
	return &val
}

// deliveryAttempts reads Pub/Sub's count, or nil when it is absent or not a number.
func deliveryAttempts(attrs map[string]string) *int32 {
	count, err := strconv.ParseInt(attrs[AttrDeliveryCount], 10, 32)
	if err != nil || count < 0 {
		return nil
	}
	return new(int32(count))
}

// typeUnknown is the type label of a dead letter whose type is absent or not
// one of ours: the attribute is the sender's, so it never becomes a label as is.
const typeUnknown = "unknown"

// metricType bounds the type label to the known event types.
func metricType(eventType string) string {
	switch eventType {
	case events.TypeCalculationPerformed, events.TypeConfigChanged:
		return eventType
	}
	return typeUnknown
}
