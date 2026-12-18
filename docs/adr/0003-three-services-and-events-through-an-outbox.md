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

## Addition (proposed, 2026-12-16): removing everything about one user

Status of this section: Proposed. The rest of this record is accepted; this
part is not decided until a person accepts it.

- **Why.** B-28: a user should be able to have everything the services hold
  about them removed. Clearing the history left the player's game and the
  dead letters that carry the user's calculations.
- **Who.** The caller removes their own data only: `DELETE /v1/me/data` on
  the gateway, and "Remove my data" on the web page with a confirmation
  step. There is no route that removes another user's data.
- **How.** The gateway calls `history`, `game` and `deadletter` at once,
  each with the caller's own token. Each service removes by the token's
  subject, never by an id in the request, and each step is idempotent. The
  answer is 204 only when every service answered 204; then the gateway
  deletes all the user's web sessions. Otherwise it answers 503, and
  repeating the request is safe and finishes the job.
- **history.** The existing clear: the entries go and the `history.clears`
  watermark moves to now.
- **game.** `DELETE /v1/game` deletes the player row, and with it the
  achievements and the leaderboard place, and moves a new watermark in
  `game.removals` to now, in one transaction. The consumer locks the row
  `FOR SHARE` as `history` does, so an event for a calculation made at or
  before the removal pays nothing (outcome `removed`). Opening the game
  afterwards starts a new player from zero.
- **deadletter.** `DELETE /v1/me/dead-letters` needs a signed-in caller but
  not the role `deadletter-operator`. It deletes the stored messages, in
  status `dead` and `replayed` alike, and the waiting rows in
  `deadletter.outbox`, whose payload is a JSON object with the caller's id
  as the string `user_id`. A payload that cannot be read that way (not UTF-8,
  not JSON, another shape) matches no one and stays. It never returns or
  logs a payload; it logs the two counts.
- **calculate** keeps nothing per user beyond the outbox row, which the relay
  deletes once the event is published.
- **The web page.** The form posts without a script and lands on the
  signed-out front page. The page's CSP allows form posts only to its own
  origin, so the removal does not pass through the issuer's end-session
  endpoint as logout does: the login server's own session stays until it
  times out (30 minutes idle, 10 hours at most, `keycloak/realm.json`), and
  "Log in" within that time signs the user in again without a password.
- **What stays, and for how long.**
  - The account in Keycloak. Removing it is the login server's business, and
    the user can log in again to an empty history and a new game.
  - The watermark rows in `history.clears` and `game.removals`: an opaque
    user id and a time. Nothing deletes them; they keep a late event from
    bringing the data back.
  - A config writer's id in `config.changes.changed_by` and on the
    `settings changed` log line, and an operator's id in
    `deadletter.messages.replayed_by`, until that dead letter's retention.
    Both belong to other records than the user's own data.
  - Log lines that carry a user id: only the `settings changed` line above.
    No other line and no span carries one (`docs/handbook/observability.md`).
    In the cloud the lines are kept by Cloud Logging's default retention;
    locally by the `grafana/otel-lgtm` image's Loki default. No file sets
    either.
  - Pub/Sub messages that carry the user id, until they are consumed or
    expire. The `calculations` subscriptions and the dead-letter
    subscriptions set no `message_retention_duration`
    (`deploy/tofu/pubsub.tf`), so the cloud default applies.
  - A message dead-lettered after the removal, until its retention (30 days
    after a replay, 90 days otherwise, ADR 0011) or a repeated request.
- **Alternatives looked at.** An operator route that removes any user: a
  second, more powerful door, and the user can do it themselves. An
  asynchronous removal through an event: needs a new topic and a status to
  poll, where three calls answer within a request. Removing by an id in the
  request: lets a mistake or a forged id remove someone else's data.
- **Consequences.** The public API gains `DELETE /v1/me/data`, `game` gains
  `DELETE /v1/game` and a third watermark-style table, and `deadletter`
  gains a route that any signed-in user may call. A partial failure leaves
  some parts removed; the 503 says so and repeating completes it.
