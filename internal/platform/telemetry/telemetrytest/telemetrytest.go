// Package telemetrytest turns telemetry on for one test, recording spans
// and metrics in memory. The providers are global: a test that uses it must
// not run in parallel with another that does.
package telemetrytest

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry"
)

// Recorder holds what the test recorded.
type Recorder struct {
	spans  *tracetest.InMemoryExporter
	reader *sdkmetric.ManualReader
}

// Start turns telemetry on, sampling every trace, until the test ends.
func Start(test testing.TB) *Recorder {
	test.Helper()
	rec := &Recorder{spans: tracetest.NewInMemoryExporter(), reader: sdkmetric.NewManualReader()}
	tracers := sdktrace.NewTracerProvider(sdktrace.WithSyncer(rec.spans), sdktrace.WithSampler(sdktrace.AlwaysSample()))
	meters := sdkmetric.NewMeterProvider(sdkmetric.WithReader(rec.reader))
	restore := telemetry.Use(tracers, meters)
	test.Cleanup(func() {
		restore()
		_ = tracers.Shutdown(context.Background())
		_ = meters.Shutdown(context.Background())
	})
	return rec
}

// Spans returns the spans ended so far.
func (rec *Recorder) Spans() tracetest.SpanStubs { return rec.spans.GetSpans() }

// Named returns the ended spans called name.
func (rec *Recorder) Named(name string) tracetest.SpanStubs {
	var out tracetest.SpanStubs
	for _, span := range rec.spans.GetSpans() {
		if span.Name == name {
			out = append(out, span)
		}
	}
	return out
}

// Metrics returns every metric recorded so far.
func (rec *Recorder) Metrics(test testing.TB) []metricdata.Metrics {
	test.Helper()
	var data metricdata.ResourceMetrics
	if err := rec.reader.Collect(context.Background(), &data); err != nil {
		test.Fatalf("collect metrics: %v", err)
	}
	var out []metricdata.Metrics
	for _, scope := range data.ScopeMetrics {
		out = append(out, scope.Metrics...)
	}
	return out
}

// Metric returns the data points of the metric called name, or nil.
func (rec *Recorder) Metric(test testing.TB, name string) metricdata.Aggregation {
	test.Helper()
	var data metricdata.ResourceMetrics
	if err := rec.reader.Collect(context.Background(), &data); err != nil {
		test.Fatalf("collect metrics: %v", err)
	}
	for _, scope := range data.ScopeMetrics {
		for _, met := range scope.Metrics {
			if met.Name == name {
				return met.Data
			}
		}
	}
	return nil
}

// Attr returns the value of key among attrs, or "" when it is absent.
func Attr(attrs []attribute.KeyValue, key string) string {
	for _, kv := range attrs {
		if string(kv.Key) == key {
			return kv.Value.String()
		}
	}
	return ""
}
