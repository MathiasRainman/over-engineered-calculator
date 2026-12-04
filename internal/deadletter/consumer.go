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
func (s *Service) Consume(ctx context.Context, subs []Subscription) error {
	s.subscribed.Store(true)
	defer s.subscribed.Store(false)
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	errs := make([]error, len(subs))
	var wg sync.WaitGroup
	for i, sub := range subs {
		wg.Go(func() {
			defer stop() // one consumer that stops stops them all
			errs[i] = sub.Subscriber.Receive(ctx, func(ctx context.Context, m *pubsub.Message) {
				ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), messageTimeout)
				defer cancel()
				s.handle(ctx, sub.Source, sub.Topic, m)
			})
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

// handle stores m and acks it, or nacks it when Postgres fails. Dead letters
// are never dead-lettered: the subscriptions have no policy.
func (s *Service) handle(ctx context.Context, source, topic string, m *pubsub.Message) {
	attempts := deliveryAttempts(m.Attributes)
	outcome, err := s.store(ctx, source, topic, m.ID, m.Attributes, attempts, m.PublishTime, m.Data)
	// Metadata only: never the payload, and so never the user id.
	attrs := []slog.Attr{
		slog.String("message_id", m.ID),
		slog.String(events.AttrEventID, m.Attributes[events.AttrEventID]),
		slog.String(events.AttrType, m.Attributes[events.AttrType]),
		slog.String("source_subscription", source),
		slog.String("source_topic", topic),
		slog.String("outcome", outcome),
	}
	if attempts != nil {
		attrs = append(attrs, slog.Int("delivery_attempts", int(*attempts)))
	}
	if err != nil {
		s.logger.LogAttrs(ctx, slog.LevelError, "dead letter received", append(attrs, slog.String(logging.KeyError, err.Error()))...)
		m.Nack()
		return
	}
	// A warning: a stored dead letter waits for an operator.
	level := slog.LevelWarn
	if outcome == outcomeDuplicate {
		level = slog.LevelInfo
	}
	s.logger.LogAttrs(ctx, level, "dead letter received", attrs...)
	m.Ack()
}

// store inserts the message, with the topic of its source, unless its source
// and message id are stored already.
func (s *Service) store(ctx context.Context, source, topic, messageID string, attrs map[string]string, attempts *int32, published time.Time, data []byte) (string, error) {
	if data == nil {
		data = []byte{} // the column is NOT NULL; an empty message is still a dead letter
	}
	n, err := s.q.InsertMessage(ctx, deadletterdb.InsertMessageParams{
		ID:                 uuid.NewV7(),
		MessageID:          messageID,
		SourceSubscription: source,
		SourceTopic:        topic,
		EventID:            attr(attrs, events.AttrEventID),
		Type:               attr(attrs, events.AttrType),
		DeliveryAttempts:   attempts,
		PublishedAt:        published,
		Payload:            data,
	})
	if err != nil {
		return outcomeFailed, fmt.Errorf("store dead letter: %w", err)
	}
	if n == 0 {
		return outcomeDuplicate, nil
	}
	return outcomeStored, nil
}

// attr returns the attribute, or nil when the message has none.
func attr(attrs map[string]string, key string) *string {
	v, ok := attrs[key]
	if !ok {
		return nil
	}
	return &v
}

// deliveryAttempts reads Pub/Sub's count, or nil when it is absent or not a number.
func deliveryAttempts(attrs map[string]string) *int32 {
	n, err := strconv.ParseInt(attrs[AttrDeliveryCount], 10, 32)
	if err != nil || n < 0 {
		return nil
	}
	return new(int32(n))
}
