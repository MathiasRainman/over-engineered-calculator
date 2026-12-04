package config

import (
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pgtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/postgres"
)

func TestMigrations(test *testing.T) {
	pgtest.CheckMigrations(test, postgres.Migrate, Migrations(), Schema,
		"changes", "changes_pkey", "settings", "settings_pkey", "outbox", "outbox_pkey", "outbox_created_at_id_idx", postgres.VersionTable)
}

// migratedPool returns a pool on a fresh database with the migrations applied.
func migratedPool(test *testing.T) *pgxpool.Pool {
	test.Helper()
	return pgtest.MigratedPool(test, postgres.Migrate, Migrations(), Schema)
}
