package pubsub_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/pubsub/v2/apiv1/pubsubpb"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub/pubsubtest"
)

func TestMissingResourcesFailAtStartup(t *testing.T) {
	pubsubtest.Start(t)
	c := open(t, pubsubtest.ProjectID)
	if _, err := c.Publisher(t.Context(), "nope"); err == nil || !strings.Contains(err.Error(), "topics/nope does not exist") {
		t.Errorf("publisher: %v", err)
	}
	if _, err := c.Subscriber(t.Context(), "nope"); err == nil || !strings.Contains(err.Error(), "subscriptions/nope does not exist") {
		t.Errorf("subscriber: %v", err)
	}
}

// The config client's own subscription: created with an expiry on a topic
// that exists, never on one that does not, and deleted again.
func TestCreateAndDeleteSubscription(t *testing.T) {
	srv := pubsubtest.Start(t)
	c := open(t, pubsubtest.ProjectID)
	if _, err := c.CreateSubscription(t.Context(), "nope", "mine", 24*time.Hour); err == nil || !strings.Contains(err.Error(), "topics/nope does not exist") {
		t.Errorf("missing topic: %v", err)
	}
	if _, err := c.CreateSubscription(t.Context(), events.ConfigTopic, "mine", 24*time.Hour); err != nil {
		t.Fatal(err)
	}
	got, err := srv.GServer.GetSubscription(t.Context(), &pubsubpb.GetSubscriptionRequest{Subscription: "projects/" + pubsubtest.ProjectID + "/subscriptions/mine"})
	if err != nil || got.GetTopic() != "projects/"+pubsubtest.ProjectID+"/topics/"+events.ConfigTopic || got.GetExpirationPolicy().GetTtl().AsDuration() != 24*time.Hour {
		t.Fatalf("subscription %v, %v", got, err)
	}
	if err := c.DeleteSubscription(t.Context(), "mine"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Subscriber(t.Context(), "mine"); err == nil {
		t.Error("the subscription is still there")
	}
}

// A nacked message comes back; an acked one does not.
func TestPublishReceiveAndRedeliverOnNack(t *testing.T) {
	srv := pubsubtest.Start(t)
	publishAndReceive(t, open(t, pubsubtest.ProjectID))
	if m := srv.Messages(); len(m) != 1 || m[0].Acks != 1 {
		t.Fatalf("server saw %+v", m)
	}
}

func open(t *testing.T, project string) *pubsub.Client {
	t.Helper()
	c, err := pubsub.Open(t.Context(), project)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func publishAndReceive(t *testing.T, c *pubsub.Client) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	p, err := c.Publisher(ctx, events.Topic)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stop()
	if _, err := p.Publish(ctx, []byte("hello"), map[string]string{events.AttrType: "x"}); err != nil {
		t.Fatal(err)
	}

	s, err := c.Subscriber(ctx, events.HistorySubscription)
	if err != nil {
		t.Fatal(err)
	}
	var (
		mu         sync.Mutex
		deliveries int
	)
	rctx, stop := context.WithCancel(ctx)
	err = s.Receive(rctx, func(_ context.Context, m *pubsub.Message) {
		mu.Lock()
		defer mu.Unlock()
		deliveries++
		if string(m.Data) != "hello" || m.Attributes[events.AttrType] != "x" {
			t.Errorf("got %q %v", m.Data, m.Attributes)
		}
		if deliveries == 1 {
			m.Nack()
			return
		}
		m.Ack()
		stop()
	})
	if err != nil {
		t.Fatal(err)
	}
	if deliveries != 2 {
		t.Fatalf("got %d deliveries, want 2", deliveries)
	}
}
