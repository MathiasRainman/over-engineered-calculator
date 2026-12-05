// Package logging builds the service's structured logger.
//
// Every line is one JSON object on the writer, with field names that Google
// Cloud Logging reads as is: severity, message and time, plus the fixed
// fields service, version and environment. A request id stored in the
// context with WithRequestID is added to every line logged with that
// context, under request_id, and so are the trace and span ids of the span
// in the context, under the names Cloud Logging reads.
package logging

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"go.opentelemetry.io/otel/trace"
)

// Fixed field names. Use these instead of string literals so the same thing
// is always called the same.
const (
	KeyService     = "service"
	KeyVersion     = "version"
	KeyEnvironment = "environment"
	KeyRequestID   = "request_id"
	KeyError       = "error"
	// The trace fields Cloud Logging reads, on lines logged inside a span (ADR 0012).
	KeyTrace        = "logging.googleapis.com/trace"
	KeySpanID       = "logging.googleapis.com/spanId"
	KeyTraceSampled = "logging.googleapis.com/trace_sampled"
)

// Options are the fixed fields of every line and the minimum level.
type Options struct {
	Level       slog.Leveler
	Service     string
	Version     string
	Environment string
	// TraceProject, when set, is the Google project that traces are named
	// under: the trace field becomes projects/<it>/traces/<id>, the form Cloud
	// Logging links to Cloud Trace. Empty writes the bare trace id.
	TraceProject string
}

// New returns a logger that writes JSON lines to out.
func New(out io.Writer, opts Options) *slog.Logger {
	handler := slog.NewJSONHandler(out, &slog.HandlerOptions{Level: opts.Level, ReplaceAttr: cloudNames})
	return slog.New(contextHandler{Handler: handler, traceProject: opts.TraceProject}).With(
		slog.String(KeyService, opts.Service),
		slog.String(KeyVersion, opts.Version),
		slog.String(KeyEnvironment, opts.Environment),
	)
}

// ParseLevel reads debug, info, warn or error, in any case.
func ParseLevel(str string) (slog.Level, error) {
	switch strings.ToLower(str) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	}
	return 0, fmt.Errorf("unknown log level %q, want debug, info, warn or error", str)
}

// cloudNames renames the built-in keys to the names Cloud Logging expects.
func cloudNames(groups []string, attr slog.Attr) slog.Attr {
	if len(groups) > 0 {
		return attr
	}
	switch attr.Key {
	case slog.LevelKey:
		level, _ := attr.Value.Any().(slog.Level)
		return slog.String("severity", severity(level))
	case slog.MessageKey:
		attr.Key = "message"
	}
	return attr
}

func severity(level slog.Level) string {
	switch {
	case level >= slog.LevelError:
		return "ERROR"
	case level >= slog.LevelWarn:
		return "WARNING"
	case level >= slog.LevelInfo:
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

// contextHandler adds the request id and the span from the context to each record.
type contextHandler struct {
	slog.Handler
	traceProject string
}

func (handler contextHandler) Handle(ctx context.Context, record slog.Record) error {
	if id := RequestID(ctx); id != "" {
		record.AddAttrs(slog.String(KeyRequestID, id))
	}
	if span := trace.SpanContextFromContext(ctx); span.IsValid() {
		traceName := span.TraceID().String()
		if handler.traceProject != "" {
			traceName = "projects/" + handler.traceProject + "/traces/" + traceName
		}
		record.AddAttrs(
			slog.String(KeyTrace, traceName),
			slog.String(KeySpanID, span.SpanID().String()),
			slog.Bool(KeyTraceSampled, span.IsSampled()),
		)
	}
	return handler.Handler.Handle(ctx, record)
}

func (handler contextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return contextHandler{Handler: handler.Handler.WithAttrs(attrs), traceProject: handler.traceProject}
}

func (handler contextHandler) WithGroup(name string) slog.Handler {
	return contextHandler{Handler: handler.Handler.WithGroup(name), traceProject: handler.traceProject}
}
