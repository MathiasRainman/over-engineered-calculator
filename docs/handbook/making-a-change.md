# Making a change

1. One small change, with its tests, its docs and diagrams, and an ADR for any
   decision (copy `docs/adr/0000-template.md`, add a row to the index).
2. `scripts/check.sh` is green.
3. The commit message follows [rules](rules.md#commit-messages).
4. It reaches `main` through a pull request; the pull request template asks for the same.

## Add or change an endpoint

1. Edit the contract first: `api/openapi.yaml` for the public API, and
   `api/calculateapi/`, `api/historyapi/`, `api/gameapi/`, `api/configapi/` or `api/deadletterapi/`
   for the service behind it. Give
   each operation an `operationId`.
2. Run `scripts/generate.sh`. The build now fails where nothing implements the
   new method: that is the to-do list.
3. Put the logic in `internal/<service>/`: the service logic in plain Go
   types, then a handler that converts to and from the generated types. Declare what it needs as a
   small interface in the same package, with a `//go:generate` moq line.
4. Stored data: a goose migration in the service's `migrations/`, queries in
   `queries.sql` naming the schema, then `scripts/generate.sh` for sqlc.
5. In the gateway, forward through the generated client. Wire in `cmd/` only.
6. Tests: unit tests with the mocks, and an acceptance test in
   `cmd/<service>/` over HTTP with a real Postgres.
7. Add the route to `scripts/smoke.sh`.

## Add or change an event

1. Edit the struct in `api/events`. Add fields; never remove or rename one.
2. The producer writes it to its outbox in the same transaction as its data.
3. The consumer stays idempotent on the event id. Test it with the same event
   delivered twice and events out of order.
