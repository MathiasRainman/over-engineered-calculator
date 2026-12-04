package main

import (
	"log/slog"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/envconfig"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/postgres"
)

// config is the environment only: the config service holds the others'
// runtime settings, not its own, so its LOG_LEVEL stays restart-only.
type config struct {
	Addr            string
	DatabaseURL     string // holds a password; never logged
	PubSubProjectID string
	LogLevel        slog.Level
	Environment     string
	Auth            auth.Config
}

// loadConfig reads and validates the configuration; the error lists every problem and never a value.
func loadConfig(lookup func(string) (string, bool)) (config, error) {
	r := envconfig.New(lookup)
	c := config{
		Addr:            r.String("HTTP_ADDR", ":8080"),
		DatabaseURL:     r.Required("DATABASE_URL"),
		PubSubProjectID: r.Required("PUBSUB_PROJECT_ID"),
		LogLevel:        r.LogLevel("LOG_LEVEL", slog.LevelInfo),
		Environment:     r.String("ENVIRONMENT", "local"),
		Auth:            auth.ReadConfig(r),
	}
	if c.DatabaseURL != "" {
		r.Check("DATABASE_URL", postgres.ParseURL(c.DatabaseURL))
	}
	return c, r.Err()
}

// buildVersion is set by the Dockerfile with -ldflags "-X main.buildVersion=...".
var buildVersion string
