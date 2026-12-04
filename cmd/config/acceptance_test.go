package main

// Acceptance tests: the real wiring over HTTP against a real Postgres (see
// internal/platform/pgtest) and the in-process Pub/Sub fake, with the
// platform config client as the consumer.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/pubsub/v2/apiv1/pubsubpb"
	"cloud.google.com/go/pubsub/v2/pstest"
	"github.com/jackc/pgx/v5"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth/authtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pgtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub/pubsubtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/settings"
)

type service struct {
	t    *testing.T
	base string
	db   *pgx.Conn
	ps   *pstest.Server
	logs *syncBuffer
	iss  *authtest.Issuer
}

func newService(t *testing.T) *service {
	t.Helper()
	dbURL := pgtest.NewDatabase(t)
	conn, err := pgx.Connect(context.Background(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return &service{t: t, db: conn, ps: pubsubtest.Start(t), logs: &syncBuffer{}, iss: authtest.Start(t)}
}

func (s *service) start() error {
	s.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	addrc := make(chan net.Addr, 1)
	done := make(chan error, 1)
	cfg := config{Addr: "127.0.0.1:0", DatabaseURL: s.db.Config().ConnString(), PubSubProjectID: pubsubtest.ProjectID, Auth: s.iss.Config()}
	logger := logging.New(s.logs, logging.Options{Level: slog.LevelDebug, Service: serviceName})
	go func() { done <- run(ctx, cfg, logger, func(a net.Addr) { addrc <- a }) }()
	select {
	case a := <-addrc:
		s.base = "http://" + a.String()
		s.t.Cleanup(func() {
			cancel()
			if err := <-done; err != nil {
				s.t.Errorf("config: %v", err)
			}
		})
		return nil
	case err := <-done:
		cancel()
		return err
	case <-time.After(30 * time.Second):
		s.t.Fatal("config did not start in 30s")
	}
	return nil
}

func (s *service) do(method, token, contentType, body string) (int, map[string]any) {
	s.t.Helper()
	req, err := http.NewRequest(method, s.base+"/v1/settings", strings.NewReader(body))
	if err != nil {
		s.t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	dec := json.NewDecoder(resp.Body)
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil && !errors.Is(err, io.EOF) {
		s.t.Fatalf("body is not a JSON object: %v", err)
	}
	return resp.StatusCode, out
}

// A change made over HTTP reaches a running client through the outbox, the
// relay and the topic, and a new client starts from the stored snapshot.
func TestAcceptanceChangeReachesAClient(t *testing.T) {
	s := newService(t)
	if err := s.start(); err != nil {
		t.Fatal(err)
	}
	ps, err := pubsub.Open(t.Context(), pubsubtest.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ps.Close() })
	level := new(slog.LevelVar)
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	c, err := settings.Start(t.Context(), settings.Options{URL: s.base, Service: "calculate", Level: level}, ps, discard)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	t.Cleanup(func() { stop(); <-done })
	if c.Snapshot().Version() != 0 {
		t.Fatalf("start version %d", c.Snapshot().Version())
	}

	token := s.iss.TokenWithRoles(t, "user-1", "demo", "config-writer")
	status, body := s.do(http.MethodPatch, token, "application/json", `{"settings":{"calculate.max_length":"8","log_level":"debug"}}`)
	if status != 200 || body["version"] != json.Number("1") {
		t.Fatalf("PATCH: %d %v", status, body)
	}
	for deadline := time.Now().Add(10 * time.Second); c.Snapshot().Version() != 1; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the change did not reach the client")
		}
	}
	if c.Snapshot().Int(settings.CalculateMaxLength) != 8 || level.Level() != slog.LevelDebug {
		t.Fatalf("client holds %v", c.Snapshot().Values())
	}
	var n int
	if err := s.db.QueryRow(t.Context(), "SELECT count(*) FROM config.outbox").Scan(&n); err != nil || n != 0 {
		t.Fatalf("outbox rows %d, %v", n, err)
	}

	late, err := settings.Start(t.Context(), settings.Options{URL: s.base, Service: "history"}, ps, discard)
	if err != nil {
		t.Fatal(err)
	}
	if late.Snapshot().Version() != 1 || late.Snapshot().Level() != slog.LevelDebug {
		t.Fatalf("late client holds %d %v", late.Snapshot().Version(), late.Snapshot().Values())
	}

	// null unsets a key: it reaches the client as its default and is no longer stored.
	status, body = s.do(http.MethodPatch, token, "application/json", `{"settings":{"calculate.max_length":null}}`)
	if status != 200 || body["version"] != json.Number("2") || body["settings"].(map[string]any)["calculate.max_length"] != "1024" ||
		fmt.Sprint(body["stored"]) != "[log_level]" {
		t.Fatalf("PATCH null: %d %v", status, body)
	}
	for deadline := time.Now().Add(10 * time.Second); c.Snapshot().Version() != 2; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the unset did not reach the client")
		}
	}
	if c.Snapshot().Int(settings.CalculateMaxLength) != 1024 {
		t.Fatalf("client holds %v", c.Snapshot().Values())
	}
	if strings.Contains(s.logs.String(), token) || strings.Contains(s.logs.String(), `"debug"}`) {
		t.Errorf("logs hold the token or a body: %s", s.logs)
	}
}

