package envconfig_test

import (
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/envconfig"
)

func lookup(env map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	}
}

func TestReader(t *testing.T) {
	r := envconfig.New(lookup(map[string]string{"SET": "x", "EMPTY": "", "LEVEL": "warn"}))

	if got := r.String("SET", "d"); got != "x" {
		t.Errorf("String(SET) = %q", got)
	}
	if got := r.String("EMPTY", "d"); got != "d" {
		t.Errorf("String(EMPTY) = %q, want default", got)
	}
	if got := r.String("UNSET", "d"); got != "d" {
		t.Errorf("String(UNSET) = %q, want default", got)
	}
	if got := r.Required("SET"); got != "x" {
		t.Errorf("Required(SET) = %q", got)
	}
	if got := r.LogLevel("LEVEL", slog.LevelInfo); got != slog.LevelWarn {
		t.Errorf("LogLevel(LEVEL) = %v", got)
	}
	if got := r.LogLevel("UNSET", slog.LevelError); got != slog.LevelError {
		t.Errorf("LogLevel(UNSET) = %v", got)
	}
	r.Check("SET", nil)
	if err := r.Err(); err != nil {
		t.Fatalf("Err() = %v, want nil", err)
	}
}

func TestReaderCollectsEveryError(t *testing.T) {
	r := envconfig.New(lookup(map[string]string{"EMPTY": "", "LEVEL": "loud", "SECRET": "hunter2"}))
	r.Required("MISSING")
	r.Required("EMPTY")
	r.LogLevel("LEVEL", slog.LevelInfo)
	r.Check("SECRET", errors.New("not a URL"))

	err := r.Err()
	if err == nil {
		t.Fatal("Err() = nil")
	}
	msg := err.Error()
	for _, want := range []string{"MISSING is required", "EMPTY is required", "LEVEL: unknown log level", "SECRET: not a URL"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q does not mention %q", msg, want)
		}
	}
	if strings.Contains(msg, "hunter2") {
		t.Error("error echoes a value")
	}
}

func TestRequiredURL(t *testing.T) {
	for v, ok := range map[string]bool{
		"http://config:8080": true, "https://config.example": true,
		"": false, "config:8080": false, "ftp://config": false, "http://": false,
	} {
		r := envconfig.New(func(string) (string, bool) { return v, v != "" })
		if got := r.RequiredURL("CONFIG_URL"); got != v || (r.Err() == nil) != ok {
			t.Errorf("%q: %q, %v", v, got, r.Err())
		}
	}
}
