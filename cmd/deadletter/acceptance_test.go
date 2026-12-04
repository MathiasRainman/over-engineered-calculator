package main

// Acceptance tests: run as main does, against a real Postgres (see
// internal/platform/pgtest) and the in-process Pub/Sub fake. The fake's own
// dead-lettering is unreliable (see pubsubtest), so the tests publish to the
// dead-letter topics as Pub/Sub does, with its attribute.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"cloud.google.com/go/pubsub/v2/apiv1/pubsubpb"
	"cloud.google.com/go/pubsub/v2/pstest"
	"github.com/jackc/pgx/v5"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/deadletter"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth/authtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pgtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub/pubsubtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/settings/settingstest"
)

// watch is a subscription to the calculations topic on which a test sees the replays.
const watch = "watch-calculations"

type harness struct {
	t    *testing.T
	base string
	db   string
	ps   *pstest.Server
	logs *syncBuffer
	iss  *authtest.Issuer
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// newHarness starts the fake with the deadletter subscriptions, as
// pubsub-setup creates them, and a watch on the calculations topic.
func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{t: t, ps: pubsubtest.Start(t), db: pgtest.NewDatabase(t), logs: &syncBuffer{}, iss: authtest.Start(t)}
	for sub, topic := range map[string]string{
		events.HistoryDeadLetterSubscription: events.HistoryDeadLetterTopic,
		events.GameDeadLetterSubscription:    events.GameDeadLetterTopic,
		watch:                                events.Topic,
	} {
		if _, err := h.ps.GServer.CreateSubscription(t.Context(), &pubsubpb.Subscription{
			Name: pubsubtest.SubscriptionName(sub), Topic: pubsubtest.TopicName(topic), AckDeadlineSeconds: 10,
		}); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

// start runs the service until the test ends.
func (h *harness) start() error {
	h.t.Helper()
	level := new(slog.LevelVar)
	logger := logging.New(h.logs, logging.Options{Level: level, Service: serviceName})
	ctx, cancel := context.WithCancel(context.Background())
	addrc := make(chan net.Addr, 1)
	done := make(chan error, 1)
	cfg := config{Addr: "127.0.0.1:0", DatabaseURL: h.db, PubSubProjectID: pubsubtest.ProjectID, Auth: h.iss.Config(),
		ConfigURL: settingstest.Start(h.t).URL, level: level}
	go func() { done <- run(ctx, cfg, logger, func(a net.Addr) { addrc <- a }) }()
	select {
	case a := <-addrc:
		h.base = "http://" + a.String()
		h.t.Cleanup(func() {
			cancel()
			if err := <-done; err != nil {
				h.t.Errorf("deadletter: %v", err)
			}
		})
		return nil
	case err := <-done:
		cancel()
		return err
	case <-time.After(30 * time.Second):
		h.t.Fatal("deadletter did not start in 30s")
	}
	return nil
}

// deadLetter publishes a message to a dead-letter topic as Pub/Sub forwards
// it after five deliveries, and waits until it is acked.
func (h *harness) deadLetter(topic string, attrs map[string]string, data []byte) {
	h.t.Helper()
	all := map[string]string{deadletter.AttrDeliveryCount: "5"}
	for k, v := range attrs {
		all[k] = v
	}
	id := h.ps.Publish(pubsubtest.TopicName(topic), data, all)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		for _, m := range h.ps.Messages() {
			if m.ID == id && m.Acks > 0 {
				return
			}
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("dead letter %s not acked in 10s: %s", id, h.logs.String())
		}
	}
}

func (h *harness) do(token, method, path string) (int, map[string]any) {
	h.t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, h.base+path, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		h.t.Fatal(err)
	}
	var out map[string]any
	if len(bytes.TrimSpace(raw)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&out); err != nil {
			h.t.Fatalf("%s %s: body %q: %v", method, path, raw, err)
		}
	}
	if bytes.Contains(raw, []byte("secret")) {
		h.t.Errorf("%s %s answers with the payload: %s", method, path, raw)
	}
	return resp.StatusCode, out
}

// poison is a payload no consumer can decode, with personal data in it.
var poison = []byte(`{"user_id":"secret-user","expression":"secret-expression"`)

