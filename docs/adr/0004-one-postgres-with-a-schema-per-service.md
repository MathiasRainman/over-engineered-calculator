# 0004. One Postgres, a schema per service

Status: Accepted. Date: 2026-12-02.

## Context

`calculate` keeps its outbox; `history` its entries and processed event ids;
the gateway its web sessions (ADR 0007). Each service must own its data, and
one kind of store is cheaper to run.

## Decision

- One Postgres database. Each service owns a schema named after it, with its
  tables and goose migrations, applied at startup. Nothing goes in `public`.
- A service never reads or writes another service's schema.
- sqlc generates queries that name the schema; pgx is the driver.
- Results are stored as `text`, exactly as returned; `numeric` would reformat them.
- Web sessions are rows in schema `gateway`, not in a cookie or a cache.

## Alternatives

- A database per service: more to run locally and in the cloud.
- A key-value store for event ids: a second store, outside the transaction.
- Redis for sessions: a second store for one small table.
- An ORM: hides the SQL that keyset paging depends on.

## Consequences

- An outbox row or a processed event id shares a transaction with its data.
- One database is a shared failure: a slow service can slow the others, and
  without it the page cannot log anyone in.
- Separation rests on convention until each service has its own role.
