package game

import (
	"context"
	"io"
	"io/fs"
	"log/slog"
	"regexp"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pgtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/postgres"
)

// A role limited to its own schema cannot run CREATE SCHEMA, even with IF NOT EXISTS.
func TestMigrationsDoNotCreateTheSchema(t *testing.T) {
	createSchema := regexp.MustCompile(`(?im)^\s*CREATE\s+SCHEMA\b`)
	err := fs.WalkDir(Migrations(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(Migrations(), path)
		if err != nil {
			return err
		}
		if createSchema.Match(b) {
			t.Errorf("%s creates a schema", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// migratedPool returns a pool on a fresh database with the migrations applied twice.
func migratedPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	pool, err := postgres.Open(ctx, pgtest.NewDatabase(t), logger, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	for range 2 {
		if err := postgres.Migrate(ctx, pool, Migrations(), Schema, logger); err != nil {
			t.Fatal(err)
		}
	}
	return pool
}

func TestMigrationsStayInSchema(t *testing.T) {
	pool := migratedPool(t)
	ctx := context.Background()
	rows, err := pool.Query(ctx, `
		SELECT n.nspname, c.relname
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname NOT IN ('pg_catalog', 'information_schema')
		  AND n.nspname NOT LIKE 'pg_toast%'
		ORDER BY 1, 2`)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for rows.Next() {
		var schema, name string
		if err := rows.Scan(&schema, &name); err != nil {
			t.Fatal(err)
		}
		if schema != Schema {
			t.Errorf("%s.%s is outside the %s schema", schema, name, Schema)
		}
		got[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"players", "players_pkey", "players_leaderboard_idx", "processed_events", "processed_events_pkey",
		"achievements", "achievements_pkey", postgres.VersionTable} {
		if !got[want] {
			t.Errorf("%s.%s missing; have %v", Schema, want, got)
		}
	}
}

// The schema refuses negative amounts even if the code had a bug.
func TestSchemaRefusesNegativeAmounts(t *testing.T) {
	pool := migratedPool(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO game.players (user_id, settled_at, press_at, active_at) VALUES ('u', now(), now(), now())`); err != nil {
		t.Fatal(err)
	}
	for _, col := range []string{"balance_mantissa", "produced_mantissa", "total_mantissa", "multiplier_mantissa", "presses"} {
		if _, err := pool.Exec(ctx, `UPDATE game.players SET `+col+` = -1`); err == nil {
			t.Errorf("%s accepted -1", col)
		}
	}
}
