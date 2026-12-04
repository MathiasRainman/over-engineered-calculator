// Package pubsub opens Google Cloud Pub/Sub publishers and subscribers that
// exist already. The client library switches to the emulator when
// PUBSUB_EMULATOR_HOST is set.
package pubsub

import (
	"context"
	"fmt"

	"cloud.google.com/go/pubsub/v2"
	"cloud.google.com/go/pubsub/v2/apiv1/pubsubpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Message is a received message; call Ack or Nack once.
type Message = pubsub.Message

// Subscriber receives from a subscription; Receive blocks until its context
// is cancelled and then waits for the messages in flight.
type Subscriber = pubsub.Subscriber

// Client is a Pub/Sub client for one project.
type Client struct {
	client *pubsub.Client
}

// Open returns a client for projectID.
func Open(ctx context.Context, projectID string) (*Client, error) {
	client, err := pubsub.NewClient(ctx, projectID)
	if err != nil {
		return nil, fmt.Errorf("pubsub: %w", err)
	}
	return &Client{client: client}, nil
}

// Close closes the client; stop its publishers first.
func (cli *Client) Close() error { return cli.client.Close() }

// Publisher returns a publisher to topic, or an error when the topic does not exist.
func (cli *Client) Publisher(ctx context.Context, topic string) (*Publisher, error) {
	name := fmt.Sprintf("projects/%s/topics/%s", cli.client.Project(), topic)
	if _, err := cli.client.TopicAdminClient.GetTopic(ctx, &pubsubpb.GetTopicRequest{Topic: name}); err != nil {
		return nil, missing("topic", name, err)
	}
	return &Publisher{pub: cli.client.Publisher(topic), topic: topic}, nil
}

// Subscriber returns a subscriber to subscription, or an error when the subscription does not exist.
func (cli *Client) Subscriber(ctx context.Context, subscription string) (*Subscriber, error) {
	name := fmt.Sprintf("projects/%s/subscriptions/%s", cli.client.Project(), subscription)
	if _, err := cli.client.SubscriptionAdminClient.GetSubscription(ctx, &pubsubpb.GetSubscriptionRequest{Subscription: name}); err != nil {
		return nil, missing("subscription", name, err)
	}
	return cli.client.Subscriber(subscription), nil
}

func missing(kind, name string, err error) error {
	if status.Code(err) == codes.NotFound {
		return fmt.Errorf("pubsub: %s %s does not exist; services never create it", kind, name)
	}
	return fmt.Errorf("pubsub: get %s %s: %w", kind, name, err)
}

// Publisher publishes to one topic.
type Publisher struct {
	pub   *pubsub.Publisher
	topic string
}

// Topic is the topic's name, without the project.
func (pub *Publisher) Topic() string { return pub.topic }

// Publish sends one message and waits until Pub/Sub accepts it, returning its server id.
func (pub *Publisher) Publish(ctx context.Context, data []byte, attrs map[string]string) (string, error) {
	return pub.pub.Publish(ctx, &pubsub.Message{Data: data, Attributes: attrs}).Get(ctx)
}

// Stop sends the messages still buffered and stops the publisher.
func (pub *Publisher) Stop() { pub.pub.Stop() }
