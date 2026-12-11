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
	test   *testing.T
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
	mu  sync.Mutex
	buf bytes.Buffer
}

func (buf *syncBuffer) Write(data []byte) (int, error) {
	buf.mu.Lock()
	defer buf.mu.Unlock()
	return buf.buf.Write(data)
}

func (buf *syncBuffer) String() string {
	buf.mu.Lock()
	defer buf.mu.Unlock()
	return buf.buf.String()
}

func startHistory(test *testing.T) *harness {
	test.Helper()
	app := &harness{test: test, ps: pubsubtest.Start(test), db: pgtest.NewDatabase(test), logs: &syncBuffer{}, iss: authtest.Start(test), level: new(slog.LevelVar)}
	app.cfg = settingstest.Start(test)
	app.token = app.iss.Token(test, "user-1", "demo")
	logger := logging.New(app.logs, logging.Options{Level: app.level, Service: "history"})
	ctx, cancel := context.WithCancel(context.Background())
	addrc := make(chan net.Addr, 1)
	done := make(chan error, 1)
	cfg := config{Addr: "127.0.0.1:0", DatabaseURL: app.db, PubSubProjectID: pubsubtest.ProjectID, Auth: app.iss.Config(), ConfigURL: app.cfg.URL, level: app.level}
	go func() { done <- run(ctx, cfg, logger, func(addr net.Addr) { addrc <- addr }) }()
	app.cancel = cancel
	app.stop = sync.OnceValue(func() error { cancel(); return <-done })
	test.Cleanup(func() {
		if err := app.stop(); err != nil {
			test.Errorf("history: %v", err)
		}
	})
	select {
	case addr := <-addrc:
		app.base = "http://" + addr.String()
	case err := <-done:
		test.Fatalf("history did not start: %v", err)
	case <-time.After(30 * time.Second):
		test.Fatal("history did not start in 30s")
	}
	return app
}

var base = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// calc is user-1's idx-th calculation, one second older than the one before.
func calc(idx int) events.CalculationPerformed {
	return events.CalculationPerformed{
		ID: uuid.NewV7(), UserID: "user-1", Expression: fmt.Sprintf("%d+0", idx), Canonical: fmt.Sprintf("%d + 0", idx), Result: fmt.Sprint(idx),
		Exact: true, AngleUnit: "radians", Precision: 34, CreatedAt: base.Add(-time.Duration(idx) * time.Second),
	}
}

// publish sends a message and returns its server id.
func (app *harness) publish(attrs map[string]string, data []byte) string {
	return app.ps.Publish("projects/"+pubsubtest.ProjectID+"/topics/"+events.Topic, data, attrs)
}

func (app *harness) publishEvent(eventID uuid.UUID, event events.CalculationPerformed) string {
	data, err := events.Encode(event)
	if err != nil {
		app.test.Fatal(err)
	}
	return app.publish(events.Attributes(eventID, events.TypeCalculationPerformed), data)
}

// waitFor polls the fake until cond holds for the message with id.
func (app *harness) waitFor(id string, cond func(*pstest.Message) bool) {
	app.test.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, msg := range app.ps.Messages() {
			if msg.ID == id && cond(msg) {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	app.test.Fatalf("message %s: condition not met in 10s", id)
}

func acked(msg *pstest.Message) bool { return msg.Acks > 0 }

// rejected is the outcomes of a message that can never be consumed: one per delivery.
var rejected = slices.Repeat([]string{"rejected"}, pubsubtest.MaxDeliveryAttempts)

// waitForOutcomes waits until count messages were consumed.
func (app *harness) waitForOutcomes(count int) {
	app.test.Helper()
	for deadline := time.Now().Add(10 * time.Second); len(app.outcomes()) < count; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			app.test.Fatalf("outcomes %v, want %d", app.outcomes(), count)
		}
	}
}

