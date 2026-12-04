package main

// Acceptance tests: the real wiring over HTTP against a real Postgres (see
// internal/platform/pgtest) and the in-process Pub/Sub fake.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"cloud.google.com/go/pubsub/v2/apiv1/pubsubpb"
	"cloud.google.com/go/pubsub/v2/pstest"
	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/calculate"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth/authtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pgtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/postgres"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub/pubsubtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/settings/settingstest"
)

type service struct {
	t    *testing.T
	base string
	db   *pgx.Conn
	ps   *pstest.Server
	logs *syncBuffer
	iss  *authtest.Issuer
	cfg  *settingstest.Server
	// settingsStart shortens the wait for the config service.
	settingsStart time.Duration
	// token is sent with each post; empty posts anonymously.
	token string
}

// newService prepares a fresh database and Pub/Sub fake; start runs the service on them.
func newService(t *testing.T) *service {
	t.Helper()
	dbURL := pgtest.NewDatabase(t)
	conn, err := pgx.Connect(context.Background(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	iss := authtest.Start(t)
	return &service{t: t, db: conn, ps: pubsubtest.Start(t), logs: &syncBuffer{}, iss: iss, cfg: settingstest.Start(t), token: iss.Token(t, "user-1", "demo")}
}

func (s *service) start() error {
	s.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	addrc := make(chan net.Addr, 1)
	done := make(chan error, 1)
	cfg := config{Addr: "127.0.0.1:0", DatabaseURL: s.db.Config().ConnString(), PubSubProjectID: pubsubtest.ProjectID, Auth: s.iss.Config(), ConfigURL: s.cfg.URL, settingsStart: s.settingsStart}
	logger := logging.New(s.logs, logging.Options{Level: slog.LevelInfo, Service: serviceName})
	go func() { done <- run(ctx, cfg, logger, func(a net.Addr) { addrc <- a }) }()
	select {
	case a := <-addrc:
		s.base = "http://" + a.String()
		s.t.Cleanup(func() {
			cancel()
			if err := <-done; err != nil {
				s.t.Errorf("calculate: %v", err)
			}
		})
		return nil
	case err := <-done:
		cancel()
		return err
	case <-time.After(30 * time.Second):
		s.t.Fatal("calculate did not start in 30s")
	}
	return nil
}

func (s *service) post(contentType, body string) (int, map[string]any) {
	s.t.Helper()
	req, err := http.NewRequest(http.MethodPost, s.base+"/v1/calculations", strings.NewReader(body))
	if err != nil {
		s.t.Fatal(err)
	}
	req.Header.Set("Content-Type", contentType)
	if s.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode, decode(s.t, resp.Body)
}

func (s *service) get(path string) int {
	s.t.Helper()
	resp, err := http.Get(s.base + path)
	if err != nil {
		s.t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

func (s *service) outboxRows() int {
	s.t.Helper()
	var n int
	if err := s.db.QueryRow(context.Background(), "SELECT count(*) FROM calculate.outbox").Scan(&n); err != nil {
		s.t.Fatal(err)
	}
	return n
}

// eventually fails the test unless cond holds within five seconds.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !cond(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
	}
}

func decode(t *testing.T, r io.Reader) map[string]any {
	t.Helper()
	var out map[string]any
	dec := json.NewDecoder(r)
	dec.UseNumber() // no float64, even in tests
	if err := dec.Decode(&out); err != nil && !errors.Is(err, io.EOF) {
		t.Fatalf("body is not a JSON object: %v", err)
	}
	return out
}

func TestAcceptanceCalculate(t *testing.T) {
	s := newService(t)
	if err := s.start(); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		body, result string
		exact        bool
	}{
		{`{"expression":"0.1 + 0.2"}`, "0.3", true},
		{`{"expression":"sqrt(2)","precision":50,"angle_unit":"degrees"}`, "1.4142135623730950488016887242096980785696718753769", false},
	}
	for i, tt := range tests {
		status, body := s.post("application/json", tt.body)
		if status != 201 || body["result"] != tt.result || body["exact"] != tt.exact {
			t.Fatalf("POST %s: %d %v", tt.body, status, body)
		}
		eventually(t, "the event is published", func() bool { return len(s.ps.Messages()) == i+1 })
		m := s.ps.Messages()[i]
		if m.Attributes[events.AttrType] != events.TypeCalculationPerformed {
			t.Errorf("attributes %v", m.Attributes)
		}
		eventID, ev, err := events.Decode(m.Attributes, m.Data)
		if err != nil {
			t.Fatalf("decode event: %v", err)
		}
		c := ev.(events.CalculationPerformed)
		if eventID[6]>>4 != 7 || eventID == c.ID {
			t.Errorf("event id %v: want its own UUIDv7, not the calculation id", eventID)
		}
		// The payload has the response's fields and names.
		var payload map[string]any
		dec := json.NewDecoder(bytes.NewReader(m.Data))
		dec.UseNumber()
		if err := dec.Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if len(payload) != len(body)+1 || payload["user_id"] != "user-1" {
			t.Errorf("payload %v, response %v; want the response's fields and user_id", payload, body)
		}
		if steps, _ := body["steps"].([]any); len(steps) != 1 {
			t.Errorf("steps %v, want one", body["steps"])
		}
		for k, v := range body {
			if !reflect.DeepEqual(payload[k], v) {
				t.Errorf("payload %s = %v, response %v", k, payload[k], v)
			}
		}
	}
	eventually(t, "the outbox is empty", func() bool { return s.outboxRows() == 0 })
}

func TestAcceptanceLogin(t *testing.T) {
	s := newService(t)
	if err := s.start(); err != nil {
		t.Fatal(err)
	}
	s.token = ""
	if status, body := s.post("application/json", `{"expression":"1 + 1"}`); status != 201 || body["result"] != "2" {
		t.Fatalf("anonymous: %d %v, want 201", status, body)
	}
	s.token = "not-a-token"
	if status, body := s.post("application/json", `{"expression":"1 + 1"}`); status != 401 || body["status"] != json.Number("401") {
		t.Fatalf("bad token: %d %v, want a 401 problem", status, body)
	}
	if n := s.outboxRows(); n != 0 || len(s.ps.Messages()) != 0 {
		t.Errorf("anonymous and refused requests left %d outbox rows and %d messages", n, len(s.ps.Messages()))
	}
}

func TestAcceptanceIssuerUnreachable(t *testing.T) {
	s := newService(t)
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	s.iss.URL = srv.URL
	if err := s.start(); err == nil || !strings.Contains(err.Error(), "discover the issuer") {
		t.Errorf("start: %v, want an issuer error", err)
	}
}

func TestAcceptanceProblems(t *testing.T) {
	s := newService(t)
	if err := s.start(); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, contentType, body string
		status                  int
		check                   map[string]any
	}{
		{"syntax", "application/json", `{"expression":"2 * (3 +"}`, 422,
			map[string]any{"type": "urn:problem:calculator:expression", "kind": "syntax", "position": json.Number("8"), "length": json.Number("0")}},
		{"bad precision", "application/json", `{"expression":"1","precision":0}`, 400,
			map[string]any{"type": "urn:problem:calculator:validation"}},
		{"too large", "application/json", `{"expression":"` + strings.Repeat("1", 70000) + `"}`, 413,
			map[string]any{"type": "about:blank"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := s.post(tt.contentType, tt.body)
			if status != tt.status || body["status"] != json.Number(strconv.Itoa(tt.status)) {
				t.Fatalf("status %d, want %d: %v", status, tt.status, body)
			}
			for k, v := range tt.check {
				if body[k] != v {
					t.Errorf("%s = %v, want %v (body %v)", k, body[k], v, body)
				}
			}
		})
	}
	for _, tt := range []struct {
		path string
		want int
	}{{"/healthz", 200}, {"/readyz", 200}, {"/v2/calculations", 404}} {
		if got := s.get(tt.path); got != tt.want {
			t.Errorf("GET %s: %d, want %d", tt.path, got, tt.want)
		}
	}
	// The relay deletes a row only after Pub/Sub took it, so a stray row is always in one of the two.
	if n := s.outboxRows(); n != 0 || len(s.ps.Messages()) != 0 {
		t.Errorf("failed requests left %d outbox rows and %d messages", n, len(s.ps.Messages()))
	}
}

