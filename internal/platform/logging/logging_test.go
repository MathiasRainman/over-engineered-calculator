package logging_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"

	"go.opentelemetry.io/otel/trace"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
)

func decode(test *testing.T, buf []byte) map[string]any {
	test.Helper()
	var line map[string]any
	if err := json.Unmarshal(buf, &line); err != nil {
		test.Fatalf("not one JSON object: %q: %v", buf, err)
	}
	return line
}

func TestNewWritesCloudLoggingFields(test *testing.T) {
	var buf bytes.Buffer
	log := logging.New(&buf, logging.Options{Level: slog.LevelInfo, Service: "gateway", Version: "v1", Environment: "test"})

	ctx := logging.WithRequestID(context.Background(), "req-1")
	log.ErrorContext(ctx, "it broke", logging.KeyError, errors.New("cause"))

	got := decode(test, buf.Bytes())
	want := map[string]string{
		"severity": "ERROR", "message": "it broke", "service": "gateway", "version": "v1",
		"environment": "test", "request_id": "req-1", "error": "cause",
	}
	for key, val := range want {
		if got[key] != val {
			test.Errorf("%s = %v, want %q", key, got[key], val)
		}
	}
	for _, key := range []string{"level", "msg"} {
		if _, ok := got[key]; ok {
			test.Errorf("field %q should have been renamed", key)
		}
	}
}

func TestNewRespectsLevel(test *testing.T) {
	var buf bytes.Buffer
	log := logging.New(&buf, logging.Options{Level: slog.LevelWarn})
	log.Info("hidden")
	if buf.Len() != 0 {
		test.Fatalf("info logged at warn level: %s", buf.String())
	}
	log.Warn("shown")
	if got := decode(test, buf.Bytes())["severity"]; got != "WARNING" {
		test.Fatalf("severity = %v, want WARNING", got)
	}
}

func TestNoRequestIDWithoutContext(test *testing.T) {
	var buf bytes.Buffer
	logging.New(&buf, logging.Options{Level: slog.LevelDebug}).With("a", 1).WithGroup("g").Debug("x", "b", 2)
	got := decode(test, buf.Bytes())
	if _, ok := got["request_id"]; ok {
		test.Fatal("request_id set without one in the context")
	}
	if got["severity"] != "DEBUG" {
		test.Fatalf("severity = %v", got["severity"])
	}
}

func TestParseLevel(test *testing.T) {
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
			test.Errorf("ParseLevel(%q) = %v, %v", tt.in, got, err)
		}
	}
}

func TestTraceFieldsInsideSpan(test *testing.T) {
	var buf bytes.Buffer
	log := logging.New(&buf, logging.Options{Level: slog.LevelInfo})
	span := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    trace.TraceID{0x4b, 0xf9, 0x2f, 0x35, 0x77, 0xb3, 0x4d, 0xa6, 0xa3, 0xce, 0x92, 0x9d, 0x0e, 0x0e, 0x47, 0x36},
		SpanID:     trace.SpanID{0x00, 0xf0, 0x67, 0xaa, 0x0b, 0xa9, 0x02, 0xb7},
		TraceFlags: trace.FlagsSampled,
	})

	log.InfoContext(trace.ContextWithSpanContext(context.Background(), span), "inside")
	got := decode(test, buf.Bytes())
	want := map[string]any{
		logging.KeyTrace:        "4bf92f3577b34da6a3ce929d0e0e4736",
		logging.KeySpanID:       "00f067aa0ba902b7",
		logging.KeyTraceSampled: true,
	}
	for key, val := range want {
		if got[key] != val {
			test.Errorf("%s = %v, want %v", key, got[key], val)
		}
	}

	buf.Reset()
	log.InfoContext(context.Background(), "outside")
	if _, ok := decode(test, buf.Bytes())[logging.KeyTrace]; ok {
		test.Error("trace field without a span")
	}
}

func TestTraceProjectNamesTheTrace(test *testing.T) {
	var buf bytes.Buffer
	log := logging.New(&buf, logging.Options{Level: slog.LevelInfo, TraceProject: "demo-project"}).With("a", 1)
	span := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    trace.TraceID{0x4b, 0xf9, 0x2f, 0x35, 0x77, 0xb3, 0x4d, 0xa6, 0xa3, 0xce, 0x92, 0x9d, 0x0e, 0x0e, 0x47, 0x36},
		SpanID:     trace.SpanID{0x00, 0xf0, 0x67, 0xaa, 0x0b, 0xa9, 0x02, 0xb7},
		TraceFlags: trace.FlagsSampled,
	})

	log.InfoContext(trace.ContextWithSpanContext(context.Background(), span), "inside")
	want := "projects/demo-project/traces/4bf92f3577b34da6a3ce929d0e0e4736"
	if got := decode(test, buf.Bytes())[logging.KeyTrace]; got != want {
		test.Errorf("%s = %v, want %v", logging.KeyTrace, got, want)
	}
}