// outcomes returns the outcome of each consumed message, in log order.
func (app *harness) outcomes() []string {
	var out []string
	sc := bufio.NewScanner(strings.NewReader(app.logs.String()))
	for sc.Scan() {
		var line map[string]any
		if err := json.Unmarshal(sc.Bytes(), &line); err != nil {
			app.test.Fatalf("log line %q: %v", sc.Text(), err)
		}
		if line["message"] == "message consumed" {
			if line["service"] != "history" || line[events.AttrEventID] == nil || line[events.AttrType] == nil || line["delivery_attempt"] == nil {
				app.test.Errorf("log line without its fields: %v", line)
			}
			out = append(out, fmt.Sprint(line["outcome"]))
		}
	}
	return out
}

func (app *harness) do(method, path string) (int, map[string]any) {
	app.test.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, app.base+path, nil)
	if err != nil {
		app.test.Fatal(err)
	}
	if app.token != "" {
		req.Header.Set("Authorization", "Bearer "+app.token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		app.test.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		app.test.Fatal(err)
	}
	var out map[string]any
	if len(bytes.TrimSpace(raw)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&out); err != nil {
			app.test.Fatalf("%s %s: body %q: %v", method, path, raw, err)
		}
	}
	return resp.StatusCode, out
}

// ids lists the ids on the first page of the history.
func (app *harness) ids() []string {
	app.test.Helper()
	status, page := app.do("GET", "/v1/calculations")
	if status != 200 {
		app.test.Fatalf("list: %d %v", status, page)
	}
	var out []string
	for _, it := range page["items"].([]any) {
		out = append(out, it.(map[string]any)["id"].(string))
	}
	return out
}

func TestAcceptanceEachUserSeesOwnHistory(test *testing.T) {
	app := startHistory(test)
	mine, theirs := calc(0), calc(1)
	theirs.UserID = "user-2"
	app.waitFor(app.publishEvent(uuid.NewV7(), mine), acked)
	app.waitFor(app.publishEvent(uuid.NewV7(), theirs), acked)

	if got := app.ids(); len(got) != 1 || got[0] != mine.ID.String() {
		test.Fatalf("user-1 lists %v, want only %s", got, mine.ID)
	}
	if status, _ := app.do("GET", "/v1/calculations/"+theirs.ID.String()); status != 404 {
		test.Errorf("another user's entry: %d, want 404", status)
	}
	if status, _ := app.do("DELETE", "/v1/calculations"); status != 204 {
		test.Fatalf("clear: %d", status)
	}
	app.token = app.iss.Token(test, "user-2", "other")
	if got := app.ids(); len(got) != 1 || got[0] != theirs.ID.String() {
		test.Errorf("user-2 lists %v after user-1 cleared, want %s", got, theirs.ID)
	}

	app.token = ""
	for _, route := range [][2]string{{"GET", "/v1/calculations"}, {"GET", "/v1/calculations/" + mine.ID.String()}, {"DELETE", "/v1/calculations"}} {
		if status, body := app.do(route[0], route[1]); status != 401 || body["status"] != json.Number("401") {
			test.Errorf("%s %s without a token: %d %v, want a 401 problem", route[0], route[1], status, body)
		}
	}
	if status, _ := app.do("GET", "/healthz"); status != 200 {
		test.Errorf("healthz without a token: %d", status)
	}
}

func TestAcceptanceEventBecomesEntry(test *testing.T) {
	app := startHistory(test)
	event := calc(0)
	event.Result = "1.000000000000000000000000000000000e-6144"
	app.waitFor(app.publishEvent(uuid.NewV7(), event), acked)

	status, got := app.do("GET", "/v1/calculations/"+event.ID.String())
	want := map[string]any{"id": event.ID.String(), "expression": "0+0", "canonical": "0 + 0", "result": event.Result,
		"exact": true, "angle_unit": "radians", "precision": json.Number("34"), "created_at": "2026-12-01T09:00:00Z"}
	if status != 200 || fmt.Sprint(got) != fmt.Sprint(want) {
		test.Errorf("GET one: %d %v\nwant %v", status, got, want)
	}
	if ids := app.ids(); len(ids) != 1 || ids[0] != event.ID.String() {
		test.Errorf("list: %v", ids)
	}
	for _, id := range []string{uuid.NewV7().String(), "xyz"} {
		status, got := app.do("GET", "/v1/calculations/"+id)
		if status != 404 || got["detail"] != "no calculation has this id; it may not be recorded yet" || got["instance"] != "/v1/calculations/"+id {
			test.Errorf("GET %s: %d %v", id, status, got)
		}
	}
}

