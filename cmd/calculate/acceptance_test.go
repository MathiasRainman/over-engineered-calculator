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
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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
	test *testing.T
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
	// stop ends the running service and returns its error; set by start.
	stop func() error
}

// newService prepares a fresh database and Pub/Sub fake, with opts, and start
// runs the service on them.
func newService(test *testing.T, opts ...pstest.ServerReactorOption) *service {
	test.Helper()
	dbURL := pgtest.NewDatabase(test)
	conn, err := pgx.Connect(context.Background(), dbURL)
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { _ = conn.Close(context.Background()) })
	iss := authtest.Start(test)
	return &service{test: test, db: conn, ps: pubsubtest.Start(test, opts...), logs: &syncBuffer{}, iss: iss, cfg: settingstest.Start(test), token: iss.Token(test, "user-1", "demo")}
}

func (svc *service) start() error {
	svc.test.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	addrc := make(chan net.Addr, 1)
	done := make(chan error, 1)
	cfg := config{Addr: "127.0.0.1:0", DatabaseURL: svc.db.Config().ConnString(), PubSubProjectID: pubsubtest.ProjectID, Auth: svc.iss.Config(), ConfigURL: svc.cfg.URL, settingsStart: svc.settingsStart}
	logger := logging.New(svc.logs, logging.Options{Level: slog.LevelInfo, Service: serviceName})
	go func() { done <- run(ctx, cfg, logger, func(addr net.Addr) { addrc <- addr }) }()
	select {
	case addr := <-addrc:
		svc.base = "http://" + addr.String()
		stop := sync.OnceValue(func() error { cancel(); return <-done })
		svc.stop = stop
		svc.test.Cleanup(func() {
			if err := stop(); err != nil {
				svc.test.Errorf("calculate: %v", err)
			}
		})
		return nil
	case err := <-done:
		cancel()
		return err
	case <-time.After(30 * time.Second):
		svc.test.Fatal("calculate did not start in 30s")
	}
	return nil
}