func TestAcceptanceProblems(t *testing.T) {
	s := newService(t)
	if err := s.start(); err != nil {
		t.Fatal(err)
	}
	writer := s.iss.TokenWithRoles(t, "user-1", "demo", "config-writer")
	reader := s.iss.Token(t, "user-2", "other")
	for _, tt := range []struct {
		name, method, token, contentType, body string
		want                                   int
	}{
		{"read is open", "GET", "", "", "", 200},
		{"anonymous write", "PATCH", "", "application/json", `{"settings":{"log_level":"warn"}}`, 401},
		{"bad token", "PATCH", "x.y.z", "application/json", `{"settings":{"log_level":"warn"}}`, 401},
		{"no role", "PATCH", reader, "application/json", `{"settings":{"log_level":"warn"}}`, 403},
		{"bad value", "PATCH", writer, "application/json", `{"settings":{"log_level":"loud"}}`, 400},
		{"unknown key", "PATCH", writer, "application/json", `{"settings":{"nope":"1"}}`, 400},
		{"unset unknown key", "PATCH", writer, "application/json", `{"settings":{"nope":null}}`, 400},
		{"unset without role", "PATCH", reader, "application/json", `{"settings":{"log_level":null}}`, 403},
		{"empty", "PATCH", writer, "application/json", `{"settings":{}}`, 400},
		{"not a string", "PATCH", writer, "application/json", `{"settings":{"calculate.max_length":8}}`, 400},
		{"unknown member", "PATCH", writer, "application/json", `{"settings":{"log_level":"warn"},"x":1}`, 400},
		{"trailing data", "PATCH", writer, "application/json", `{"settings":{"log_level":"warn"}} {}`, 400},
		{"media type", "PATCH", writer, "text/plain", `{"settings":{"log_level":"warn"}}`, 415},
		{"too large", "PATCH", writer, "application/json", `{"settings":{"log_level":"` + strings.Repeat("a", 70<<10) + `"}}`, 413},
		{"method", "POST", writer, "application/json", `{}`, 405},
	} {
		status, body := s.do(tt.method, tt.token, tt.contentType, tt.body)
		if status != tt.want {
			t.Errorf("%s: %d %v, want %d", tt.name, status, body, tt.want)
		}
	}
	if status, body := s.do("GET", "", "", ""); status != 200 || body["version"] != json.Number("0") {
		t.Errorf("a refused change was stored: %v", body)
	}
}

func TestAcceptanceTopicMissing(t *testing.T) {
	s := newService(t)
	if _, err := s.ps.GServer.DeleteTopic(context.Background(), &pubsubpb.DeleteTopicRequest{
		Topic: "projects/" + pubsubtest.ProjectID + "/topics/" + events.ConfigTopic,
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