// Steps are stored as JSON and read back as sent; an entry without them, as
// from an event or a row older than steps, has no steps member.
func TestAcceptanceSteps(test *testing.T) {
	app := startHistory(test)
	with, without := calc(0), calc(1)
	with.Expression, with.Canonical, with.Result, with.Exact = "2*pi", "2 * pi", "6.2832", false
	with.Precision = 5
	with.Steps = []events.Step{{Text: "pi", Value: "3.1416", Exact: false}, {Text: "2 * pi", Value: "6.2832", Exact: false}}
	app.waitFor(app.publishEvent(uuid.NewV7(), with), acked)
	app.waitFor(app.publishEvent(uuid.NewV7(), without), acked)

	_, got := app.do("GET", "/v1/calculations/"+with.ID.String())
	want := `[map[exact:false text:pi value:3.1416] map[exact:false text:2 * pi value:6.2832]]`
	if fmt.Sprint(got["steps"]) != want {
		test.Errorf("steps %v, want %s", got["steps"], want)
	}
	_, got = app.do("GET", "/v1/calculations/"+without.ID.String())
	if _, ok := got["steps"]; ok {
		test.Errorf("entry without steps has %v", got["steps"])
	}
	_, page := app.do("GET", "/v1/calculations")
	items := page["items"].([]any)
	if len(items) != 2 || fmt.Sprint(items[0].(map[string]any)["steps"]) != want || items[1].(map[string]any)["steps"] != nil {
		test.Errorf("list: %v", items)
	}

	ctx := context.Background()
	conn, err := pgx.Connect(ctx, app.db)
	if err != nil {
		test.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	var stored *string
	if err := conn.QueryRow(ctx, "SELECT steps::text FROM history.entries WHERE id = $1", without.ID).Scan(&stored); err != nil || stored != nil {
		test.Errorf("steps of an entry without them: %v, %v; want NULL", stored, err)
	}
}

func TestAcceptanceMessages(test *testing.T) {
	valid, err := events.Encode(calc(0))
	if err != nil {
		test.Fatal(err)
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
		test.Run(tt.name, func(test *testing.T) {
			app := startHistory(test)
			dead := pubsubtest.WatchDeadLetters(test, app.ps, events.DeadLetterTopic(events.HistorySubscription))
			// One at a time, so the outcomes are in order.
			for _, message := range tt.msgs {
				id := app.publish(message.attrs, message.data)
				if tt.outcomes[0] == "rejected" {
					dead.Wait(test, message.data)
					app.waitForOutcomes(len(tt.outcomes))
					continue
				}
				app.waitFor(id, acked)
			}
			if ids := app.ids(); len(ids) != tt.entries {
				test.Errorf("%d entries, want %d", len(ids), tt.entries)
			}
			if got := app.outcomes(); strings.Join(got, ",") != strings.Join(tt.outcomes, ",") {
				test.Errorf("outcomes %v, want %v", got, tt.outcomes)
			}
		})
	}
}

// A message history cannot consume is delivered five times, each logged with
// its attempt, and then forwarded to history's dead-letter topic.
func TestAcceptanceRejectedReachesTheDeadLetterTopic(test *testing.T) {
	app := startHistory(test)
	dead := pubsubtest.WatchDeadLetters(test, app.ps, events.DeadLetterTopic(events.HistorySubscription))
	eventID := uuid.NewV7().String()
	app.publish(map[string]string{events.AttrEventID: eventID, events.AttrType: events.TypeCalculationPerformed}, []byte("not json"))
	letter := dead.Wait(test, []byte("not json"))
	app.waitForOutcomes(pubsubtest.MaxDeliveryAttempts)

	var attempts []string
	for line := range strings.Lines(app.logs.String()) {
		var entry map[string]any
		if json.Unmarshal([]byte(line), &entry) == nil && entry["message"] == "message consumed" {
			if entry["severity"] != "ERROR" || entry[events.AttrEventID] != eventID {
				test.Errorf("log line %v", entry)
			}
			attempts = append(attempts, fmt.Sprint(entry["delivery_attempt"]))
		}
	}
	if strings.Join(attempts, ",") != "1,2,3,4,5" {
		test.Errorf("delivery attempts %v, want 1 to 5", attempts)
	}
	if strings.Contains(app.logs.String(), "not json") {
		test.Error("the payload is in the logs")
	}

	if letter.Attributes[events.AttrEventID] != eventID {
		test.Errorf("dead letter %v", letter)
	}
}

func TestAcceptanceStoreFailureIsRedelivered(test *testing.T) {
	app := startHistory(test)
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, app.db)
	if err != nil {
		test.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, "ALTER TABLE history.entries ADD CONSTRAINT reject_all CHECK (false) NOT VALID"); err != nil {
		test.Fatal(err)
	}

	event := calc(0)
	id := app.publishEvent(uuid.NewV7(), event)
	// Two failed stores, not two deliveries: a delivery counts before its
	// store runs, and that store must still meet the constraint.
	for deadline := time.Now().Add(10 * time.Second); len(app.outcomes()) < 2; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			test.Fatalf("outcomes %v, want two failures before the constraint goes", app.outcomes())
		}
	}
	if _, err := conn.Exec(ctx, "ALTER TABLE history.entries DROP CONSTRAINT reject_all"); err != nil {
		test.Fatal(err)
	}
	app.waitFor(id, acked)

	if ids := app.ids(); len(ids) != 1 || ids[0] != event.ID.String() {
		test.Errorf("after redelivery: %v", ids)
	}
	got := app.outcomes()
	if len(got) < 3 || got[0] != "failed" || got[len(got)-1] != "recorded" {
		test.Errorf("outcomes %v, want failures then recorded", got)
	}
	if !strings.Contains(app.logs.String(), `"severity":"ERROR"`) {
		test.Error("the failure is not logged at error level")
	}
}

