package main

// Acceptance tests: run as main does, against a real Postgres (see
// internal/platform/pgtest) and the in-process Pub/Sub fake.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"cloud.google.com/go/pubsub/v2/apiv1/pubsubpb"
	"cloud.google.com/go/pubsub/v2/pstest"
	"github.com/jackc/pgx/v5"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth/authtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pgtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub/pubsubtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/settings/settingstest"
)

type harness struct {
	t      *testing.T
	base   string
	db     string
	ps     *pstest.Server
	logs   *syncBuffer
	iss    *authtest.Issuer
	cfg    *settingstest.Server
	level  *slog.LevelVar     // set by the runtime settings
	token  string             // sent with each request; empty sends none
	cancel context.CancelFunc // starts the shutdown
	stop   func() error       // cancels and returns run's error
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

func startHistory(t *testing.T) *harness {
	t.Helper()
	h := &harness{t: t, ps: pubsubtest.Start(t), db: pgtest.NewDatabase(t), logs: &syncBuffer{}, iss: authtest.Start(t), level: new(slog.LevelVar)}
	h.cfg = settingstest.Start(t)
	h.token = h.iss.Token(t, "user-1", "demo")
	logger := logging.New(h.logs, logging.Options{Level: h.level, Service: "history"})
	ctx, cancel := context.WithCancel(context.Background())
	addrc := make(chan net.Addr, 1)
	done := make(chan error, 1)
	cfg := config{Addr: "127.0.0.1:0", DatabaseURL: h.db, PubSubProjectID: pubsubtest.ProjectID, Auth: h.iss.Config(), ConfigURL: h.cfg.URL, level: h.level}
	go func() { done <- run(ctx, cfg, logger, func(a net.Addr) { addrc <- a }) }()
	h.cancel = cancel
	h.stop = sync.OnceValue(func() error { cancel(); return <-done })
	t.Cleanup(func() {
		if err := h.stop(); err != nil {
			t.Errorf("history: %v", err)
		}
	})
	select {
	case a := <-addrc:
		h.base = "http://" + a.String()
	case err := <-done:
		t.Fatalf("history did not start: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("history did not start in 30s")
	}
	return h
}

var base = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// calc is user-1's i-th calculation, one second older than the one before.
func calc(i int) events.CalculationPerformed {
	return events.CalculationPerformed{
		ID: uuid.NewV7(), UserID: "user-1", Expression: fmt.Sprintf("%d+0", i), Canonical: fmt.Sprintf("%d + 0", i), Result: fmt.Sprint(i),
		Exact: true, AngleUnit: "radians", Precision: 34, CreatedAt: base.Add(-time.Duration(i) * time.Second),
	}
}

// publish sends a message and returns its server id.
func (h *harness) publish(attrs map[string]string, data []byte) string {
	return h.ps.Publish("projects/"+pubsubtest.ProjectID+"/topics/"+events.Topic, data, attrs)
}

func (h *harness) publishEvent(eventID uuid.UUID, c events.CalculationPerformed) string {
	data, err := events.Encode(c)
	if err != nil {
		h.t.Fatal(err)
	}
	return h.publish(events.Attributes(eventID, events.TypeCalculationPerformed), data)
}

// waitFor polls the fake until cond holds for the message with id.
func (h *harness) waitFor(id string, cond func(*pstest.Message) bool) {
	h.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, m := range h.ps.Messages() {
			if m.ID == id && cond(m) {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.t.Fatalf("message %s: condition not met in 10s", id)
}

func acked(m *pstest.Message) bool { return m.Acks > 0 }

// deadLettered holds once the message was delivered as often as the
// dead-letter policy allows and never acked.
func deadLettered(m *pstest.Message) bool {
	return m.Deliveries >= pubsubtest.MaxDeliveryAttempts && m.Acks == 0
}

// rejected is the outcomes of a message that can never be consumed: one per delivery.
var rejected = slices.Repeat([]string{"rejected"}, pubsubtest.MaxDeliveryAttempts)

// waitForOutcomes waits until n messages were consumed.
func (h *harness) waitForOutcomes(n int) {
	h.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); len(h.outcomes()) < n; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			h.t.Fatalf("outcomes %v, want %d", h.outcomes(), n)
		}
	}
}

// outcomes returns the outcome of each consumed message, in log order.
func (h *harness) outcomes() []string {
	var out []string
	sc := bufio.NewScanner(strings.NewReader(h.logs.String()))
	for sc.Scan() {
		var line map[string]any
		if err := json.Unmarshal(sc.Bytes(), &line); err != nil {
			h.t.Fatalf("log line %q: %v", sc.Text(), err)
		}
		if line["message"] == "message consumed" {
			if line["service"] != "history" || line[events.AttrEventID] == nil || line[events.AttrType] == nil || line["delivery_attempt"] == nil {
				h.t.Errorf("log line without its fields: %v", line)
			}
			out = append(out, fmt.Sprint(line["outcome"]))
		}
	}
	return out
}

func (h *harness) do(method, path string) (int, map[string]any) {
	h.t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, h.base+path, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	if h.token != "" {
		req.Header.Set("Authorization", "Bearer "+h.token)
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
	return resp.StatusCode, out
}

// ids lists the ids on the first page of the history.
func (h *harness) ids() []string {
	h.t.Helper()
	status, page := h.do("GET", "/v1/calculations")
	if status != 200 {
		h.t.Fatalf("list: %d %v", status, page)
	}
	var out []string
	for _, it := range page["items"].([]any) {
		out = append(out, it.(map[string]any)["id"].(string))
	}
	return out
}

func TestAcceptanceEachUserSeesOwnHistory(t *testing.T) {
	h := startHistory(t)
	mine, theirs := calc(0), calc(1)
	theirs.UserID = "user-2"
	h.waitFor(h.publishEvent(uuid.NewV7(), mine), acked)
	h.waitFor(h.publishEvent(uuid.NewV7(), theirs), acked)

	if got := h.ids(); len(got) != 1 || got[0] != mine.ID.String() {
		t.Fatalf("user-1 lists %v, want only %s", got, mine.ID)
	}
	if status, _ := h.do("GET", "/v1/calculations/"+theirs.ID.String()); status != 404 {
		t.Errorf("another user's entry: %d, want 404", status)
	}
	if status, _ := h.do("DELETE", "/v1/calculations"); status != 204 {
		t.Fatalf("clear: %d", status)
	}
	h.token = h.iss.Token(t, "user-2", "other")
	if got := h.ids(); len(got) != 1 || got[0] != theirs.ID.String() {
		t.Errorf("user-2 lists %v after user-1 cleared, want %s", got, theirs.ID)
	}

	h.token = ""
	for _, r := range [][2]string{{"GET", "/v1/calculations"}, {"GET", "/v1/calculations/" + mine.ID.String()}, {"DELETE", "/v1/calculations"}} {
		if status, body := h.do(r[0], r[1]); status != 401 || body["status"] != json.Number("401") {
			t.Errorf("%s %s without a token: %d %v, want a 401 problem", r[0], r[1], status, body)
		}
	}
	if status, _ := h.do("GET", "/healthz"); status != 200 {
		t.Errorf("healthz without a token: %d", status)
	}
}

func TestAcceptanceEventBecomesEntry(t *testing.T) {
	h := startHistory(t)
	c := calc(0)
	c.Result = "1.000000000000000000000000000000000e-6144"
	h.waitFor(h.publishEvent(uuid.NewV7(), c), acked)

	status, got := h.do("GET", "/v1/calculations/"+c.ID.String())
	want := map[string]any{"id": c.ID.String(), "expression": "0+0", "canonical": "0 + 0", "result": c.Result,
		"exact": true, "angle_unit": "radians", "precision": json.Number("34"), "created_at": "2026-12-01T09:00:00Z"}
	if status != 200 || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("GET one: %d %v\nwant %v", status, got, want)
	}
	if ids := h.ids(); len(ids) != 1 || ids[0] != c.ID.String() {
		t.Errorf("list: %v", ids)
	}
	for _, id := range []string{uuid.NewV7().String(), "xyz"} {
		status, got := h.do("GET", "/v1/calculations/"+id)
		if status != 404 || got["detail"] != "no calculation has this id; it may not be recorded yet" || got["instance"] != "/v1/calculations/"+id {
			t.Errorf("GET %s: %d %v", id, status, got)
		}
	}
}

// Steps are stored as JSON and read back as sent; an entry without them, as
// from an event or a row older than steps, has no steps member.
func TestAcceptanceSteps(t *testing.T) {
	h := startHistory(t)
	with, without := calc(0), calc(1)
	with.Expression, with.Canonical, with.Result, with.Exact = "2*pi", "2 * pi", "6.2832", false
	with.Precision = 5
	with.Steps = []events.Step{{Text: "pi", Value: "3.1416", Exact: false}, {Text: "2 * pi", Value: "6.2832", Exact: false}}
	h.waitFor(h.publishEvent(uuid.NewV7(), with), acked)
	h.waitFor(h.publishEvent(uuid.NewV7(), without), acked)

	_, got := h.do("GET", "/v1/calculations/"+with.ID.String())
	want := `[map[exact:false text:pi value:3.1416] map[exact:false text:2 * pi value:6.2832]]`
	if fmt.Sprint(got["steps"]) != want {
		t.Errorf("steps %v, want %s", got["steps"], want)
	}
	_, got = h.do("GET", "/v1/calculations/"+without.ID.String())
	if _, ok := got["steps"]; ok {
		t.Errorf("entry without steps has %v", got["steps"])
	}
	_, page := h.do("GET", "/v1/calculations")
	items := page["items"].([]any)
	if len(items) != 2 || fmt.Sprint(items[0].(map[string]any)["steps"]) != want || items[1].(map[string]any)["steps"] != nil {
		t.Errorf("list: %v", items)
	}

	ctx := context.Background()
	conn, err := pgx.Connect(ctx, h.db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	var stored *string
	if err := conn.QueryRow(ctx, "SELECT steps::text FROM history.entries WHERE id = $1", without.ID).Scan(&stored); err != nil || stored != nil {
		t.Errorf("steps of an entry without them: %v, %v; want NULL", stored, err)
	}
}

func TestAcceptanceMessages(t *testing.T) {
	valid, err := events.Encode(calc(0))
	if err != nil {
		t.Fatal(err)
	}
	eventID := uuid.NewV7()
	ok := events.Attributes(eventID, events.TypeCalculationPerformed)
	type msg struct {
		attrs map[string]string
		data  []byte
	}
	tests := []struct {
		name     string
		msgs     []msg
		entries  int
		outcomes []string
	}{
		{"new", []msg{{ok, valid}}, 1, []string{"recorded"}},
		{"same event twice", []msg{{ok, valid}, {ok, valid}}, 1, []string{"recorded", "duplicate"}},
		// The deadletter service replays a dead letter with its event id, type
		// and payload only; history handled it before, so it is a duplicate.
		{"replay of a handled event", []msg{{ok, valid}, {map[string]string{events.AttrEventID: eventID.String(), events.AttrType: events.TypeCalculationPerformed}, valid}}, 1, []string{"recorded", "duplicate"}},
		{"same calculation, new event id", []msg{{ok, valid}, {events.Attributes(uuid.NewV7(), events.TypeCalculationPerformed), valid}}, 1, []string{"recorded", "recorded"}},
		// A rejected message is nacked until the dead-letter policy forwards it (ADR 0011).
		{"malformed data", []msg{{ok, []byte(`{"id":`)}}, 0, rejected},
		{"missing event id", []msg{{map[string]string{events.AttrType: events.TypeCalculationPerformed}, valid}}, 0, rejected},
		{"unknown type", []msg{{events.Attributes(eventID, "Other"), valid}}, 0, rejected},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := startHistory(t)
			// One at a time, so the outcomes are in order.
			for _, m := range tt.msgs {
				id := h.publish(m.attrs, m.data)
				if tt.outcomes[0] == "rejected" {
					h.waitFor(id, deadLettered)
					h.waitForOutcomes(len(tt.outcomes))
					continue
				}
				h.waitFor(id, acked)
			}
			if ids := h.ids(); len(ids) != tt.entries {
				t.Errorf("%d entries, want %d", len(ids), tt.entries)
			}
			if got := h.outcomes(); strings.Join(got, ",") != strings.Join(tt.outcomes, ",") {
				t.Errorf("outcomes %v, want %v", got, tt.outcomes)
			}
		})
	}
}

