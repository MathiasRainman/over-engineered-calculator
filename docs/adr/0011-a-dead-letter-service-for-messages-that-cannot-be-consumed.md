# 0011. A dead-letter service for messages that cannot be consumed

Status: Proposed. Date: 2026-12-03.

## Context

Today no subscription has a dead-letter topic or a limit on delivery
attempts; `pubsub-setup` creates them with only an ack deadline. In `history`
and `game` a message ends in one of four ways, logged as `outcome`:
`recorded`/`credited`, `duplicate` (both acked), `rejected` and `failed`. A
`rejected` message (undecodable, an unknown type, or an arithmetic error in
`game`) is acked and logged at error level, so it is gone and only a log line
remains. A `failed` message (the database write failed) is nacked and
redelivered at once, with no limit, until the write succeeds or the
subscription's retention expires it. A message that fails every time is
retried forever. Nobody is told, and nothing can replay a lost one.

## Decision

- **Dead-letter topics.** Each consumer subscription (`history-calculations`,
  `game-calculations`) gets its own dead-letter topic, `<subscription>-dead`,
  and a policy of 5 delivery attempts, with exponential backoff between
  attempts (10 s to 10 min). `pubsub-setup` creates them locally and OpenTofu
  in the cloud (ADR 0009), with the rights Pub/Sub needs to forward. A service
  still never creates a topic or subscription.
- **Rejected is nacked.** `history` and `game` nack a `rejected` message
  instead of acking it, so it reaches the dead-letter topic after the fifth
  attempt, about a minute later. Pub/Sub cannot forward a message on the
  first delivery, and a consumer cannot publish it (an event leaves a service
  only through its outbox). Five tries of a message that cannot decode cost
  nothing.
- **The service.** A new `deadletter` service owns the schema `deadletter` and
  one subscription per dead-letter topic. It stores each message in
  `deadletter.messages`: Pub/Sub message id (unique, so a redelivery stores
  once), event id and type from the attributes, source subscription, delivery
  attempts, publish time, received time, the payload, and a status (`dead` or
  `replayed`, with when and by whom). Pub/Sub does not forward the consumer's
  error; to see why, find the log line of the event id in the consumer.
- **Bodies.** The payload holds the expression and the user id, so it is
  stored in the schema and never logged, listed or put in a metric label. The
  list returns metadata only. Rows are deleted 30 days after they are
  replayed or, if never replayed, 90 days after they arrive.
- **List and replay.** REST on `deadletter` behind login (ADR 0007, token
  checked by the service itself) and the Keycloak realm role
  `deadletter-operator`, as `config-writer` in ADR 0010. `GET /v1/dead-letters`
  lists, keyset paged; `POST /v1/dead-letters/{id}/replay` answers 202. Not
  routed by the gateway; the contract is in `api/`.
- **Replay.** In one transaction the service marks the row `replayed` and
  inserts an outbox row with the original event id, type and payload. Its own
  relay publishes it to `calculations`, the original topic, and so the
  invariant "an event leaves only through its outbox" holds. Both consumers
  receive it, and the one that already handled it acks a duplicate without a
  write, since consumers are idempotent on the event id. A message that still
  fails is dead-lettered again as a new row.
- **No dead letters for the config subscription.** The per-replica
  subscription on `config-changed` (ADR 0010) gets no policy. Its client acks
  every message, drops an invalid value with one log line, and refetches every
  5 minutes, so a lost or bad message heals by itself, and the subscription
  expires with its replica.
- **Measured and alerted.** `deadletter` counts messages received by source
  subscription and type, and exports the number stored with status `dead` and
  the age of the oldest. Alerts, as files per ADR 0012: any message `dead` for
  15 minutes (a ticket, not a page); the oldest unacked message on a
  dead-letter subscription older than 5 minutes (the service is down or cannot
  store). Consumers log the delivery attempt of each message. Dead letters are
  never dead-lettered.
- **Local.** `deadletter` joins `compose.yaml` like `config`, on a loopback
  port, and `keycloak-setup` gives `demo` the new role.

## Alternatives

- Keep ack on rejected and log: simple, but the event is lost and only a
  person reading logs knows.
- A limit on delivery attempts and no service: Pub/Sub then forwards to a
  topic nobody reads; the message sits until retention drops it.
- A table in each consumer's schema: keeps one schema per service, but then `history` and `game` each need a list and a replay.
- Each consumer publishes to a dead-letter topic itself: gets there on the
  first failure, but bypasses the outbox and keeps no record on a crash.
- A shared dead-letter topic: fewer topics, but the source subscription then
  comes only from an attribute and rights cannot be split.
- Replay straight to one subscription: not possible in Pub/Sub; the other
  consumer's duplicate ack is the price.

## Consequences

- A poison message stops retrying after 5 attempts and waits to be seen and
  replayed. `failed` for a reason outside the message (the database down) also
  dead-letters after five delivery attempts, so a long outage fills the list;
  replay then recovers each message, in no order.
- A sixth service, schema, database role, subscription pair and outbox. The
  contract, the realm role and `deadletter` in `scripts/smoke.sh` must exist
  before the consumers change.
- Dead letters hold personal data for up to 90 days.
- The Pub/Sub emulator forwards to dead-letter topics: measured with the
  pinned emulator image, a message nacked five times with a 10 s to 10 min
  backoff arrived on the dead-letter topic about 90 s after it was published,
  under a new message id, with its attributes and the
  `CloudPubSubDeadLetterSource*` attributes. `scripts/smoke.sh` checks it
  locally end to end.
