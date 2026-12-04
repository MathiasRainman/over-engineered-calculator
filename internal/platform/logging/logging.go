// Package logging builds the service's structured logger.
//
// Every line is one JSON object on the writer, with field names that Google
// Cloud Logging reads as is: severity, message and time, plus the fixed
// fields service, version and environment. A request id stored in the
// context with WithRequestID is added to every line logged with that
// context, under request_id.
package logging

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
)

// Fixed field names. Use these instead of string literals so the same thing
// is always called the same.
const (
	KeyService     = "service"
	KeyVersion     = "version"
	KeyEnvironment = "environment"
	KeyRequestID   = "request_id"
	KeyError       = "error"
)

// Options are the fixed fields of every line and the minimum level.
type Options struct {
	Level       slog.Leveler
	Service     string
	Version     string
	Environment string
}

// New returns a logger that writes JSON lines to w.
func New(w io.Writer, o Options) *slog.Logger {
	h := slog.NewJSONHandler(w, &slog.HandlerOptions{Level: o.Level, ReplaceAttr: cloudNames})
	return slog.New(contextHandler{h}).With(
		slog.String(KeyService, o.Service),
		slog.String(KeyVersion, o.Version),
		slog.String(KeyEnvironment, o.Environment),
	)
}

// ParseLevel reads debug, info, warn or error, in any case.
func ParseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(s) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	}
	return 0, fmt.Errorf("unknown log level %q, want debug, info, warn or error", s)
}

// cloudNames renames the built-in keys to the names Cloud Logging expects.
func cloudNames(groups []string, a slog.Attr) slog.Attr {
	if len(groups) > 0 {
		return a
	}
	switch a.Key {
	case slog.LevelKey:
		level, _ := a.Value.Any().(slog.Level)
		return slog.String("severity", severity(level))
	case slog.MessageKey:
		a.Key = "message"
	}
	return a
}

func severity(l slog.Level) string {
	switch {
	case l >= slog.LevelError:
		return "ERROR"
	case l >= slog.LevelWarn:
		return "WARNING"
	case l >= slog.LevelInfo:
		return "INFO"
	}
	return "DEBUG"
}

type ctxKey struct{}

// WithRequestID returns a context that carries the request id.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, ctxKey{}, id)
}

// RequestID returns the request id in ctx, or "".
func RequestID(ctx context.Context) string {
	id, _ := ctx.Value(ctxKey{}).(string)
	return id
}

// contextHandler adds the request id from the context to each record.
type contextHandler struct{ slog.Handler }

func (h contextHandler) Handle(ctx context.Context, r slog.Record) error {
	if id := RequestID(ctx); id != "" {
		r.AddAttrs(slog.String(KeyRequestID, id))
	}
	return h.Handler.Handle(ctx, r)
}

func (h contextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return contextHandler{h.Handler.WithAttrs(attrs)}
}

func (h contextHandler) WithGroup(name string) slog.Handler {
	return contextHandler{h.Handler.WithGroup(name)}
}
