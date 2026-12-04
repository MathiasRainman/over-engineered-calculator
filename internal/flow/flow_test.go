// Package flow holds the one test that runs several services together: it
// is the only place that imports more than one service, because the trace it
// checks crosses all of them.
package flow

import (
	"context"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/api/calculateapi"
	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/api/gameapi"
	"github.com/MathiasRainman/over-engineered-calculator/api/historyapi"
	"github.com/MathiasRainman/over-engineered-calculator/internal/calculate"
	"github.com/MathiasRainman/over-engineered-calculator/internal/game"
	"github.com/MathiasRainman/over-engineered-calculator/internal/game/magwasm"
	"github.com/MathiasRainman/over-engineered-calculator/internal/gateway"
	"github.com/MathiasRainman/over-engineered-calculator/internal/history"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth/authtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/httpserver"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pgtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/postgres"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub/pubsubtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/settings"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry/telemetrytest"
)

// defaults is a settings source at the catalogue's defaults.
type defaults struct{}

func (defaults) Snapshot() *settings.Snapshot { return settings.Defaults() }

// serve runs a service's handler behind the telemetry and auth middleware, as the services wire it.
func serve(test *testing.T, verifier *auth.Verifier, register func(*http.ServeMux)) *httptest.Server {
	test.Helper()
	mux := http.NewServeMux()
	register(mux)
	route := func(req *http.Request) string {
		_, pattern := mux.Handler(req)
		return pattern
	}
	srv := httptest.NewServer(httpserver.Chain(mux, telemetry.Middleware(route), httpserver.RequestID(), verifier.Middleware))
	test.Cleanup(srv.Close)
	return srv
}

// TestOneTraceFollowsACalculation makes a calculation through the gateway
// and finds the picture ADR 0012 promises: the gateway and calculate in one
// trace, the relay's and both consumers' spans in their own, each linked to
// calculate's span, and a history row and a game credit at the end.
func TestOneTraceFollowsACalculation(test *testing.T) {
	rec := telemetrytest.Start(test)
	ctx := test.Context()
	logger := logging.New(io.Discard, logging.Options{Level: slog.LevelInfo, Service: "flow"})

	dbURL := pgtest.NewDatabase(test)
	pool, err := postgres.Open(ctx, dbURL, logger, time.Second)
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(pool.Close)
	for schema, migrations := range map[string]fs.FS{
		calculate.Schema: calculate.Migrations(), history.Schema: history.Migrations(), game.Schema: game.Migrations(),
	} {
		if err := postgres.Migrate(ctx, pool, migrations, schema, logger); err != nil {
			test.Fatal(err)
		}
	}

	fake := pubsubtest.Start(test)
	if _, err := fake.GServer.CreateSubscription(ctx, pubsubtest.ConsumerSubscription(events.GameSubscription, events.DeadLetterTopic(events.GameSubscription))); err != nil {
		test.Fatal(err)
	}
	client, err := pubsub.Open(ctx, pubsubtest.ProjectID)
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { _ = client.Close() })
	pub, err := client.Publisher(ctx, events.Topic)
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(pub.Stop)

	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{}, 3)
	test.Cleanup(func() {
		stop()
		for range cap(done) {
			<-done
		}
	})
	go func() { defer func() { done <- struct{}{} }(); calculate.Relay(runCtx, pool, pub, logger) }()

	historySvc := history.New(pool, logger)
	historySub, err := client.Subscriber(ctx, events.HistorySubscription)
	if err != nil {
		test.Fatal(err)
	}
	go func() { defer func() { done <- struct{}{} }(); _ = historySvc.Consume(runCtx, historySub) }()

	mag, err := magwasm.New(ctx)
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { _ = mag.Close(context.WithoutCancel(ctx)) })
	gameSvc := game.New(pool, mag, defaults{}, logger)
	gameSub, err := client.Subscriber(ctx, events.GameSubscription)
	if err != nil {
		test.Fatal(err)
	}
	go func() { defer func() { done <- struct{}{} }(); _ = gameSvc.Consume(runCtx, gameSub) }()

	issuer := authtest.Start(test)
	verifier := issuer.Verifier(test)
	calcSrv := serve(test, verifier, func(mux *http.ServeMux) {
		calculateapi.Register(mux, calculate.NewHandler(pool, defaults{}, logger), logger)
	})
	histSrv := serve(test, verifier, func(mux *http.ServeMux) { historyapi.Register(mux, historySvc, logger) })
	gameSrv := serve(test, verifier, func(mux *http.ServeMux) { gameapi.Register(mux, gameSvc, logger) })

	hc := &http.Client{Timeout: 5 * time.Second, Transport: telemetry.Transport(nil)}
	calc, err := calculateapi.NewClientWithResponses(calcSrv.URL, calculateapi.WithHTTPClient(hc), calculateapi.WithRequestEditorFn(auth.Forward))
	if err != nil {
		test.Fatal(err)
	}
	hist, err := historyapi.NewClientWithResponses(histSrv.URL, historyapi.WithHTTPClient(hc), historyapi.WithRequestEditorFn(auth.Forward))
	if err != nil {
		test.Fatal(err)
	}
	gameClient, err := gameapi.NewClientWithResponses(gameSrv.URL, gameapi.WithHTTPClient(hc), gameapi.WithRequestEditorFn(auth.Forward))
	if err != nil {
		test.Fatal(err)
	}
	gate := serve(test, verifier, func(mux *http.ServeMux) {
		api.Register(mux, gateway.New(calc, hist, gameClient, pool, logger), logger)
	})

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, gate.URL+"/v1/calculations", strings.NewReader(`{"expression":"6 * 7"}`))
	if err != nil {
		test.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+issuer.Token(test, "user-1", "demo"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		test.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		test.Fatalf("status %d, want 201", resp.StatusCode)
	}

	// The request trace: the gateway's server span and calculate's.
	gateSpan, handler := requestSpans(test, rec)
	if handler.SpanContext.TraceID() != gateSpan.SpanContext.TraceID() {
		test.Fatal("calculate's span is not in the gateway's trace")
	}

	// The relay and both consumers start their own traces, linked to calculate's span.
	for _, name := range []string{"send " + events.Topic, "process " + events.HistorySubscription, "process " + events.GameSubscription} {
		eventually(test, "the span "+name, func() bool { return len(rec.Named(name)) > 0 })
		span := rec.Named(name)[0]
		if span.SpanContext.TraceID() == handler.SpanContext.TraceID() {
			test.Errorf("%s is in the request's trace, want its own", name)
		}
		if !linked(span, handler) {
			test.Errorf("%s links %v, want calculate's span", name, span.Links)
		}
	}

	// The end of the picture: the history row and the game credit exist.
	eventually(test, "the history row and the game credit", func() bool {
		return outcome(test, rec, events.HistorySubscription) == "recorded" && outcome(test, rec, events.GameSubscription) == "credited"
	})
}

