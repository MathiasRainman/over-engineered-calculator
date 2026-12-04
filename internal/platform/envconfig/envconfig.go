// Package envconfig reads startup configuration from environment variables.
//
// A Reader collects every problem instead of stopping at the first, so a
// misconfigured program reports all of them at once and refuses to start.
package envconfig

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
)

// Reader reads variables through a lookup function, normally os.LookupEnv.
type Reader struct {
	lookup func(string) (string, bool)
	errs   []error
}

// New returns a Reader that uses lookup.
func New(lookup func(string) (string, bool)) *Reader {
	return &Reader{lookup: lookup}
}

// String returns the variable, or def when it is unset or empty.
func (reader *Reader) String(name, def string) string {
	if val, ok := reader.lookup(name); ok && val != "" {
		return val
	}
	return def
}

// Required returns the variable and records an error when it is unset or
// empty.
func (reader *Reader) Required(name string) string {
	val, ok := reader.lookup(name)
	if !ok || val == "" {
		reader.errs = append(reader.errs, fmt.Errorf("%s is required", name))
	}
	return val
}

// RequiredURL returns the variable and records an error when it is unset,
// empty or not an absolute http or https URL.
func (reader *Reader) RequiredURL(name string) string {
	val := reader.Required(name)
	if val == "" {
		return val
	}
	if parsed, err := url.Parse(val); err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		reader.errs = append(reader.errs, fmt.Errorf("%s: must be an http or https URL", name))
	}
	return val
}

// LogLevel returns the variable as a log level, or def when it is unset.
func (reader *Reader) LogLevel(name string, def slog.Level) slog.Level {
	val := reader.String(name, "")
	if val == "" {
		return def
	}
	level, err := logging.ParseLevel(val)
	if err != nil {
		reader.errs = append(reader.errs, fmt.Errorf("%s: %w", name, err))
	}
	return level
}

// Check records err against the variable name when it is not nil. Use it for
// validation the Reader does not know about. It never echoes the value, which
// may be a secret.
func (reader *Reader) Check(name string, err error) {
	if err != nil {
		reader.errs = append(reader.errs, fmt.Errorf("%s: %w", name, err))
	}
}

// Err returns every problem found so far, joined, or nil.
func (reader *Reader) Err() error {
	return errors.Join(reader.errs...)
}
