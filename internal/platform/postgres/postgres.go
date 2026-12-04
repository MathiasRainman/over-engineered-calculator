// Package postgres opens the connection pool and applies migrations.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

// ParseURL checks a connection string without connecting. Its error never
// contains the URL, which holds a password.
func ParseURL(url string) error {
	if _, err := pgxpool.ParseConfig(url); err != nil {
		return errors.New("not a valid Postgres connection string")
	}
	return nil
}

// Open creates a pool and waits until the database answers, retrying every
// retryEvery until ctx is done. Starting next to a database that is still
// booting, as in Docker Compose, is normal.
func Open(ctx context.Context, url string, logger *slog.Logger, retryEvery time.Duration) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, errors.New("parse database URL: not a valid Postgres connection string")
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create pool: %w", err)
	}
	for {
		err := pool.Ping(ctx)
		if err == nil {
			return pool, nil
		}
		logger.WarnContext(ctx, "database not reachable yet", "error", err)
		select {
		case <-ctx.Done():
			pool.Close()
			return nil, fmt.Errorf("connect to database: %w", err)
		case <-time.After(retryEvery):
		}
	}
}

// VersionTable is the name of goose's version table inside a slice's schema.
const VersionTable = "goose_db_version"

// schemaName is what Migrate accepts as a slice schema: a lower-case
// identifier that needs no quoting in SQL.
var schemaName = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

// Migrate applies the goose migrations in fsys that are not applied yet to
// the slice that owns schema. Every slice has its own schema in the one
// database, and goose's version table lives in that schema
// (schema.goose_db_version), so each slice keeps its own version history.
// The schema is created first if it is missing, because goose needs it for
// the version table; migrations must not create it themselves (see
// ensureSchema).
// A Postgres advisory lock lets several replicas start at once.
func Migrate(ctx context.Context, pool *pgxpool.Pool, fsys fs.FS, schema string, logger *slog.Logger) error {
	if !schemaName.MatchString(schema) || schema == "public" || strings.HasPrefix(schema, "pg_") {
		return fmt.Errorf("migrations: %q is not a slice schema name", schema)
	}
	if err := ensureSchema(ctx, pool, schema); err != nil {
		return fmt.Errorf("schema %s: %w", schema, err)
	}

	db := stdlib.OpenDBFromPool(pool)
	defer func() { _ = db.Close() }()

	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return fmt.Errorf("migration lock: %w", err)
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, db, fsys,
		goose.WithTableName(schema+"."+VersionTable),
		goose.WithSessionLocker(locker),
		goose.WithDisableGlobalRegistry(true),
	)
	if err != nil {
		return fmt.Errorf("migrations for %s: %w", schema, err)
	}
	results, err := provider.Up(ctx)
	if err != nil {
		return fmt.Errorf("apply migrations for %s: %w", schema, err)
	}
	for _, result := range results {
		logger.InfoContext(ctx, "migration applied", "schema", schema, "migration", result.Source.Version, "file", result.Source.Path)
	}
	return nil
}

// ensureSchema creates schema unless it exists. It looks before it creates
// because CREATE SCHEMA IF NOT EXISTS still needs the CREATE right on the
// database, which a role limited to its own, already created schema lacks.
// A transaction-scoped advisory lock keeps two replicas from racing.
func ensureSchema(ctx context.Context, pool *pgxpool.Pool, schema string) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext('postgres.Migrate schema'))"); err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = $1)", schema).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return nil
		}
		_, err := tx.Exec(ctx, "CREATE SCHEMA "+pgx.Identifier{schema}.Sanitize())
		return err
	})
}
