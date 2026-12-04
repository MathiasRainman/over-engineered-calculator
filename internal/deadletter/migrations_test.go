package deadletter

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pgtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/postgres"
)

func TestMigrations(test *testing.T) {
	pool := pgtest.CheckMigrations(test, postgres.Migrate, Migrations(), Schema,
		"messages", "messages_pkey", "messages_source_subscription_message_id_key", "messages_received_at_id_idx", "outbox", "outbox_pkey", "outbox_created_at_id_idx", postgres.VersionTable)

	// A dead letter and its replay carry the topic of their source.
	for _, table := range []string{"messages", "outbox"} {
		col := map[string]string{"messages": "source_topic", "outbox": "topic"}[table]
		var nullable string
		if err := pool.QueryRow(context.Background(), `SELECT is_nullable FROM information_schema.columns WHERE table_schema = $1 AND table_name = $2 AND column_name = $3`, Schema, table, col).Scan(&nullable); err != nil || nullable != "NO" {
			test.Errorf("%s.%s: nullable %q, %v; want a NOT NULL column", table, col, nullable, err)
		}
	}
}

// migratedPool returns a pool on a fresh database with the migrations applied.
func migratedPool(test *testing.T) *pgxpool.Pool {
	test.Helper()
	return pgtest.MigratedPool(test, postgres.Migrate, Migrations(), Schema)
}
