package game

import (
	"context"
	"testing"
	"time"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/api/gameapi"
)

// Prune deletes ids past the retention; an id inside it is still a
// duplicate, and its redelivery starts the retention again.
func TestPruneKeepsRecentIDs(test *testing.T) {
	svc, _ := newService(test)
	ctx := context.Background()
	keptAttrs, keptData := event("u4", "42")
	oldAttrs, oldData := event("u4", "42")
	deliver := func(attrs map[string]string, data []byte, want string) {
		test.Helper()
		if got, err := svc.credit(ctx, attrs, data); got != want || err != nil {
			test.Fatalf("%s %v, want %s", got, err, want)
		}
	}
	deliver(keptAttrs, keptData, outcomeCredited)
	deliver(oldAttrs, oldData, outcomeCredited)
	days := int(ProcessedRetention / (24 * time.Hour))
	age := func(attrs map[string]string, ageDays int) {
		if _, err := svc.pool.Exec(ctx, `UPDATE game.processed_events SET processed_at = now() - make_interval(days => $2) WHERE event_id = $1`,
			attrs[events.AttrEventID], ageDays); err != nil {
			test.Fatal(err)
		}
	}
	age(keptAttrs, days-1)
	age(oldAttrs, days+1)
	count := func() int {
		var rows int
		if err := svc.pool.QueryRow(ctx, `SELECT count(*) FROM game.processed_events`).Scan(&rows); err != nil {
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
	if err := svc.pool.QueryRow(ctx, `SELECT processed_at > now() - interval '1 hour' FROM game.processed_events WHERE event_id = $1`,
		keptAttrs[events.AttrEventID]).Scan(&fresh); err != nil || !fresh {
		test.Errorf("redelivery did not restart the retention: %v %v", fresh, err)
	}
	res, err := svc.GetGame(user("u4", "di"), gameapi.GetGameRequestObject{})
	if err != nil {
		test.Fatal(err)
	}
	if st := api.GameState(res.(gameapi.GetGame200JSONResponse)); st.Calculations != 2 {
		test.Errorf("calculations %d, want 2", st.Calculations)
	}
}
