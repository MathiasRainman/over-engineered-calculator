package main

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MathiasRainman/over-engineered-calculator/internal/game"
	"github.com/MathiasRainman/over-engineered-calculator/internal/game/magwasm"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth/authtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/settings"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry"
)

// defaults is a settings source at the catalogue's defaults.
type defaults struct{}

func (defaults) Snapshot() *settings.Snapshot { return settings.Defaults() }

func TestRoutesWithoutDatabase(test *testing.T) {
	pool, err := pgxpool.New(context.Background(), "postgres://u:p@127.0.0.1:1/db?connect_timeout=1")
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(pool.Close)
	var logs bytes.Buffer
	logger := logging.New(&logs, logging.Options{Level: slog.LevelInfo})
	mag, err := magwasm.New(test.Context())
	if err != nil {
		test.Fatal(err)
	}
	handler := newHandler(game.New(pool, mag, defaults{}, logger), authtest.Start(test).Verifier(test), logger)

	tests := []struct {
		method, path string
		want         int
		contentType  string
	}{
		{http.MethodGet, "/healthz", 200, "application/json"},
		{http.MethodPost, "/healthz", 405, "application/problem+json"},
		{http.MethodGet, "/nope", 404, "application/problem+json"},
	}
	for _, tt := range tests {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(tt.method, tt.path, nil))
		if rec.Code != tt.want || rec.Header().Get("Content-Type") != tt.contentType || rec.Header().Get("X-Request-Id") == "" {
			test.Errorf("%s %s: %d %q %v, want %d %q and a request id", tt.method, tt.path, rec.Code, rec.Header().Get("Content-Type"), rec.Header(), tt.want, tt.contentType)
		}
	}
	if !strings.Contains(logs.String(), `"message":"request"`) || !strings.Contains(logs.String(), `"requestUrl":"/nope"`) || strings.Contains(logs.String(), `"route":"GET /healthz"`) {
		test.Errorf("want an access line for /nope and none for the healthy /healthz: %s", logs.String())
	}
}

func TestLoadConfig(test *testing.T) {
	env := func(values map[string]string) func(string) (string, bool) {
		return func(key string) (string, bool) { val, ok := values[key]; return val, ok }
	}
	const dsn = "postgres://user:s3cret@db:5432/x" //nolint:gosec // fake credentials; the test checks errors never echo them
	const issuer = "http://keycloak/realms/calculator"

	cfg, err := loadConfig(env(map[string]string{"DATABASE_URL": dsn, "PUBSUB_PROJECT_ID": "p", "OIDC_ISSUER_URL": issuer, "OIDC_AUDIENCE": "calculator-api", "CONFIG_URL": "http://config:8080"}))
	if err != nil || cfg != (config{Addr: ":8080", DatabaseURL: dsn, PubSubProjectID: "p", LogLevel: slog.LevelInfo, Environment: "local", Auth: auth.Config{IssuerURL: issuer, DiscoveryURL: issuer, Audience: "calculator-api"}, Telemetry: telemetry.Config{SampleRatio: 1}, ConfigURL: "http://config:8080"}) {
		test.Errorf("defaults: %+v, %v", cfg, err)
	}
	cfg, err = loadConfig(env(map[string]string{"DATABASE_URL": dsn, "PUBSUB_PROJECT_ID": "p", "OIDC_ISSUER_URL": issuer, "OIDC_AUDIENCE": "calculator-api", "CONFIG_URL": "http://config:8080", "HTTP_ADDR": "127.0.0.1:9000", "LOG_LEVEL": "debug", "ENVIRONMENT": "ci"}))
	if err != nil || cfg.Addr != "127.0.0.1:9000" || cfg.LogLevel != slog.LevelDebug || cfg.Environment != "ci" {
		test.Errorf("explicit: %+v, %v", cfg, err)
	}
	_, err = loadConfig(env(map[string]string{"LOG_LEVEL": "loud"}))
	for _, want := range []string{"DATABASE_URL is required", "PUBSUB_PROJECT_ID is required", "OIDC_ISSUER_URL is required", "OIDC_AUDIENCE is required", "CONFIG_URL is required", "LOG_LEVEL"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			test.Errorf("got %v, want %q among the problems", err, want)
		}
	}
	_, err = loadConfig(env(map[string]string{"DATABASE_URL": "postgres://user:s3cret@db:notaport/x", "PUBSUB_PROJECT_ID": "p", "OIDC_ISSUER_URL": issuer, "OIDC_AUDIENCE": "calculator-api", "CONFIG_URL": "http://config:8080"}))
	if err == nil || strings.Contains(err.Error(), "s3cret") {
		test.Errorf("bad URL: got %v; want an error without the password", err)
	}
}