func TestAcceptanceShutdownFinishesTheMessageInFlight(test *testing.T) {
	app := startHistory(test)
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, app.db)
	if err != nil {
		test.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	tx, err := conn.Begin(ctx)
	if err != nil {
		test.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "LOCK TABLE history.entries IN SHARE MODE"); err != nil {
		test.Fatal(err)
	}

	event := calc(0)
	id := app.publishEvent(uuid.NewV7(), event)
	// pg_locks is live, unlike pg_stat_activity inside a transaction.
	const waiting = "SELECT count(*) FROM pg_locks WHERE NOT granted AND database = (SELECT oid FROM pg_database WHERE datname = current_database())"
	for count := 0; count == 0; {
		if err := tx.QueryRow(ctx, waiting).Scan(&count); err != nil {
			test.Fatal(err)
		}
	}
	app.cancel()
	if err := tx.Commit(ctx); err != nil {
		test.Fatal(err)
	}
	if err := app.stop(); err != nil {
		test.Fatalf("stop: %v", err)
	}

	app.waitFor(id, acked)
	var count int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM history.entries WHERE id = $1", event.ID).Scan(&count); err != nil || count != 1 {
		test.Errorf("entry rows %d, %v; want the message recorded", count, err)
	}
}

func TestAcceptanceClearKeepsProcessedEvents(test *testing.T) {
	app := startHistory(test)
	old, event := uuid.NewV7(), calc(0)
	app.waitFor(app.publishEvent(old, event), acked)

	if status, _ := app.do("DELETE", "/v1/calculations"); status != 204 {
		test.Fatalf("DELETE: %d", status)
	}
	if ids := app.ids(); len(ids) != 0 {
		test.Fatalf("after clear: %v", ids)
	}
	app.waitFor(app.publishEvent(old, event), acked)
	if ids := app.ids(); len(ids) != 0 {
		test.Errorf("a replayed event came back: %v", ids)
	}
	fresh := calc(1)
	fresh.CreatedAt = time.Now().UTC().Truncate(time.Microsecond) // made after the clear
	app.waitFor(app.publishEvent(uuid.NewV7(), fresh), acked)
	if ids := app.ids(); len(ids) != 1 || ids[0] != fresh.ID.String() {
		test.Errorf("new event after clear: %v", ids)
	}
}

