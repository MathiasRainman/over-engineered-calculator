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
)

// config is the startup configuration, read once from the environment.
type config struct {
	Addr            string
	DatabaseURL     string // holds a password; never logged
	PubSubProjectID string
	LogLevel        slog.Level
	Environment     string
	Auth            auth.Config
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
	r := envconfig.New(lookup)
	c := config{
		Addr:            r.String("HTTP_ADDR", ":8080"),
		DatabaseURL:     r.Required("DATABASE_URL"),
		PubSubProjectID: r.Required("PUBSUB_PROJECT_ID"),
		LogLevel:        r.LogLevel("LOG_LEVEL", slog.LevelInfo),
		Environment:     r.String("ENVIRONMENT", "local"),
		Auth:            auth.ReadConfig(r),
		ConfigURL:       r.RequiredURL("CONFIG_URL"),
	}
	if raw := r.Required("DEAD_LETTER_SOURCES"); raw != "" {
		var err error
		c.Sources, err = parseSources(raw)
		r.Check("DEAD_LETTER_SOURCES", err)
	}
	if c.DatabaseURL != "" {
		r.Check("DATABASE_URL", postgres.ParseURL(c.DatabaseURL))
	}
	return c, r.Err()
}

// source is a consumer subscription and the topic it reads.
type source struct {
	Subscription string
	Topic        string
}

// parseSources reads "<subscription>=<topic>[,<subscription>=<topic>...]".
func parseSources(s string) ([]source, error) {
	var out []source
	seen := map[string]bool{}
	for i, entry := range strings.Split(s, ",") {
		sub, topic, ok := strings.Cut(strings.TrimSpace(entry), "=")
		sub, topic = strings.TrimSpace(sub), strings.TrimSpace(topic)
		switch {
		case !ok:
			return nil, fmt.Errorf("entry %d is not <subscription>=<topic>", i+1)
		case sub == "" || topic == "":
			return nil, fmt.Errorf("entry %d has an empty subscription or topic", i+1)
		case strings.Contains(topic, "="):
			return nil, fmt.Errorf("entry %d is not <subscription>=<topic>", i+1)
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
