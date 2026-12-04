package pgtest

import (
	"context"
	"io"
	"io/fs"
	"log/slog"
	"regexp"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Migrator applies a service's migrations to a schema; postgres.Migrate fits.
// It is a parameter because pgtest cannot import postgres, whose tests use it.
type Migrator func(ctx context.Context, pool *pgxpool.Pool, fsys fs.FS, schema string, logger *slog.Logger) error

var createSchema = regexp.MustCompile(`(?im)^\s*CREATE\s+SCHEMA\b`)

// MigratedPool returns a pool on a fresh database with the migrations applied twice.
func MigratedPool(test *testing.T, migrate Migrator, migrations fs.FS, schema string) *pgxpool.Pool {
	test.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	pool, err := pgxpool.New(ctx, NewDatabase(test))
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(pool.Close)
	for range 2 {
		if err := migrate(ctx, pool, migrations, schema, logger); err != nil {
			test.Fatal(err)
		}
	}
	return pool
}

// CheckMigrations checks that no migration creates the schema, that the
// migrations only touch their schema, that every name in want exists there
// and that public stays empty. It returns the migrated pool for more checks.
func CheckMigrations(test *testing.T, migrate Migrator, migrations fs.FS, schema string, want ...string) *pgxpool.Pool {
	test.Helper()
	// A role limited to its own schema cannot run CREATE SCHEMA, even with IF NOT EXISTS.
	err := fs.WalkDir(migrations, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := fs.ReadFile(migrations, path)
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

	pool := MigratedPool(test, migrate, migrations, schema)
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
		var found, name string
		if err := rows.Scan(&found, &name); err != nil {
			test.Fatal(err)
		}
		if found != schema {
			test.Errorf("%s.%s is outside the %s schema", found, name, schema)
		}
		got[name] = true
	}
	if err := rows.Err(); err != nil {
		test.Fatal(err)
	}
	for _, name := range want {
		if !got[name] {
			test.Errorf("%s.%s missing; have %v", schema, name, got)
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
	return pool
}
