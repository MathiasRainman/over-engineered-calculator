package main

import (
	"context"
	"testing"
	"time"
	"uuid"

	"cloud.google.com/go/pubsub/v2/pstest"
	"github.com/jackc/pgx/v5"
)

// A consumer slower than the ack deadline gets the message again while it is
// still on the first delivery, and the event is stored once.
func TestAcceptanceSlowConsumerStoresOnce(test *testing.T) {
	app := startHistory(test)
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, app.db)
	if err != nil {
		test.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	// The lock holds every store until the transaction ends.
	tx, err := conn.Begin(ctx)
	if err != nil {
		test.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "LOCK TABLE history.entries IN SHARE MODE"); err != nil {
		test.Fatal(err)
	}

	event := calc(0)
	id := app.publishEvent(uuid.NewV7(), event)
	waitForWaitingStore(test, tx)
	// The fake's clock passes the ack deadline, which leases never push past
	// a few minutes, so it delivers the message again; ten minutes would drop it.
	app.ps.SetTimeNowFunc(func() time.Time { return time.Now().Add(5 * time.Minute) })
	app.waitFor(id, func(msg *pstest.Message) bool { return msg.Deliveries >= 2 })
	if err := tx.Commit(ctx); err != nil {
		test.Fatal(err)
	}

	app.waitForOutcomes(2)
	if got := app.outcomes(); countOf(got, "recorded") != 1 || countOf(got, "duplicate") != len(got)-1 {
		test.Errorf("outcomes %v, want one recorded and the rest duplicate", got)
	}
	var count int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM history.entries WHERE id = $1", event.ID).Scan(&count); err != nil || count != 1 {
		test.Errorf("entry rows %d, %v; want 1", count, err)
	}
}

// waitForWaitingStore waits until a store waits for the lock tx holds.
func waitForWaitingStore(test *testing.T, tx pgx.Tx) {
	test.Helper()
	// pg_locks is live, unlike pg_stat_activity inside a transaction.
	const waiting = "SELECT count(*) FROM pg_locks WHERE NOT granted AND database = (SELECT oid FROM pg_database WHERE datname = current_database())"
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var got int
		if err := tx.QueryRow(context.Background(), waiting).Scan(&got); err != nil {
			test.Fatal(err)
		}
		if got > 0 {
			return
		}
		if time.Now().After(deadline) {
			test.Fatal("no store waits for the lock")
		}
	}
}

func countOf(outcomes []string, outcome string) int {
	count := 0
	for _, got := range outcomes {
		if got == outcome {
			count++
		}
	}
	return count
}
