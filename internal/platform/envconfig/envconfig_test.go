package envconfig_test

import (
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/envconfig"
)

func lookup(env map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		val, ok := env[key]
		return val, ok
	}
}

func TestReader(test *testing.T) {
	reader := envconfig.New(lookup(map[string]string{"SET": "x", "EMPTY": "", "LEVEL": "warn"}))

	if got := reader.String("SET", "d"); got != "x" {
		test.Errorf("String(SET) = %q", got)
	}
	if got := reader.String("EMPTY", "d"); got != "d" {
		test.Errorf("String(EMPTY) = %q, want default", got)
	}
	if got := reader.String("UNSET", "d"); got != "d" {
		test.Errorf("String(UNSET) = %q, want default", got)
	}
	if got := reader.Required("SET"); got != "x" {
		test.Errorf("Required(SET) = %q", got)
	}
	if got := reader.LogLevel("LEVEL", slog.LevelInfo); got != slog.LevelWarn {
		test.Errorf("LogLevel(LEVEL) = %v", got)
	}
	if got := reader.LogLevel("UNSET", slog.LevelError); got != slog.LevelError {
		test.Errorf("LogLevel(UNSET) = %v", got)
	}
	reader.Check("SET", nil)
	if err := reader.Err(); err != nil {
		test.Fatalf("Err() = %v, want nil", err)
	}
}

func TestReaderCollectsEveryError(test *testing.T) {
	reader := envconfig.New(lookup(map[string]string{"EMPTY": "", "LEVEL": "loud", "SECRET": "hunter2"}))
	reader.Required("MISSING")
	reader.Required("EMPTY")
	reader.LogLevel("LEVEL", slog.LevelInfo)
	reader.Check("SECRET", errors.New("not a URL"))

	err := reader.Err()
	if err == nil {
		test.Fatal("Err() = nil")
	}
	msg := err.Error()
	for _, want := range []string{"MISSING is required", "EMPTY is required", "LEVEL: unknown log level", "SECRET: not a URL"} {
		if !strings.Contains(msg, want) {
			test.Errorf("error %q does not mention %q", msg, want)
		}
	}
	if strings.Contains(msg, "hunter2") {
		test.Error("error echoes a value")
	}
}

func TestRequiredURL(test *testing.T) {
	for val, ok := range map[string]bool{
		"http://config:8080": true, "https://config.example": true,
		"": false, "config:8080": false, "ftp://config": false, "http://": false,
	} {
		reader := envconfig.New(func(string) (string, bool) { return val, val != "" })
		if got := reader.RequiredURL("CONFIG_URL"); got != val || (reader.Err() == nil) != ok {
			test.Errorf("%q: %q, %v", val, got, reader.Err())
		}
	}
}
