package postgres

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pgtest"
)

func TestParseURL(test *testing.T) {
	if err := ParseURL("postgres://u:p@localhost:5432/db?sslmode=disable"); err != nil {
		test.Errorf("valid URL: %v", err)
	}
	err := ParseURL("postgres://u:hunter2@localhost:notaport/db")
	if err == nil || strings.Contains(err.Error(), "hunter2") {
		test.Errorf("invalid URL: got %v; want an error without the password", err)
	}
}

func TestOpenGivesUp(test *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_, err := Open(ctx, "postgres://u:hunter2@127.0.0.1:1/db?connect_timeout=1", slog.New(slog.DiscardHandler), 50*time.Millisecond)
	if err == nil {
		test.Fatal("connected to nothing")
	}
	if strings.Contains(err.Error(), "hunter2") {
		test.Errorf("error leaks the password: %v", err)
	}
}

func TestMigrateRejectsSchemaNames(test *testing.T) {
	for _, name := range []string{"", "public", "pg_temp", "History", "a-b", "a.b", `x"; DROP`, strings.Repeat("a", 64)} {
		// The name is checked before the pool is touched, so nil is fine.
		if err := Migrate(context.Background(), nil, fstest.MapFS{}, name, slog.New(slog.DiscardHandler)); err == nil {
			test.Errorf("schema %q accepted", name)
		}
	}
}

// TestMigrateAnySchema runs a slice's migrations for a schema other than
// history, twice, and checks where the tables went.
func TestMigrateAnySchema(test *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	logger := slog.New(slog.DiscardHandler)
	pool, err := Open(ctx, pgtest.NewDatabase(test), logger, 100*time.Millisecond)
	if err != nil {
		test.Fatal(err)
	}
	defer pool.Close()

	fsys := fstest.MapFS{"00001_things.sql": {Data: []byte(
		"-- +goose Up\nCREATE SCHEMA IF NOT EXISTS demo;\nCREATE TABLE demo.things (id int PRIMARY KEY);\n" +
			"-- +goose Down\nDROP TABLE demo.things;\n")}}
	for range 2 {
		if err := Migrate(ctx, pool, fsys, "demo", logger); err != nil {
			test.Fatal(err)
		}
	}

	var tables []string
	rows, err := pool.Query(ctx, "SELECT schemaname || '.' || tablename FROM pg_tables WHERE schemaname NOT IN ('pg_catalog', 'information_schema') ORDER BY 1")
	if err != nil {
		test.Fatal(err)
	}
	for rows.Next() {
		var str string
		if err := rows.Scan(&str); err != nil {
			test.Fatal(err)
		}
		tables = append(tables, str)
	}
	if err := rows.Err(); err != nil {
		test.Fatal(err)
	}
	if want := "demo." + VersionTable + " demo.things"; strings.Join(tables, " ") != want {
		test.Errorf("tables %v, want %s", tables, want)
	}
	var applied int
	if err := pool.QueryRow(ctx, "SELECT max(version_id) FROM demo."+VersionTable).Scan(&applied); err != nil || applied != 1 {
		test.Errorf("version %d, %v; want 1", applied, err)
	}
}
