package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry/telemetrytest"
)

// TestTelemetryFollowsCalculation makes one calculation through a gateway
// stand-in and finds the spans of the gateway, calculate's handler, the
// relay's publish and a consumer: the first two in one trace, the others
// linked to calculate's span by the outbox's traceparent.
func TestTelemetryFollowsCalculation(test *testing.T) {
	rec := telemetrytest.Start(test)
	svc := newService(test)
	if err := svc.start(); err != nil {
		test.Fatal(err)
	}

	// The gateway's wiring: the middleware on its server, the transport on its client.
	client := &http.Client{Transport: telemetry.Transport(nil)}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/calculations", func(res http.ResponseWriter, req *http.Request) {
		out, err := http.NewRequestWithContext(req.Context(), http.MethodPost, svc.base+"/v1/calculations", req.Body)
		if err != nil {
			test.Error(err)
			return
		}
		out.Header.Set("Content-Type", "application/json")
		out.Header.Set("Authorization", req.Header.Get("Authorization"))
		resp, err := client.Do(out)
		if err != nil {
			test.Error(err)
			return
		}
		defer func() { _ = resp.Body.Close() }()
		res.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(res, resp.Body)
	})
	gateway := httptest.NewServer(telemetry.Middleware(func(req *http.Request) string {
		_, pattern := mux.Handler(req)
		return pattern
	})(mux))
	defer gateway.Close()

	req, err := http.NewRequest(http.MethodPost, gateway.URL+"/api/calculations", strings.NewReader(`{"expression":"6 * 7"}`))
	if err != nil {
		test.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+svc.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		test.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		test.Fatalf("status %d", resp.StatusCode)
	}

	gatewaySpan := server(test, rec.Named("POST /api/calculations"))
	handler := server(test, rec.Named("POST /v1/calculations"))
	if handler.SpanContext.TraceID() != gatewaySpan.SpanContext.TraceID() {
		test.Fatal("calculate's span is not in the gateway's trace")
	}
	if got := telemetrytest.Attr(handler.Attributes, telemetry.LabelRoute); got != "POST /v1/calculations" {
		test.Errorf("route = %q", got)
	}

	// The outbox row carried the handler's span to the message.
	eventually(test, "the event is published", func() bool { return len(svc.ps.Messages()) == 1 })
	msg := svc.ps.Messages()[0]
	parent := trace.SpanContextFromContext(contextFrom(msg.Attributes[events.AttrTraceparent]))
	if parent.TraceID() != handler.SpanContext.TraceID() || parent.SpanID() != handler.SpanContext.SpanID() {
		test.Fatalf("traceparent %q does not name calculate's span", msg.Attributes[events.AttrTraceparent])
	}

	eventually(test, "the relay's span ends", func() bool { return len(rec.Named("send "+events.Topic)) == 1 })
	publish := rec.Named("send " + events.Topic)[0]
	if publish.SpanKind != trace.SpanKindProducer || !linked(publish, handler) {
		test.Errorf("relay span kind %v links %v, want a producer linked to calculate's span", publish.SpanKind, publish.Links)
	}
	if publish.SpanContext.TraceID() == handler.SpanContext.TraceID() {
		test.Error("relay span is in the request's trace, want its own")
	}

	_, span := telemetry.StartConsumer(context.Background(), events.HistorySubscription, msg.Attributes)
	telemetry.End(span, "recorded", nil)
	consumer := rec.Named("process " + events.HistorySubscription)[0]
	if !linked(consumer, handler) {
		test.Errorf("consumer links %v, want calculate's span", consumer.Links)
	}

	if !strings.Contains(svc.logs.String(), `"logging.googleapis.com/trace":"`+handler.SpanContext.TraceID().String()+`"`) {
		test.Error("no log line carries the request's trace id")
	}
	eventually(test, "the outbox gauges are read", func() bool { return rec.Metric(test, telemetry.MetricOutboxRows) != nil })
}

// server returns the only server span of spans.
func server(test *testing.T, spans tracetest.SpanStubs) tracetest.SpanStub {
	test.Helper()
	var found []tracetest.SpanStub
	for _, span := range spans {
		if span.SpanKind == trace.SpanKindServer {
			found = append(found, span)
		}
	}
	if len(found) != 1 {
		test.Fatalf("server spans = %d, want 1", len(found))
	}
	return found[0]
}

func linked(span, target tracetest.SpanStub) bool {
	for _, link := range span.Links {
		if link.SpanContext.SpanID() == target.SpanContext.SpanID() && link.SpanContext.TraceID() == target.SpanContext.TraceID() {
			return true
		}
	}
	return false
}

// contextFrom returns a context with the remote span a traceparent names.
func contextFrom(traceparent string) context.Context {
	return propagation.TraceContext{}.Extract(context.Background(), propagation.MapCarrier{"traceparent": traceparent})
}