func (svc *service) post(contentType, body string) (int, map[string]any) {
	svc.test.Helper()
	req, err := http.NewRequest(http.MethodPost, svc.base+"/v1/calculations", strings.NewReader(body))
	if err != nil {
		svc.test.Fatal(err)
	}
	req.Header.Set("Content-Type", contentType)
	if svc.token != "" {
		req.Header.Set("Authorization", "Bearer "+svc.token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		svc.test.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode, decode(svc.test, resp.Body)
}

func (svc *service) get(path string) int {
	svc.test.Helper()
	resp, err := http.Get(svc.base + path)
	if err != nil {
		svc.test.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

func (svc *service) outboxRows() int {
	svc.test.Helper()
	var count int
	if err := svc.db.QueryRow(context.Background(), "SELECT count(*) FROM calculate.outbox").Scan(&count); err != nil {
		svc.test.Fatal(err)
	}
	return count
}

// eventually fails the test unless cond holds within five seconds.
func eventually(test *testing.T, what string, cond func() bool) {
	test.Helper()
	for deadline := time.Now().Add(10 * time.Second); !cond(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			test.Fatalf("timed out waiting until %s", what)
		}
	}
}

func decode(test *testing.T, reader io.Reader) map[string]any {
	test.Helper()
	var out map[string]any
	dec := json.NewDecoder(reader)
	dec.UseNumber() // no float64, even in tests
	if err := dec.Decode(&out); err != nil && !errors.Is(err, io.EOF) {
		test.Fatalf("body is not a JSON object: %v", err)
	}
	return out
}

func TestAcceptanceCalculate(test *testing.T) {
	svc := newService(test)
	if err := svc.start(); err != nil {
		test.Fatal(err)
	}
	tests := []struct {
		body, result string
		exact        bool
	}{
		{`{"expression":"0.1 + 0.2"}`, "0.3", true},
		{`{"expression":"sqrt(2)","precision":50,"angle_unit":"degrees"}`, "1.4142135623730950488016887242096980785696718753769", false},
	}
	for idx, tt := range tests {
		status, body := svc.post("application/json", tt.body)
		if status != 201 || body["result"] != tt.result || body["exact"] != tt.exact {
			test.Fatalf("POST %s: %d %v", tt.body, status, body)
		}
		eventually(test, "the event is published", func() bool { return len(svc.ps.Messages()) == idx+1 })
		msg := svc.ps.Messages()[idx]
		if msg.Attributes[events.AttrType] != events.TypeCalculationPerformed {
			test.Errorf("attributes %v", msg.Attributes)
		}
		eventID, ev, err := events.Decode(msg.Attributes, msg.Data)
		if err != nil {
			test.Fatalf("decode event: %v", err)
		}
		event := ev.(events.CalculationPerformed)
		if eventID[6]>>4 != 7 || eventID == event.ID {
			test.Errorf("event id %v: want its own UUIDv7, not the calculation id", eventID)
		}
		// The payload has the response's fields and names.
		var payload map[string]any
		dec := json.NewDecoder(bytes.NewReader(msg.Data))
		dec.UseNumber()
		if err := dec.Decode(&payload); err != nil {
			test.Fatal(err)
		}
		if len(payload) != len(body)+1 || payload["user_id"] != "user-1" {
			test.Errorf("payload %v, response %v; want the response's fields and user_id", payload, body)
		}
		if steps, _ := body["steps"].([]any); len(steps) != 1 {
			test.Errorf("steps %v, want one", body["steps"])
		}
		for key, val := range body {
			if !reflect.DeepEqual(payload[key], val) {
				test.Errorf("payload %s = %v, response %v", key, payload[key], val)
			}
		}
	}
	eventually(test, "the outbox is empty", func() bool { return svc.outboxRows() == 0 })
}

func TestAcceptanceLogin(test *testing.T) {
	svc := newService(test)
	if err := svc.start(); err != nil {
		test.Fatal(err)
	}
	svc.token = ""
	if status, body := svc.post("application/json", `{"expression":"1 + 1"}`); status != 201 || body["result"] != "2" {
		test.Fatalf("anonymous: %d %v, want 201", status, body)
	}
	svc.token = "not-a-token"
	if status, body := svc.post("application/json", `{"expression":"1 + 1"}`); status != 401 || body["status"] != json.Number("401") {
		test.Fatalf("bad token: %d %v, want a 401 problem", status, body)
	}
	if count := svc.outboxRows(); count != 0 || len(svc.ps.Messages()) != 0 {
		test.Errorf("anonymous and refused requests left %d outbox rows and %d messages", count, len(svc.ps.Messages()))
	}
}

func TestAcceptanceIssuerUnreachable(test *testing.T) {
	svc := newService(test)
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	svc.iss.URL = srv.URL
	svc.iss.DiscoveryTimeout = 2 * time.Second
	if err := svc.start(); err == nil || !strings.Contains(err.Error(), "discover the issuer: no answer within 2s") {
		test.Errorf("start: %v, want an issuer error", err)
	}
}

// A replica that starts before its issuer waits for it.
func TestAcceptanceIssuerLate(test *testing.T) {
	svc := newService(test)
	svc.iss.SetDown(true)
	time.AfterFunc(1500*time.Millisecond, func() { svc.iss.SetDown(false) })
	if err := svc.start(); err != nil {
		test.Fatalf("start: %v", err)
	}
	if status := svc.get("/readyz"); status != http.StatusOK {
		test.Errorf("GET /readyz = %d, want 200", status)
	}
	if strings.Contains(svc.logs.String(), "discover the issuer") {
		test.Errorf("a failed attempt was logged: %s", svc.logs.String())
	}
}

func TestAcceptanceProblems(test *testing.T) {
	svc := newService(test)
	if err := svc.start(); err != nil {
		test.Fatal(err)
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
		test.Run(tt.name, func(test *testing.T) {
			status, body := svc.post(tt.contentType, tt.body)
			if status != tt.status || body["status"] != json.Number(strconv.Itoa(tt.status)) {
				test.Fatalf("status %d, want %d: %v", status, tt.status, body)
			}
			for key, val := range tt.check {
				if body[key] != val {
					test.Errorf("%s = %v, want %v (body %v)", key, body[key], val, body)
				}
			}
		})
	}
	for _, tt := range []struct {
		path string
		want int
	}{{"/healthz", 200}, {"/readyz", 200}, {"/v2/calculations", 404}} {
		if got := svc.get(tt.path); got != tt.want {
			test.Errorf("GET %s: %d, want %d", tt.path, got, tt.want)
		}
	}
	// The relay deletes a row only after Pub/Sub took it, so a stray row is always in one of the two.
	if count := svc.outboxRows(); count != 0 || len(svc.ps.Messages()) != 0 {
		test.Errorf("failed requests left %d outbox rows and %d messages", count, len(svc.ps.Messages()))
	}
}

func TestAcceptanceOutboxWriteFails(test *testing.T) {
	svc := newService(test)
	if err := svc.start(); err != nil {
		test.Fatal(err)
	}
	// Every new outbox row now violates a constraint.
	if _, err := svc.db.Exec(context.Background(), "ALTER TABLE calculate.outbox ADD CONSTRAINT reject_all CHECK (false) NOT VALID"); err != nil {
		test.Fatal(err)
	}
	status, body := svc.post("application/json", `{"expression":"2+2"}`)
	if status != 500 || body["type"] != "about:blank" {
		test.Fatalf("got %d %v, want a 500 problem", status, body)
	}
	if detail, _ := body["detail"].(string); strings.Contains(detail, "reject_all") || strings.Contains(detail, "constraint") {
		test.Errorf("500 leaks the cause: %q", detail)
	}
}

// seedOutbox migrates the schema and leaves count rows in the outbox, a
// second apart and oldest first, as after a crash; it returns their ids.
func (svc *service) seedOutbox(count int) []string {
	svc.test.Helper()
	pool, err := postgres.Open(context.Background(), svc.db.Config().ConnString(), slog.New(slog.DiscardHandler), time.Second)
	if err != nil {
		svc.test.Fatal(err)
	}
	err = postgres.Migrate(context.Background(), pool, calculate.Migrations(), calculate.Schema, slog.New(slog.DiscardHandler))
	pool.Close()
	if err != nil {
		svc.test.Fatal(err)
	}
	ids := make([]string, count)
	for idx := range ids {
		id := uuid.NewV7()
		ids[idx] = id.String()
		if _, err := svc.db.Exec(context.Background(), "INSERT INTO calculate.outbox (id, type, payload, created_at) VALUES ($1, $2, '{}', now() - make_interval(secs => $3))",
			id, events.TypeCalculationPerformed, count-idx); err != nil {
			svc.test.Fatal(err)
		}
	}
	return ids
}

// publishedIDs is the event id of each message the fake holds, in publish order.
func (svc *service) publishedIDs() []string {
	var ids []string
	for _, msg := range svc.ps.Messages() {
		ids = append(ids, msg.Attributes[events.AttrEventID])
	}
	return ids
}

func accepted(id string) *pubsubpb.PublishResponse {
	return &pubsubpb.PublishResponse{MessageIds: []string{id}}
}

func TestAcceptanceRelayRetries(test *testing.T) {
	svc := newService(test)
	svc.seedOutbox(1)
	// The first publish fails, the second is accepted.
	svc.ps.SetAutoPublishResponse(false)
	svc.ps.AddPublishResponse(nil, status.Error(codes.PermissionDenied, "injected"))
	svc.ps.AddPublishResponse(accepted("m1"), nil)

	if err := svc.start(); err != nil {
		test.Fatal(err)
	}
	eventually(test, "the row is published and deleted", func() bool { return svc.outboxRows() == 0 })
	if count := strings.Count(svc.logs.String(), `"message":"publish failed; the row is retried with backoff while later rows go on"`); count != 1 {
		test.Errorf("logged %d publish failures, want 1: %s", count, svc.logs.String())
	}
}

// publishReactor answers a publish with its error, or lets the fake take the
// message when it returns nil.
type publishReactor func(eventID string) error

func (react publishReactor) React(req any) (bool, any, error) {
	publish, ok := req.(*pubsubpb.PublishRequest)
	if !ok || len(publish.Messages) == 0 {
		return false, nil, nil
	}
	err := react(publish.Messages[0].Attributes[events.AttrEventID])
	return err != nil, nil, err
}

func onPublish(react publishReactor) pstest.ServerReactorOption {
	return pstest.ServerReactorOption{FuncName: "Publish", Reactor: react}
}

// A row that keeps failing waits while the rows after it go, and is logged
// when it first fails and when it is published, not at every attempt.
func TestAcceptanceFailingRowDoesNotStallTheRelay(test *testing.T) {
	var ids []string
	var failures atomic.Int32
	svc := newService(test, onPublish(func(eventID string) error {
		if eventID == ids[0] && failures.Add(1) <= 2 {
			return status.Error(codes.PermissionDenied, "injected")
		}
		return nil
	}))
	ids = svc.seedOutbox(2)
	if err := svc.start(); err != nil {
		test.Fatal(err)
	}
	eventually(test, "both rows are published", func() bool { return svc.outboxRows() == 0 })
	if got := svc.publishedIDs(); !slices.Equal(got, []string{ids[1], ids[0]}) {
		test.Errorf("published %v, want the second row before the first %v", got, ids)
	}
	logs := svc.logs.String()
	if count := strings.Count(logs, `"message":"publish failed; the row is retried with backoff while later rows go on"`); count != 1 {
		test.Errorf("logged %d publish failures, want 1: %s", count, logs)
	}
	if !strings.Contains(logs, `"message":"outbox row published after failed attempts"`) || !strings.Contains(logs, `"failed_attempts":2`) {
		test.Errorf("the late publish is not logged with its attempts: %s", logs)
	}
}

// A relay killed after Pub/Sub took some rows of a batch but before it
// deleted them loses none: its transaction dies with it, and after a restart
// every row is published, the early ones again under the same event id, which
// consumers drop as duplicates.
func TestAcceptanceRelayKilledMidBatch(test *testing.T) {
	const (
		running = iota
		killed
		restarted
	)
	var ids []string
	var phase atomic.Int32
	killedc := make(chan struct{})
	var killer *pgx.Conn
	svc := newService(test, onPublish(func(eventID string) error {
		switch {
		case phase.Load() == killed:
			return status.Error(codes.PermissionDenied, "relay is down")
		case phase.Load() == running && eventID == ids[2]:
			// The relay dies with the first two rows published: its session goes.
			_, err := killer.Exec(context.Background(), "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = current_database() AND state = 'idle in transaction' AND pid <> pg_backend_pid()")
			phase.Store(killed)
			close(killedc)
			if err != nil {
				return status.Error(codes.Internal, err.Error())
			}
			return status.Error(codes.PermissionDenied, "relay is down")
		}
		return nil
	}))
	ids = svc.seedOutbox(3)
	conn, err := pgx.ConnectConfig(context.Background(), svc.db.Config())
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { _ = conn.Close(context.Background()) })
	killer = conn

	if err := svc.start(); err != nil {
		test.Fatal(err)
	}
	select {
	case <-killedc:
	case <-time.After(5 * time.Second):
		test.Fatal("the relay never reached the third row")
	}
	if err := svc.stop(); err != nil {
		test.Fatal(err)
	}
	if got := svc.publishedIDs(); !slices.Equal(got, ids[:2]) {
		test.Fatalf("before the kill published %v, want %v", got, ids[:2])
	}
	if count := svc.outboxRows(); count != 3 {
		test.Fatalf("after the kill the outbox holds %d rows, want all 3", count)
	}

	phase.Store(restarted)
	if err := svc.start(); err != nil {
		test.Fatal(err)
	}
	eventually(test, "the outbox is empty", func() bool { return svc.outboxRows() == 0 })
	published := svc.publishedIDs()
	for _, id := range ids {
		if !slices.Contains(published, id) {
			test.Errorf("row %s was never published: %v", id, published)
		}
	}
	for _, id := range published {
		if !slices.Contains(ids, id) {
			test.Errorf("a message has event id %s, not one of the rows %v", id, ids)
		}
	}
	if len(published) != 5 {
		test.Errorf("published %v, want the two early rows twice and the third once", published)
	}
}

// A limit changed in the config service applies to the next request of a
// running service, without a restart.
func TestAcceptanceRuntimeLimit(test *testing.T) {
	svc := newService(test)
	if err := svc.start(); err != nil {
		test.Fatal(err)
	}
	if status, body := svc.post("application/json", `{"expression":"1 + 2 + 3"}`); status != 201 {
		test.Fatalf("before: %d %v", status, body)
	}
	svc.cfg.Set(test, map[string]string{"calculate.max_length": "8"})
	eventually(test, "the limit applies", func() bool {
		status, body := svc.post("application/json", `{"expression":"1 + 2 + 3"}`)
		return status == 422 && body["kind"] == "limit"
	})
	if status, body := svc.post("application/json", `{"expression":"1 + 2"}`); status != 201 {
		test.Fatalf("short: %d %v", status, body)
	}
}

// A replica that starts while the config service is down exits.
func TestAcceptanceConfigDown(test *testing.T) {
	svc := newService(test)
	svc.cfg.SetDown(true)
	svc.settingsStart = 2 * time.Second
	if err := svc.start(); err == nil || !strings.Contains(err.Error(), "no runtime settings") {
		test.Fatalf("start: %v", err)
	}
}

func TestAcceptanceTopicMissing(test *testing.T) {
	svc := newService(test)
	if _, err := svc.ps.GServer.DeleteTopic(context.Background(), &pubsubpb.DeleteTopicRequest{
		Topic: "projects/" + pubsubtest.ProjectID + "/topics/" + events.Topic,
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
