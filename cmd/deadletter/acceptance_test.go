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

// auditSource is a consumer of a second topic, which is not calculations.
var auditSource = source{Subscription: "audit-consumer", Topic: "audit-events"}

// auditWatch is a subscription to the second topic.
const auditWatch = "watch-audit-events"

type harness struct {
	test *testing.T
	base string
	db   string
	ps   *pstest.Server
	logs *syncBuffer
	iss  *authtest.Issuer
	// sources is what DEAD_LETTER_SOURCES holds.
	sources []source
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (sbuf *syncBuffer) Write(data []byte) (int, error) {
	sbuf.mu.Lock()
	defer sbuf.mu.Unlock()
	return sbuf.buf.Write(data)
}

func (sbuf *syncBuffer) String() string {
	sbuf.mu.Lock()
	defer sbuf.mu.Unlock()
	return sbuf.buf.String()
}

// newHarness starts the fake with the dead-letter topics and subscriptions of
// the sources, as pubsub-setup creates them, and a watch on each topic. The
// sources are history and game on calculations, and extra.
func newHarness(test *testing.T, extra ...source) *harness {
	test.Helper()
	rig := &harness{test: test, ps: pubsubtest.Start(test), db: pgtest.NewDatabase(test), logs: &syncBuffer{}, iss: authtest.Start(test)}
	rig.sources = append([]source{{events.HistorySubscription, events.Topic}, {events.GameSubscription, events.Topic}}, extra...)
	subs := map[string]string{watch: events.Topic}
	for _, src := range rig.sources {
		dead := events.DeadLetterTopic(src.Subscription)
		subs[events.DeadLetterSubscription(src.Subscription)] = dead
		if src.Topic != events.Topic {
			subs["watch-"+src.Topic] = src.Topic
			for _, topic := range []string{src.Topic, dead} {
				if _, err := rig.ps.GServer.CreateTopic(test.Context(), &pubsubpb.Topic{Name: pubsubtest.TopicName(topic)}); err != nil {
					test.Fatal(err)
				}
			}
		}
	}
	for sub, topic := range subs {
		if _, err := rig.ps.GServer.CreateSubscription(test.Context(), &pubsubpb.Subscription{
			Name: pubsubtest.SubscriptionName(sub), Topic: pubsubtest.TopicName(topic), AckDeadlineSeconds: 10,
		}); err != nil {
			test.Fatal(err)
		}
	}
	return rig
}

// start runs the service until the test ends.
func (rig *harness) start() error {
	rig.test.Helper()
	level := new(slog.LevelVar)
	logger := logging.New(rig.logs, logging.Options{Level: level, Service: serviceName})
	ctx, cancel := context.WithCancel(context.Background())
	addrc := make(chan net.Addr, 1)
	done := make(chan error, 1)
	cfg := config{Addr: "127.0.0.1:0", DatabaseURL: rig.db, PubSubProjectID: pubsubtest.ProjectID, Auth: rig.iss.Config(),
		ConfigURL: settingstest.Start(rig.test).URL, Sources: rig.sources, level: level}
	go func() { done <- run(ctx, cfg, logger, func(addr net.Addr) { addrc <- addr }) }()
	select {
	case addr := <-addrc:
		rig.base = "http://" + addr.String()
		rig.test.Cleanup(func() {
			cancel()
			if err := <-done; err != nil {
				rig.test.Errorf("deadletter: %v", err)
			}
		})
		return nil
	case err := <-done:
		cancel()
		return err
	case <-time.After(30 * time.Second):
		rig.test.Fatal("deadletter did not start in 30s")
	}
	return nil
}

// deadLetter publishes a message to a dead-letter topic as Pub/Sub forwards
// it after five deliveries, and waits until it is acked.
func (rig *harness) deadLetter(topic string, attrs map[string]string, data []byte) {
	rig.test.Helper()
	all := map[string]string{deadletter.AttrDeliveryCount: "5"}
	for key, val := range attrs {
		all[key] = val
	}
	id := rig.ps.Publish(pubsubtest.TopicName(topic), data, all)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		for _, msg := range rig.ps.Messages() {
			if msg.ID == id && msg.Acks > 0 {
				return
			}
		}
		if time.Now().After(deadline) {
			rig.test.Fatalf("dead letter %s not acked in 10s: %s", id, rig.logs.String())
		}
	}
}

