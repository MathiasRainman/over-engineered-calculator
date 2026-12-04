# 0006. Tests against a real Postgres

Status: Accepted. Date: 2026-12-02.

## Context

Stores, migrations and the outbox must be tested on the database they run
on. Some developers have Docker, some have a Postgres already.

## Decision

- `pgtest.NewDatabase(t)` gives each test a new database: on
  `TEST_DATABASE_URL` when set, else in a container of the `compose.yaml`
  image. Without either the test is skipped; with `CI` set it fails.
- Pub/Sub in tests is the client library's in-process fake server. One test
  package, `internal/platform/pubsub/emulator_test.go`, runs the real emulator
  in a container; `scripts/check.sh` compares its image pin with
  `compose.yaml`.
- Each `cmd/<service>` has acceptance tests over HTTP against a running service.

## Alternatives

- Only an external Postgres: every developer must start one.
- Only containers: fails where Docker is unavailable.
- SQLite or in-memory stores: another dialect; keyset paging goes untested.

## Consequences

- Full coverage needs Docker or `TEST_DATABASE_URL`; the gate fails on skips in CI.
- The whole system end to end is checked by `scripts/smoke.sh`.
