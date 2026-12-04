package main

import (
	"bytes"
	"context"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth/authtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/settings"
)

// defaults is a settings source at the catalogue's defaults.
type defaults struct{}

func (defaults) Snapshot() *settings.Snapshot { return settings.Defaults() }

func TestRoutesWithoutDatabase(t *testing.T) {
	// Creating a pool does not connect, so it stands for a database that never answers.
	pool, err := pgxpool.New(context.Background(), "postgres://u:p@127.0.0.1:1/db?connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	var logs bytes.Buffer
	h := newHandler(pool, defaults{}, authtest.Start(t).Verifier(t), logging.New(&logs, logging.Options{Level: slog.LevelInfo, Service: serviceName}))

	for _, tt := range []struct {
		method, path, body string
		want               int
	}{
		{"GET", "/healthz", "", 200},
		{"GET", "/readyz", "", 503},
		{"POST", "/v1/calculations", `{"expression":"1 +"}`, 422},
		{"POST", "/healthz", "", 405},
		{"GET", "/nope", "", 404},
	} {
		req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tt.want {
			t.Errorf("%s %s: status %d, want %d", tt.method, tt.path, rec.Code, tt.want)
		}
		if rec.Header().Get("X-Request-Id") == "" {
			t.Errorf("%s %s: no X-Request-Id", tt.method, tt.path)
		}
	}
	if !strings.Contains(logs.String(), `"message":"request"`) || !strings.Contains(logs.String(), `"service":"calculate"`) {
		t.Errorf("no access log with service=calculate: %s", logs.String())
	}
}

func TestLoadConfig(t *testing.T) {
	env := func(m map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
	}
	const dsn = "postgres://user:s3cret@db:5432/x" //nolint:gosec // fake credentials; errors must never echo them
	const issuer = "http://keycloak/realms/calculator"

	c, err := loadConfig(env(map[string]string{"DATABASE_URL": dsn, "PUBSUB_PROJECT_ID": "p", "OIDC_ISSUER_URL": issuer, "OIDC_AUDIENCE": "calculator-api", "CONFIG_URL": "http://config:8080"}))
	if err != nil || c.Addr != ":8080" || c.LogLevel != slog.LevelInfo || c.Environment != "local" || c.DatabaseURL != dsn || c.PubSubProjectID != "p" || c.ConfigURL != "http://config:8080" {
		t.Errorf("defaults: %+v, %v", c, err)
	}

	c, err = loadConfig(env(map[string]string{"DATABASE_URL": dsn, "PUBSUB_PROJECT_ID": "p", "OIDC_ISSUER_URL": issuer, "OIDC_AUDIENCE": "calculator-api", "CONFIG_URL": "http://config:8080", "HTTP_ADDR": "127.0.0.1:9000", "LOG_LEVEL": "debug", "ENVIRONMENT": "ci"}))
	if err != nil || c.Addr != "127.0.0.1:9000" || c.LogLevel != slog.LevelDebug || c.Environment != "ci" {
		t.Errorf("explicit: %+v, %v", c, err)
	}

	_, err = loadConfig(env(map[string]string{"LOG_LEVEL": "loud"}))
	for _, want := range []string{"DATABASE_URL is required", "PUBSUB_PROJECT_ID is required", "OIDC_ISSUER_URL is required", "OIDC_AUDIENCE is required", "CONFIG_URL is required", "LOG_LEVEL"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err %v, want it to report %q", err, want)
		}
	}

	_, err = loadConfig(env(map[string]string{"DATABASE_URL": "postgres://user:s3cret@db:notaport/x", "PUBSUB_PROJECT_ID": "p", "OIDC_ISSUER_URL": issuer, "OIDC_AUDIENCE": "calculator-api", "CONFIG_URL": "http://config:8080"}))
	if err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("bad URL: got %v; want an error without the password", err)
	}
}