func (rig *harness) do(token, method, path string) (int, map[string]any) {
	rig.test.Helper()
	return rig.send(token, method, path, "", "")
}

// send is do with a body of contentType, when not empty.
func (rig *harness) send(token, method, path, contentType, body string) (int, map[string]any) {
	rig.test.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, rig.base+path, strings.NewReader(body))
	if err != nil {
		rig.test.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		rig.test.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		rig.test.Fatal(err)
	}
	var out map[string]any
	if len(bytes.TrimSpace(raw)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&out); err != nil {
			rig.test.Fatalf("%s %s: body %q: %v", method, path, raw, err)
		}
	}
	if bytes.Contains(raw, []byte("secret")) {
		rig.test.Errorf("%s %s answers with the payload: %s", method, path, raw)
	}
	return resp.StatusCode, out
}

// poison is a payload no consumer can decode, with personal data in it.
var poison = []byte(`{"user_id":"secret-user","expression":"secret-expression"`)

// A dead letter is stored, listed without its payload to an operator only,
// and replayed once to the calculations topic with its original event id,
// type and payload; the logs hold none of the payload or the token.
func TestAcceptanceStoreListAndReplay(test *testing.T) {
	rig := newHarness(test)
	if err := rig.start(); err != nil {
		test.Fatal(err)
	}
	eventID := uuid.NewV7().String()
	original := events.Attributes(uuid.MustParse(eventID), events.TypeCalculationPerformed)
	rig.deadLetter(events.DeadLetterTopic(events.HistorySubscription), original, poison)
	rig.deadLetter(events.DeadLetterTopic(events.GameSubscription), original, poison)

	operator := rig.iss.TokenWithRoles(test, "user-op", "demo", deadletter.OperatorRole)
	plain := rig.iss.Token(test, "user-2", "other")
	for _, route := range [][2]string{{"GET", "/v1/dead-letters"}, {"POST", "/v1/dead-letters/" + uuid.NewV7().String() + "/replay"}} {
		if status, body := rig.do("", route[0], route[1]); status != 401 || body["status"] != json.Number("401") {
			test.Errorf("%s %s without a token: %d %v", route[0], route[1], status, body)
		}
		if status, body := rig.do(plain, route[0], route[1]); status != 403 || body["status"] != json.Number("403") {
			test.Errorf("%s %s without the role: %d %v", route[0], route[1], status, body)
		}
	}

	status, page := rig.do(operator, "GET", "/v1/dead-letters")
	items, _ := page["items"].([]any)
	if status != 200 || len(items) != 2 {
		test.Fatalf("list: %d %v", status, page)
	}
	sources := map[string]map[string]any{}
	for _, it := range items {
		letter := it.(map[string]any)
		sources[fmt.Sprint(letter["source_subscription"])] = letter
		if letter["event_id"] != eventID || letter["type"] != events.TypeCalculationPerformed || letter["delivery_attempts"] != json.Number("5") || letter["status"] != "dead" {
			test.Errorf("item %v", letter)
		}
		if _, ok := letter["payload"]; ok {
			test.Errorf("item holds the payload: %v", letter)
		}
	}
	hist, ok := sources[events.HistorySubscription]
	if !ok || sources[events.GameSubscription] == nil {
		test.Fatalf("sources %v", sources)
	}

	path := "/v1/dead-letters/" + hist["id"].(string) + "/replay"
	status, got := rig.do(operator, "POST", path)
	if status != 202 || got["status"] != "replayed" || got["replayed_by"] != "user-op" || got["replayed_at"] == nil {
		test.Fatalf("replay: %d %v", status, got)
	}
	if status, got := rig.do(operator, "POST", path); status != 409 {
		test.Errorf("second replay: %d %v", status, got)
	}
	if status, _ := rig.do(operator, "POST", "/v1/dead-letters/not-an-id/replay"); status != 404 {
		test.Errorf("unknown id: %d", status)
	}

	msg := rig.pullReplay(watch)
	if string(msg.Data) != string(poison) || len(msg.Attributes) != 2 || msg.Attributes[events.AttrEventID] != eventID || msg.Attributes[events.AttrType] != events.TypeCalculationPerformed {
		test.Errorf("replayed message %q %v, want the original", msg.Data, msg.Attributes)
	}
	conn, err := pgx.Connect(test.Context(), rig.db)
	if err != nil {
		test.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	var count int
	if err := conn.QueryRow(test.Context(), "SELECT count(*) FROM deadletter.outbox").Scan(&count); err != nil || count != 0 {
		test.Errorf("outbox rows %d, %v", count, err)
	}

	logs := rig.logs.String()
	if strings.Contains(logs, "secret") || strings.Contains(logs, operator) || strings.Contains(logs, "user-op") {
		test.Errorf("logs hold the payload, the token or the user id: %s", logs)
	}
	if !strings.Contains(logs, `"message":"dead letter received"`) || !strings.Contains(logs, `"message":"dead letter replayed"`) {
		test.Errorf("no log lines of the dead letters: %s", logs)
	}
}

// pullReplay waits for the one replay on a watch subscription.
func (rig *harness) pullReplay(sub string) *pubsubpb.PubsubMessage {
	rig.test.Helper()
	return rig.pullReplays(sub, 1)[0]
}

// pullReplays waits for n replays on a watch subscription, and no more.
func (rig *harness) pullReplays(sub string, count int) []*pubsubpb.PubsubMessage {
	rig.test.Helper()
	var got []*pubsubpb.PubsubMessage
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		resp, err := rig.ps.GServer.Pull(rig.test.Context(), &pubsubpb.PullRequest{Subscription: pubsubtest.SubscriptionName(sub), MaxMessages: 10})
		if err != nil {
			rig.test.Fatal(err)
		}
		for _, received := range resp.ReceivedMessages {
			got = append(got, received.Message)
		}
		if len(got) > count {
			rig.test.Fatalf("%d replays on %s, want %d", len(got), sub, count)
		}
		if len(got) == count {
			return got
		}
	}
	rig.test.Fatalf("%d of %d replays on %s in 10s", len(got), count, sub)
	return nil
}

