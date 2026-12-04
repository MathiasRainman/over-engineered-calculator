// Package telemetry sets up OpenTelemetry traces and metrics (ADR 0012):
// the SDK, OTLP export, the W3C trace context, and the helpers every service
// uses for HTTP, the outbox and the consumers. It also holds the only list of
// metric label names and the constructors of every metric.
//
// Without OTEL_EXPORTER_OTLP_ENDPOINT telemetry is off: Start changes
// nothing, spans are not recorded and metrics go nowhere.
package telemetry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"uuid"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/metric"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/envconfig"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
)

// scope names the tracer and the meter of every service.
const scope = "github.com/MathiasRainman/over-engineered-calculator"

// Config is where to export and how many traces to keep.
type Config struct {
	// Endpoint is the collector's OTLP/HTTP base URL; empty turns telemetry off.
	Endpoint string
	// SampleRatio is the share of new traces kept, 0 to 1.
	SampleRatio float64
}

// ReadConfig reads OTEL_EXPORTER_OTLP_ENDPOINT and OTEL_TRACES_SAMPLER_ARG (default 1).
func ReadConfig(reader *envconfig.Reader) Config {
	cfg := Config{Endpoint: reader.String("OTEL_EXPORTER_OTLP_ENDPOINT", ""), SampleRatio: 1}
	if cfg.Endpoint != "" {
		if parsed, err := url.Parse(cfg.Endpoint); err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			reader.Check("OTEL_EXPORTER_OTLP_ENDPOINT", errors.New("must be an http or https URL"))
		}
	}
	if raw := reader.String("OTEL_TRACES_SAMPLER_ARG", ""); raw != "" {
		ratio, err := strconv.ParseFloat(raw, 64)
		if err != nil || ratio < 0 || ratio > 1 {
			reader.Check("OTEL_TRACES_SAMPLER_ARG", errors.New("must be a number from 0 to 1"))
		}
		cfg.SampleRatio = ratio
	}
	return cfg
}

// Resource names the process in every span and metric.
type Resource struct {
	Service string
	Version string
	// Instance is service.instance.id; empty takes the host name, which is the pod's name in the cluster.
	Instance string
}

// enabled is true while providers from Start or Use are global.
var enabled atomic.Bool

// Enabled reports whether telemetry is on.
func Enabled() bool { return enabled.Load() }

// Start exports traces and metrics to cfg.Endpoint and makes the W3C trace
// context the propagator. Without an endpoint it does nothing. Call the
// returned function once, at exit, to flush and stop the exporters.
func Start(ctx context.Context, cfg Config, res Resource, logger *slog.Logger) (func(context.Context) error, error) {
	if cfg.Endpoint == "" {
		return func(context.Context) error { return nil }, nil
	}
	base := strings.TrimSuffix(cfg.Endpoint, "/")
	spans, err := otlptracehttp.New(ctx, otlptracehttp.WithEndpointURL(base+"/v1/traces"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: trace exporter: %w", err)
	}
	metrics, err := otlpmetrichttp.New(ctx, otlpmetrichttp.WithEndpointURL(base+"/v1/metrics"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: metric exporter: %w", err)
	}
	attrs, err := resource.Merge(resource.Default(), describe(res))
	if err != nil {
		return nil, fmt.Errorf("telemetry: resource: %w", err)
	}
	tracers := sdktrace.NewTracerProvider(
		sdktrace.WithResource(attrs),
		sdktrace.WithBatcher(spans),
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.TraceIDRatioBased(cfg.SampleRatio))),
	)
	meters := sdkmetric.NewMeterProvider(
		sdkmetric.WithResource(attrs),
		sdkmetric.WithReader(sdkmetric.NewPeriodicReader(metrics)),
	)
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		logger.Warn("telemetry export failed", logging.KeyError, err.Error())
	}))
	restore := Use(tracers, meters)
	return func(ctx context.Context) error {
		defer restore()
		return errors.Join(tracers.Shutdown(ctx), meters.Shutdown(ctx))
	}, nil
}

// describe returns the service's resource attributes.
func describe(res Resource) *resource.Resource {
	instance := res.Instance
	if instance == "" {
		instance, _ = os.Hostname()
	}
	if instance == "" {
		instance = uuid.NewV4().String()
	}
	return resource.NewWithAttributes(semconv.SchemaURL,
		semconv.ServiceName(res.Service),
		semconv.ServiceVersion(res.Version),
		semconv.ServiceInstanceID(instance),
	)
}

// Use makes the providers global, with the W3C trace context as propagator,
// and turns telemetry on. The returned function turns it off again. Tests
// use it through telemetrytest.
func Use(tracers trace.TracerProvider, meters metric.MeterProvider) (restore func()) {
	otel.SetTracerProvider(tracers)
	otel.SetMeterProvider(meters)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	enabled.Store(true)
	return func() {
		enabled.Store(false)
		otel.SetTracerProvider(tracenoop.NewTracerProvider())
		otel.SetMeterProvider(metricnoop.NewMeterProvider())
		otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())
	}
}

// tracer is the tracer of the global provider, looked up at each use so tests can swap it.
func tracer() trace.Tracer { return otel.Tracer(scope) }
