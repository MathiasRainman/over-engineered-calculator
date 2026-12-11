# 0010. A config service and one way for settings to reach services

Status: Accepted. Date: 2026-12-03.

## Context

Today every service reads its settings from the environment once, validates
them and exits with status 2 when one is wrong (`cmd/*/config.go`, helpers in
`internal/platform/envconfig`). Changing any value, even the log level, means
restarting every replica, and each service repeats its own list. The game and
the calculator limits will add settings that operators want to change while
the system runs, the same way in all services, with a history of who changed
what. A `config` service is the way to get this.

## Decision

- **Owner.** A new `config` service owns runtime settings in its own schema
  `config`: the calculator limits and the log level. `precision` is not a
  runtime setting, since the public contract documents its default. There are
  no feature switches yet; they come with the first feature to switch. A setting is
  defined once in a catalogue in shared code (key, type, default, bounds, the
  services it applies to). The `config` service validates a change against it
  and stores it as a new version: one number rising by one for the whole set,
  with who changed it and when.
- **At start.** The shared platform code gets a config client. After the
  environment is read, it fetches the snapshot from `GET /v1/settings` on the
  `config` service (`CONFIG_URL`), validates every value with the same
  catalogue, and stops the start on a wrong one, as with the environment today.
  It retries for 30 s before giving up.
- **A change.** `config` writes the new version and a `ConfigChanged` event
  (the version and the whole snapshot) to its outbox in one transaction; its
  relay publishes it to the topic `config-changed`, created by `pubsub-setup`
  and infrastructure, never by a service. Each replica has its own
  subscription with an expiry of 24 h, so a dead replica leaves nothing
  behind. The client applies an event only when its version is newer than the
  one it holds, so duplicates and any order are harmless. A refetch comes from the source
  of truth: when it returns a lower version than the one held (the config
  schema was restored), the client applies it and logs a warning. A value that fails
  validation is dropped, logged once, and the last good snapshot stays. The
  client also refetches every 5 minutes, which covers a lost message or an
  expired subscription.
- **Use.** Code reads settings from the client's current snapshot, never
  caching a value across requests. Only keys in the catalogue can change at
  runtime; the rest is restart-only.
- **Who may change.** Writes are REST on `config` behind login (ADR 0007,
  token checked by `config` itself) and need the Keycloak realm role
  `config-writer`. The snapshot read is open inside the
  cluster and is not routed by the gateway; it holds no secrets.
- **When `config` is down.** Running services keep the last good snapshot and
  go on calculating; nothing in the request path calls `config`. A replica
  that starts meanwhile cannot get a snapshot and exits after 30 s, so the
  orchestrator keeps retrying. `config` down never fails a request.
- **Stays in the environment.** Everything needed to start and to find the
  rest: `HTTP_ADDR`, `ENVIRONMENT` (a log label), `DATABASE_URL`,
  `PUBSUB_PROJECT_ID`, `PUBSUB_EMULATOR_HOST`, the `OIDC_*` values,
  `CONFIG_URL`, and every secret (`SESSION_KEY`, `OIDC_CLIENT_SECRET`,
  passwords). `LOG_LEVEL` stays as the value used until the snapshot arrives.
  Secrets never go into `config`.
- **Environment names.** `config` holds one set of values per deployment.
  Local and cloud differ by which values were stored, not by code that
  checks the environment name.

## Changes to the invariants

Two invariants change, in the same change as the code, in `docs/handbook/rules.md`
and its copy in `AGENTS.md`:

- "Startup config comes from the environment ..." becomes: bootstrap values
  and secrets come from the environment; runtime settings come from the
  `config` service. Both are validated once at start and a wrong value stops
  the start; a wrong value arriving later is rejected and the last good one is
  kept.
- "Services never create Pub/Sub topics or subscriptions" gets one exception:
  the config client creates its own per-replica subscription on
  `config-changed`, with an expiry. Topics are still never created by a
  service, and the client fails at start when the topic is missing.

The outbox rule holds: `ConfigChanged` leaves `config` only through its
outbox.

## Alternatives

- Keep the environment only: no new service, but every change is a restart of
  every replica, with no history.
- Kubernetes ConfigMaps: no service to write, but local and cloud would differ
  in mechanism, and compose has no equivalent.
- Services poll `config` and nothing else: simplest, but a change takes up to
  one interval and every replica keeps hitting `config`. Kept only as the
  backstop.
- A shared subscription for all replicas: one replica would take each event and
  the others would never see it.
- Each service owns its settings in its own schema: three change paths, three
  histories, no common validation.
- Secrets in `config`: it would then hold the credentials of every service.

## Consequences

- One way to change a setting, with a version and an audit trail, and no
  restart.
- A fifth service, one more schema, one more database role and one more
  readiness dependency at start. New replicas cannot start while `config` is
  down.
- Every service gains `CONFIG_URL`, a topic, and a per-replica subscription
  that expires; replicas can briefly hold different versions, about seconds.
- The catalogue is shared code, so a new setting touches the catalogue,
  `config` and the reading service in one change.
- The config client, the catalogue and `ConfigChanged` in `api/events` must
  exist before any service moves a setting over.

## Details

- Names: service `config`, topic `config-changed`, event `ConfigChanged`,
  `CONFIG_URL`, subscriptions named per service and replica.
- The event carries the whole snapshot, not a diff.
- A replica that starts while `config` is down exits, rather than run on
  compiled-in defaults that may be stale.
- The snapshot read is unauthenticated inside the cluster; a service token
  would need client-credentials login for every service.
- Storage: one versioned row set in schema `config`, the current values plus a
  change log.
