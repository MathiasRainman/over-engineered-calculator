package main

import (
	"encoding/base64"
	"errors"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/envconfig"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/postgres"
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
	Auth         auth.Config
	Session      web.SessionConfig
	// The runtime settings: the config service, and the Pub/Sub project of
	// its config-changed topic.
	ConfigURL       string
	PubSubProjectID string
	// level is LOG_LEVEL until the runtime settings arrive; nil in tests.
	level *slog.LevelVar
	// settingsStart is how long the start waits for the config service; zero is ADR 0010's 30 s.
	settingsStart time.Duration
}

// loadConfig reads and validates the configuration; the error lists every problem.
func loadConfig(lookup func(string) (string, bool)) (config, error) {
	r := envconfig.New(lookup)
	c := config{
		Addr:         r.String("HTTP_ADDR", ":8080"),
		CalculateURL: r.Required("CALCULATE_URL"),
		HistoryURL:   r.Required("HISTORY_URL"),
		GameURL:      r.Required("GAME_URL"),
		LogLevel:     r.LogLevel("LOG_LEVEL", slog.LevelInfo),
		Environment:  r.String("ENVIRONMENT", "local"),
		DatabaseURL:  r.Required("DATABASE_URL"),
		Auth:         auth.ReadConfig(r),
		Session: web.SessionConfig{
			ClientID:     r.String("OIDC_CLIENT_ID", "calculator-web"),
			ClientSecret: r.Required("OIDC_CLIENT_SECRET"),
			PublicURL:    strings.TrimSuffix(r.Required("PUBLIC_URL"), "/"),
		},
		ConfigURL:       r.RequiredURL("CONFIG_URL"),
		PubSubProjectID: r.Required("PUBSUB_PROJECT_ID"),
	}
	if c.DatabaseURL != "" {
		r.Check("DATABASE_URL", postgres.ParseURL(c.DatabaseURL))
	}
	if c.Session.PublicURL != "" {
		r.Check("PUBLIC_URL", checkURL(c.Session.PublicURL))
	}
	if key := r.Required("SESSION_KEY"); key != "" {
		k, err := base64.StdEncoding.DecodeString(key)
		if err != nil || len(k) != 32 {
			r.Check("SESSION_KEY", errors.New("must be 32 bytes in base64, as from openssl rand -base64 32"))
		}
		c.Session.Key = k
	}
	if c.CalculateURL != "" {
		r.Check("CALCULATE_URL", checkURL(c.CalculateURL))
	}
	if c.HistoryURL != "" {
		r.Check("HISTORY_URL", checkURL(c.HistoryURL))
	}
	if c.GameURL != "" {
		r.Check("GAME_URL", checkURL(c.GameURL))
	}
	return c, r.Err()
}

func checkURL(s string) error {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("must be an http or https URL")
	}
	return nil
}

// buildVersion is set by the Dockerfile with -ldflags "-X main.buildVersion=...".
var buildVersion string