// A dead letter of a source on another topic replays to that topic, not to
// calculations, and so does one whose source is no longer in the list.
func TestAcceptanceReplayGoesToTheSourceTopic(test *testing.T) {
	rig := newHarness(test, auditSource)
	if err := rig.start(); err != nil {
		test.Fatal(err)
	}
	eventID := uuid.NewV7().String()
	attrs := events.Attributes(uuid.MustParse(eventID), events.TypeCalculationPerformed)
	rig.deadLetter(events.DeadLetterTopic(auditSource.Subscription), attrs, poison)

	// A dead letter stored when "removed-consumer" was still a source.
	conn, err := pgx.Connect(test.Context(), rig.db)
	if err != nil {
		test.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	removed := uuid.NewV7().String()
	if _, err := conn.Exec(test.Context(), `INSERT INTO deadletter.messages (id, message_id, source_subscription, source_topic, event_id, type, published_at, payload)
		VALUES ($1, '1', 'removed-consumer', $2, $3, $4, now(), $5)`, uuid.NewV7().String(), auditSource.Topic, removed, events.TypeCalculationPerformed, []byte("old")); err != nil {
		test.Fatal(err)
	}

	operator := rig.iss.TokenWithRoles(test, "user-op", "demo", deadletter.OperatorRole)
	status, page := rig.do(operator, "GET", "/v1/dead-letters")
	items, _ := page["items"].([]any)
	if status != 200 || len(items) != 2 {
		test.Fatalf("list: %d %v", status, page)
	}
	ids := map[string]string{}
	for _, it := range items {
		letter := it.(map[string]any)
		if letter["source_topic"] != auditSource.Topic {
			test.Errorf("item %v: source_topic is not %s", letter, auditSource.Topic)
		}
		ids[fmt.Sprint(letter["source_subscription"])] = letter["id"].(string)
	}
	for _, sub := range []string{auditSource.Subscription, "removed-consumer"} {
		if status, got := rig.do(operator, "POST", "/v1/dead-letters/"+ids[sub]+"/replay"); status != 202 {
			test.Fatalf("replay %s: %d %v", sub, status, got)
		}
	}

	got := map[string]*pubsubpb.PubsubMessage{}
	for _, msg := range rig.pullReplays(auditWatch, 2) {
		got[msg.Attributes[events.AttrEventID]] = msg
	}
	if msg := got[eventID]; msg == nil || string(msg.Data) != string(poison) {
		test.Errorf("replay of the listed source: %v", got)
	}
	if msg := got[removed]; msg == nil || string(msg.Data) != "old" {
		test.Errorf("replay of the removed source: %v", got)
	}
	resp, err := rig.ps.GServer.Pull(test.Context(), &pubsubpb.PullRequest{Subscription: pubsubtest.SubscriptionName(watch), MaxMessages: 10})
	if err != nil || len(resp.ReceivedMessages) != 0 {
		test.Errorf("%d messages on calculations, %v; want none", len(resp.GetReceivedMessages()), err)
	}
}

// A dead letter that cannot be stored is nacked and stored on redelivery.
func TestAcceptanceStoreFailureIsRedelivered(test *testing.T) {
	rig := newHarness(test)
	if err := rig.start(); err != nil {
		test.Fatal(err)
	}
	conn, err := pgx.Connect(test.Context(), rig.db)
	if err != nil {
		test.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	if _, err := conn.Exec(test.Context(), "ALTER TABLE deadletter.messages ADD CONSTRAINT reject_all CHECK (false) NOT VALID"); err != nil {
		test.Fatal(err)
	}
	rig.ps.Publish(pubsubtest.TopicName(events.DeadLetterTopic(events.GameSubscription)), poison, map[string]string{events.AttrEventID: uuid.NewV7().String()})
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(rig.logs.String(), `"outcome":"failed"`); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			test.Fatalf("no failed store: %s", rig.logs.String())
		}
	}
	if _, err := conn.Exec(test.Context(), "ALTER TABLE deadletter.messages DROP CONSTRAINT reject_all"); err != nil {
		test.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(rig.logs.String(), `"outcome":"stored"`); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			test.Fatalf("not stored after redelivery: %s", rig.logs.String())
		}
	}
	var count int
	if err := conn.QueryRow(test.Context(), "SELECT count(*) FROM deadletter.messages").Scan(&count); err != nil || count != 1 {
		test.Errorf("rows %d, %v; want 1", count, err)
	}
}

