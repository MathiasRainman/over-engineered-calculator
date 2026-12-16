package main

// Acceptance tests: run as main does, with the real magnitude module,
// against a real Postgres (see internal/platform/pgtest) and the in-process
// Pub/Sub fake.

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

	"cloud.google.com/go/pubsub/v2/pstest"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth/authtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pgtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub/pubsubtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/settings/settingstest"
)

type harness struct {
	test *testing.T
	base string
	ps   *pstest.Server
	logs *syncBuffer
	iss  *authtest.Issuer
	cfg  *settingstest.Server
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

// startGame runs the service. pubsubtest does not create the game's
// subscription; the deployment does, so the test does too.
func startGame(test *testing.T) *harness {
	test.Helper()
	app := &harness{test: test, ps: pubsubtest.Start(test), logs: &syncBuffer{}, iss: authtest.Start(test), cfg: settingstest.Start(test)}
	if _, err := app.ps.GServer.CreateSubscription(test.Context(), pubsubtest.ConsumerSubscription(events.GameSubscription, events.DeadLetterTopic(events.GameSubscription))); err != nil {
		test.Fatal(err)
	}
	level := new(slog.LevelVar)
	logger := logging.New(app.logs, logging.Options{Level: level, Service: serviceName})
	ctx, cancel := context.WithCancel(context.Background())
	addrc := make(chan net.Addr, 1)
	done := make(chan error, 1)
	cfg := config{Addr: "127.0.0.1:0", DatabaseURL: pgtest.NewDatabase(test), PubSubProjectID: pubsubtest.ProjectID,
		Auth: app.iss.Config(), ConfigURL: app.cfg.URL, level: level}
	go func() { done <- run(ctx, cfg, logger, func(addr net.Addr) { addrc <- addr }) }()
	stop := sync.OnceValue(func() error { cancel(); return <-done })
	test.Cleanup(func() {
		if err := stop(); err != nil {
			test.Errorf("game: %v", err)
		}
	})
	select {
	case addr := <-addrc:
		app.base = "http://" + addr.String()
	case err := <-done:
		test.Fatalf("game did not start: %v", err)
	case <-time.After(30 * time.Second):
		test.Fatal("game did not start in 30s")
	}
	return app
}

func (app *harness) do(token, method, path, body string) (int, map[string]any) {
	app.test.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, app.base+path, strings.NewReader(body))
	if err != nil {
		app.test.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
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
		if err := json.Unmarshal(raw, &out); err != nil {
			app.test.Fatalf("%s %s: body %q: %v", method, path, raw, err)
		}
	}
	return resp.StatusCode, out
}

func (app *harness) publish(eventID uuid.UUID, event events.CalculationPerformed) {
	data, err := events.Encode(event)
	if err != nil {
		app.test.Fatal(err)
	}
	app.ps.Publish("projects/"+pubsubtest.ProjectID+"/topics/"+events.Topic, data, events.Attributes(eventID, events.TypeCalculationPerformed))
}

// consumed waits until count messages were consumed and returns their outcomes.
func (app *harness) consumed(count int) []string {
	app.test.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var out []string
		for line := range strings.Lines(app.logs.String()) {
			var entry map[string]any
			if json.Unmarshal([]byte(line), &entry) == nil && entry["message"] == "message consumed" {
				out = append(out, entry["outcome"].(string))
			}
		}
		if len(out) >= count {
			return out
		}
		time.Sleep(10 * time.Millisecond)
	}
	app.test.Fatalf("%d messages not consumed in 10s: %s", count, app.logs.String())
	return nil
}

func calculation(userID, result string, exact bool, created time.Time) events.CalculationPerformed {
	return events.CalculationPerformed{ID: uuid.NewV7(), UserID: userID, Expression: result, Canonical: result, Result: result,
		Exact: exact, AngleUnit: "radians", Precision: 34, CreatedAt: created}
}

func amount(st map[string]any, key string) map[string]any { return st[key].(map[string]any) }

func TestAcceptancePlay(test *testing.T) {
	app := startGame(test)
	if code, _ := app.do("", "GET", "/v1/game", ""); code != 401 {
		test.Fatalf("anonymous: %d", code)
	}
	tok := app.iss.Token(test, "user-1", "demo")
	code, st := app.do(tok, "GET", "/v1/game", "")
	if code != 200 || amount(st, "balance")["display"] != "0" || len(st["operators"].([]any)) != 11 {
		test.Fatalf("new game: %d %v", code, st)
	}
	time.Sleep(time.Second) // let the press allowance fill
	code, res := app.do(tok, "POST", "/v1/game/presses", `{"count":12}`)
	if code != 200 || res["accepted"].(float64) < 12 {
		test.Fatalf("press: %d %v", code, res)
	}
	code, st = app.do(tok, "POST", "/v1/game/purchases", `{"kind":"operator","id":"add"}`)
	if code != 200 || st["operators"].([]any)[0].(map[string]any)["owned"].(float64) != 1 {
		test.Fatalf("buy: %d %v", code, st)
	}
	if bal := amount(st, "balance"); bal["mantissa"].(float64) < 0 || !strings.HasPrefix(bal["display"].(string), "2.") {
		test.Errorf("balance after 12 presses and a 10-digit adder: %v", bal)
	}
	if code, problem := app.do(tok, "POST", "/v1/game/purchases", `{"kind":"operator","id":"svc"}`); code != 409 || problem["status"].(float64) != 409 {
		test.Errorf("undiscovered: %d %v", code, problem)
	}
	if code, _ := app.do(tok, "POST", "/v1/game/purchases", `{"kind":"operator","id":"add","price":0}`); code != 400 {
		test.Errorf("client-sent price accepted: %d", code)
	}
	if code, _ := app.do(tok, "POST", "/v1/game/refactor", ""); code != 409 {
		test.Errorf("early refactor: %d", code)
	}
	code, board := app.do(tok, "GET", "/v1/game/leaderboard?limit=5", "")
	if entries := board["entries"].([]any); code != 200 || len(entries) != 1 || entries[0].(map[string]any)["username"] != "demo" {
		test.Errorf("leaderboard: %d %v", code, board)
	}
}