// A dead letter is stored, listed without its payload to an operator only,
// and replayed once to the calculations topic with its original event id,
// type and payload; the logs hold none of the payload or the token.
func TestAcceptanceStoreListAndReplay(t *testing.T) {
	h := newHarness(t)
	if err := h.start(); err != nil {
		t.Fatal(err)
	}
	eventID := uuid.NewV7().String()
	original := events.Attributes(uuid.MustParse(eventID), events.TypeCalculationPerformed)
	h.deadLetter(events.HistoryDeadLetterTopic, original, poison)
	h.deadLetter(events.GameDeadLetterTopic, original, poison)

	operator := h.iss.TokenWithRoles(t, "user-op", "demo", deadletter.OperatorRole)
	plain := h.iss.Token(t, "user-2", "other")
	for _, r := range [][2]string{{"GET", "/v1/dead-letters"}, {"POST", "/v1/dead-letters/" + uuid.NewV7().String() + "/replay"}} {
		if status, body := h.do("", r[0], r[1]); status != 401 || body["status"] != json.Number("401") {
			t.Errorf("%s %s without a token: %d %v", r[0], r[1], status, body)
		}
		if status, body := h.do(plain, r[0], r[1]); status != 403 || body["status"] != json.Number("403") {
			t.Errorf("%s %s without the role: %d %v", r[0], r[1], status, body)
		}
	}

	status, page := h.do(operator, "GET", "/v1/dead-letters")
	items, _ := page["items"].([]any)
	if status != 200 || len(items) != 2 {
		t.Fatalf("list: %d %v", status, page)
	}
	sources := map[string]map[string]any{}
	for _, it := range items {
		d := it.(map[string]any)
		sources[fmt.Sprint(d["source_subscription"])] = d
		if d["event_id"] != eventID || d["type"] != events.TypeCalculationPerformed || d["delivery_attempts"] != json.Number("5") || d["status"] != "dead" {
			t.Errorf("item %v", d)
		}
		if _, ok := d["payload"]; ok {
			t.Errorf("item holds the payload: %v", d)
		}
	}
	hist, ok := sources[events.HistorySubscription]
	if !ok || sources[events.GameSubscription] == nil {
		t.Fatalf("sources %v", sources)
	}

	path := "/v1/dead-letters/" + hist["id"].(string) + "/replay"
	status, got := h.do(operator, "POST", path)
	if status != 202 || got["status"] != "replayed" || got["replayed_by"] != "user-op" || got["replayed_at"] == nil {
		t.Fatalf("replay: %d %v", status, got)
	}
	if status, got := h.do(operator, "POST", path); status != 409 {
		t.Errorf("second replay: %d %v", status, got)
	}
	if status, _ := h.do(operator, "POST", "/v1/dead-letters/not-an-id/replay"); status != 404 {
		t.Errorf("unknown id: %d", status)
	}

	m := h.pullReplay()
	if string(m.Data) != string(poison) || len(m.Attributes) != 2 || m.Attributes[events.AttrEventID] != eventID || m.Attributes[events.AttrType] != events.TypeCalculationPerformed {
		t.Errorf("replayed message %q %v, want the original", m.Data, m.Attributes)
	}
	conn, err := pgx.Connect(t.Context(), h.db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	var n int
	if err := conn.QueryRow(t.Context(), "SELECT count(*) FROM deadletter.outbox").Scan(&n); err != nil || n != 0 {
		t.Errorf("outbox rows %d, %v", n, err)
	}

	logs := h.logs.String()
	if strings.Contains(logs, "secret") || strings.Contains(logs, operator) || strings.Contains(logs, "user-op") {
		t.Errorf("logs hold the payload, the token or the user id: %s", logs)
	}
	if !strings.Contains(logs, `"message":"dead letter received"`) || !strings.Contains(logs, `"message":"dead letter replayed"`) {
		t.Errorf("no log lines of the dead letters: %s", logs)
	}
}

// pullReplay waits for the one replay on the watch subscription.
func (h *harness) pullReplay() *pubsubpb.PubsubMessage {
	h.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		resp, err := h.ps.GServer.Pull(h.t.Context(), &pubsubpb.PullRequest{Subscription: pubsubtest.SubscriptionName(watch), MaxMessages: 10})
		if err != nil {
			h.t.Fatal(err)
		}
		switch len(resp.ReceivedMessages) {
		case 0:
			continue
		case 1:
			return resp.ReceivedMessages[0].Message
		default:
			h.t.Fatalf("%d replays, want one", len(resp.ReceivedMessages))
		}
	}
	h.t.Fatal("no replay on the calculations topic in 10s")
	return nil
}

// A dead letter that cannot be stored is nacked and stored on redelivery.
func TestAcceptanceStoreFailureIsRedelivered(t *testing.T) {
	h := newHarness(t)
	if err := h.start(); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(t.Context(), h.db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	if _, err := conn.Exec(t.Context(), "ALTER TABLE deadletter.messages ADD CONSTRAINT reject_all CHECK (false) NOT VALID"); err != nil {
		t.Fatal(err)
	}
	h.ps.Publish(pubsubtest.TopicName(events.GameDeadLetterTopic), poison, map[string]string{events.AttrEventID: uuid.NewV7().String()})
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(h.logs.String(), `"outcome":"failed"`); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no failed store: %s", h.logs.String())
		}
	}
	if _, err := conn.Exec(t.Context(), "ALTER TABLE deadletter.messages DROP CONSTRAINT reject_all"); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(h.logs.String(), `"outcome":"stored"`); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("not stored after redelivery: %s", h.logs.String())
		}
	}
	var n int
	if err := conn.QueryRow(t.Context(), "SELECT count(*) FROM deadletter.messages").Scan(&n); err != nil || n != 1 {
		t.Errorf("rows %d, %v; want 1", n, err)
	}
}

func TestAcceptanceSubscriptionMissing(t *testing.T) {
	h := newHarness(t)
	if _, err := h.ps.GServer.DeleteSubscription(context.Background(), &pubsubpb.DeleteSubscriptionRequest{
		Subscription: pubsubtest.SubscriptionName(events.GameDeadLetterSubscription),
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.start(); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("start: %v, want a missing subscription error", err)
	}
}