func TestAcceptanceSubscriptionMissing(test *testing.T) {
	rig := newHarness(test)
	if _, err := rig.ps.GServer.DeleteSubscription(context.Background(), &pubsubpb.DeleteSubscriptionRequest{
		Subscription: pubsubtest.SubscriptionName(events.DeadLetterSubscription(events.GameSubscription)),
	}); err != nil {
		test.Fatal(err)
	}
	if err := rig.start(); err == nil || !strings.Contains(err.Error(), "does not exist") {
		test.Errorf("start: %v, want a missing subscription error", err)
	}
}

// A bulk replay answers per id over HTTP, publishes each replayed letter
// once, and holds its body to the contract.
func TestAcceptanceBulkReplay(test *testing.T) {
	rig := newHarness(test)
	if err := rig.start(); err != nil {
		test.Fatal(err)
	}
	eventID := uuid.NewV7()
	original := events.Attributes(eventID, events.TypeCalculationPerformed)
	rig.deadLetter(events.DeadLetterTopic(events.HistorySubscription), original, poison)
	rig.deadLetter(events.DeadLetterTopic(events.GameSubscription), original, poison)
	operator := rig.iss.TokenWithRoles(test, "user-op", "demo", deadletter.OperatorRole)
	const path, jsonType = "/v1/dead-letters/replay", "application/json"

	_, page := rig.do(operator, "GET", "/v1/dead-letters")
	ids := map[string]string{}
	for _, item := range page["items"].([]any) {
		letter := item.(map[string]any)
		ids[letter["source_subscription"].(string)] = letter["id"].(string)
	}
	hist, game, unknown := ids[events.HistorySubscription], ids[events.GameSubscription], uuid.NewV7().String()

	outcomes := func(body map[string]any) string {
		var out []string
		for _, item := range body["results"].([]any) {
			out = append(out, item.(map[string]any)["outcome"].(string))
		}
		return strings.Join(out, ",")
	}
	status, body := rig.send(operator, "POST", path, jsonType, fmt.Sprintf(`{"ids":[%q,%q]}`, hist, unknown))
	if status != 200 || outcomes(body) != "replayed,not_found" {
		test.Fatalf("first batch: %d %v", status, body)
	}
	status, body = rig.send(operator, "POST", path, jsonType, fmt.Sprintf(`{"ids":[%q,%q]}`, hist, game))
	if status != 200 || outcomes(body) != "already_replayed,replayed" {
		test.Fatalf("second batch: %d %v", status, body)
	}
	// Both sources read calculations, so the watch sees each replay once.
	for _, msg := range rig.pullReplays(watch, 2) {
		if msg.Attributes[events.AttrEventID] != eventID.String() || string(msg.Data) != string(poison) {
			test.Errorf("replayed %v %q", msg.Attributes, msg.Data)
		}
	}

	plain := rig.iss.Token(test, "user-2", "other")
	for _, tc := range []struct {
		name, token, contentType, body string
		status                         int
	}{
		{"no token", "", jsonType, `{"ids":["x"]}`, 401},
		{"no role", plain, jsonType, `{"ids":["x"]}`, 403},
		{"not json", operator, "text/plain", `{"ids":["x"]}`, 415},
		{"unknown member", operator, jsonType, `{"ids":["x"],"all":true}`, 400},
		{"empty", operator, jsonType, `{"ids":[]}`, 400},
		{"no ids", operator, jsonType, `{}`, 400},
	} {
		if status, body := rig.send(tc.token, "POST", path, tc.contentType, tc.body); status != tc.status || body["status"] != json.Number(fmt.Sprint(tc.status)) {
			test.Errorf("%s: %d %v, want %d", tc.name, status, body, tc.status)
		}
	}
	if logs := rig.logs.String(); strings.Contains(logs, "secret") || strings.Contains(logs, operator) {
		test.Errorf("logs hold the payload or the token: %s", logs)
	}
}