func TestAcceptanceOutboxWriteFails(t *testing.T) {
	s := newService(t)
	if err := s.start(); err != nil {
		t.Fatal(err)
	}
	// Every new outbox row now violates a constraint.
	if _, err := s.db.Exec(context.Background(), "ALTER TABLE calculate.outbox ADD CONSTRAINT reject_all CHECK (false) NOT VALID"); err != nil {
		t.Fatal(err)
	}
	status, body := s.post("application/json", `{"expression":"2+2"}`)
	if status != 500 || body["type"] != "about:blank" {
		t.Fatalf("got %d %v, want a 500 problem", status, body)
	}
	if detail, _ := body["detail"].(string); strings.Contains(detail, "reject_all") || strings.Contains(detail, "constraint") {
		t.Errorf("500 leaks the cause: %q", detail)
	}
}

func TestAcceptanceRelayRetries(t *testing.T) {
	s := newService(t)
	// A row left from before the start, as after a crash.
	pool, err := postgres.Open(context.Background(), s.db.Config().ConnString(), slog.New(slog.DiscardHandler), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	err = postgres.Migrate(context.Background(), pool, calculate.Migrations(), calculate.Schema, slog.New(slog.DiscardHandler))
	pool.Close()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(context.Background(), "INSERT INTO calculate.outbox (id, type, payload) VALUES ($1, $2, '{}')",
		uuid.NewV7(), events.TypeCalculationPerformed); err != nil {
		t.Fatal(err)
	}
	// The first publish fails, the second is accepted.
	s.ps.SetAutoPublishResponse(false)
	s.ps.AddPublishResponse(nil, status.Error(codes.PermissionDenied, "injected"))
	s.ps.AddPublishResponse(&pubsubpb.PublishResponse{MessageIds: []string{"m1"}}, nil)

	if err := s.start(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the row is published and deleted", func() bool { return s.outboxRows() == 0 })
	if n := strings.Count(s.logs.String(), `"message":"relay failed; retrying at the next poll"`); n != 1 {
		t.Errorf("logged %d relay failures, want 1: %s", n, s.logs.String())
	}
}

// A limit changed in the config service applies to the next request of a
// running service, without a restart.
func TestAcceptanceRuntimeLimit(t *testing.T) {
	s := newService(t)
	if err := s.start(); err != nil {
		t.Fatal(err)
	}
	if status, body := s.post("application/json", `{"expression":"1 + 2 + 3"}`); status != 201 {
		t.Fatalf("before: %d %v", status, body)
	}
	s.cfg.Set(t, map[string]string{"calculate.max_length": "8"})
	eventually(t, "the limit applies", func() bool {
		status, body := s.post("application/json", `{"expression":"1 + 2 + 3"}`)
		return status == 422 && body["kind"] == "limit"
	})
	if status, body := s.post("application/json", `{"expression":"1 + 2"}`); status != 201 {
		t.Fatalf("short: %d %v", status, body)
	}
}

// A replica that starts while the config service is down exits.
func TestAcceptanceConfigDown(t *testing.T) {
	s := newService(t)
	s.cfg.SetDown(true)
	s.settingsStart = 2 * time.Second
	if err := s.start(); err == nil || !strings.Contains(err.Error(), "no runtime settings") {
		t.Fatalf("start: %v", err)
	}
}

func TestAcceptanceTopicMissing(t *testing.T) {
	s := newService(t)
	if _, err := s.ps.GServer.DeleteTopic(context.Background(), &pubsubpb.DeleteTopicRequest{
		Topic: "projects/" + pubsubtest.ProjectID + "/topics/" + events.Topic,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.start(); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("start: %v, want a missing topic error", err)
	}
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
