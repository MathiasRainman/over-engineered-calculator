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

## Addition (accepted, 2026-12-11): a clear holds against late events

- **Why.** A clear deleted a user's entries and kept the processed event ids,
  so a redelivery stayed out. An event delivered for the first time after the
  clear, for a calculation made before it, was written back: the clear
  depended on the order the events arrived in.
- **What changes.** `history.clears` holds a watermark per user. A clear moves
  it to the database's `now()`, never back, and deletes the entries in the same
  transaction. The consumer writes no entry for a calculation whose
  `created_at` is at or before its user's watermark; it still records the
  event id and logs the outcome `cleared`.
- **Ordering.** The consumer locks its user's watermark row `FOR SHARE`, and
  makes the row first when the user has none, so a clear and an event for the
  same user take turns: the clear deletes the entry, or the consumer sees the
  new watermark.
- **Consequence.** `created_at` comes from `calculate`'s clock and the
  watermark from Postgres's. A calculation made in the moment of a clear
  falls on whichever side the clocks put it; the skew is milliseconds.

## Addition (accepted, 2026-12-11): a row that cannot publish does not hold back the rest

- **Why.** A relay stopped its batch at the first failed publish and began
  the next poll with the same row. A row that Pub/Sub kept refusing, such as
  a replay to a topic that is gone, held back every row after it and logged
  an error every 500 ms.
- **What changes.** Each outbox (`calculate`, `config`, `deadletter`) counts
  a row's failed publishes and keeps it until 2^attempts seconds after the
  last, at most a minute. A poll skips rows that are waiting, so later rows go
  past. When Pub/Sub itself is down, each poll still tries one row.
- **Order.** A row that failed can be published after rows written later.
  Consumers already accept any order.
- **Logging.** A row's first failure is logged at error level and its
  publish after failures at info level with the count; the attempts between
  are not logged. In `calculate` and `config` the outbox-age gauge shows a
  row that keeps waiting.

## Addition (proposed, 2026-12-11): event ids are kept 120 days after their last delivery

- **Why.** `history.processed_events` and `game.processed_events` were never
  deleted, so they grew with every calculation.
- **What changes.** Every hour each consumer deletes the ids whose
  `processed_at` is more than 120 days old. A redelivery of a known id sets
  its `processed_at` to now, so the 120 days run from the last delivery.
- **Why 120 days.** A subscription keeps a message 7 days (the Pub/Sub
  default), far less than this. The longest gap is a replay (ADR 0011): an
  event one consumer handled reaches the other's dead-letter topic within the
  7 days of its subscription, `deadletter` stores it within the 7 days of its
  own, an operator can replay it up to 90 days after it arrived, and the
  replay reaches the first consumer within 7 more: 111 days. A replay that
  fails again comes back as a new dead letter and starts that count again,
  which is why a redelivery restarts the retention.
- **History does not depend on it.** An entry is keyed by its calculation id
  and written with `ON CONFLICT DO NOTHING`, and an event for a calculation
  at or before a clear writes nothing, so an event whose id was pruned still
  writes nothing twice; it is logged `recorded` instead of `duplicate`. Game
  depends on it: a pruned id would pay its bonus and count it again.
- **Consequence.** The retention is a constant, as the dead-letter retention
  is, not a runtime setting. Raising the dead-letter retention or a
  subscription's message retention past it means raising it too.
