package pubsub_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub/pubsubtest"
)

func TestMissingResourcesFailAtStartup(test *testing.T) {
	pubsubtest.Start(test)
	client := open(test, pubsubtest.ProjectID)
	if _, err := client.Publisher(test.Context(), "nope"); err == nil || !strings.Contains(err.Error(), "topics/nope does not exist") {
		test.Errorf("publisher: %v", err)
	}
	if _, err := client.Subscriber(test.Context(), "nope"); err == nil || !strings.Contains(err.Error(), "subscriptions/nope does not exist") {
		test.Errorf("subscriber: %v", err)
	}
}

// A nacked message comes back; an acked one does not.
func TestPublishReceiveAndRedeliverOnNack(test *testing.T) {
	srv := pubsubtest.Start(test)
	publishAndReceive(test, open(test, pubsubtest.ProjectID))
	if msg := srv.Messages(); len(msg) != 1 || msg[0].Acks != 1 {
		test.Fatalf("server saw %+v", msg)
	}
}

func open(test *testing.T, project string) *pubsub.Client {
	test.Helper()
	client, err := pubsub.Open(test.Context(), project)
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { _ = client.Close() })
	return client
}

func publishAndReceive(test *testing.T, client *pubsub.Client) {
	test.Helper()
	ctx, cancel := context.WithTimeout(test.Context(), 30*time.Second)
	defer cancel()

	pub, err := client.Publisher(ctx, events.Topic)
	if err != nil {
		test.Fatal(err)
	}
	defer pub.Stop()
	if _, err := pub.Publish(ctx, []byte("hello"), map[string]string{events.AttrType: "x"}); err != nil {
		test.Fatal(err)
	}

	sub, err := client.Subscriber(ctx, events.HistorySubscription)
	if err != nil {
		test.Fatal(err)
	}
	var (
		mu         sync.Mutex
		deliveries int
	)
	rctx, stop := context.WithCancel(ctx)
	err = sub.Receive(rctx, func(_ context.Context, msg *pubsub.Message) {
		mu.Lock()
		defer mu.Unlock()
		deliveries++
		if string(msg.Data) != "hello" || msg.Attributes[events.AttrType] != "x" {
			test.Errorf("got %q %v", msg.Data, msg.Attributes)
		}
		if deliveries == 1 {
			msg.Nack()
			return
		}
		msg.Ack()
		stop()
	})
	if err != nil {
		test.Fatal(err)
	}
	if deliveries != 2 {
		test.Fatalf("got %d deliveries, want 2", deliveries)
	}
}
