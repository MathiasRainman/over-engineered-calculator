package deadletter

import (
	"log/slog"
	"testing"
	"time"
	"uuid"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/MathiasRainman/over-engineered-calculator/api/deadletterapi"
	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry/telemetrytest"
)

// A new dead letter counts once by source and type; a redelivery does not,
// and a type that is absent or not ours is counted as unknown.
func TestReceivedMetric(test *testing.T) {
	rec := telemetrytest.Start(test)
	svc := New(migratedPool(test), slog.New(slog.DiscardHandler))
	known := map[string]string{events.AttrEventID: uuid.NewV7().String(), events.AttrType: events.TypeCalculationPerformed}
	storeOne(test, svc, events.HistorySubscription, "1", known)
	if outcome, err := svc.store(test.Context(), events.HistorySubscription, events.Topic, "1", known, nil, time.Now(), payload); err != nil || outcome != outcomeDuplicate {
		test.Fatalf("redelivery: %s %v", outcome, err)
	}
	storeOne(test, svc, events.GameSubscription, "2", map[string]string{})
	storeOne(test, svc, events.GameSubscription, "3", map[string]string{events.AttrType: "secret-user-42"})

	sum, ok := rec.Metric(test, telemetry.MetricDeadReceived).(metricdata.Sum[int64])
	if !ok {
		test.Fatalf("%s not recorded", telemetry.MetricDeadReceived)
	}
	got := map[string]int64{}
	for _, point := range sum.DataPoints {
		attrs := point.Attributes.ToSlice()
		got[telemetrytest.Attr(attrs, telemetry.LabelSource)+" "+telemetrytest.Attr(attrs, telemetry.LabelType)] = point.Value
	}
	want := map[string]int64{
		events.HistorySubscription + " " + events.TypeCalculationPerformed: 1,
		events.GameSubscription + " " + typeUnknown:                        2,
	}
	if len(got) != len(want) {
		test.Fatalf("points %v, want %v", got, want)
	}
	for key, count := range want {
		if got[key] != count {
			test.Errorf("%s = %d, want %d; points %v", key, got[key], count, got)
		}
	}
}

// The relay's gauges count what is still dead and the replays waiting to go.
func TestGauges(test *testing.T) {
	rec := telemetrytest.Start(test)
	pool := migratedPool(test)
	svc := New(pool, slog.New(slog.DiscardHandler))
	storeOne(test, svc, events.HistorySubscription, "1", map[string]string{events.AttrEventID: uuid.NewV7().String()})
	id := onlyID(test, svc)
	if _, err := svc.ReplayDeadLetter(asOperator(test), deadletterapi.ReplayDeadLetterRequestObject{Id: id}); err != nil {
		test.Fatal(err)
	}
	storeOne(test, svc, events.GameSubscription, "2", map[string]string{})
	storeOne(test, svc, events.GameSubscription, "3", map[string]string{})
	if err := newGauges().measure(test.Context(), pool); err != nil {
		test.Fatal(err)
	}

	for name, want := range map[string]int64{telemetry.MetricDeadRows: 2, telemetry.MetricOutboxRows: 1} {
		gauge, ok := rec.Metric(test, name).(metricdata.Gauge[int64])
		if !ok || len(gauge.DataPoints) != 1 || gauge.DataPoints[0].Value != want {
			test.Errorf("%s = %+v, want %d", name, gauge, want)
		}
	}
	for _, name := range []string{telemetry.MetricDeadAge, telemetry.MetricOutboxAge} {
		gauge, ok := rec.Metric(test, name).(metricdata.Gauge[float64])
		if !ok || len(gauge.DataPoints) != 1 || gauge.DataPoints[0].Value <= 0 {
			test.Errorf("%s = %+v, want an age above 0", name, gauge)
		}
	}
}
