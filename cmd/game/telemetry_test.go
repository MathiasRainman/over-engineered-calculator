package main

import (
	"context"
	"testing"
	"time"
	"uuid"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub/pubsubtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry/telemetrytest"
)

// TestConsumerSpanAndMetrics: the game's consumer links its span to the
// message's traceparent and records the consumer and wasm metrics.
func TestConsumerSpanAndMetrics(test *testing.T) {
	rec := telemetrytest.Start(test)
	app := startGame(test)

	_, writer := telemetry.StartPublish(context.Background(), events.Topic, "", "")
	writer.End()
	traceparent := "00-" + writer.SpanContext().TraceID().String() + "-" + writer.SpanContext().SpanID().String() + "-01"
	data, err := events.Encode(calculation("user-1", "42", true, time.Now()))
	if err != nil {
		test.Fatal(err)
	}
	attrs := events.WithTraceparent(events.Attributes(uuid.NewV7(), events.TypeCalculationPerformed), traceparent)
	app.ps.Publish("projects/"+pubsubtest.ProjectID+"/topics/"+events.Topic, data, attrs)
	if got := app.consumed(1); got[0] != "credited" {
		test.Fatalf("outcomes %v", got)
	}

	spans := rec.Named("process " + events.GameSubscription)
	if len(spans) != 1 || len(spans[0].Links) != 1 || spans[0].Links[0].SpanContext.SpanID() != writer.SpanContext().SpanID() {
		test.Fatalf("consumer spans %+v, want one linked to the writer", spans)
	}
	if spans[0].Parent.IsValid() {
		test.Error("consumer span has a parent, want a new trace")
	}

	attempts, ok := rec.Metric(test, telemetry.MetricDeliveryAttempt).(metricdata.Histogram[int64])
	if !ok || len(attempts.DataPoints) != 1 || attempts.DataPoints[0].Sum != 1 {
		test.Errorf("%s = %+v, want the first attempt", telemetry.MetricDeliveryAttempt, attempts)
	}
	wasm, ok := rec.Metric(test, telemetry.MetricWasmDuration).(metricdata.Histogram[float64])
	if !ok || len(wasm.DataPoints) == 0 {
		test.Fatalf("%s = %+v, want calls", telemetry.MetricWasmDuration, wasm)
	}
	for _, point := range wasm.DataPoints {
		if op, _ := point.Attributes.Value(telemetry.LabelOperation); op.AsString() == "" {
			test.Error("a wasm call without its operation")
		}
	}
}
