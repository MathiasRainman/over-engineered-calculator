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
	t    *testing.T
	base string
	ps   *pstest.Server
	logs *syncBuffer
	iss  *authtest.Issuer
	cfg  *settingstest.Server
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

// startGame runs the service. pubsubtest does not create the game's
// subscription; the deployment does, so the test does too.
func startGame(t *testing.T) *harness {
	t.Helper()
	h := &harness{t: t, ps: pubsubtest.Start(t), logs: &syncBuffer{}, iss: authtest.Start(t), cfg: settingstest.Start(t)}
	if _, err := h.ps.GServer.CreateSubscription(t.Context(), pubsubtest.ConsumerSubscription(events.GameSubscription, events.DeadLetterTopic(events.GameSubscription))); err != nil {
		t.Fatal(err)
	}
	level := new(slog.LevelVar)
	logger := logging.New(h.logs, logging.Options{Level: level, Service: serviceName})
	ctx, cancel := context.WithCancel(context.Background())
	addrc := make(chan net.Addr, 1)
	done := make(chan error, 1)
	cfg := config{Addr: "127.0.0.1:0", DatabaseURL: pgtest.NewDatabase(t), PubSubProjectID: pubsubtest.ProjectID,
		Auth: h.iss.Config(), ConfigURL: h.cfg.URL, level: level}
	go func() { done <- run(ctx, cfg, logger, func(a net.Addr) { addrc <- a }) }()
	stop := sync.OnceValue(func() error { cancel(); return <-done })
	t.Cleanup(func() {
		if err := stop(); err != nil {
			t.Errorf("game: %v", err)
		}
	})
	select {
	case a := <-addrc:
		h.base = "http://" + a.String()
	case err := <-done:
		t.Fatalf("game did not start: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("game did not start in 30s")
	}
	return h
}

func (h *harness) do(token, method, path, body string) (int, map[string]any) {
	h.t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, h.base+path, strings.NewReader(body))
	if err != nil {
		h.t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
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
		if err := json.Unmarshal(raw, &out); err != nil {
			h.t.Fatalf("%s %s: body %q: %v", method, path, raw, err)
		}
	}
	return resp.StatusCode, out
}

func (h *harness) publish(eventID uuid.UUID, c events.CalculationPerformed) {
	data, err := events.Encode(c)
	if err != nil {
		h.t.Fatal(err)
	}
	h.ps.Publish("projects/"+pubsubtest.ProjectID+"/topics/"+events.Topic, data, events.Attributes(eventID, events.TypeCalculationPerformed))
}