// Events pay once whatever the order and however often they arrive.
func TestAcceptanceEventsAreIdempotentAndUnordered(test *testing.T) {
	app := startGame(test)
	newer := calculation("user-1", "4", true, time.Now())
	older := calculation("user-1", "0.3333", false, time.Now().Add(-time.Hour))
	id1, id2 := uuid.NewV7(), uuid.NewV7()
	app.publish(id1, newer)
	app.publish(id2, older)
	app.publish(id1, newer)
	app.publish(uuid.NewV7(), calculation("user-2", "1", true, time.Now()))
	out := app.consumed(4)
	credited, duplicate := 0, 0
	for _, outcome := range out {
		switch outcome {
		case "credited":
			credited++
		case "duplicate":
			duplicate++
		}
	}
	if credited != 3 || duplicate != 1 {
		test.Fatalf("outcomes %v", out)
	}
	code, st := app.do(app.iss.Token(test, "user-1", "demo"), "GET", "/v1/game", "")
	if code != 200 || st["calculations"].(float64) != 2 {
		test.Fatalf("game: %d %v", code, st)
	}
	// max(10×1, 25)×2 = 50 for the exact "4", 10×5 = 50 for the five digits of "0.3333".
	if bal := amount(st, "balance"); bal["mantissa"].(float64) != 1 || bal["exponent"].(float64) != 2 || bal["display"] != "100.000" {
		test.Errorf("balance %v, want 100", bal)
	}
	if count := len(st["achievements"].([]any)); count != 3 {
		test.Errorf("achievements %v", st["achievements"])
	}
}

// The places of the display texts, changed in the config service, apply to
// the next request of the running service, without a restart.
func TestAcceptanceRuntimePlaces(test *testing.T) {
	app := startGame(test)
	tok := app.iss.Token(test, "user-1", "demo")
	if code, st := app.do(tok, "GET", "/v1/game", ""); code != 200 || amount(st, "multiplier")["display"] != "1.000" {
		test.Fatalf("before: %d %v", code, st)
	}
	app.cfg.Set(test, map[string]string{"game.mantissa_places": "1"})
	settingstest.Eventually(test, "the places apply", func() bool {
		code, st := app.do(tok, "GET", "/v1/game", "")
		return code == 200 && amount(st, "multiplier")["display"] == "1.0"
	})
}

// A message the game cannot consume is nacked on each of its five deliveries
// (ADR 0011), each logged with its attempt, so Pub/Sub dead-letters it.
func TestAcceptanceRejectedIsNacked(test *testing.T) {
	app := startGame(test)
	dead := pubsubtest.WatchDeadLetters(test, app.ps, events.DeadLetterTopic(events.GameSubscription))
	eventID := uuid.NewV7().String()
	app.ps.Publish(pubsubtest.TopicName(events.Topic), []byte(`{"id":`), map[string]string{events.AttrEventID: eventID, events.AttrType: events.TypeCalculationPerformed})
	if out := app.consumed(pubsubtest.MaxDeliveryAttempts); strings.Join(out, ",") != "rejected,rejected,rejected,rejected,rejected" {
		test.Fatalf("outcomes %v", out)
	}
	var attempts []string
	for line := range strings.Lines(app.logs.String()) {
		var entry map[string]any
		if json.Unmarshal([]byte(line), &entry) == nil && entry["message"] == "message consumed" && entry[events.AttrEventID] == eventID {
			attempts = append(attempts, fmt.Sprint(entry["delivery_attempt"]))
		}
	}
	if strings.Join(attempts, ",") != "1,2,3,4,5" {
		test.Errorf("delivery attempts %v, want 1 to 5", attempts)
	}
	dead.Wait(test, []byte(`{"id":`))
}

// DELETE /v1/game removes the caller's game, and an event first delivered
// afterwards for a calculation made before it makes no player again.
func TestAcceptanceRemoveGame(test *testing.T) {
	app := startGame(test)
	if code, _ := app.do("", "DELETE", "/v1/game", ""); code != 401 {
		test.Fatalf("anonymous: %d", code)
	}
	token := app.iss.Token(test, "user-1", "demo")
	app.publish(uuid.NewV7(), calculation("user-1", "4", true, time.Now()))
	app.consumed(1)
	if code, _ := app.do(token, "DELETE", "/v1/game", ""); code != 204 {
		test.Fatalf("remove: %d", code)
	}
	if code, _ := app.do(token, "DELETE", "/v1/game", ""); code != 204 {
		test.Fatalf("remove again: %d", code)
	}
	app.publish(uuid.NewV7(), calculation("user-1", "5", true, time.Now().Add(-time.Minute)))
	if out := app.consumed(2); out[1] != "removed" {
		test.Fatalf("outcomes %v", out)
	}
	code, st := app.do(token, "GET", "/v1/game", "")
	if code != 200 || st["calculations"].(float64) != 0 || len(st["achievements"].([]any)) != 0 {
		test.Fatalf("game after removal: %d %v", code, st)
	}
}
