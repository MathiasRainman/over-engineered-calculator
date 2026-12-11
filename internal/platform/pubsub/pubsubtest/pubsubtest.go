// Package pubsubtest runs the official in-process Pub/Sub fake (pstest) for tests.
package pubsubtest

import (
	"bytes"
	"testing"
	"time"

	"cloud.google.com/go/pubsub/v2/apiv1/pubsubpb"
	"cloud.google.com/go/pubsub/v2/pstest"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
)

// ProjectID is the project the fake's topic and subscription belong to.
const ProjectID = "test"

// MaxDeliveryAttempts is the dead-letter policy's limit (ADR 0011).
const MaxDeliveryAttempts = 5

// SettingsServices are the services that read settings; Start makes each one
// its subscription to the config-changed topic, as pubsub-setup does.
var SettingsServices = []string{"gateway", "calculate", "history", "game", "deadletter"}

// Start runs a fake with the calculations topic, history's subscription with
// its dead-letter policy, both dead-letter topics, the config-changed topic
// and a subscription to it for each of SettingsServices, and points PUBSUB_EMULATOR_HOST at it for the rest of the test.
//
// The fake ignores the retry policy, so it redelivers a nacked message at
// once, and after the last attempt it forwards the message to the dead-letter
// topic again on every tick, with no Pub/Sub attributes; a test of the
// deadletter service publishes to the dead-letter topic itself. Reactors in
// opts see each request before the fake does.
func Start(test *testing.T, opts ...pstest.ServerReactorOption) *pstest.Server {
	test.Helper()
	srv := pstest.NewServer(opts...)
	test.Cleanup(func() { _ = srv.Close() })
	test.Setenv("PUBSUB_EMULATOR_HOST", srv.Addr)

	for _, name := range []string{events.Topic, events.DeadLetterTopic(events.HistorySubscription), events.DeadLetterTopic(events.GameSubscription), events.ConfigTopic} {
		if _, err := srv.GServer.CreateTopic(test.Context(), &pubsubpb.Topic{Name: TopicName(name)}); err != nil {
			test.Fatal(err)
		}
	}
	if _, err := srv.GServer.CreateSubscription(test.Context(), ConsumerSubscription(events.HistorySubscription, events.DeadLetterTopic(events.HistorySubscription))); err != nil {
		test.Fatal(err)
	}
	for _, service := range SettingsServices {
		AddSettingsSubscription(test, srv, service)
	}
	return srv
}

// AddSettingsSubscription makes the subscription of service to the
// config-changed topic, as infrastructure does.
func AddSettingsSubscription(test *testing.T, srv *pstest.Server, service string) {
	test.Helper()
	if _, err := srv.GServer.CreateSubscription(test.Context(), &pubsubpb.Subscription{
		Name:                     SubscriptionName(events.SettingsSubscription(service)),
		Topic:                    TopicName(events.ConfigTopic),
		AckDeadlineSeconds:       10,
		MessageRetentionDuration: durationpb.New(10 * time.Minute),
	}); err != nil {
		test.Fatal(err)
	}
}

// DeadLetters watches a dead-letter topic through its own subscription.
// It is how a test proves that a message was never acked by the consumer: the
// fake forwards a message only after MaxDeliveryAttempts deliveries without a
// client ack. The fake acks the original itself when it forwards it, so the
// original's ack count proves nothing afterwards.
type DeadLetters struct {
	srv  *pstest.Server
	sub  string
	seen []*pubsubpb.PubsubMessage
}

// WatchDeadLetters starts watching; call it before the message is published.
func WatchDeadLetters(test *testing.T, srv *pstest.Server, deadLetterTopic string) *DeadLetters {
	test.Helper()
	dead := &DeadLetters{srv: srv, sub: SubscriptionName("watch-" + deadLetterTopic)}
	if _, err := srv.GServer.CreateSubscription(test.Context(), &pubsubpb.Subscription{
		Name: dead.sub, Topic: TopicName(deadLetterTopic), AckDeadlineSeconds: 600,
	}); err != nil {
		test.Fatal(err)
	}
	return dead
}

// Wait returns the dead letter with this payload, failing after 10 s.
func (dead *DeadLetters) Wait(test *testing.T, data []byte) *pubsubpb.PubsubMessage {
	test.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		resp, err := dead.srv.GServer.Pull(test.Context(), &pubsubpb.PullRequest{Subscription: dead.sub, MaxMessages: 100})
		if err != nil {
			test.Fatal(err)
		}
		for _, received := range resp.ReceivedMessages {
			dead.seen = append(dead.seen, received.Message)
		}
		for _, msg := range dead.seen {
			if bytes.Equal(msg.Data, data) {
				return msg
			}
		}
	}
	test.Fatalf("no dead letter with payload %q in 10s", data)
	return nil
}

// TopicName is the full name of a topic in ProjectID.
func TopicName(topic string) string { return "projects/" + ProjectID + "/topics/" + topic }

// SubscriptionName is the full name of a subscription in ProjectID.
func SubscriptionName(sub string) string { return "projects/" + ProjectID + "/subscriptions/" + sub }

// ConsumerSubscription is a subscription to the calculations topic with the
// dead-letter policy, as pubsub-setup creates it.
func ConsumerSubscription(sub, deadLetterTopic string) *pubsubpb.Subscription {
	return &pubsubpb.Subscription{
		Name:               SubscriptionName(sub),
		Topic:              TopicName(events.Topic),
		AckDeadlineSeconds: 10,
		DeadLetterPolicy: &pubsubpb.DeadLetterPolicy{
			DeadLetterTopic:     TopicName(deadLetterTopic),
			MaxDeliveryAttempts: MaxDeliveryAttempts,
		},
	}
}
