package logging_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
)

func decode(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("not one JSON object: %q: %v", b, err)
	}
	return m
}

func TestNewWritesCloudLoggingFields(t *testing.T) {
	var buf bytes.Buffer
	log := logging.New(&buf, logging.Options{Level: slog.LevelInfo, Service: "gateway", Version: "v1", Environment: "test"})

	ctx := logging.WithRequestID(context.Background(), "req-1")
	log.ErrorContext(ctx, "it broke", logging.KeyError, errors.New("cause"))

	got := decode(t, buf.Bytes())
	want := map[string]string{
		"severity": "ERROR", "message": "it broke", "service": "gateway", "version": "v1",
		"environment": "test", "request_id": "req-1", "error": "cause",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %v, want %q", k, got[k], v)
		}
	}
	for _, k := range []string{"level", "msg"} {
		if _, ok := got[k]; ok {
			t.Errorf("field %q should have been renamed", k)
		}
	}
}

func TestNewRespectsLevel(t *testing.T) {
	var buf bytes.Buffer
	log := logging.New(&buf, logging.Options{Level: slog.LevelWarn})
	log.Info("hidden")
	if buf.Len() != 0 {
		t.Fatalf("info logged at warn level: %s", buf.String())
	}
	log.Warn("shown")
	if got := decode(t, buf.Bytes())["severity"]; got != "WARNING" {
		t.Fatalf("severity = %v, want WARNING", got)
	}
}

func TestNoRequestIDWithoutContext(t *testing.T) {
	var buf bytes.Buffer
	logging.New(&buf, logging.Options{Level: slog.LevelDebug}).With("a", 1).WithGroup("g").Debug("x", "b", 2)
	got := decode(t, buf.Bytes())
	if _, ok := got["request_id"]; ok {
		t.Fatal("request_id set without one in the context")
	}
	if got["severity"] != "DEBUG" {
		t.Fatalf("severity = %v", got["severity"])
	}
}

func TestParseLevel(t *testing.T) {
	tests := []struct {
		in      string
		want    slog.Level
		wantErr bool
	}{
		{"debug", slog.LevelDebug, false},
		{"INFO", slog.LevelInfo, false},
		{"warn", slog.LevelWarn, false},
		{"warning", slog.LevelWarn, false},
		{"Error", slog.LevelError, false},
		{"", 0, true},
		{"verbose", 0, true},
	}
	for _, tt := range tests {
		got, err := logging.ParseLevel(tt.in)
		if (err != nil) != tt.wantErr || got != tt.want {
			t.Errorf("ParseLevel(%q) = %v, %v", tt.in, got, err)
		}
	}
}
