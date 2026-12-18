package main

import (
	"encoding/base64"
	"errors"
	"log/slog"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/envconfig"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/postgres"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry"
	"github.com/MathiasRainman/over-engineered-calculator/internal/web"
)

// config is the startup configuration, read once from the environment.
type config struct {
	Addr         string
	CalculateURL string
	HistoryURL   string
	GameURL      string
	DatabaseURL  string // holds a password; never logged
	LogLevel     slog.Level
	Environment  string
	// LogTraceProject, when set, makes log lines name traces projects/<it>/traces/<id>.
	LogTraceProject string
	Auth            auth.Config
	Telemetry       telemetry.Config
	Session         web.SessionConfig
	// The runtime settings: the config service, and the Pub/Sub project of
	// its config-changed topic.
	ConfigURL       string
	PubSubProjectID string
	// DeadletterURL is the deadletter service, which the dead-letters page
	// calls with the user's token (ADR 0011).
	DeadletterURL string
	// level is LOG_LEVEL until the runtime settings arrive; nil in tests.
	level *slog.LevelVar
	// settingsStart is how long the start waits for the config service; zero is ADR 0010's 30 s.
	settingsStart time.Duration
	// listener, when set, is served instead of listening on Addr; tests only.
	listener net.Listener
}

// loadConfig reads and validates the configuration; the error lists every problem.
func loadConfig(lookup func(string) (string, bool)) (config, error) {
	reader := envconfig.New(lookup)
	cfg := config{
		Addr:            reader.String("HTTP_ADDR", ":8080"),
		CalculateURL:    reader.Required("CALCULATE_URL"),
		HistoryURL:      reader.Required("HISTORY_URL"),
		GameURL:         reader.Required("GAME_URL"),
		LogLevel:        reader.LogLevel("LOG_LEVEL", slog.LevelInfo),
		Environment:     reader.String("ENVIRONMENT", "local"),
		LogTraceProject: reader.String("LOG_TRACE_PROJECT", ""),
		DatabaseURL:     reader.Required("DATABASE_URL"),
		Auth:            auth.ReadConfig(reader),
		Telemetry:       telemetry.ReadConfig(reader),
		Session: web.SessionConfig{
			ClientID:     reader.String("OIDC_CLIENT_ID", "calculator-web"),
			ClientSecret: reader.Required("OIDC_CLIENT_SECRET"),
			PublicURL:    strings.TrimSuffix(reader.Required("PUBLIC_URL"), "/"),
		},
		ConfigURL:       reader.RequiredURL("CONFIG_URL"),
		PubSubProjectID: reader.Required("PUBSUB_PROJECT_ID"),
		DeadletterURL:   reader.RequiredURL("DEADLETTER_URL"),
	}
	if cfg.DatabaseURL != "" {
		reader.Check("DATABASE_URL", postgres.ParseURL(cfg.DatabaseURL))
	}
	if cfg.Session.PublicURL != "" {
		reader.Check("PUBLIC_URL", checkURL(cfg.Session.PublicURL))
	}
	if key := reader.Required("SESSION_KEY"); key != "" {
		raw, err := base64.StdEncoding.DecodeString(key)
		if err != nil || len(raw) != 32 {
			reader.Check("SESSION_KEY", errors.New("must be 32 bytes in base64, as from openssl rand -base64 32"))
		}
		cfg.Session.Key = raw
	}
	if cfg.CalculateURL != "" {
		reader.Check("CALCULATE_URL", checkURL(cfg.CalculateURL))
	}
	if cfg.HistoryURL != "" {
		reader.Check("HISTORY_URL", checkURL(cfg.HistoryURL))
	}
	if cfg.GameURL != "" {
		reader.Check("GAME_URL", checkURL(cfg.GameURL))
	}
	return cfg, reader.Err()
}

func checkURL(str string) error {
	parsed, err := url.Parse(str)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return errors.New("must be an http or https URL")
	}
	return nil
}

// buildVersion is set by the Dockerfile with -ldflags "-X main.buildVersion=...".
var buildVersion string