// An event first delivered after a clear, for a calculation made before it,
// writes no entry: the clear holds whatever order the events arrive in.
func TestAcceptanceLateEventAfterClear(test *testing.T) {
	app := startHistory(test)
	app.waitFor(app.publishEvent(uuid.NewV7(), calc(0)), acked)
	if status, _ := app.do("DELETE", "/v1/calculations"); status != 204 {
		test.Fatalf("DELETE: %d", status)
	}
	app.waitFor(app.publishEvent(uuid.NewV7(), calc(1)), acked)
	if ids := app.ids(); len(ids) != 0 {
		test.Errorf("a late event came back after the clear: %v", ids)
	}
	if got := app.outcomes(); !slices.Equal(got, []string{"recorded", "cleared"}) {
		test.Errorf("outcomes %v", got)
	}
	other := calc(2)
	other.UserID = "user-2"
	app.waitFor(app.publishEvent(uuid.NewV7(), other), acked)
	app.token = app.iss.Token(test, "user-2", "other")
	if ids := app.ids(); len(ids) != 1 || ids[0] != other.ID.String() {
		test.Errorf("another user's entry after user-1 cleared: %v", ids)
	}
}

func TestAcceptancePages(test *testing.T) {
	app := startHistory(test)
	cs := []events.CalculationPerformed{calc(0), calc(1), calc(2), calc(3), calc(4)}
	// Two share a time, so the id breaks the tie.
	cs[2].CreatedAt = cs[1].CreatedAt
	if cs[2].ID.String() > cs[1].ID.String() {
		cs[1], cs[2] = cs[2], cs[1]
	}
	// Oldest first, to show the order is by calculation time, not arrival.
	for idx := len(cs) - 1; idx >= 0; idx-- {
		app.waitFor(app.publishEvent(uuid.NewV7(), cs[idx]), acked)
	}

	var seen []string
	path := "/v1/calculations?limit=2"
	for range 10 {
		status, page := app.do("GET", path)
		if status != 200 {
			test.Fatalf("list: %d %v", status, page)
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
	for _, event := range cs {
		want = append(want, event.ID.String())
	}
	if strings.Join(seen, ",") != strings.Join(want, ",") {
		test.Errorf("pages gave %v\nwant %v", seen, want)
	}
	if _, page := app.do("GET", "/v1/calculations?limit=5"); len(page["items"].([]any)) != 5 || page["next_cursor"] != nil {
		test.Errorf("exact page: %v", page)
	}

	for _, tt := range []struct{ query, field string }{
		{"limit=0", "limit"},
		{"limit=101", "limit"},
		{"cursor=abc", "cursor"},
	} {
		status, body := app.do("GET", "/v1/calculations?"+tt.query)
		errs, _ := body["errors"].([]any)
		if status != 400 || body["type"] != "urn:problem:calculator:validation" || len(errs) != 1 || errs[0].(map[string]any)["field"] != tt.field {
			test.Errorf("%s: %d %v", tt.query, status, body)
		}
	}
}

func TestAcceptanceHealth(test *testing.T) {
	app := startHistory(test)
	for _, path := range []string{"/healthz", "/readyz"} {
		if status, body := app.do("GET", path); status != 200 || body["status"] != "ok" {
			test.Errorf("%s: %d %v", path, status, body)
		}
	}
}

// log_level is a runtime setting: a change applies to the running service.
func TestAcceptanceRuntimeLogLevel(test *testing.T) {
	app := startHistory(test)
	if app.level.Level() != slog.LevelInfo {
		test.Fatalf("level at start %v", app.level.Level())
	}
	app.cfg.Set(test, map[string]string{"log_level": "error"})
	settingstest.Eventually(test, "the level applies", func() bool { return app.level.Level() == slog.LevelError })
}
