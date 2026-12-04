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
	test *testing.T
	base string
	db   *pgx.Conn
	ps   *pstest.Server
	logs *syncBuffer
	iss  *authtest.Issuer
}

func newService(test *testing.T) *service {
	test.Helper()
	dbURL := pgtest.NewDatabase(test)
	conn, err := pgx.Connect(context.Background(), dbURL)
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { _ = conn.Close(context.Background()) })
	return &service{test: test, db: conn, ps: pubsubtest.Start(test), logs: &syncBuffer{}, iss: authtest.Start(test)}
}

func (svc *service) start() error {
	svc.test.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	addrc := make(chan net.Addr, 1)
	done := make(chan error, 1)
	cfg := config{Addr: "127.0.0.1:0", DatabaseURL: svc.db.Config().ConnString(), PubSubProjectID: pubsubtest.ProjectID, Auth: svc.iss.Config()}
	logger := logging.New(svc.logs, logging.Options{Level: slog.LevelDebug, Service: serviceName})
	go func() { done <- run(ctx, cfg, logger, func(addr net.Addr) { addrc <- addr }) }()
	select {
	case addr := <-addrc:
		svc.base = "http://" + addr.String()
		svc.test.Cleanup(func() {
			cancel()
			if err := <-done; err != nil {
				svc.test.Errorf("config: %v", err)
			}
		})
		return nil
	case err := <-done:
		cancel()
		return err
	case <-time.After(30 * time.Second):
		svc.test.Fatal("config did not start in 30s")
	}
	return nil
}

func (svc *service) do(method, token, contentType, body string) (int, map[string]any) {
	svc.test.Helper()
	req, err := http.NewRequest(method, svc.base+"/v1/settings", strings.NewReader(body))
	if err != nil {
		svc.test.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		svc.test.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	dec := json.NewDecoder(resp.Body)
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil && !errors.Is(err, io.EOF) {
		svc.test.Fatalf("body is not a JSON object: %v", err)
	}
	return resp.StatusCode, out
}

// A change made over HTTP reaches a running client through the outbox, the
// relay and the topic, and a new client starts from the stored snapshot.
func TestAcceptanceChangeReachesAClient(test *testing.T) {
	svc := newService(test)
	if err := svc.start(); err != nil {
		test.Fatal(err)
	}
	ps, err := pubsub.Open(test.Context(), pubsubtest.ProjectID)
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { _ = ps.Close() })
	level := new(slog.LevelVar)
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	client, err := settings.Start(test.Context(), settings.Options{URL: svc.base, Service: "calculate", Level: level}, ps, discard)
	if err != nil {
		test.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { client.Run(ctx); close(done) }()
	test.Cleanup(func() { stop(); <-done })
	if client.Snapshot().Version() != 0 {
		test.Fatalf("start version %d", client.Snapshot().Version())
	}

	token := svc.iss.TokenWithRoles(test, "user-1", "demo", "config-writer")
	status, body := svc.do(http.MethodPatch, token, "application/json", `{"settings":{"calculate.max_length":"8","log_level":"debug"}}`)
	if status != 200 || body["version"] != json.Number("1") {
		test.Fatalf("PATCH: %d %v", status, body)
	}
	for deadline := time.Now().Add(10 * time.Second); client.Snapshot().Version() != 1; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			test.Fatal("the change did not reach the client")
		}
	}
	if client.Snapshot().Int(settings.CalculateMaxLength) != 8 || level.Level() != slog.LevelDebug {
		test.Fatalf("client holds %v", client.Snapshot().Values())
	}
	var count int
	if err := svc.db.QueryRow(test.Context(), "SELECT count(*) FROM config.outbox").Scan(&count); err != nil || count != 0 {
		test.Fatalf("outbox rows %d, %v", count, err)
	}

	late, err := settings.Start(test.Context(), settings.Options{URL: svc.base, Service: "history"}, ps, discard)
	if err != nil {
		test.Fatal(err)
	}
	if late.Snapshot().Version() != 1 || late.Snapshot().Level() != slog.LevelDebug {
		test.Fatalf("late client holds %d %v", late.Snapshot().Version(), late.Snapshot().Values())
	}

	// null unsets a key: it reaches the client as its default and is no longer stored.
	status, body = svc.do(http.MethodPatch, token, "application/json", `{"settings":{"calculate.max_length":null}}`)
	if status != 200 || body["version"] != json.Number("2") || body["settings"].(map[string]any)["calculate.max_length"] != "1024" ||
		fmt.Sprint(body["stored"]) != "[log_level]" {
		test.Fatalf("PATCH null: %d %v", status, body)
	}
	for deadline := time.Now().Add(10 * time.Second); client.Snapshot().Version() != 2; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			test.Fatal("the unset did not reach the client")
		}
	}
	if client.Snapshot().Int(settings.CalculateMaxLength) != 1024 {
		test.Fatalf("client holds %v", client.Snapshot().Values())
	}
	if strings.Contains(svc.logs.String(), token) || strings.Contains(svc.logs.String(), `"debug"}`) {
		test.Errorf("logs hold the token or a body: %s", svc.logs)
	}
}

func TestAcceptanceProblems(test *testing.T) {
	svc := newService(test)
	if err := svc.start(); err != nil {
		test.Fatal(err)
	}
	writer := svc.iss.TokenWithRoles(test, "user-1", "demo", "config-writer")
	reader := svc.iss.Token(test, "user-2", "other")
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
		status, body := svc.do(tt.method, tt.token, tt.contentType, tt.body)
		if status != tt.want {
			test.Errorf("%s: %d %v, want %d", tt.name, status, body, tt.want)
		}
	}
	if status, body := svc.do("GET", "", "", ""); status != 200 || body["version"] != json.Number("0") {
		test.Errorf("a refused change was stored: %v", body)
	}
}

func TestAcceptanceTopicMissing(test *testing.T) {
	svc := newService(test)
	if _, err := svc.ps.GServer.DeleteTopic(context.Background(), &pubsubpb.DeleteTopicRequest{
		Topic: "projects/" + pubsubtest.ProjectID + "/topics/" + events.ConfigTopic,
	}); err != nil {
		test.Fatal(err)
	}
	if err := svc.start(); err == nil || !strings.Contains(err.Error(), "does not exist") {
		test.Errorf("start: %v, want a missing topic error", err)
	}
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
