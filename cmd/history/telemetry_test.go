package main

import (
	"context"
	"strings"
	"testing"
	"uuid"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry/telemetrytest"
)

// TestConsumerSpansLinkToWriter: a message with a traceparent gets a new
// span linked to it; one without gets its own trace and is still recorded.
func TestConsumerSpansLinkToWriter(test *testing.T) {
	rec := telemetrytest.Start(test)
	app := startHistory(test)

	_, writer := telemetry.StartPublish(context.Background(), events.Topic, "", "")
	writer.End()
	traceparent := "00-" + writer.SpanContext().TraceID().String() + "-" + writer.SpanContext().SpanID().String() + "-01"
	data, err := events.Encode(calc(1))
	if err != nil {
		test.Fatal(err)
	}
	app.publish(events.WithTraceparent(events.Attributes(uuid.NewV7(), events.TypeCalculationPerformed), traceparent), data)
	app.publishEvent(uuid.NewV7(), calc(2))
	app.waitForOutcomes(2)
	if got := app.outcomes(); got[0] != "recorded" || got[1] != "recorded" {
		test.Fatalf("outcomes %v", got)
	}

	spans := rec.Named("process " + events.HistorySubscription)
	if len(spans) != 2 {
		test.Fatalf("consumer spans = %d, want 2", len(spans))
	}
	var linked, unlinked int
	for _, span := range spans {
		switch {
		case span.Parent.IsValid() || span.SpanContext.TraceID() == writer.SpanContext().TraceID():
			test.Error("consumer span continues the writer's trace, want a new one")
		case len(span.Links) == 1 && span.Links[0].SpanContext.SpanID() == writer.SpanContext().SpanID():
			linked++
		case len(span.Links) == 0:
			unlinked++
		}
		if !strings.Contains(app.logs.String(), `"logging.googleapis.com/trace":"`+span.SpanContext.TraceID().String()+`"`) {
			test.Error("the consumer's log line does not carry its trace id")
		}
	}
	if linked != 1 || unlinked != 1 {
		test.Errorf("linked %d, unlinked %d; want one each", linked, unlinked)
	}

	sum, ok := rec.Metric(test, telemetry.MetricConsumed).(metricdata.Sum[int64])
	if !ok || len(sum.DataPoints) != 1 || sum.DataPoints[0].Value != 2 {
		test.Fatalf("%s = %+v, want 2 recorded", telemetry.MetricConsumed, sum)
	}
	point := sum.DataPoints[0].Attributes
	if sub, _ := point.Value(telemetry.LabelSubscription); sub.AsString() != events.HistorySubscription {
		test.Errorf("subscription label %q", sub.AsString())
	}
	if outcome, _ := point.Value(telemetry.LabelOutcome); outcome.AsString() != "recorded" {
		test.Errorf("outcome label %q", outcome.AsString())
	}
}
