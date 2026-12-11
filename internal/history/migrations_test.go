package history

import (
	"testing"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pgtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/postgres"
)

func TestMigrations(test *testing.T) {
	pgtest.CheckMigrations(test, postgres.Migrate, Migrations(), Schema,
		"entries", "entries_pkey", "entries_user_id_created_at_id_idx", "processed_events", "processed_events_pkey", "clears", "clears_pkey", postgres.VersionTable)
}
