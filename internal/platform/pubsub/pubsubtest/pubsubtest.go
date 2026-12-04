// Package pubsubtest runs the official in-process Pub/Sub fake (pstest) for tests.
package pubsubtest

import (
	"testing"

	"cloud.google.com/go/pubsub/v2/apiv1/pubsubpb"
	"cloud.google.com/go/pubsub/v2/pstest"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
)

// ProjectID is the project the fake's topic and subscription belong to.
const ProjectID = "test"

// MaxDeliveryAttempts is the dead-letter policy's limit (ADR 0011).
const MaxDeliveryAttempts = 5

// Start runs a fake with the calculations topic, history's subscription with
// its dead-letter policy, both dead-letter topics and the config-changed
// topic, and points PUBSUB_EMULATOR_HOST at it for the rest of the test.
//
// The fake ignores the retry policy, so it redelivers a nacked message at
// once, and after the last attempt it forwards the message to the dead-letter
// topic again on every tick, with no Pub/Sub attributes; a test of the
// deadletter service publishes to the dead-letter topic itself.
func Start(t *testing.T) *pstest.Server {
	t.Helper()
	srv := pstest.NewServer()
	t.Cleanup(func() { _ = srv.Close() })
	t.Setenv("PUBSUB_EMULATOR_HOST", srv.Addr)

	for _, name := range []string{events.Topic, events.HistoryDeadLetterTopic, events.GameDeadLetterTopic, events.ConfigTopic} {
		if _, err := srv.GServer.CreateTopic(t.Context(), &pubsubpb.Topic{Name: TopicName(name)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := srv.GServer.CreateSubscription(t.Context(), ConsumerSubscription(events.HistorySubscription, events.HistoryDeadLetterTopic)); err != nil {
		t.Fatal(err)
	}
	return srv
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
