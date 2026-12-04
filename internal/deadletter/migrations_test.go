package deadletter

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
func TestMigrationsDoNotCreateTheSchema(test *testing.T) {
	createSchema := regexp.MustCompile(`(?im)^\s*CREATE\s+SCHEMA\b`)
	err := fs.WalkDir(Migrations(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := fs.ReadFile(Migrations(), path)
		if err != nil {
			return err
		}
		if createSchema.Match(data) {
			test.Errorf("%s creates a schema", path)
		}
		return nil
	})
	if err != nil {
		test.Fatal(err)
	}
}

// migratedPool returns a pool on a fresh database with the migrations applied twice.
func migratedPool(test *testing.T) *pgxpool.Pool {
	test.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	pool, err := postgres.Open(ctx, pgtest.NewDatabase(test), logger, 100*time.Millisecond)
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(pool.Close)
	if err := postgres.Migrate(ctx, pool, Migrations(), Schema, logger); err != nil {
		test.Fatal(err)
	}
	if err := postgres.Migrate(ctx, pool, Migrations(), Schema, logger); err != nil {
		test.Fatal(err)
	}
	return pool
}

func TestMigrationsStayInSchema(test *testing.T) {
	pool := migratedPool(test)
	ctx := context.Background()

	rows, err := pool.Query(ctx, `
		SELECT n.nspname, c.relname
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname NOT IN ('pg_catalog', 'information_schema')
		  AND n.nspname NOT LIKE 'pg_toast%'
		ORDER BY 1, 2`)
	if err != nil {
		test.Fatal(err)
	}
	got := map[string]bool{}
	for rows.Next() {
		var schema, name string
		if err := rows.Scan(&schema, &name); err != nil {
			test.Fatal(err)
		}
		if schema != Schema {
			test.Errorf("%s.%s is outside the %s schema", schema, name, Schema)
		}
		got[name] = true
	}
	if err := rows.Err(); err != nil {
		test.Fatal(err)
	}
	for _, want := range []string{"messages", "messages_pkey", "messages_source_subscription_message_id_key", "messages_received_at_id_idx", "outbox", "outbox_pkey", "outbox_created_at_id_idx", postgres.VersionTable} {
		if !got[want] {
			test.Errorf("%s.%s missing; have %v", Schema, want, got)
		}
	}

	// A dead letter and its replay carry the topic of their source.
	for _, table := range []string{"messages", "outbox"} {
		col := map[string]string{"messages": "source_topic", "outbox": "topic"}[table]
		var nullable string
		if err := pool.QueryRow(ctx, `SELECT is_nullable FROM information_schema.columns WHERE table_schema = $1 AND table_name = $2 AND column_name = $3`, Schema, table, col).Scan(&nullable); err != nil || nullable != "NO" {
			test.Errorf("%s.%s: nullable %q, %v; want a NOT NULL column", table, col, nullable, err)
		}
	}

	var inPublic int
	if err := pool.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'public')
		     + (SELECT count(*) FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace WHERE n.nspname = 'public')
		     + (SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = 'public')`).Scan(&inPublic); err != nil {
		test.Fatal(err)
	}
	if inPublic != 0 {
		test.Errorf("%d relations, types or functions in public, want none", inPublic)
	}
}
