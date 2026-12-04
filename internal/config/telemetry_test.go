package config

import (
	"io"
	"log/slog"
	"testing"

	"github.com/MathiasRainman/over-engineered-calculator/api/configapi"
	"github.com/MathiasRainman/over-engineered-calculator/internal/config/configdb"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry/telemetrytest"
)

// The outbox row holds the traceparent of the request's span, written in the
// change's transaction; without a span it is empty.
func TestOutboxHoldsTraceparent(test *testing.T) {
	pool := migratedPool(test)
	svc := New(pool, slog.New(slog.NewTextHandler(io.Discard, nil)))
	change(test, svc, &writer, map[string]string{"calculate.max_length": "8"})

	telemetrytest.Start(test)
	ctx, span := telemetry.StartPublish(auth.WithUser(test.Context(), writer), "requests", "", "")
	want := telemetry.Traceparent(ctx)
	if _, err := svc.UpdateSettings(ctx, configapi.UpdateSettingsRequestObject{Body: &configapi.SettingsChange{Settings: set(map[string]string{"calculate.max_length": "9"})}}); err != nil {
		test.Fatal(err)
	}
	span.End()

	rows, err := configdb.New(pool).LockOutboxBatch(test.Context(), 10)
	if err != nil || len(rows) != 2 {
		test.Fatalf("outbox %v %v", rows, err)
	}
	if rows[0].Traceparent != "" || want == "" || rows[1].Traceparent != want {
		test.Errorf("traceparents %q, %q; want none, then %q", rows[0].Traceparent, rows[1].Traceparent, want)
	}
}
