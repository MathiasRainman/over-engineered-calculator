package main

import (
	"log/slog"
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
	// level is LOG_LEVEL until the runtime settings arrive; nil in tests.
	level *slog.LevelVar
	// settingsStart is how long the start waits for the config service; zero is ADR 0010's 30 s.
	settingsStart time.Duration
}

// loadConfig reads and validates the configuration; the error lists every problem and no value.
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
		ConfigURL:       reader.RequiredURL("CONFIG_URL"),
	}
	if cfg.DatabaseURL != "" {
		reader.Check("DATABASE_URL", postgres.ParseURL(cfg.DatabaseURL))
	}
	return cfg, reader.Err()
}

// buildVersion is set by the Dockerfile with -ldflags "-X main.buildVersion=...".
var buildVersion string