// requestSpans returns the gateway's and calculate's server spans of the
// calculation: both are named by the route, and only the gateway's is a root.
func requestSpans(test *testing.T, rec *telemetrytest.Recorder) (gateSpan, handler tracetest.SpanStub) {
	test.Helper()
	var servers []tracetest.SpanStub
	eventually(test, "both server spans", func() bool {
		servers = servers[:0]
		for _, span := range rec.Named("POST /v1/calculations") {
			if span.SpanKind == trace.SpanKindServer {
				servers = append(servers, span)
			}
		}
		return len(servers) == 2
	})
	if servers[0].Parent.IsValid() {
		return servers[1], servers[0]
	}
	return servers[0], servers[1]
}

// linked reports whether span links to target.
func linked(span, target tracetest.SpanStub) bool {
	for _, link := range span.Links {
		if link.SpanContext.SpanID() == target.SpanContext.SpanID() && link.SpanContext.TraceID() == target.SpanContext.TraceID() {
			return true
		}
	}
	return false
}

// outcome returns the outcome label of the one message subscription handled, or "".
func outcome(test *testing.T, rec *telemetrytest.Recorder, subscription string) string {
	test.Helper()
	sum, ok := rec.Metric(test, telemetry.MetricConsumed).(metricdata.Sum[int64])
	if !ok {
		return ""
	}
	for _, point := range sum.DataPoints {
		if got, _ := point.Attributes.Value(telemetry.LabelSubscription); got.AsString() == subscription {
			val, _ := point.Attributes.Value(telemetry.LabelOutcome)
			return val.AsString()
		}
	}
	return ""
}

// eventually fails the test unless cond holds within ten seconds.
func eventually(test *testing.T, what string, cond func() bool) {
	test.Helper()
	for deadline := time.Now().Add(10 * time.Second); !cond(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			test.Fatalf("timed out waiting for %s", what)
		}
	}
}