// Any signed-in user removes the dead letters that carry their user id,
// without the operator role; the others stay.
func TestAcceptanceRemoveMyDeadLetters(test *testing.T) {
	rig := newHarness(test)
	if err := rig.start(); err != nil {
		test.Fatal(err)
	}
	topic := events.DeadLetterTopic(events.HistorySubscription)
	attrs := events.Attributes(uuid.NewV7(), events.TypeCalculationPerformed)
	rig.deadLetter(topic, attrs, []byte(`{"user_id":"user-2","expression":"1+1"}`))
	rig.deadLetter(topic, attrs, []byte(`{"user_id":"user-3","expression":"1+1"}`))
	rig.deadLetter(topic, attrs, poison)
	if status, _ := rig.do("", "DELETE", "/v1/me/dead-letters"); status != 401 {
		test.Errorf("without a token: %d", status)
	}
	plain := rig.iss.Token(test, "user-2", "other")
	if status, body := rig.do(plain, "DELETE", "/v1/me/dead-letters"); status != 204 {
		test.Fatalf("remove: %d %v", status, body)
	}
	operator := rig.iss.TokenWithRoles(test, "user-op", "demo", deadletter.OperatorRole)
	if status, page := rig.do(operator, "GET", "/v1/dead-letters"); status != 200 || len(page["items"].([]any)) != 2 {
		test.Errorf("after removal: %d %v, want 2 left", status, page)
	}
	if strings.Contains(rig.logs.String(), "1+1") {
		test.Errorf("a payload was logged: %s", rig.logs.String())
	}
}
