package calculate

import (
	"testing"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pgtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/postgres"
)

func TestMigrations(test *testing.T) {
	pgtest.CheckMigrations(test, postgres.Migrate, Migrations(), Schema,
		"outbox", "outbox_pkey", "outbox_created_at_id_idx", postgres.VersionTable)
}
