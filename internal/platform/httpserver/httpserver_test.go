package httpserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/httpserver"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/problem"
)

func testLogger(buf *bytes.Buffer) *slog.Logger {
	return logging.New(buf, logging.Options{Level: slog.LevelDebug, Service: "test"})
}

func lines(test *testing.T, buf *bytes.Buffer) []map[string]any {
	test.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			test.Fatalf("log line is not JSON: %q", line)
		}
		out = append(out, entry)
	}
	return out
}

func TestRequestID(test *testing.T) {
	var seen string
	handler := httpserver.RequestID()(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		seen = logging.RequestID(req.Context())
	}))

	tests := []struct {
		name, in string
		keep     bool
	}{
		{"valid is kept", "abc-123_X.y", true},
		{"missing is generated", "", false},
		{"unsafe is replaced", "a b\nc", false},
		{"too long is replaced", strings.Repeat("a", 65), false},
	}
	for _, tt := range tests {
		test.Run(tt.name, func(test *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			if tt.in != "" {
				req.Header.Set(httpserver.RequestIDHeader, tt.in)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			got := rec.Header().Get(httpserver.RequestIDHeader)
			if got != seen || got == "" {
				test.Fatalf("header %q, context %q", got, seen)
			}
			if tt.keep != (got == tt.in) {
				test.Fatalf("got %q for input %q, keep = %v", got, tt.in, tt.keep)
			}
		})
	}
}

func TestAccessLog(test *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /things/{id}", func(res http.ResponseWriter, req *http.Request) {
		_, _ = io.Copy(io.Discard, req.Body)
		res.WriteHeader(http.StatusTeapot)
		_, _ = res.Write([]byte("12345"))
	})
	route := func(req *http.Request) string {
		_, pattern := mux.Handler(req)
		return pattern
	}
	// Deadline sits between the log and the mux, as in the services: it hands the mux
	// a copy of the request, so the log cannot rely on req.Pattern.
	handler := httpserver.Chain(mux, httpserver.RequestID(), httpserver.AccessLog(logger, route), httpserver.Deadline())

	const secret = "Bearer s3cr3t-token"
	req := httptest.NewRequest(http.MethodPost, "/things/7?token=q5ery", strings.NewReader(`{"password":"pw-in-body"}`))
	req.Header.Set("Authorization", secret)
	req.Header.Set(httpserver.RequestIDHeader, "rid-1")
	handler.ServeHTTP(httptest.NewRecorder(), req)

	out := buf.String()
	for _, leak := range []string{"s3cr3t-token", "pw-in-body", "q5ery"} {
		if strings.Contains(out, leak) {
			test.Errorf("access log contains %q: %s", leak, out)
		}
	}
	ls := lines(test, &buf)
	if len(ls) != 1 {
		test.Fatalf("got %d lines, want 1", len(ls))
	}
	line := ls[0]
	if line["message"] != "request" || line["route"] != "POST /things/{id}" || line["request_id"] != "rid-1" || line["severity"] != "INFO" {
		test.Errorf("line = %v", line)
	}
	hr, _ := line["httpRequest"].(map[string]any)
	if hr["requestMethod"] != "POST" || hr["requestUrl"] != "/things/7" || hr["status"] != float64(418) || hr["responseSize"] != "5" {
		test.Errorf("httpRequest = %v", hr)
	}
	if lat, _ := hr["latency"].(string); !strings.HasSuffix(lat, "s") || !strings.Contains(lat, ".") {
		test.Errorf("latency = %q", lat)
	}
}

func TestAccessLogDefaultsTo200(test *testing.T) {
	for name, handler := range map[string]http.HandlerFunc{
		"no write":   func(http.ResponseWriter, *http.Request) {},
		"body first": func(res http.ResponseWriter, _ *http.Request) { _, _ = res.Write([]byte("ok")) },
	} {
		var buf bytes.Buffer
		httpserver.AccessLog(testLogger(&buf), func(*http.Request) string { return "" })(handler).
			ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
		if hr, _ := lines(test, &buf)[0]["httpRequest"].(map[string]any); hr["status"] != float64(200) {
			test.Errorf("%s: status = %v", name, hr["status"])
		}
	}
}

// A probe that answers 200 writes no line; a failing probe does.
func TestAccessLogSkipsHealthyProbes(test *testing.T) {
	for _, tc := range []struct {
		route  string
		status int
		lines  int
	}{{"GET /healthz", 200, 0}, {"GET /readyz", 200, 0}, {"GET /readyz", 503, 1}, {"GET /v1/history", 200, 1}} {
		var buf bytes.Buffer
		handler := http.HandlerFunc(func(res http.ResponseWriter, _ *http.Request) { res.WriteHeader(tc.status) })
		httpserver.AccessLog(testLogger(&buf), func(*http.Request) string { return tc.route })(handler).
			ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
		if got := strings.Count(buf.String(), "\n"); got != tc.lines {
			test.Errorf("%s %d: %d lines, want %d", tc.route, tc.status, got, tc.lines)
		}
	}
}