// A message history cannot consume is delivered five times, each logged with
// its attempt, and then forwarded to history's dead-letter topic.
func TestAcceptanceRejectedReachesTheDeadLetterTopic(t *testing.T) {
	h := startHistory(t)
	const watch = "watch-dead"
	if _, err := h.ps.GServer.CreateSubscription(t.Context(), &pubsubpb.Subscription{
		Name: pubsubtest.SubscriptionName(watch), Topic: pubsubtest.TopicName(events.HistoryDeadLetterTopic), AckDeadlineSeconds: 10,
	}); err != nil {
		t.Fatal(err)
	}
	eventID := uuid.NewV7().String()
	h.waitFor(h.publish(map[string]string{events.AttrEventID: eventID, events.AttrType: events.TypeCalculationPerformed}, []byte("not json")), deadLettered)
	h.waitForOutcomes(pubsubtest.MaxDeliveryAttempts)

	var attempts []string
	for line := range strings.Lines(h.logs.String()) {
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil && m["message"] == "message consumed" {
			if m["severity"] != "ERROR" || m[events.AttrEventID] != eventID {
				t.Errorf("log line %v", m)
			}
			attempts = append(attempts, fmt.Sprint(m["delivery_attempt"]))
		}
	}
	if strings.Join(attempts, ",") != "1,2,3,4,5" {
		t.Errorf("delivery attempts %v, want 1 to 5", attempts)
	}
	if strings.Contains(h.logs.String(), "not json") {
		t.Error("the payload is in the logs")
	}

	resp, err := h.ps.GServer.Pull(t.Context(), &pubsubpb.PullRequest{Subscription: pubsubtest.SubscriptionName(watch), MaxMessages: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.ReceivedMessages) == 0 {
		t.Fatal("nothing on the dead-letter topic")
	}
	if m := resp.ReceivedMessages[0].Message; m.Attributes[events.AttrEventID] != eventID || string(m.Data) != "not json" {
		t.Errorf("dead letter %v", m)
	}
}

func TestAcceptanceStoreFailureIsRedelivered(t *testing.T) {
	h := startHistory(t)
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, h.db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, "ALTER TABLE history.entries ADD CONSTRAINT reject_all CHECK (false) NOT VALID"); err != nil {
		t.Fatal(err)
	}

	c := calc(0)
	id := h.publishEvent(uuid.NewV7(), c)
	// Two failed stores, not two deliveries: a delivery counts before its
	// store runs, and that store must still meet the constraint.
	for deadline := time.Now().Add(10 * time.Second); len(h.outcomes()) < 2; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("outcomes %v, want two failures before the constraint goes", h.outcomes())
		}
	}
	if _, err := conn.Exec(ctx, "ALTER TABLE history.entries DROP CONSTRAINT reject_all"); err != nil {
		t.Fatal(err)
	}
	h.waitFor(id, acked)

	if ids := h.ids(); len(ids) != 1 || ids[0] != c.ID.String() {
		t.Errorf("after redelivery: %v", ids)
	}
	got := h.outcomes()
	if len(got) < 3 || got[0] != "failed" || got[len(got)-1] != "recorded" {
		t.Errorf("outcomes %v, want failures then recorded", got)
	}
	if !strings.Contains(h.logs.String(), `"severity":"ERROR"`) {
		t.Error("the failure is not logged at error level")
	}
}

