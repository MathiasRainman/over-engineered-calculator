# Architecture

What is built. Planned parts are in [architecture-planned.md](architecture-planned.md);
the reasons are in the [ADRs](adr/README.md).

![Overview](diagrams/overview.svg)

## Services

`docker compose up --build` starts six services, Postgres 18.7, the Pub/Sub
emulator, Keycloak 26.8, and three one-shot containers: `pubsub-setup` creates
the topics and the subscriptions of history, game and deadletter, `keycloak-schema` creates the Postgres schema
Keycloak keeps its data in (sign-ups survive a restart), `keycloak-setup` sets
the web client's secret and the demo user `demo` / `demo`, who has the roles
`config-writer` and `deadletter-operator`. The gateway is published on `127.0.0.1:8080`, `config` on
`127.0.0.1:8081`, `deadletter` on `127.0.0.1:8082` and Keycloak on `127.0.0.1:8180`, loopback only because the
credentials are inline.

| Service | Does | Keeps |
| --- | --- | --- |
| `gateway` | Serves the public API (`api/openapi.yaml`), Swagger UI at `/docs/` and the web page. Calls `calculate`, `history` and `game`. | Schema `gateway`: web sessions and logins in progress. |
| `calculate` | Evaluates expressions with `internal/expr`. Stores a `CalculationPerformed` event in its outbox; its relay publishes it. | Schema `calculate`: the outbox. |
| `history` | Consumes the events. Lists, gets and clears entries. | Schema `history`: entries and processed event ids. |
| `game` | Keeps each logged-in player's idle game ([ADR 0008](adr/0008-a-game-service-that-keeps-the-score.md)): settles production, takes presses, purchases and refactors, credits a bonus and achievements for each calculation from its own subscription, ranks a leaderboard. Amounts through `magnitude` as WebAssembly. | Schema `game`: players, owned operators, upgrades, achievements and processed event ids. |
| `config` | Serves the runtime settings and stores changes; its relay publishes `ConfigChanged`. Not behind the gateway. | Schema `config`: current values, the change log and the outbox. |
| `deadletter` | Stores the messages history and game gave up on, lists them to an operator and replays one ([ADR 0011](adr/0011-a-dead-letter-service-for-messages-that-cannot-be-consumed.md)); its relay publishes a replay to the topic the message came from. Not behind the gateway. | Schema `deadletter`: the dead letters and the outbox. |

The gateway calls `calculate`, `history` and `game` over HTTP/JSON, each through its
own contract and generated client ([ADR 0002](adr/0002-contract-first-http-apis-with-generated-code.md)).
`calculate` reaches `history` only through Pub/Sub
([ADR 0003](adr/0003-three-services-and-events-through-an-outbox.md)).
No service imports another's packages.

## One calculation

1. The gateway checks the body against the public contract and calls
   `calculate`'s `POST /v1/calculations`.
2. `calculate` evaluates. In one transaction it inserts an outbox row: the
   event id, the type and the calculation as JSON. Then it answers 201.
3. The relay, a goroutine in `calculate`, polls the outbox every 500 ms. It
   locks up to 100 rows with `FOR UPDATE SKIP LOCKED`, publishes each to the
   topic `calculations` and deletes the row once Pub/Sub accepts it. A failed
   publish leaves the row for the next poll.
