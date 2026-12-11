package telemetry_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/trace"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/envconfig"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry/telemetrytest"
)

func lookup(env map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		val, ok := env[name]
		return val, ok
	}
}

func TestReadConfig(test *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		want    telemetry.Config
		wantErr bool
	}{
		{"unset", nil, telemetry.Config{SampleRatio: 1}, false},
		{"endpoint and ratio", map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://lgtm:4318", "OTEL_TRACES_SAMPLER_ARG": "0.25"},
			telemetry.Config{Endpoint: "http://lgtm:4318", SampleRatio: 0.25}, false},
		{"endpoint not a URL", map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "lgtm:4318"}, telemetry.Config{}, true},
		{"ratio above one", map[string]string{"OTEL_TRACES_SAMPLER_ARG": "2"}, telemetry.Config{}, true},
		{"ratio not a number", map[string]string{"OTEL_TRACES_SAMPLER_ARG": "half"}, telemetry.Config{}, true},
	}
	for _, tt := range tests {
		test.Run(tt.name, func(test *testing.T) {
			reader := envconfig.New(lookup(tt.env))
			got := telemetry.ReadConfig(reader)
			if err := reader.Err(); (err != nil) != tt.wantErr {
				test.Fatalf("err = %v, want error %v", err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				test.Fatalf("config = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestOffWithoutEndpoint(test *testing.T) {
	before := runtime.NumGoroutine()
	shutdown, err := telemetry.Start(context.Background(), telemetry.Config{SampleRatio: 1}, telemetry.Resource{Service: "test"}, slog.New(slog.DiscardHandler))
	if err != nil {
		test.Fatal(err)
	}
	if telemetry.Enabled() {
		test.Error("enabled without an endpoint")
	}
	ctx, span := telemetry.StartConsumer(context.Background(), "sub", map[string]string{})
	if span.SpanContext().IsValid() {
		test.Error("a span was recorded")
	}
	if got := telemetry.Traceparent(ctx); got != "" {
		test.Errorf("traceparent = %q, want none", got)
	}
	telemetry.NewConsumed("sub").Record(ctx, "recorded", 1)
	if got := runtime.NumGoroutine(); got > before {
		test.Errorf("goroutines = %d, were %d", got, before)
	}
	if err := shutdown(context.Background()); err != nil {
		test.Fatal(err)
	}
}

func TestStartExportsToEndpoint(test *testing.T) {
	var mu sync.Mutex
	paths := map[string]bool{}
	collector := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
		_, _ = io.Copy(io.Discard, req.Body)
		mu.Lock()
		paths[req.URL.Path] = true
		mu.Unlock()
		res.Header().Set("Content-Type", "application/x-protobuf")
	}))
	defer collector.Close()

	shutdown, err := telemetry.Start(context.Background(), telemetry.Config{Endpoint: collector.URL, SampleRatio: 1},
		telemetry.Resource{Service: "test", Version: "v1"}, slog.New(slog.DiscardHandler))
	if err != nil {
		test.Fatal(err)
	}
	if !telemetry.Enabled() {
		test.Error("not enabled with an endpoint")
	}
	_, span := telemetry.StartConsumer(context.Background(), "sub", map[string]string{})
	span.End()
	telemetry.NewConsumed("sub").Record(context.Background(), "recorded", 1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := shutdown(ctx); err != nil {
		test.Fatal(err)
	}
	if telemetry.Enabled() {
		test.Error("still enabled after shutdown")
	}
	mu.Lock()
	defer mu.Unlock()
	for _, path := range []string{"/v1/traces", "/v1/metrics"} {
		if !paths[path] {
			test.Errorf("nothing posted to %s; got %v", path, paths)
		}
	}
}

func TestTraceparentLinksConsumer(test *testing.T) {
	rec := telemetrytest.Start(test)
	ctx, writer := telemetry.StartPublish(context.Background(), "calculations", "event-1", "")
	traceparent := telemetry.Traceparent(ctx)
	if len(traceparent) != 55 {
		test.Fatalf("traceparent = %q, want a W3C traceparent", traceparent)
	}
	writer.End()

	attrs := events.WithTraceparent(map[string]string{events.AttrEventID: "event-1"}, traceparent)
	_, consumer := telemetry.StartConsumer(ctx, "history-calculations", attrs)
	telemetry.End(consumer, "recorded", nil)

	spans := rec.Named("process history-calculations")
	if len(spans) != 1 {
		test.Fatalf("consumer spans = %d, want 1", len(spans))
	}
	got := spans[0]
	if got.SpanKind != trace.SpanKindConsumer {
		test.Errorf("kind = %v, want consumer", got.SpanKind)
	}
	if got.SpanContext.TraceID() == writer.SpanContext().TraceID() || got.Parent.IsValid() {
		test.Error("consumer span is a child of the writer; want a new trace")
	}
	if len(got.Links) != 1 || got.Links[0].SpanContext.SpanID() != writer.SpanContext().SpanID() ||
		got.Links[0].SpanContext.TraceID() != writer.SpanContext().TraceID() {
		test.Errorf("links = %+v, want one to the writer", got.Links)
	}
	if val := telemetrytest.Attr(got.Attributes, telemetry.LabelOutcome); val != "recorded" {
		test.Errorf("outcome = %q", val)
	}
}

func TestConsumerWithoutTraceparent(test *testing.T) {
	rec := telemetrytest.Start(test)
	for _, attrs := range []map[string]string{{}, {events.AttrTraceparent: "not a traceparent"}} {
		_, span := telemetry.StartConsumer(context.Background(), "game-calculations", attrs)
		span.End()
	}
	spans := rec.Named("process game-calculations")
	if len(spans) != 2 {
		test.Fatalf("spans = %d, want 2", len(spans))
	}
	for _, span := range spans {
		if !span.SpanContext.IsValid() || len(span.Links) != 0 {
			test.Errorf("span %v links %v, want its own trace without links", span.SpanContext, span.Links)
		}
	}
}

func TestWithTraceparentSkipsEmpty(test *testing.T) {
	attrs := events.WithTraceparent(map[string]string{}, "")
	if _, ok := attrs[events.AttrTraceparent]; ok {
		test.Error("empty traceparent added")
	}
}

func TestMiddlewareAndTransport(test *testing.T) {
	rec := telemetrytest.Start(test)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/items/{id}", func(res http.ResponseWriter, _ *http.Request) {
		res.WriteHeader(http.StatusTeapot)
	})
	route := func(req *http.Request) string {
		_, pattern := mux.Handler(req)
		return pattern
	}
	srv := httptest.NewServer(telemetry.Middleware(route)(mux))
	defer srv.Close()

	client := &http.Client{Transport: telemetry.Transport(nil)}
	ctx, parent := telemetry.StartPublish(context.Background(), "t", "", "")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/items/secret-42", nil)
	if err != nil {
		test.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		test.Fatal(err)
	}
	_ = resp.Body.Close()
	parent.End()

	servers := rec.Named("GET /v1/items/{id}")
	if len(servers) != 1 {
		test.Fatalf("server spans = %d, want 1 named by the pattern; spans %v", len(servers), rec.Spans())
	}
	server := servers[0]
	if server.SpanContext.TraceID() != parent.SpanContext().TraceID() {
		test.Error("server span is not in the caller's trace")
	}
	if got := telemetrytest.Attr(server.Attributes, telemetry.LabelRoute); got != "GET /v1/items/{id}" {
		test.Errorf("route = %q", got)
	}
	if got := telemetrytest.Attr(server.Attributes, telemetry.LabelStatus); got != "418" {
		test.Errorf("status = %q", got)
	}
	if len(rec.Named(http.MethodGet)) != 1 {
		test.Error("no client span")
	}

	hist, ok := rec.Metric(test, telemetry.MetricHTTPDuration).(metricdata.Histogram[float64])
	if !ok || len(hist.DataPoints) != 1 {
		test.Fatalf("duration = %+v", hist)
	}
	point := hist.DataPoints[0]
	if got := telemetrytest.Attr(point.Attributes.ToSlice(), telemetry.LabelRoute); got != "GET /v1/items/{id}" || point.Count != 1 {
		test.Errorf("route label %q count %d", got, point.Count)
	}
	for _, kv := range point.Attributes.ToSlice() {
		if kv.Value.String() == "/v1/items/secret-42" {
			test.Error("the path is a label")
		}
	}
}

func TestConsumedMetric(test *testing.T) {
	rec := telemetrytest.Start(test)
	consumed := telemetry.NewConsumed("history-calculations")
	consumed.Record(context.Background(), "recorded", 2)
	consumed.Record(context.Background(), "duplicate", 0)

	sum, ok := rec.Metric(test, telemetry.MetricConsumed).(metricdata.Sum[int64])
	if !ok || len(sum.DataPoints) != 2 {
		test.Fatalf("consumer_messages_total = %+v", sum)
	}
	attempts, ok := rec.Metric(test, telemetry.MetricDeliveryAttempt).(metricdata.Histogram[int64])
	if !ok || len(attempts.DataPoints) != 1 || attempts.DataPoints[0].Sum != 2 {
		test.Fatalf("delivery attempts = %+v, want one point of 2", attempts)
	}
}

// TestMetricsAreRegistered records every instrument once and checks that
// Metrics lists exactly what they register, with the units and kinds.
func TestMetricsAreRegistered(test *testing.T) {
	rec := telemetrytest.Start(test)
	ctx := context.Background()
	telemetry.NewOutbox().Record(ctx, 1, time.Second)
	telemetry.NewConsumed("sub").Record(ctx, "recorded", 1)
	telemetry.NewSettingsVersion().Record(ctx, 1)
	telemetry.NewWasmCalls().Record(ctx, "add", time.Millisecond)
	dead := telemetry.NewDeadLetters()
	dead.Received(ctx, "history-calculations", "CalculationPerformed")
	dead.Record(ctx, 1, time.Minute)
	srv := httptest.NewServer(telemetry.Middleware(func(*http.Request) string { return "GET /x" })(http.NotFoundHandler()))
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/x")
	if err != nil {
		test.Fatal(err)
	}
	_ = resp.Body.Close()

	// The middleware records after the response is written, so wait for it.
	var recorded []metricdata.Metrics
	for deadline := time.Now().Add(5 * time.Second); len(recorded) < len(telemetry.Metrics()) && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		recorded = rec.Metrics(test)
	}
	got := map[string]telemetry.Metric{}
	for _, met := range recorded {
		_, histogram := met.Data.(metricdata.Histogram[float64])
		_, intHistogram := met.Data.(metricdata.Histogram[int64])
		got[met.Name] = telemetry.Metric{Name: met.Name, Unit: met.Unit, Histogram: histogram || intHistogram}
	}
	for _, want := range telemetry.Metrics() {
		if got[want.Name] != want {
			test.Errorf("%s: registered as %+v, listed as %+v", want.Name, got[want.Name], want)
		}
		delete(got, want.Name)
	}
	for name := range got {
		test.Errorf("%s is registered but not listed in Metrics", name)
	}
}
