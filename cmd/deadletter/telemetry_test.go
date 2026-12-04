package main

import (
	"context"
	"testing"
	"uuid"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/deadletter"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry/telemetrytest"
)

// A dead letter's traceparent is stored and sent again with its replay; the
// consumer's and the relay's spans link to it.
func TestReplayKeepsTraceparent(test *testing.T) {
	rec := telemetrytest.Start(test)
	rig := newHarness(test)
	if err := rig.start(); err != nil {
		test.Fatal(err)
	}
	_, writer := telemetry.StartPublish(context.Background(), events.Topic, "", "")
	writer.End()
	traceparent := "00-" + writer.SpanContext().TraceID().String() + "-" + writer.SpanContext().SpanID().String() + "-01"
	attrs := events.WithTraceparent(events.Attributes(uuid.NewV7(), events.TypeCalculationPerformed), traceparent)
	rig.deadLetter(events.DeadLetterTopic(events.HistorySubscription), attrs, poison)

	operator := rig.iss.TokenWithRoles(test, "user-op", "demo", deadletter.OperatorRole)
	status, page := rig.do(operator, "GET", "/v1/dead-letters")
	items, _ := page["items"].([]any)
	if status != 200 || len(items) != 1 {
		test.Fatalf("list: %d %v", status, page)
	}
	letterID := items[0].(map[string]any)["id"].(string)
	if status, got := rig.do(operator, "POST", "/v1/dead-letters/"+letterID+"/replay"); status != 202 {
		test.Fatalf("replay: %d %v", status, got)
	}
	msg := rig.pullReplay(watch)
	if msg.Attributes[events.AttrTraceparent] != traceparent || len(msg.Attributes) != 3 {
		test.Errorf("replayed attributes %v, want the original three", msg.Attributes)
	}

	for _, name := range []string{"process " + events.DeadLetterSubscription(events.HistorySubscription), "send " + events.Topic} {
		var found bool
		for _, span := range rec.Named(name) {
			if len(span.Links) == 1 && span.Links[0].SpanContext.SpanID() == writer.SpanContext().SpanID() {
				found = true
			}
		}
		if !found {
			test.Errorf("no span %q linked to the writer", name)
		}
	}
}