- `LOG_LEVEL` is a runtime setting, with the environment value as its
  start-up fallback.

## Addition (2026-12-03): unsetting a key, and the settings page

- **Unset.** In a change, a key given as JSON `null` is unset: its stored row
  is deleted and it follows the catalogue's default again, including a default
  that a later release changes. It is part of the same transaction and version
  as the rest of the change, the change log keeps it as `null`, and
  `ConfigChanged` carries the whole snapshot as before, so clients see only
  values and need no change. An unknown key is refused as when setting it;
  unsetting a key with no stored value is allowed and still makes a version.
  `null` was chosen over a separate list of keys to unset because the
  generated type stays one map (`map[string]*string`) and one key cannot be
  both set and unset in one change.
- **Stored or default.** The snapshot answer gains `stored`, the keys that
  hold a stored value, in key order. The event does not change.
- **The page.** The gateway serves `/settings` for users whose token has
  `config-writer`, and 403 to everyone else, anonymous included. It lists the
  catalogue with each setting's doc, services, current value, stored or
  default, and the version; a writer sets a value or resets it to the default
  (an unset). The gateway calls `config` over its contract with the session's
  token and never imports `internal/config`; `config` checks the role again.
  The page reads the realm roles from the session's access token without a
  second signature check: the token came from the issuer's token endpoint, it
  is sealed in the session row, and the roles only decide what the page shows.
  Its POST is under the same cross-site guard as the page's other POSTs
  (ADR 0005), and it needs no script beyond htmx.

## Addition (proposed, 2026-12-03): feature switches

Status of this section: Proposed. The rest of this record is accepted; this
part is not decided until a person accepts it.

- **What a switch is.** A setting of the catalogue with a boolean kind: the
  values `true` and `false`, nothing else, and a default. It has a key under
  the service that reads it (`<service>.<feature>`), a doc text saying what
  `true` turns on, and the services that read it, like every other setting.
  It goes through the same change, version, event and page; reset returns it
  to its default.
- **How services read it.** `Snapshot.Bool(key)`, read on each use like
  `Int`, never cached across requests. A switch only chooses between two code
  paths that both exist and are tested; it never holds a secret or a
  per-user rule, and it never depends on the environment name.
- **The first real one.** A candidate is the game's bonus for real
  calculations (`game.calculation_bonus`, default `true`): turning it off
  stops `game` paying digits for `CalculationPerformed` without a deploy,
  should the bonus be abused. Whichever comes first, it arrives with its
  feature. The work is [B-20](../backlog.md).
- **Why none is built yet.** A switch with nothing behind it is dead code with
  a test and a page entry. The boolean kind, `Bool` and the first switch come
  in one change with the feature they switch, so that change shows why the
  kind is needed and how it is used.

## Addition (accepted, 2026-12-04): settings subscriptions come from infrastructure

- **Why.** Creating a subscription is a right on the whole Pub/Sub project.
  A service that may create and delete its own settings subscription may
  therefore also read and delete every other subscription, which breaks
  ADR 0009: each consumer may read only its own subscription. The exception
  this record gave the config client is withdrawn.
- **One subscription per service.** Each service that reads settings has one
  subscription on `config-changed`, named `config-changed-<service>`. It is
  created by `pubsub-setup` locally and by `deploy/tofu` in the cloud, never
  by a service. It does not expire, and it keeps an unacknowledged event for
  10 minutes, since the refetch replaces anything older.
- **Rights.** A service identity may consume from its own settings
  subscription and nothing else on `config-changed`. No service identity may
  create, change or delete a subscription. The project-wide role in
  `deploy/tofu` goes away.
- **The client.** It opens the subscription by name and neither creates nor
  deletes it. A missing subscription stops the start, as a missing topic
  does. Versions, validation and the refetch are unchanged.
- **More than one replica.** The replicas of a service share its
  subscription, so one of them gets each event and applies it at once. The
  others apply the change at their next refetch, at most 5 minutes later.
  The refetch is what guarantees that every replica reaches the current
  version; the event only makes it faster for the replica that receives it.
  With one replica per service (ADR 0009) every change still arrives at
  once.
- **What this replaces above.** "Each replica has its own subscription with
  an expiry of 24 h" in the decision; the exception in "Changes to the
  invariants", so the invariant reads again "Services never create Pub/Sub
  topics or subscriptions", with no exception; and "about seconds" in the
  consequences, which becomes at most the refetch interval when a service
  has more than one replica. The alternative "a shared subscription for all
  replicas" was rejected because the other replicas would never see the
  event; the refetch answers that, at the cost of the delay.
- **Alternatives looked at.** A subscription per replica created by
  infrastructure: every replica gets every event, but replicas need stable
  names, so Deployments become StatefulSets and scaling becomes an
  infrastructure change. Per-replica subscriptions in a second cloud project:
  the calculation subscriptions are out of reach, but services can still
  delete each other's settings subscriptions and there is a second project
  to run. No Pub/Sub for settings: no rights at all, but every change waits
  for a poll.
- **In the same change as the code.** The invariant in
  `docs/handbook/rules.md` and its copy in `AGENTS.md`, the client,
  `pubsub-setup` in `compose.yaml`, `deploy/tofu`, and the tests, which
  create their own subscription.

## Addition (accepted, 2026-12-11): a late refetch does not undo a newer snapshot

- **Why.** A refetch that returns a lower version is applied, as above. If an
  event with a newer version arrived while that refetch was on its way, the
  answer would undo it.
- **What changes.** The lower version is applied only when the snapshot held
  when the refetch asked is still the current one. Otherwise the answer is
  dropped. This narrows "the client applies it and logs a warning" in the
  decision. Higher versions and events are handled as before.
