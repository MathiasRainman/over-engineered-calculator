# 0003. Three services, events through Pub/Sub with a transactional outbox

Status: Accepted. Date: 2026-12-02.

## Context

The brief asks for microservices. A calculation must not fail because history
or the broker is down, and no calculation may be lost in between.

## Decision

- `gateway` (public API and web page; its only data is web sessions, ADR 0007) calls `calculate` and `history`
  over HTTP/JSON.
- `calculate` stores a `CalculationPerformed` event in its outbox in one
  transaction, then answers. Its relay publishes the row to Pub/Sub and deletes it.
- `history` stores the entry and the event id in one transaction, then acks.
  A known event id is acked without a write. Delivery is at least once, any order.

ADR 0008 adds `game` and ADR 0010 adds `config`, joined the same way.

## Alternatives

- One process: simplest, but not microservices.
- `calculate` calls `history` directly: history down means calculations down.
- Publish inside the request: a broker outage fails it; a crash loses the event.

## Consequences

- History is eventually consistent: an entry appears a moment after the answer.
- When history cannot be written, the calculation still returns 201 with its
  result. The event waits, in the outbox if Pub/Sub is down or in the
  subscription if `history` is down, and is delivered when that part recovers.
- Only `calculate`'s own outbox write can fail a calculation: a 500, no event.
