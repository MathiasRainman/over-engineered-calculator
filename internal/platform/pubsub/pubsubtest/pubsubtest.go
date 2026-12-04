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

// Start runs a fake with the calculations topic, history's subscription and
// the config-changed topic, and points PUBSUB_EMULATOR_HOST at it for the
// rest of the test.
func Start(t *testing.T) *pstest.Server {
	t.Helper()
	srv := pstest.NewServer()
	t.Cleanup(func() { _ = srv.Close() })
	t.Setenv("PUBSUB_EMULATOR_HOST", srv.Addr)

	topic := "projects/" + ProjectID + "/topics/" + events.Topic
	if _, err := srv.GServer.CreateTopic(t.Context(), &pubsubpb.Topic{Name: topic}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.GServer.CreateSubscription(t.Context(), &pubsubpb.Subscription{
		Name:               "projects/" + ProjectID + "/subscriptions/" + events.HistorySubscription,
		Topic:              topic,
		AckDeadlineSeconds: 10,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.GServer.CreateTopic(t.Context(), &pubsubpb.Topic{Name: "projects/" + ProjectID + "/topics/" + events.ConfigTopic}); err != nil {
		t.Fatal(err)
	}
	return srv
}
