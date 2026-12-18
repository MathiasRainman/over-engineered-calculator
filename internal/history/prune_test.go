package history

import (
	"context"
	"log/slog"
	"testing"
	"time"
	"uuid"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pgtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/postgres"
)

// Prune deletes ids past the retention; an id inside it is still a
// duplicate, and its redelivery starts the retention again.
func TestPruneKeepsRecentIDs(test *testing.T) {
	pool := pgtest.MigratedPool(test, postgres.Migrate, Migrations(), Schema)
	svc := New(pool, slog.New(slog.DiscardHandler))
	ctx := context.Background()
	event := func() (map[string]string, []byte) {
		data, err := events.Encode(events.CalculationPerformed{
			ID: uuid.NewV7(), UserID: "user-1", Expression: "1+1", Canonical: "1 + 1", Result: "2",
			Exact: true, AngleUnit: "radians", Precision: 34, CreatedAt: time.Now().UTC(),
		})
		if err != nil {
			test.Fatal(err)
		}
		return events.Attributes(uuid.NewV7(), events.TypeCalculationPerformed), data
	}
	deliver := func(attrs map[string]string, data []byte, want string) {
		test.Helper()
		if got, err := svc.record(ctx, attrs, data); got != want || err != nil {
			test.Fatalf("%s %v, want %s", got, err, want)
		}
	}
	keptAttrs, keptData := event()
	oldAttrs, oldData := event()
	deliver(keptAttrs, keptData, outcomeRecorded)
	deliver(oldAttrs, oldData, outcomeRecorded)
	days := int(ProcessedRetention / (24 * time.Hour))
	age := func(attrs map[string]string, ageDays int) {
		if _, err := pool.Exec(ctx, `UPDATE history.processed_events SET processed_at = now() - make_interval(days => $2) WHERE event_id = $1`,
			attrs[events.AttrEventID], ageDays); err != nil {
			test.Fatal(err)
		}
	}
	age(keptAttrs, days-1)
	age(oldAttrs, days+1)
	count := func() int {
		var rows int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM history.processed_events`).Scan(&rows); err != nil {
			test.Fatal(err)
		}
		return rows
	}
	pruneCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); svc.Prune(pruneCtx, time.Hour) }()
	for deadline := time.Now().Add(10 * time.Second); count() != 1 && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if rows := count(); rows != 1 {
		test.Fatalf("%d ids left, want 1", rows)
	}

	deliver(keptAttrs, keptData, outcomeDuplicate)
	var fresh bool
	if err := pool.QueryRow(ctx, `SELECT processed_at > now() - interval '1 hour' FROM history.processed_events WHERE event_id = $1`,
		keptAttrs[events.AttrEventID]).Scan(&fresh); err != nil || !fresh {
		test.Errorf("redelivery did not restart the retention: %v %v", fresh, err)
	}
}
