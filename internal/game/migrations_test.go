package game

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pgtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/postgres"
)

func TestMigrations(test *testing.T) {
	pgtest.CheckMigrations(test, postgres.Migrate, Migrations(), Schema,
		"players", "players_pkey", "players_leaderboard_idx", "processed_events", "processed_events_pkey", "achievements", "achievements_pkey", postgres.VersionTable)
}

// The schema refuses negative amounts even if the code had a bug.
func TestSchemaRefusesNegativeAmounts(test *testing.T) {
	pool := migratedPool(test)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO game.players (user_id, settled_at, press_at, active_at) VALUES ('u', now(), now(), now())`); err != nil {
		test.Fatal(err)
	}
	for _, col := range []string{"balance_mantissa", "produced_mantissa", "total_mantissa", "multiplier_mantissa", "presses"} {
		if _, err := pool.Exec(ctx, `UPDATE game.players SET `+col+` = -1`); err == nil {
			test.Errorf("%s accepted -1", col)
		}
	}
}

// migratedPool returns a pool on a fresh database with the migrations applied.
func migratedPool(test *testing.T) *pgxpool.Pool {
	test.Helper()
	return pgtest.MigratedPool(test, postgres.Migrate, Migrations(), Schema)
}
