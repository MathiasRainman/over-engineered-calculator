package main

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/envconfig"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/postgres"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry"
)

// config is the startup configuration, read once from the environment.
type config struct {
	Addr            string
	DatabaseURL     string // holds a password; never logged
	PubSubProjectID string
	LogLevel        slog.Level
	Environment     string
	// LogTraceProject, when set, makes log lines name traces projects/<it>/traces/<id>.
	LogTraceProject string
	Auth            auth.Config
	Telemetry       telemetry.Config
	ConfigURL       string
	// Sources are the consumer subscriptions whose dead letters it stores (ADR 0011).
	Sources []source
	// level is LOG_LEVEL until the runtime settings arrive; nil in tests.
	level *slog.LevelVar
	// settingsStart is how long the start waits for the config service; zero is ADR 0010's 30 s.
	settingsStart time.Duration
}

// loadConfig reads and validates the configuration; the error lists every problem and no value.
func loadConfig(lookup func(string) (string, bool)) (config, error) {
	env := envconfig.New(lookup)
	cfg := config{
		Addr:            env.String("HTTP_ADDR", ":8080"),
		DatabaseURL:     env.Required("DATABASE_URL"),
		PubSubProjectID: env.Required("PUBSUB_PROJECT_ID"),
		LogLevel:        env.LogLevel("LOG_LEVEL", slog.LevelInfo),
		Environment:     env.String("ENVIRONMENT", "local"),
		LogTraceProject: env.String("LOG_TRACE_PROJECT", ""),
		Auth:            auth.ReadConfig(env),
		Telemetry:       telemetry.ReadConfig(env),
		ConfigURL:       env.RequiredURL("CONFIG_URL"),
	}
	if raw := env.Required("DEAD_LETTER_SOURCES"); raw != "" {
		var err error
		cfg.Sources, err = parseSources(raw)
		env.Check("DEAD_LETTER_SOURCES", err)
	}
	if cfg.DatabaseURL != "" {
		env.Check("DATABASE_URL", postgres.ParseURL(cfg.DatabaseURL))
	}
	return cfg, env.Err()
}

// source is a consumer subscription and the topic it reads.
type source struct {
	Subscription string
	Topic        string
}

// parseSources reads "<subscription>=<topic>[,<subscription>=<topic>...]".
func parseSources(spec string) ([]source, error) {
	var out []source
	seen := map[string]bool{}
	for idx, entry := range strings.Split(spec, ",") {
		sub, topic, ok := strings.Cut(strings.TrimSpace(entry), "=")
		sub, topic = strings.TrimSpace(sub), strings.TrimSpace(topic)
		switch {
		case !ok:
			return nil, fmt.Errorf("entry %d is not <subscription>=<topic>", idx+1)
		case sub == "" || topic == "":
			return nil, fmt.Errorf("entry %d has an empty subscription or topic", idx+1)
		case strings.Contains(topic, "="):
			return nil, fmt.Errorf("entry %d is not <subscription>=<topic>", idx+1)
		case seen[sub]:
			return nil, errors.New("subscription " + sub + " is listed twice")
		}
		seen[sub] = true
		out = append(out, source{sub, topic})
	}
	return out, nil
}

// buildVersion is set by the Dockerfile with -ldflags "-X main.buildVersion=...".
var buildVersion string
