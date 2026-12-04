// Package pgtest gives tests a fresh, empty Postgres database.
//
// With TEST_DATABASE_URL set, it connects there and creates a new database
// per call, which it drops when the test ends; the user needs the CREATEDB
// privilege. Without it, it starts a container of Image with
// testcontainers, which needs a Docker daemon the test can reach over the
// container's mapped port. When no Docker daemon is found the test is
// skipped, except under CI (the CI variable set and not "false"), where a
// skipped database test would pass the gate unseen, so it fails instead.
// Any other failure fails the test.
package pgtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
)

// EnvURL names the variable with an admin connection string.
const EnvURL = "TEST_DATABASE_URL"

// Image is the Postgres image testcontainers starts. It is the same tag and
// digest as the postgres service in compose.yaml; scripts/check.sh fails if
// they differ.
const Image = "postgres:18.7@sha256:64c8b0d31e4ab6ea665e8426ea406a94bf52de3c05b3a4a8bf713704eefa9328"

var (
	containerOnce sync.Once
	containerURL  string
	containerErr  error
)

// NewDatabase returns the URL of a new empty database that is dropped at
// the end of the test.
func NewDatabase(test *testing.T) string {
	test.Helper()
	admin := os.Getenv(EnvURL)
	if admin == "" {
		admin = container(test)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		test.Fatalf("pgtest: connect: %v", err)
	}
	defer func() { _ = conn.Close(context.Background()) }()

	name := "test_" + randomHex()
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		test.Fatalf("pgtest: create database: %v", err)
	}
	test.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		adminConn, err := pgx.Connect(ctx, admin)
		if err != nil {
			test.Errorf("pgtest: connect for cleanup: %v", err)
			return
		}
		defer func() { _ = adminConn.Close(context.Background()) }()
		if _, err := adminConn.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)"); err != nil {
			test.Errorf("pgtest: drop database: %v", err)
		}
	})

	parsed, err := url.Parse(admin)
	if err != nil {
		test.Fatalf("pgtest: %s is not a URL", EnvURL)
	}
	parsed.Path = "/" + name
	return parsed.String()
}

// container starts one Postgres container per test binary. It is removed by
// the testcontainers reaper when the binary exits.
func container(test *testing.T) string {
	test.Helper()
	if err := dockerUnavailable(); err != nil {
		noDatabase(test, err)
	}
	containerOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		pgContainer, err := tcpostgres.Run(ctx, Image,
			tcpostgres.WithDatabase("postgres"),
			tcpostgres.WithUsername("postgres"),
			tcpostgres.WithPassword("postgres"),
			tcpostgres.BasicWaitStrategies(),
		)
		if err != nil {
			containerErr = err
			return
		}
		containerURL, containerErr = pgContainer.ConnectionString(ctx, "sslmode=disable")
	})
	if containerErr != nil {
		test.Fatalf("pgtest: start Postgres with testcontainers (set %s to use a running server): %v", EnvURL, containerErr)
	}
	return containerURL
}

// dockerUnavailable reports why testcontainers cannot reach a Docker
// daemon, or nil when it can.
func dockerUnavailable() (err error) {
	defer func() {
		// testcontainers panics on some broken Docker configurations.
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("%v", recovered)
		}
	}()
	provider, err := testcontainers.ProviderDefault.GetProvider()
	if err != nil {
		return err
	}
	defer func() { _ = provider.Close() }()
	return provider.Health(context.Background())
}

// noDatabase ends a test that has no database to use.
func noDatabase(tb testing.TB, cause error) {
	tb.Helper()
	msg := fmt.Sprintf("pgtest: no database: set %s to an admin connection string, or make a Docker daemon reachable for testcontainers: %v", EnvURL, cause)
	if ci := os.Getenv("CI"); ci != "" && ci != "false" {
		tb.Fatal(msg)
		return
	}
	tb.Skip(msg)
}

func randomHex() string {
	buf := make([]byte, 8)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}
