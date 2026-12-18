# 0011. A dead-letter service for messages that cannot be consumed

Status: Accepted. Date: 2026-12-03.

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

MUST, MUST NOT, SHOULD and MAY are used as in RFC 2119 and RFC 8174.

### Pub/Sub

- Each consumer subscription (today `history-calculations` and
  `game-calculations`) MUST have its own dead-letter topic,
  `<subscription>-dead`, and a policy of 5 delivery attempts with exponential
  backoff from 10 s to 10 min.
- `deadletter` reads each dead-letter topic through one subscription,
  `deadletter-<subscription>-dead`. These subscriptions MUST NOT have a
  dead-letter policy: a dead letter is never dead-lettered.
- `pubsub-setup` creates all of it locally and OpenTofu in the cloud
  (ADR 0009), with the rights Pub/Sub needs to forward. A service MUST NOT
  create a topic or a subscription.
- The settings subscriptions on `config-changed` (ADR 0010) get no policy.
  Their client acks every message, drops an invalid value with one log line
  and refetches every 5 minutes, so a lost or bad message heals by itself.

### Sources

- A source is a consumer subscription and the topic it reads. `deadletter`
  MUST take its sources from the environment variable `DEAD_LETTER_SOURCES`,
  a list of `<subscription>=<topic>`, and MUST NOT name a source in code.
- Every other name follows from the source: the dead-letter topic is
  `<subscription>-dead` and the subscription `deadletter` reads is
  `deadletter-<subscription>-dead`.
- The value MUST come from the same list that creates the Pub/Sub resources:
  one variable in `compose.yaml`, read by `pubsub-setup` and by `deadletter`,
  and one map in OpenTofu. Adding or removing a consumer is one edit to that
  list; `deadletter` is not rebuilt.
- `deadletter` MUST NOT start with an empty or malformed list, or when one
  of its subscriptions does not exist.
- A stored dead letter keeps the topic of its source, so a replay goes to
  the topic the message came from, also after the source is removed from
  the list.

### Consumers

- `history` and `game` MUST nack a `rejected` message instead of acking it,
  so it reaches the dead-letter topic after the fifth attempt, about 90 s
  later. Pub/Sub cannot forward on the first delivery, and a consumer cannot
  publish the message itself (an event leaves a service only through its
  outbox).
- `failed` stays a nack. `recorded`, `credited` and `duplicate` stay an ack.
- Each consumer MUST log the delivery attempt of every message.

### The service

- A new `deadletter` service owns the schema `deadletter` (ADR 0004), with
  its own migrations and outbox.
- It stores each message once in `deadletter.messages`. A message is unique
  on (source subscription, Pub/Sub message id), since a message id is unique
  only within its topic. A redelivery is acked without a second row.
- A row holds: its own id (a UUID, RFC 9562), the message id, the source
  subscription and its topic, the event id and type from the attributes, the
  delivery attempts, the publish time, the received time, the payload as
  bytes, and a status, `dead` or `replayed`, with when and by whom.
- Any message on a dead-letter topic MUST be stored, also one that is empty
  or has no attributes. Event id, type and delivery attempts MAY be absent.
- A message that cannot be stored MUST be nacked, so Pub/Sub keeps it.
- Pub/Sub does not forward the consumer's error. To see why a message
  failed, find the log line of its event id in the consumer.

### Personal data

- The payload holds the expression and the user id. It MUST NOT be logged,
  listed, returned by the API or put in a metric label. It leaves the schema
  only through a replay.
- Rows MUST be deleted 30 days after they are replayed or, if never
  replayed, 90 days after they arrive. The service checks at start and then
  every hour.

### The API

- The contract is `api/deadletterapi/openapi.yaml`, with generated code
  (ADR 0002). The gateway MUST NOT route it.
- Both operations need a bearer token (RFC 6750) that the service checks
  itself (ADR 0007) and the Keycloak realm role `deadletter-operator`, as
  `config-writer` in ADR 0010. No token or a bad one answers 401 with a
  `WWW-Authenticate` challenge; a user without the role answers 403.
- Status codes follow RFC 9110. Every error is an RFC 9457 problem. Times are
  RFC 3339.
- `GET /v1/dead-letters` lists metadata, newest first, whatever the status.
  Pages are keyset pages on (received time, id): `limit` from 1 to 100,
  20 by default, and an opaque `cursor`.
- `POST /v1/dead-letters/{id}/replay` answers 202, since the event is
  published afterwards. An unknown id answers 404. A dead letter is replayed
  at most once; a second replay answers 409.
- `/healthz` and `/readyz` need no token. The service is ready when Postgres
  answers and its consumers run.
- A request body is at most 64 KiB.

### Replay

- In one transaction the service marks the row `replayed`, with the user id
  of the caller, and inserts an outbox row with the original event id, type
  and payload, and the topic of its source. Its relay publishes that row to
  that topic, so "an event leaves only through its outbox" holds.
- A replayed message MUST be the message as first published: the same
  payload and the same attributes, and no others.
- Every consumer of the topic receives it. One that handled it before acks a
  duplicate without a write, since consumers are idempotent on the event id.
- A message that still fails is dead-lettered again, as a new row.
- More than one replica MAY run: relays skip rows another relay holds.

