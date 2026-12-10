package main

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MathiasRainman/over-engineered-calculator/internal/deadletter"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth/authtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry"
)

func TestRoutesWithoutDatabase(test *testing.T) {
	pool, err := pgxpool.New(context.Background(), "postgres://u:p@127.0.0.1:1/db?connect_timeout=1")
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(pool.Close)
	var logs bytes.Buffer
	logger := logging.New(&logs, logging.Options{Level: slog.LevelInfo})
	handler := newHandler(deadletter.New(pool, logger), authtest.Start(test).Verifier(test), logger)

	tests := []struct {
		method, path string
		want         int
		contentType  string
	}{
		{http.MethodGet, "/healthz", 200, "application/json"},
		{http.MethodPost, "/healthz", 405, "application/problem+json"},
		{http.MethodGet, "/nope", 404, "application/problem+json"},
		{http.MethodGet, "/readyz", 503, "application/problem+json"},
		{http.MethodGet, "/v1/dead-letters", 401, "application/problem+json"},
		{http.MethodPost, "/v1/dead-letters/x/replay", 401, "application/problem+json"},
		{http.MethodGet, "/v1/dead-letters?limit=x", 400, "application/problem+json"},
	}
	for _, tt := range tests {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(tt.method, tt.path, nil))
		if rec.Code != tt.want || rec.Header().Get("Content-Type") != tt.contentType || rec.Header().Get("X-Request-Id") == "" {
			test.Errorf("%s %s: %d %q %v, want %d %q and a request id", tt.method, tt.path, rec.Code, rec.Header().Get("Content-Type"), rec.Header(), tt.want, tt.contentType)
		}
	}
	if !strings.Contains(logs.String(), `"message":"request"`) || !strings.Contains(logs.String(), `"route":"GET /readyz"`) || strings.Contains(logs.String(), `"route":"GET /healthz"`) {
		test.Errorf("want an access line for the failing /readyz and none for the healthy /healthz: %s", logs.String())
	}
}

func TestLoadConfig(test *testing.T) {
	env := func(vars map[string]string) func(string) (string, bool) {
		return func(key string) (string, bool) { val, ok := vars[key]; return val, ok }
	}
	const dsn = "postgres://user:s3cret@db:5432/x" //nolint:gosec // fake credentials; the test checks errors never echo them
	const issuer = "http://keycloak/realms/calculator"

	cfg, err := loadConfig(env(map[string]string{"DATABASE_URL": dsn, "PUBSUB_PROJECT_ID": "p", "OIDC_ISSUER_URL": issuer, "OIDC_AUDIENCE": "calculator-api", "CONFIG_URL": "http://config:8080", "DEAD_LETTER_SOURCES": "a=t"}))
	if err != nil || !reflect.DeepEqual(cfg, config{Addr: ":8080", DatabaseURL: dsn, PubSubProjectID: "p", LogLevel: slog.LevelInfo, Environment: "local", Auth: auth.Config{IssuerURL: issuer, DiscoveryURL: issuer, Audience: "calculator-api"}, Telemetry: telemetry.Config{SampleRatio: 1}, ConfigURL: "http://config:8080", Sources: []source{{"a", "t"}}}) {
		test.Errorf("defaults: %+v, %v", cfg, err)
	}
	cfg, err = loadConfig(env(map[string]string{"DATABASE_URL": dsn, "PUBSUB_PROJECT_ID": "p", "OIDC_ISSUER_URL": issuer, "OIDC_AUDIENCE": "calculator-api", "CONFIG_URL": "http://config:8080", "DEAD_LETTER_SOURCES": "a=t", "HTTP_ADDR": "127.0.0.1:9000", "LOG_LEVEL": "debug", "ENVIRONMENT": "ci"}))
	if err != nil || cfg.Addr != "127.0.0.1:9000" || cfg.LogLevel != slog.LevelDebug || cfg.Environment != "ci" {
		test.Errorf("explicit: %+v, %v", cfg, err)
	}
	_, err = loadConfig(env(map[string]string{"LOG_LEVEL": "loud"}))
	for _, want := range []string{"DATABASE_URL is required", "PUBSUB_PROJECT_ID is required", "OIDC_ISSUER_URL is required", "OIDC_AUDIENCE is required", "CONFIG_URL is required", "DEAD_LETTER_SOURCES is required", "LOG_LEVEL"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			test.Errorf("got %v, want %q among the problems", err, want)
		}
	}
	_, err = loadConfig(env(map[string]string{"DATABASE_URL": "postgres://user:s3cret@db:notaport/x", "PUBSUB_PROJECT_ID": "p", "OIDC_ISSUER_URL": issuer, "OIDC_AUDIENCE": "calculator-api", "CONFIG_URL": "http://config:8080", "DEAD_LETTER_SOURCES": "a=t"}))
	if err == nil || strings.Contains(err.Error(), "s3cret") {
		test.Errorf("bad URL: got %v; want an error without the password", err)
	}
}

func TestParseSources(test *testing.T) {
	tests := []struct {
		name, in string
		want     []source
		err      string // a part of the error; empty when the value is valid
	}{
		{name: "one", in: "history-calculations=calculations", want: []source{{"history-calculations", "calculations"}}},
		{name: "two on one topic", in: "history-calculations=calculations,game-calculations=calculations",
			want: []source{{"history-calculations", "calculations"}, {"game-calculations", "calculations"}}},
		{name: "two topics", in: "a=t1,b=t2", want: []source{{"a", "t1"}, {"b", "t2"}}},
		{name: "spaces", in: " a = t1 , b=t2 ", want: []source{{"a", "t1"}, {"b", "t2"}}},
		{name: "empty", in: "", err: "entry 1 is not"},
		{name: "no equals sign", in: "a", err: "entry 1 is not"},
		{name: "second entry malformed", in: "a=t,b", err: "entry 2 is not"},
		{name: "two equals signs", in: "a=t=u", err: "entry 1 is not"},
		{name: "empty subscription", in: "=t", err: "entry 1 has an empty"},
		{name: "empty topic", in: "a=", err: "entry 1 has an empty"},
		{name: "trailing comma", in: "a=t,", err: "entry 2 is not"},
		{name: "duplicate subscription", in: "a=t1,a=t2", err: "subscription a is listed twice"},
	}
	for _, tt := range tests {
		test.Run(tt.name, func(test *testing.T) {
			got, err := parseSources(tt.in)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					test.Fatalf("parseSources(%q) error %v, want %q", tt.in, err, tt.err)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(got, tt.want) {
				test.Errorf("parseSources(%q) = %v, %v; want %v", tt.in, got, err, tt.want)
			}
		})
	}
}

func TestLoadConfigRejectsBadSources(test *testing.T) {
	env := map[string]string{"DATABASE_URL": "postgres://u@db/x", "PUBSUB_PROJECT_ID": "p", "OIDC_ISSUER_URL": "http://keycloak/realms/calculator", "OIDC_AUDIENCE": "a", "CONFIG_URL": "http://config:8080"}
	for _, value := range []string{"", "a", "a=t,a=u"} {
		env["DEAD_LETTER_SOURCES"] = value
		_, err := loadConfig(func(key string) (string, bool) { val, ok := env[key]; return val, ok })
		if err == nil || !strings.Contains(err.Error(), "DEAD_LETTER_SOURCES") {
			test.Errorf("%q: got %v, want an error naming DEAD_LETTER_SOURCES", value, err)
		}
	}
}
