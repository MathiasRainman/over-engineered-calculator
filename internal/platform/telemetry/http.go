package telemetry

import (
	"net/http"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"
)

// untraced are the probe routes: measured, but without a span every few seconds.
var untraced = map[string]bool{"GET /healthz": true, "GET /readyz": true}

// Middleware starts a server span per request, continuing the caller's trace
// from its traceparent header, and records the request metrics. The span's
// name and the route label are the pattern route returns, never the path.
// Put it first, so the logs of the other middlewares carry the span.
func Middleware(route func(*http.Request) string) func(http.Handler) http.Handler {
	metrics := newHTTPMetrics()
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
			start := time.Now()
			pattern := route(req)
			ctx := otel.GetTextMapPropagator().Extract(req.Context(), propagation.HeaderCarrier(req.Header))
			span := trace.SpanFromContext(ctx)
			if !untraced[pattern] {
				ctx, span = tracer().Start(ctx, pattern, trace.WithSpanKind(trace.SpanKindServer),
					trace.WithAttributes(semconv.HTTPRoute(pattern), attribute.String(LabelMethod, req.Method)))
				defer span.End()
			}
			rec := &status{ResponseWriter: res}
			next.ServeHTTP(rec, req.WithContext(ctx))
			code := rec.code
			if code == 0 {
				code = http.StatusOK
			}
			span.SetAttributes(attribute.Int(LabelStatus, code))
			if code >= http.StatusInternalServerError {
				span.SetStatus(codes.Error, http.StatusText(code))
			}
			metrics.record(ctx, pattern, req.Method, code, time.Since(start))
		})
	}
}

// status remembers the response code.
type status struct {
	http.ResponseWriter
	code int
}

func (rec *status) WriteHeader(code int) {
	if rec.code == 0 {
		rec.code = code
	}
	rec.ResponseWriter.WriteHeader(code)
}

func (rec *status) Write(buf []byte) (int, error) {
	if rec.code == 0 {
		rec.code = http.StatusOK
	}
	return rec.ResponseWriter.Write(buf)
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (rec *status) Unwrap() http.ResponseWriter { return rec.ResponseWriter }

// Transport returns base, or http.DefaultTransport when nil, with a client
// span per request and the traceparent header of that span.
func Transport(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return transport{base: base}
}

type transport struct{ base http.RoundTripper }

func (trans transport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx, span := tracer().Start(req.Context(), req.Method, trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.String(LabelMethod, req.Method), semconv.ServerAddress(req.URL.Hostname())))
	defer span.End()
	out := req.Clone(ctx)
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(out.Header))
	resp, err := trans.base.RoundTrip(out)
	if err != nil {
		span.SetStatus(codes.Error, "request failed")
		return resp, err
	}
	span.SetAttributes(attribute.Int(LabelStatus, resp.StatusCode))
	if resp.StatusCode >= http.StatusInternalServerError {
		span.SetStatus(codes.Error, http.StatusText(resp.StatusCode))
	}
	return resp, nil
}
