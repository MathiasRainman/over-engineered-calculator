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
)

// defaults is a settings source at the catalogue's defaults.
type defaults struct{}

func (defaults) Snapshot() *settings.Snapshot { return settings.Defaults() }

func TestRoutesWithoutDatabase(t *testing.T) {
	pool, err := pgxpool.New(context.Background(), "postgres://u:p@127.0.0.1:1/db?connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	var logs bytes.Buffer
	logger := logging.New(&logs, logging.Options{Level: slog.LevelInfo})
	mag, err := magwasm.New(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	h := newHandler(game.New(pool, mag, defaults{}, logger), authtest.Start(t).Verifier(t), logger)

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
		h.ServeHTTP(rec, httptest.NewRequest(tt.method, tt.path, nil))
		if rec.Code != tt.want || rec.Header().Get("Content-Type") != tt.contentType || rec.Header().Get("X-Request-Id") == "" {
			t.Errorf("%s %s: %d %q %v, want %d %q and a request id", tt.method, tt.path, rec.Code, rec.Header().Get("Content-Type"), rec.Header(), tt.want, tt.contentType)
		}
	}
	if !strings.Contains(logs.String(), `"message":"request"`) || !strings.Contains(logs.String(), `"route":"GET /healthz"`) {
		t.Errorf("no access log with the route: %s", logs.String())
	}
}

func TestLoadConfig(t *testing.T) {
	env := func(m map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
	}
	const dsn = "postgres://user:s3cret@db:5432/x" //nolint:gosec // fake credentials; the test checks errors never echo them
	const issuer = "http://keycloak/realms/calculator"

	c, err := loadConfig(env(map[string]string{"DATABASE_URL": dsn, "PUBSUB_PROJECT_ID": "p", "OIDC_ISSUER_URL": issuer, "OIDC_AUDIENCE": "calculator-api", "CONFIG_URL": "http://config:8080"}))
	if err != nil || c != (config{Addr: ":8080", DatabaseURL: dsn, PubSubProjectID: "p", LogLevel: slog.LevelInfo, Environment: "local", Auth: auth.Config{IssuerURL: issuer, DiscoveryURL: issuer, Audience: "calculator-api"}, ConfigURL: "http://config:8080"}) {
		t.Errorf("defaults: %+v, %v", c, err)
	}
	c, err = loadConfig(env(map[string]string{"DATABASE_URL": dsn, "PUBSUB_PROJECT_ID": "p", "OIDC_ISSUER_URL": issuer, "OIDC_AUDIENCE": "calculator-api", "CONFIG_URL": "http://config:8080", "HTTP_ADDR": "127.0.0.1:9000", "LOG_LEVEL": "debug", "ENVIRONMENT": "ci"}))
	if err != nil || c.Addr != "127.0.0.1:9000" || c.LogLevel != slog.LevelDebug || c.Environment != "ci" {
		t.Errorf("explicit: %+v, %v", c, err)
	}
	_, err = loadConfig(env(map[string]string{"LOG_LEVEL": "loud"}))
	for _, want := range []string{"DATABASE_URL is required", "PUBSUB_PROJECT_ID is required", "OIDC_ISSUER_URL is required", "OIDC_AUDIENCE is required", "CONFIG_URL is required", "LOG_LEVEL"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %q among the problems", err, want)
		}
	}
	_, err = loadConfig(env(map[string]string{"DATABASE_URL": "postgres://user:s3cret@db:notaport/x", "PUBSUB_PROJECT_ID": "p", "OIDC_ISSUER_URL": issuer, "OIDC_AUDIENCE": "calculator-api", "CONFIG_URL": "http://config:8080"}))
	if err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("bad URL: got %v; want an error without the password", err)
	}
}