func TestAcceptanceShutdownFinishesTheMessageInFlight(t *testing.T) {
	h := startHistory(t)
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, h.db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "LOCK TABLE history.entries IN SHARE MODE"); err != nil {
		t.Fatal(err)
	}

	c := calc(0)
	id := h.publishEvent(uuid.NewV7(), c)
	// pg_locks is live, unlike pg_stat_activity inside a transaction.
	const waiting = "SELECT count(*) FROM pg_locks WHERE NOT granted AND database = (SELECT oid FROM pg_database WHERE datname = current_database())"
	for n := 0; n == 0; {
		if err := tx.QueryRow(ctx, waiting).Scan(&n); err != nil {
			t.Fatal(err)
		}
	}
	h.cancel()
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := h.stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}

	h.waitFor(id, acked)
	var n int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM history.entries WHERE id = $1", c.ID).Scan(&n); err != nil || n != 1 {
		t.Errorf("entry rows %d, %v; want the message recorded", n, err)
	}
}

func TestAcceptanceClearKeepsProcessedEvents(t *testing.T) {
	h := startHistory(t)
	old, c := uuid.NewV7(), calc(0)
	h.waitFor(h.publishEvent(old, c), acked)

	if status, _ := h.do("DELETE", "/v1/calculations"); status != 204 {
		t.Fatalf("DELETE: %d", status)
	}
	if ids := h.ids(); len(ids) != 0 {
		t.Fatalf("after clear: %v", ids)
	}
	h.waitFor(h.publishEvent(old, c), acked)
	if ids := h.ids(); len(ids) != 0 {
		t.Errorf("a replayed event came back: %v", ids)
	}
	fresh := calc(1)
	h.waitFor(h.publishEvent(uuid.NewV7(), fresh), acked)
	if ids := h.ids(); len(ids) != 1 || ids[0] != fresh.ID.String() {
		t.Errorf("new event after clear: %v", ids)
	}
}

