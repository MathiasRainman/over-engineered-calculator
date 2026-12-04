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
func (r *Reader) String(name, def string) string {
	if v, ok := r.lookup(name); ok && v != "" {
		return v
	}
	return def
}

// Required returns the variable and records an error when it is unset or
// empty.
func (r *Reader) Required(name string) string {
	v, ok := r.lookup(name)
	if !ok || v == "" {
		r.errs = append(r.errs, fmt.Errorf("%s is required", name))
	}
	return v
}

// RequiredURL returns the variable and records an error when it is unset,
// empty or not an absolute http or https URL.
func (r *Reader) RequiredURL(name string) string {
	v := r.Required(name)
	if v == "" {
		return v
	}
	if u, err := url.Parse(v); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		r.errs = append(r.errs, fmt.Errorf("%s: must be an http or https URL", name))
	}
	return v
}

// LogLevel returns the variable as a log level, or def when it is unset.
func (r *Reader) LogLevel(name string, def slog.Level) slog.Level {
	v := r.String(name, "")
	if v == "" {
		return def
	}
	l, err := logging.ParseLevel(v)
	if err != nil {
		r.errs = append(r.errs, fmt.Errorf("%s: %w", name, err))
	}
	return l
}

// Check records err against the variable name when it is not nil. Use it for
// validation the Reader does not know about. It never echoes the value, which
// may be a secret.
func (r *Reader) Check(name string, err error) {
	if err != nil {
		r.errs = append(r.errs, fmt.Errorf("%s: %w", name, err))
	}
}

// Err returns every problem found so far, joined, or nil.
func (r *Reader) Err() error {
	return errors.Join(r.errs...)
}