### Local

- `deadletter` joins `compose.yaml` on `127.0.0.1:8082`, like `config`.
  `keycloak-setup` creates the role and gives it to `demo`.
- The runtime setting `log.level` (ADR 0010) applies to `deadletter` too.
- `scripts/smoke.sh` checks the whole path: a poison message is
  dead-lettered, listed and replayed.

### Built and planned

Built: everything above, including the topics, subscriptions, policies,
forwarding rights, database role and workload identity in `deploy/tofu`
(ADR 0009). Also built (B-17): the metrics of ADR 0012, dead letters
received by source subscription and type, the number stored with status
`dead` and the age of the oldest; and the alert files, any message `dead`
for 15 minutes (a ticket) and the oldest unacked message on a dead-letter
subscription older than 5 minutes (a page), in
`deploy/observability/alerts/deadletters.yaml`, applied in the cloud with
[B-12](../backlog.md). Names: [observability](../handbook/observability.md).

## Alternatives

- Keep ack on rejected and log: simple, but the event is lost and only a
  person reading logs knows.
- A limit on delivery attempts and no service: Pub/Sub then forwards to a
  topic nobody reads; the message sits until retention drops it.
- A table in each consumer's schema: keeps one schema per service, but then
  `history` and `game` each need a list and a replay.
- Each consumer publishes to a dead-letter topic itself: gets there on the
  first failure, but bypasses the outbox and keeps no record on a crash.
- A shared dead-letter topic: fewer topics, but the source subscription then
  comes only from an attribute and rights cannot be split.
- The sources as constants in the code: adding a consumer then needs a
  rebuild of `deadletter`, and a replay could only go to one topic.
- `deadletter` finds its sources by listing the project's subscriptions: no
  list at all, but it needs a project-wide read right (ADR 0009).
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
- A replay goes to the whole topic, so every consumer sees the event again.
  A new consumer of `calculations` MUST be idempotent on the event id.
- The relay retries a replay to a topic that no longer exists with a backoff
  of up to a minute and publishes the rows behind it meanwhile, so replays can
  go out of order (ADR 0003, addition of 2026-12-11).
- A dead letter is seen in the list, as a warning in the log of
  `deadletter`, in its metrics and, after 15 minutes, in an alert.
- Not checked: Pub/Sub in the cloud, and a long database outage filling
  the list.
- The Pub/Sub emulator forwards to dead-letter topics: measured with the
  pinned emulator image, a message nacked five times with a 10 s to 10 min
  backoff arrived on the dead-letter topic about 90 s after it was published,
  under a new message id, with its attributes and the
  `CloudPubSubDeadLetterSource*` attributes. `scripts/smoke.sh` checks it
  locally end to end.

## Addition (proposed, 2026-12-11): a page for operators and bulk replay

Status of this section: Proposed. The rest of this record is accepted; this
part is not decided until a person accepts it.

- **Why.** B-18: an operator should see and replay dead letters on the site,
  not with `curl` and a token, and a backlog after an outage should not need
  one request per message.
- **The gateway.** "The gateway MUST NOT route it" now reads: the gateway's
  public REST API MUST NOT route it. The web page MAY call `deadletter`, at
  the new required `DEADLETTER_URL`, with the session user's token and the
  request id, as the settings page calls `config` (ADR 0010). `deadletter`
  still checks the token and the role on every call; the gateway checks the
  role only to decide what to show.
- **The page.** `GET /dead-letters` and `POST /web/dead-letters/replay`,
  for the role `deadletter-operator` only. Anyone else gets 403 with the
  page's problem and sees no link. It shows a page of 50: source
  subscription and topic, type, event id, received time, delivery attempts
  and status. Never the payload, and not `replayed_by`, a user id. The
  reason a message failed is not stored; the page points to the consumer's
  log under the event id. "Replay selected" sends the ticked ids, "replay
  all shown" the page's dead ones; the answer is the same page with the
  outcome of each.
- **Bulk replay.** `POST /v1/dead-letters/replay` with `{"ids": [...]}`, 1 to
  100 ids, none twice; otherwise 400 on `ids`. It answers 200 with one
  result per id in request order: `replayed` (with the dead letter),
  `already_replayed`, `not_found` (also for an id that is not a UUID) or
  `failed`. Each message replays in its own transaction, exactly as the
  single replay, so one that fails rolls back alone and can be retried; if
  the request is cancelled the ids not yet tried are `failed`. Failures are
  logged once per request with counts, never ids with payloads.
- **Alternatives looked at.** One transaction for all: all or nothing, but
  one bad row would hold back the rest, and a long transaction would lock up
  to 100 rows. Replay every dead letter of a source: no id list, but a
  request could replay more than the operator saw. 207 Multi-Status: WebDAV,
  not used elsewhere here. A route on the gateway's REST API: a second door
  to an internal service.
- **Consequences.** The gateway needs `DEADLETTER_URL` (compose and
  `deploy/k8s/gateway.yaml`) and can reach `deadletter`; the NetworkPolicy
  is unchanged. A bulk replay of 100 messages is 100 transactions and up to
  100 outbox rows, published by the relay as usual.