func TestAcceptancePages(t *testing.T) {
	h := startHistory(t)
	cs := []events.CalculationPerformed{calc(0), calc(1), calc(2), calc(3), calc(4)}
	// Two share a time, so the id breaks the tie.
	cs[2].CreatedAt = cs[1].CreatedAt
	if cs[2].ID.String() > cs[1].ID.String() {
		cs[1], cs[2] = cs[2], cs[1]
	}
	// Oldest first, to show the order is by calculation time, not arrival.
	for i := len(cs) - 1; i >= 0; i-- {
		h.waitFor(h.publishEvent(uuid.NewV7(), cs[i]), acked)
	}

	var seen []string
	path := "/v1/calculations?limit=2"
	for range 10 {
		status, page := h.do("GET", path)
		if status != 200 {
			t.Fatalf("list: %d %v", status, page)
		}
		for _, it := range page["items"].([]any) {
			seen = append(seen, it.(map[string]any)["id"].(string))
		}
		next, ok := page["next_cursor"].(string)
		if !ok {
			break
		}
		path = "/v1/calculations?limit=2&cursor=" + next
	}
	var want []string
	for _, c := range cs {
		want = append(want, c.ID.String())
	}
	if strings.Join(seen, ",") != strings.Join(want, ",") {
		t.Errorf("pages gave %v\nwant %v", seen, want)
	}
	if _, page := h.do("GET", "/v1/calculations?limit=5"); len(page["items"].([]any)) != 5 || page["next_cursor"] != nil {
		t.Errorf("exact page: %v", page)
	}

	for _, tt := range []struct{ query, field string }{
		{"limit=0", "limit"},
		{"limit=101", "limit"},
		{"cursor=abc", "cursor"},
	} {
		status, body := h.do("GET", "/v1/calculations?"+tt.query)
		errs, _ := body["errors"].([]any)
		if status != 400 || body["type"] != "urn:problem:calculator:validation" || len(errs) != 1 || errs[0].(map[string]any)["field"] != tt.field {
			t.Errorf("%s: %d %v", tt.query, status, body)
		}
	}
}

func TestAcceptanceHealth(t *testing.T) {
	h := startHistory(t)
	for _, p := range []string{"/healthz", "/readyz"} {
		if status, body := h.do("GET", p); status != 200 || body["status"] != "ok" {
			t.Errorf("%s: %d %v", p, status, body)
		}
	}
}

// log_level is a runtime setting: a change applies to the running service.
func TestAcceptanceRuntimeLogLevel(t *testing.T) {
	h := startHistory(t)
	if h.level.Level() != slog.LevelInfo {
		t.Fatalf("level at start %v", h.level.Level())
	}
	h.cfg.Set(t, map[string]string{"log_level": "error"})
	settingstest.Eventually(t, "the level applies", func() bool { return h.level.Level() == slog.LevelError })
}
