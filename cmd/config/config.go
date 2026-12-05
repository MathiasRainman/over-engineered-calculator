package main

import (
	"log/slog"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/envconfig"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/postgres"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry"
)

// config is the environment only: the config service holds the others'
// runtime settings, not its own, so its LOG_LEVEL stays restart-only.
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
}

// loadConfig reads and validates the configuration; the error lists every problem and never a value.
func loadConfig(lookup func(string) (string, bool)) (config, error) {
	reader := envconfig.New(lookup)
	cfg := config{
		Addr:            reader.String("HTTP_ADDR", ":8080"),
		DatabaseURL:     reader.Required("DATABASE_URL"),
		PubSubProjectID: reader.Required("PUBSUB_PROJECT_ID"),
		LogLevel:        reader.LogLevel("LOG_LEVEL", slog.LevelInfo),
		Environment:     reader.String("ENVIRONMENT", "local"),
		LogTraceProject: reader.String("LOG_TRACE_PROJECT", ""),
		Auth:            auth.ReadConfig(reader),
		Telemetry:       telemetry.ReadConfig(reader),
	}
	if cfg.DatabaseURL != "" {
		reader.Check("DATABASE_URL", postgres.ParseURL(cfg.DatabaseURL))
	}
	return cfg, reader.Err()
}

// buildVersion is set by the Dockerfile with -ldflags "-X main.buildVersion=...".
var buildVersion string