4. `history` receives from the subscription `history-calculations`. In one
   transaction it inserts the event id into `history.processed_events` and the
   entry into `history.entries`, then acks. A known event id is acked with no
   write. Any other outcome is nacked, and Pub/Sub redelivers it 10 s to
   10 min later; a message that cannot be decoded is logged at error level as
   `rejected`. After the fifth delivery Pub/Sub moves it to the dead-letter
   topic (see [Dead letters](#dead-letters)).
5. For a logged-in user, `game` receives the same event from
   `game-calculations` and, in one transaction, records the event id, settles
   the player, credits the bonus and any achievement. It acks and nacks as
   `history` does, on its own.

Sequence diagrams: [one calculation](diagrams/calculate-request.md).

## Eventual consistency

A calculation answers at once and appears in history a moment later, usually
within a second.

- `POST /v1/calculations` returns 201 with the result and a `Location`.
- `GET /v1/calculations/{id}` right after can be a 404. Its detail says the
  calculation may not be recorded yet; a client retries.
- The list sorts by calculation time, not arrival. An entry that arrives late
  can be missed by a client paging through at that moment.
- `DELETE /v1/calculations` clears what has arrived. An event still in flight
  lands after the clear. Processed event ids survive a clear, so a redelivered
  event never brings a cleared entry back.
- The web page shows the result at once and adds it to the top of the shown
  history from the same response. A reload shows what `history` has stored.

What happens when a part is down:

| Down | `POST` | History |
| --- | --- | --- |
| `history` | 201 | Events wait in the subscription and arrive on recovery. |
| Pub/Sub | 201 | Events wait in the outbox and are published on recovery. |
| `calculate` or its database write | 500 or 503 | Nothing stored, no event. |
| Postgres | 503 | Reads and writes fail; nothing is lost that was answered 201. |

## Runtime settings

[ADR 0010](adr/0010-a-config-service-and-one-way-for-settings-to-reach-services.md).
Settings that may change while a service runs live in `config`; bootstrap
values and secrets stay in the environment.

- The catalogue is `internal/platform/settings`: each key with its type, range,
  default and the services that read it. `log_level` (gateway, calculate,
  history, game, deadletter), `calculate.max_length`, `max_depth`, `max_exponent`,
  `max_factorial` (the limits under [Expressions](../README.md#expressions)),
  and the game's `game.mantissa_places` (gateway, game), `full_rate_seconds`,
  `away_cap_hours`, `bonus_every_seconds`, `bonus_burst` (see [Game](#game)).
- `GET /v1/settings` (`api/configapi/openapi.yaml`) answers the snapshot,
  `{"version": n, "settings": {...}, "stored": [...]}` with every key,
  defaults filled in; `stored` names the keys that hold a stored value.
  It needs no token. The gateway does not route it; services reach it inside
  the cluster, and compose also publishes `config` on 127.0.0.1:8081 for
  operators and the smoke script.
- `PATCH /v1/settings` with `{"settings": {"key": "value"}}` needs a token with
  the realm role `config-writer` (401 without a token, 403 without the role)
  and a value the catalogue accepts (400 naming each bad key). `null` as a
  value unsets the key: its row goes and it follows the catalogue's default
  again. In one transaction it locks the change log, stores the change as the
  next version with the user id (an unset as `null`), updates or deletes the
  current values and puts a `ConfigChanged` with the whole snapshot in the
  outbox. Its relay publishes to `config-changed` like `calculate`'s.
- The gateway's page `/settings` lets a user with `config-writer` do the same
  in a browser (see [Web page](#web-page)); it calls `config` over its
  contract with the session's token, and `config` checks the role again.
- Every other service uses the client in `internal/platform/settings`. At
  start it creates its own subscription `config-changed-<service>-<random>`
  with a 24 h expiry, then fetches the snapshot, retrying for 30 s; without an
  answer, or with a value the catalogue refuses, the replica exits. While
  running it applies a newer version from an event, refetches every 5 min in
  case an event was lost, keeps the last good snapshot when config is down or
  sends a bad value (logged once), and deletes its subscription on shutdown.
  Code reads `Snapshot()` on each use.
- `LOG_LEVEL` from the environment is the level until the first snapshot
  arrives; from then on `log_level` sets it. `config` itself logs at
  `LOG_LEVEL`.
- `precision` stays a request field with its default of 34 in the public
  contract, so it is not a setting.

## Dead letters

[ADR 0011](adr/0011-a-dead-letter-service-for-messages-that-cannot-be-consumed.md).
A message a consumer cannot handle is not acked and lost; it ends up in
`deadletter`, where an operator can see and replay it.

- The consumer subscriptions are listed once, as `<subscription>=<topic>`,
  in `DEAD_LETTER_SOURCES`. In `compose.yaml` one value feeds `pubsub-setup`
  and `deadletter`, so adding or removing a consumer is one edit there.
- Each listed subscription (`history-calculations` and `game-calculations`)
  carries a dead-letter policy:
  5 delivery attempts, a retry backoff of 10 s to 10 min, then the message
  goes to `<subscription>-dead`. Each consumer logs `delivery_attempt` on its
  line. The config subscriptions have no policy.
- `deadletter` reads one subscription per dead-letter topic,
  `deadletter-<subscription>-dead`, which has no policy of its own. It stores
  each message once, keyed by the source subscription and message id, with
  the source's topic, event id, type, delivery count, publish time and
  payload, and acks; a
  failed write is nacked. A redelivery is a no-op.
- `GET /v1/dead-letters` (`api/deadletterapi/openapi.yaml`) pages through
  them, newest first, without the payload. `POST /v1/dead-letters/{id}/replay`
  marks the row replayed and puts its event in the outbox in one transaction
  (202); a second replay is 409, since a message that fails again comes back
  as a new row. The relay publishes the replay to the stored topic with the
  original attributes and data, so a consumer that had handled the event
  counts it a duplicate. Both need the realm role `deadletter-operator` (401
  without a token, 403 without the role).
- Every hour it deletes replayed rows 30 days after the replay and the rest
  90 days after they arrived.
- Its log lines carry ids, type, source subscription, outcome and counts;
  never the payload or the user.
- Locally, Pub/Sub moves the message after about 90 s of backoff; the
  emulator forwards like Pub/Sub, with the
  `CloudPubSubDeadLetterSource*` attributes and a new message id.

## Game

[ADR 0008](adr/0008-a-game-service-that-keeps-the-score.md). "Carry the One"
for a logged-in player lives in `game`; the rules are Go in `internal/game`,
the page only shows and sends.

- Routes, every one needing a token (401 without): `GET /v1/game` (the state,
  settled), `POST /v1/game/presses` `{"count": n}` (1 to 1000; answers how many
  were accepted), `POST /v1/game/purchases` `{"kind": "operator"|"upgrade",
  "id": ...}`, `POST /v1/game/refactor`, `GET /v1/game/leaderboard?limit=`
  (1 to 100, default 10). A purchase or refactor the state does not allow is
  a 409; an unknown id is a 400. Contract: `api/gameapi/openapi.yaml`, the
  public one carries the same paths.
- Every read and write locks the player's row, settles production since the
  last settle, then acts, in one transaction. Production runs from the last
  press, purchase or refactor (`active_at`): full rate for 60 s, half rate
  beyond, nothing from 8 hours on (the defaults of `game.full_rate_seconds`
  and `game.away_cap_hours`). Reads and calculation events settle but do
  not move `active_at`, so a polling tab goes to half rate like a closed one.
  Settling pays whole milliseconds, so often or rarely pays the same. A clock
  that goes back pays nothing.
- Presses: an allowance of 20 a second, saved up for at most 10 s; a batch
  beyond it is accepted in part.
- The state carries `rate` (full) and `rate_now` with `presence` (`active`,
  `idle`, `away`): the rate that applies at the settle time, from the same
  times `settle` pays by. The page shows `rate_now` and a note when it is
  halved or stopped.
- Prices: first price × 1.15^owned, unrounded, in the browser game too
  (three places below 1000, as `magnitude` prints, by default). Refactor needs the run to have
  produced 1e6 × 10^refactors; it doubles the multiplier and clears the
  balance, operators and upgrades.
- Calculation bonus: 30 s of production plus 10 per digit of the result, at
  least 25, ×2 when exact, ×3 with the upgrade "contract". An allowance of
  one paid bonus every 5 s, saved up to 12 (`game.bonus_every_seconds`,
  `game.bonus_burst`), on the consumer's clock
  (`bonus_at`); a calculation beyond it pays nothing but still counts. Achievements come
  only from events and are stored once per player. "Show your work" needs an event with 10 or more
  steps; a calculation with more than 32 steps carries none (ADR 0001), so it
  does not count.
- Amounts are `magnitude` values: `{"mantissa", "exponent", "display"}` in
  the contract, two columns in the database (CHECKed non-negative). No
  `float64` arithmetic in Go; a test in `internal/game` type-checks the
  package to keep it so. The crate runs in-process as WebAssembly under
  `wazero`, one instance behind a mutex; `scripts/wasm.sh` builds it into
  `internal/game/magwasm/magnitude.wasm` (not tracked, embedded), and the
  image builds its own in a Rust stage.
- Runtime settings: `game` reads its snapshot once per request or event, so
  a change applies from the next one, without a restart. `game.mantissa_places`
  (0 to 20, default 3) is the decimal places of every `display`, in the
  state, the prices and the leaderboard alike; display texts are made on
  each answer, never stored or parsed back, and every check (a price
  affordable, a refactor reached) compares the exact amounts. Few places show
  a price rounded, possibly below what it costs. The timings
  (`full_rate_seconds` 10 to 600, `away_cap_hours` 1 to 24, so the window
  always ends before the cap; `bonus_every_seconds` 1 to 60, `bonus_burst`
  1 to 60) apply to the time a player has not been paid for yet: the next
  settle pays everything since the last one by the current values, and time
  already paid is never paid again or taken back. The press allowance, the
  half rate, the bonus sizes, prices, operators, upgrades and the refactor
  threshold are fixed: they are the game's economy.
- The leaderboard ranks lifetime digits produced, non-zero first, then exponent,
  then mantissa, and shows the username from the token. A player the
  consumer created before they opened the game has no username yet and is
  not listed.

## API

- Public routes: `POST`, `GET` and `DELETE /v1/calculations`,
  `GET /v1/calculations/{id}`, the game's routes under `/v1/game`
  (see [Game](#game)), `GET /healthz`, `GET /readyz`,
  `GET /openapi.yaml`, `GET /docs/`.
- Login ([ADR 0007](adr/0007-login-with-keycloak-checked-by-every-service.md)):
  every service checks the bearer token itself (issuer, audience
  `calculator-api`, expiry) and the gateway forwards it. Calculating works
  without one; the history routes answer 401 and show only the caller's
  entries. A bad token is a 401 everywhere. `scripts/token.sh` prints a demo
  token. `go-oidc` and `x/oauth2` do the protocol so no JWT or OAuth code is
  hand-written; `go-jose` only signs tokens in tests.
- Internal contracts use the same paths and bodies for their operations, so the
  gateway passes 4xx problems through unchanged and adds nothing.
- Results are decimal strings, never JSON numbers.
- Bodies are checked strictly before decoding, by the gateway and by
  `calculate`: another media type is a 415; unknown members, trailing data or a
  missing `expression` is a 400.
- Errors are RFC 9457 problems. 400 lists the fields outside the contract. 422
  carries `kind`, `position` and `length` in code points. 404, 405, 413, 415,
  500 and 503 use `about:blank`. A 500 never says why; the cause is logged.
- The gateway answers 503 when a service cannot be reached or the request ran
  out of time, and 500 for any other service failure.
- The history is paged newest first with an opaque keyset cursor over
  `(created_at, id)`. `limit` is 1 to 100, default 20. Keyset paging stays
  correct while rows are added, which offset paging does not.

## Calculator core

`internal/expr` turns a line of text into a decimal result
([ADR 0001](adr/0001-exact-decimals-with-a-hand-written-parser.md)). It has no
I/O and no global state; only `calculate` uses it. The syntax tree prints back
in a canonical form, returned as `canonical`. The evaluator records each
operation, function call and constant as a step (its canonical text, its value
rounded to the precision, and whether that value is exact), returned as
`steps`; more than 32 steps are dropped together. Scientific functions are part of
the one engine; there is no second mode. The grammar and measured time bounds
are in `internal/expr/doc.go`.

## Web page

`internal/web`, served by the gateway
([ADR 0005](adr/0005-server-rendered-web-page-with-vendored-htmx.md)): an
expression field with a keypad, radians or degrees, an optional precision, the
result or the marked fault, and the newest 20 entries with a clear button.
Under a result and under each entry with steps, a native `<details>` block
("How") lists them; in an inexact calculation the first rounded step is marked
as where exactness was lost.

- Routes: `GET /`, `GET /game`, `GET /web/static/{file}`,
  `POST /web/calculate`, `GET /web/history`, `GET /web/history/{id}`,
  `POST /web/history/clear`, `GET /web/game`, `POST /web/game/presses`,
  `/web/game/purchases` and `/web/game/refactor`, `GET /web/game/leaderboard`,
  `GET /auth/login`, `GET /auth/callback`,
  `POST /auth/logout`, `GET /settings`, `POST /web/settings`.
- Login is the authorization code flow with PKCE and a nonce, as the
  confidential client `calculator-web`. The gateway keeps the session: the
  cookie holds a random id, the row its hash and the tokens sealed with
  AES-GCM under `SESSION_KEY`. It refreshes the access token near expiry; a
  refused refresh ends the session. Logged out, the page calculates and asks
  for a login instead of a history.
- The page renders the history itself; a failed read shows in the history
  only and never hides the calculator. Errors are HTML fragments with the
  API's status codes.
- A new result adds an "in flight" row that polls `GET /web/history/{id}`
  once a second: 204 until history has the entry, then the stored row, and
  286 (htmx's "stop polling") after 30 s.
- The idle game on `/game`: logged out, it runs in the browser
  (`static/game.js`) and keeps its state in `localStorage`; a real calculation
  pays a bonus there. Logged in, the page is in server mode
  (`data-game-mode="server"`): `static/game-server.js` polls `/web/game` every
  2 s, sends presses in batches, and the `/web/game` routes relay to `game`
  with the session's token; the page never computes an amount. Both modes draw
  through `static/game-kit.js`. Nothing is uploaded at login. The page
  passes `game.mantissa_places`, from the gateway's own snapshot, as
  `data-game-places`, so the browser game prints the same places; its
  timings are its own copies of the defaults and do not follow the game
  settings, which apply to the server game only.
- The settings page `/settings` is for users whose token has the realm role
  `config-writer`: the navigation links to it only for them, and anyone else,
  anonymous included, gets 403 on both its routes. The session's user carries
  the access token's realm roles, read without a second signature check since
  the token came from the issuer's token endpoint; `config` verifies it on
  every change. The page lists every catalogue entry with its doc, the
  services that read it, its current value, whether it is stored or the
  default, and the snapshot's version. Each setting is a form whose Save or
  "Reset to default" posts to `POST /web/settings` (`action` `set` or
  `reset`, the latter a `null` in the change); htmx swaps the whole list, so
  the version and every row stay current. A value `config` refuses stays in
  its field with `config`'s reason under it. No script of its own; without
  htmx the same POST answers the whole page.

## Storage

One Postgres database, one schema per service
([ADR 0004](adr/0004-one-postgres-with-a-schema-per-service.md)). Tables:
[data model](diagrams/data-model.md).

- Each service applies its embedded goose migrations at startup.
  `postgres.Migrate` creates the schema when missing; migrations never do.
- Calculation ids and event ids are UUIDv7, made in `calculate`.
- All services connect with one role locally.

## Events

- Event types live in `api/events`, one Go struct per event, encoded as JSON.
  Fields are added, never removed or renamed.
- `CalculationPerformed` carries the calculation with the same fields and
  names as the API, `steps` included, plus `user_id`. Events from before steps
  existed have none, and `history` stores those as `NULL`; an entry without
  steps is answered without the member. An anonymous calculation stores no event. Message attributes: `event_id` and `type`.
- `ConfigChanged` carries `version` and the whole `settings` snapshot.
- Services never create topics or subscriptions. Locally `pubsub-setup` creates
  them; a service fails at startup when its topic or subscription is missing.
  The exception is the settings client's own per-replica subscription on
  `config-changed`.
- `PUBSUB_EMULATOR_HOST` is the only local-versus-cloud switch for Pub/Sub.

## Configuration

Bootstrap values, read once from the environment. A service lists every
problem and exits with status 2 when any is wrong. Runtime settings are under
[Runtime settings](#runtime-settings).

| Variable | Services | Default |
| --- | --- | --- |
| `HTTP_ADDR` | all | `:8080` |
| `LOG_LEVEL` | all | `info`; the fallback until the runtime `log_level` arrives |
| `ENVIRONMENT` | all | `local`; a log label only |
| `CALCULATE_URL`, `HISTORY_URL`, `GAME_URL` | gateway | required |
| `CONFIG_URL` | gateway, calculate, history, game, deadletter | required |
| `DEAD_LETTER_SOURCES` | deadletter | required; `<subscription>=<topic>`, comma separated |
| `PUBSUB_PROJECT_ID` | all | required |
| `PUBSUB_EMULATOR_HOST` | all | unset in the cloud |
| `OIDC_ISSUER_URL`, `OIDC_AUDIENCE` | all | required |
| `OIDC_DISCOVERY_URL` | all | the issuer URL; locally the inside host |
| `DATABASE_URL` | all | required |
| `OIDC_CLIENT_SECRET`, `SESSION_KEY` (32 bytes, base64), `PUBLIC_URL` | gateway | required |
| `OIDC_CLIENT_ID` | gateway | `calculator-web` |

## Runtime

- Middleware in every service, outermost first: request id (`X-Request-Id`,
  passed on to the services), access log, panic recovery, 10 s deadline,
  64 KiB body limit.
- Each service has `/healthz` (the process runs) and `/readyz`. `calculate`
  is ready when Postgres answers; `history` when Postgres answers and its
  consumer runs; `game` likewise; the gateway when
  `calculate`, `history`, `game` and its own Postgres are ready; `config` when
  Postgres answers; `deadletter` when Postgres answers and its consumers run. `calculate` stays ready while Pub/Sub is down, and no
service's readiness depends on `config` once it has started.
- Logs are JSON from `log/slog` on stdout with `severity`, `message`,
  `service`, `version`, `environment` and `request_id`. One access line per
  request; one line per consumed message with the event id and outcome.
- On SIGTERM a service stops accepting, finishes requests and messages in
  flight, and exits within 10 s.
- Each image is distroless, with base images pinned by digest, a
  `HEALTHCHECK` that probes its own `/healthz`, and the `VERSION` build
  argument as its version.

## `magnitude`

`magnitude/` is a Rust crate: a number type with an `f64` mantissa and an
`i32` exponent, printed as `1.500K` or `3.20e45`. It is for the idle game's
amounts and large-number display, and never computes a calculator result.
`game` runs it as WebAssembly (crate `magnitude-wasm`, see [Game](#game)). See [magnitude/README.md](../magnitude/README.md).