// consumed waits until n messages were consumed and returns their outcomes.
func (h *harness) consumed(n int) []string {
	h.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var out []string
		for line := range strings.Lines(h.logs.String()) {
			var m map[string]any
			if json.Unmarshal([]byte(line), &m) == nil && m["message"] == "message consumed" {
				out = append(out, m["outcome"].(string))
			}
		}
		if len(out) >= n {
			return out
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.t.Fatalf("%d messages not consumed in 10s: %s", n, h.logs.String())
	return nil
}

func calculation(userID, result string, exact bool, created time.Time) events.CalculationPerformed {
	return events.CalculationPerformed{ID: uuid.NewV7(), UserID: userID, Expression: result, Canonical: result, Result: result,
		Exact: exact, AngleUnit: "radians", Precision: 34, CreatedAt: created}
}

func amount(st map[string]any, key string) map[string]any { return st[key].(map[string]any) }

func TestAcceptancePlay(t *testing.T) {
	h := startGame(t)
	if code, _ := h.do("", "GET", "/v1/game", ""); code != 401 {
		t.Fatalf("anonymous: %d", code)
	}
	tok := h.iss.Token(t, "user-1", "demo")
	code, st := h.do(tok, "GET", "/v1/game", "")
	if code != 200 || amount(st, "balance")["display"] != "0" || len(st["operators"].([]any)) != 8 {
		t.Fatalf("new game: %d %v", code, st)
	}
	time.Sleep(time.Second) // let the press allowance fill
	code, res := h.do(tok, "POST", "/v1/game/presses", `{"count":12}`)
	if code != 200 || res["accepted"].(float64) < 12 {
		t.Fatalf("press: %d %v", code, res)
	}
	code, st = h.do(tok, "POST", "/v1/game/purchases", `{"kind":"operator","id":"add"}`)
	if code != 200 || st["operators"].([]any)[0].(map[string]any)["owned"].(float64) != 1 {
		t.Fatalf("buy: %d %v", code, st)
	}
	if b := amount(st, "balance"); b["mantissa"].(float64) < 0 || !strings.HasPrefix(b["display"].(string), "2.") {
		t.Errorf("balance after 12 presses and a 10-digit adder: %v", b)
	}
	if code, p := h.do(tok, "POST", "/v1/game/purchases", `{"kind":"operator","id":"svc"}`); code != 409 || p["status"].(float64) != 409 {
		t.Errorf("undiscovered: %d %v", code, p)
	}
	if code, _ := h.do(tok, "POST", "/v1/game/purchases", `{"kind":"operator","id":"add","price":0}`); code != 400 {
		t.Errorf("client-sent price accepted: %d", code)
	}
	if code, _ := h.do(tok, "POST", "/v1/game/refactor", ""); code != 409 {
		t.Errorf("early refactor: %d", code)
	}
	code, board := h.do(tok, "GET", "/v1/game/leaderboard?limit=5", "")
	if e := board["entries"].([]any); code != 200 || len(e) != 1 || e[0].(map[string]any)["username"] != "demo" {
		t.Errorf("leaderboard: %d %v", code, board)
	}
}

// Events pay once whatever the order and however often they arrive.
func TestAcceptanceEventsAreIdempotentAndUnordered(t *testing.T) {
	h := startGame(t)
	newer := calculation("user-1", "4", true, time.Now())
	older := calculation("user-1", "0.3333", false, time.Now().Add(-time.Hour))
	id1, id2 := uuid.NewV7(), uuid.NewV7()
	h.publish(id1, newer)
	h.publish(id2, older)
	h.publish(id1, newer)
	h.publish(uuid.NewV7(), calculation("user-2", "1", true, time.Now()))
	out := h.consumed(4)
	credited, duplicate := 0, 0
	for _, o := range out {
		switch o {
		case "credited":
			credited++
		case "duplicate":
			duplicate++
		}
	}
	if credited != 3 || duplicate != 1 {
		t.Fatalf("outcomes %v", out)
	}
	code, st := h.do(h.iss.Token(t, "user-1", "demo"), "GET", "/v1/game", "")
	if code != 200 || st["calculations"].(float64) != 2 {
		t.Fatalf("game: %d %v", code, st)
	}
	// max(10×1, 25)×2 = 50 for the exact "4", 10×5 = 50 for the five digits of "0.3333".
	if b := amount(st, "balance"); b["mantissa"].(float64) != 1 || b["exponent"].(float64) != 2 || b["display"] != "100.000" {
		t.Errorf("balance %v, want 100", b)
	}
	if n := len(st["achievements"].([]any)); n != 3 {
		t.Errorf("achievements %v", st["achievements"])
	}
}

// The places of the display texts, changed in the config service, apply to
// the next request of the running service, without a restart.
func TestAcceptanceRuntimePlaces(t *testing.T) {
	h := startGame(t)
	tok := h.iss.Token(t, "user-1", "demo")
	if code, st := h.do(tok, "GET", "/v1/game", ""); code != 200 || amount(st, "multiplier")["display"] != "1.000" {
		t.Fatalf("before: %d %v", code, st)
	}
	h.cfg.Set(t, map[string]string{"game.mantissa_places": "1"})
	settingstest.Eventually(t, "the places apply", func() bool {
		code, st := h.do(tok, "GET", "/v1/game", "")
		return code == 200 && amount(st, "multiplier")["display"] == "1.0"
	})
}

// A message the game cannot consume is nacked on each of its five deliveries
// (ADR 0011), each logged with its attempt, so Pub/Sub dead-letters it.
func TestAcceptanceRejectedIsNacked(t *testing.T) {
	h := startGame(t)
	dead := pubsubtest.WatchDeadLetters(t, h.ps, events.DeadLetterTopic(events.GameSubscription))
	eventID := uuid.NewV7().String()
	h.ps.Publish(pubsubtest.TopicName(events.Topic), []byte(`{"id":`), map[string]string{events.AttrEventID: eventID, events.AttrType: events.TypeCalculationPerformed})
	if out := h.consumed(pubsubtest.MaxDeliveryAttempts); strings.Join(out, ",") != "rejected,rejected,rejected,rejected,rejected" {
		t.Fatalf("outcomes %v", out)
	}
	var attempts []string
	for line := range strings.Lines(h.logs.String()) {
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil && m["message"] == "message consumed" && m[events.AttrEventID] == eventID {
			attempts = append(attempts, fmt.Sprint(m["delivery_attempt"]))
		}
	}
	if strings.Join(attempts, ",") != "1,2,3,4,5" {
		t.Errorf("delivery attempts %v, want 1 to 5", attempts)
	}
	dead.Wait(t, []byte(`{"id":`))
}
