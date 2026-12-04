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

func lines(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if l == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("log line is not JSON: %q", l)
		}
		out = append(out, m)
	}
	return out
}

func TestRequestID(t *testing.T) {
	var seen string
	h := httpserver.RequestID()(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		seen = logging.RequestID(r.Context())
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
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			if tt.in != "" {
				r.Header.Set(httpserver.RequestIDHeader, tt.in)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			got := w.Header().Get(httpserver.RequestIDHeader)
			if got != seen || got == "" {
				t.Fatalf("header %q, context %q", got, seen)
			}
			if tt.keep != (got == tt.in) {
				t.Fatalf("got %q for input %q, keep = %v", got, tt.in, tt.keep)
			}
		})
	}
}

func TestAccessLog(t *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /things/{id}", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte("12345"))
	})
	route := func(r *http.Request) string {
		_, pattern := mux.Handler(r)
		return pattern
	}
	// Deadline sits between the log and the mux, as in the services: it hands the mux
	// a copy of the request, so the log cannot rely on r.Pattern.
	h := httpserver.Chain(mux, httpserver.RequestID(), httpserver.AccessLog(logger, route), httpserver.Deadline())

	const secret = "Bearer s3cr3t-token"
	r := httptest.NewRequest(http.MethodPost, "/things/7?token=q5ery", strings.NewReader(`{"password":"pw-in-body"}`))
	r.Header.Set("Authorization", secret)
	r.Header.Set(httpserver.RequestIDHeader, "rid-1")
	h.ServeHTTP(httptest.NewRecorder(), r)

	out := buf.String()
	for _, leak := range []string{"s3cr3t-token", "pw-in-body", "q5ery"} {
		if strings.Contains(out, leak) {
			t.Errorf("access log contains %q: %s", leak, out)
		}
	}
	ls := lines(t, &buf)
	if len(ls) != 1 {
		t.Fatalf("got %d lines, want 1", len(ls))
	}
	l := ls[0]
	if l["message"] != "request" || l["route"] != "POST /things/{id}" || l["request_id"] != "rid-1" || l["severity"] != "INFO" {
		t.Errorf("line = %v", l)
	}
	hr, _ := l["httpRequest"].(map[string]any)
	if hr["requestMethod"] != "POST" || hr["requestUrl"] != "/things/7" || hr["status"] != float64(418) || hr["responseSize"] != "5" {
		t.Errorf("httpRequest = %v", hr)
	}
	if lat, _ := hr["latency"].(string); !strings.HasSuffix(lat, "s") || !strings.Contains(lat, ".") {
		t.Errorf("latency = %q", lat)
	}
}

func TestAccessLogDefaultsTo200(t *testing.T) {
	for name, h := range map[string]http.HandlerFunc{
		"no write":   func(http.ResponseWriter, *http.Request) {},
		"body first": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) },
	} {
		var buf bytes.Buffer
		httpserver.AccessLog(testLogger(&buf), func(*http.Request) string { return "" })(h).
			ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
		if hr, _ := lines(t, &buf)[0]["httpRequest"].(map[string]any); hr["status"] != float64(200) {
			t.Errorf("%s: status = %v", name, hr["status"])
		}
	}
}

func TestRecover(t *testing.T) {
	var buf bytes.Buffer
	h := httpserver.Chain(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	}), httpserver.RequestID(), httpserver.Recover(testLogger(&buf)))

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))

	if w.Code != http.StatusInternalServerError || w.Header().Get("Content-Type") != problem.ContentType {
		t.Fatalf("status %d, content type %q", w.Code, w.Header().Get("Content-Type"))
	}
	var p problem.Problem
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || p.Status != 500 || p.RequestID == "" {
		t.Fatalf("problem = %+v, %v", p, err)
	}
	ls := lines(t, &buf)
	if len(ls) != 1 || ls[0]["severity"] != "ERROR" || ls[0]["error"] != "boom" || ls[0]["stack"] == "" {
		t.Fatalf("log = %v", ls)
	}
}

func TestRecoverAfterWriteKeepsResponse(t *testing.T) {
	var buf bytes.Buffer
	h := httpserver.Recover(testLogger(&buf))(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		panic("late")
	}))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusAccepted || w.Body.Len() != 0 {
		t.Fatalf("status %d body %q", w.Code, w.Body.String())
	}
}

func TestRecoverPassesAbortHandler(t *testing.T) {
	var buf bytes.Buffer
	h := httpserver.Recover(testLogger(&buf))(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler)
	}))
	defer func() {
		if v := recover(); v != http.ErrAbortHandler { //nolint:errorlint // identity, as net/http compares it
			t.Fatalf("recovered %v, want http.ErrAbortHandler", v)
		}
		if buf.Len() != 0 {
			t.Fatalf("abort was logged: %s", buf.String())
		}
	}()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
}

func TestChainOrder(t *testing.T) {
	var order []string
	mw := func(name string) httpserver.Middleware {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				order = append(order, name)
				next.ServeHTTP(w, r)
			})
		}
	}
	h := httpserver.Chain(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { order = append(order, "h") }), mw("a"), mw("b"))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	if strings.Join(order, ",") != "a,b,h" {
		t.Fatalf("order = %v", order)
	}
}

func TestFallback(t *testing.T) {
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
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(tt.method, tt.path, nil))
		if w.Code != tt.status || w.Header().Get("Allow") != tt.allow {
			t.Errorf("%s %s: status %d allow %q, want %d %q", tt.method, tt.path, w.Code, w.Header().Get("Allow"), tt.status, tt.allow)
		}
		if tt.status >= 400 && w.Header().Get("Content-Type") != problem.ContentType {
			t.Errorf("%s %s: content type %q", tt.method, tt.path, w.Header().Get("Content-Type"))
		}
	}
}

func TestRunServesAndShutsDown(t *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)
	srv := httpserver.New("127.0.0.1:0", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}), logger)

	ctx, cancel := context.WithCancel(context.Background())
	addrc := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() { done <- httpserver.Run(ctx, srv, logger, time.Second, func(a net.Addr) { addrc <- a }) }()

	addr := <-addrc
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr.String()+"/", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "ok" {
		t.Fatalf("body = %q", body)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if srv.ReadHeaderTimeout == 0 || srv.WriteTimeout == 0 || srv.IdleTimeout == 0 || srv.ReadTimeout == 0 {
		t.Fatal("server without timeouts")
	}
}

func TestRunListenError(t *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)
	srv := httpserver.New("256.0.0.1:0", http.NotFoundHandler(), logger)
	if err := httpserver.Run(context.Background(), srv, logger, time.Second, nil); err == nil {
		t.Fatal("Run with a bad address returned nil")
	}
}
