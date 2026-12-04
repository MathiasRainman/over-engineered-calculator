package pubsub_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	gpubsub "cloud.google.com/go/pubsub/v2"
	"cloud.google.com/go/pubsub/v2/apiv1/pubsubpb"
	"github.com/testcontainers/testcontainers-go"
	tcpubsub "github.com/testcontainers/testcontainers-go/modules/gcloud/pubsub"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
)

// emulatorImage should match the emulator in compose.yaml.
const emulatorImage = "gcr.io/google.com/cloudsdktool/google-cloud-cli:594.0.1-emulators@sha256:17b4e7f940db19984c051a321c32f57bf679cb7148835fd16ddc7ce2908a70d8"

func TestAgainstEmulator(test *testing.T) {
	if err := dockerHealth(); err != nil {
		if ci := os.Getenv("CI"); ci != "" && ci != "false" {
			test.Fatalf("no Docker for the Pub/Sub emulator: %v", err)
		}
		test.Skipf("no Docker for the Pub/Sub emulator: %v", err)
	}
	ctx, cancel := context.WithTimeout(test.Context(), 2*time.Minute)
	defer cancel()
	ctr, err := tcpubsub.Run(ctx, emulatorImage, tcpubsub.WithProjectID("emulator"))
	testcontainers.CleanupContainer(test, ctr)
	if err != nil {
		test.Fatal(err)
	}
	test.Setenv("PUBSUB_EMULATOR_HOST", ctr.URI())

	admin, err := gpubsub.NewClient(ctx, "emulator")
	if err != nil {
		test.Fatal(err)
	}
	defer func() { _ = admin.Close() }()
	topic := "projects/emulator/topics/" + events.Topic
	if _, err := admin.TopicAdminClient.CreateTopic(ctx, &pubsubpb.Topic{Name: topic}); err != nil {
		test.Fatal(err)
	}
	if _, err := admin.SubscriptionAdminClient.CreateSubscription(ctx, &pubsubpb.Subscription{
		Name:  "projects/emulator/subscriptions/" + events.HistorySubscription,
		Topic: topic,
	}); err != nil {
		test.Fatal(err)
	}

	publishAndReceive(test, open(test, "emulator"))
}

func dockerHealth() (err error) {
	defer func() {
		// testcontainers panics on some broken Docker configurations.
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("%v", recovered)
		}
	}()
	provider, err := testcontainers.ProviderDefault.GetProvider()
	if err != nil {
		return err
	}
	defer func() { _ = provider.Close() }()
	return provider.Health(context.Background())
}