func TestRecover(test *testing.T) {
	var buf bytes.Buffer
	handler := httpserver.Chain(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	}), httpserver.RequestID(), httpserver.Recover(testLogger(&buf)))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))

	if rec.Code != http.StatusInternalServerError || rec.Header().Get("Content-Type") != problem.ContentType {
		test.Fatalf("status %d, content type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	var issue problem.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &issue); err != nil || issue.Status != 500 || issue.RequestID == "" {
		test.Fatalf("problem = %+v, %v", issue, err)
	}
	ls := lines(test, &buf)
	if len(ls) != 1 || ls[0]["severity"] != "ERROR" || ls[0]["error"] != "boom" || ls[0]["stack"] == "" {
		test.Fatalf("log = %v", ls)
	}
}

func TestRecoverAfterWriteKeepsResponse(test *testing.T) {
	var buf bytes.Buffer
	handler := httpserver.Recover(testLogger(&buf))(http.HandlerFunc(func(res http.ResponseWriter, _ *http.Request) {
		res.WriteHeader(http.StatusAccepted)
		panic("late")
	}))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusAccepted || rec.Body.Len() != 0 {
		test.Fatalf("status %d body %q", rec.Code, rec.Body.String())
	}
}

func TestRecoverPassesAbortHandler(test *testing.T) {
	var buf bytes.Buffer
	handler := httpserver.Recover(testLogger(&buf))(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler)
	}))
	defer func() {
		if recovered := recover(); recovered != http.ErrAbortHandler { //nolint:errorlint // identity, as net/http compares it
			test.Fatalf("recovered %v, want http.ErrAbortHandler", recovered)
		}
		if buf.Len() != 0 {
			test.Fatalf("abort was logged: %s", buf.String())
		}
	}()
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
}

func TestChainOrder(test *testing.T) {
	var order []string
	mw := func(name string) httpserver.Middleware {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
				order = append(order, name)
				next.ServeHTTP(res, req)
			})
		}
	}
	handler := httpserver.Chain(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { order = append(order, "h") }), mw("a"), mw("b"))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	if strings.Join(order, ",") != "a,b,h" {
		test.Fatalf("order = %v", order)
	}
}

func TestFallback(test *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /items", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("POST /items", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("GET /items/{id}", func(http.ResponseWriter, *http.Request) {})
	mux.Handle("/", httpserver.Fallback(mux))

	tests := []struct {
		method, path string
		status       int
		allow        string
	}{
		{http.MethodGet, "/nope", 404, ""},
		{http.MethodDelete, "/items", 405, "GET, HEAD, POST"},
		{http.MethodPut, "/items/3", 405, "GET, HEAD"},
		{http.MethodGet, "/items", 200, ""},
	}
	for _, tt := range tests {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(tt.method, tt.path, nil))
		if rec.Code != tt.status || rec.Header().Get("Allow") != tt.allow {
			test.Errorf("%s %s: status %d allow %q, want %d %q", tt.method, tt.path, rec.Code, rec.Header().Get("Allow"), tt.status, tt.allow)
		}
		if tt.status >= 400 && rec.Header().Get("Content-Type") != problem.ContentType {
			test.Errorf("%s %s: content type %q", tt.method, tt.path, rec.Header().Get("Content-Type"))
		}
	}
}

func TestRunServesAndShutsDown(test *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)
	srv := httpserver.New("127.0.0.1:0", http.HandlerFunc(func(res http.ResponseWriter, _ *http.Request) {
		_, _ = res.Write([]byte("ok"))
	}), logger)

	ctx, cancel := context.WithCancel(context.Background())
	addrc := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() { done <- httpserver.Run(ctx, srv, logger, time.Second, func(bound net.Addr) { addrc <- bound }) }()

	addr := <-addrc
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr.String()+"/", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		test.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "ok" {
		test.Fatalf("body = %q", body)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			test.Fatalf("Run = %v", err)
		}
	case <-time.After(5 * time.Second):
		test.Fatal("Run did not return after cancel")
	}
	if srv.ReadHeaderTimeout == 0 || srv.WriteTimeout == 0 || srv.IdleTimeout == 0 || srv.ReadTimeout == 0 {
		test.Fatal("server without timeouts")
	}
}

func TestRunListenError(test *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)
	srv := httpserver.New("256.0.0.1:0", http.NotFoundHandler(), logger)
	if err := httpserver.Run(context.Background(), srv, logger, time.Second, nil); err == nil {
		test.Fatal("Run with a bad address returned nil")
	}
}
