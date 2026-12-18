# Architecture

What is built. The work that is not done is in the [backlog](backlog.md);
the reasons are in the [ADRs](adr/README.md).

![Overview](diagrams/overview.svg)

## Services

`docker compose up --build` starts six services, Postgres 18.7, the Pub/Sub
emulator, Keycloak 26.8, and three one-shot containers: `pubsub-setup` creates
the topics and the subscriptions of history, game and deadletter, `keycloak-schema` creates the Postgres schema
where Keycloak stores its data, so sign-ups survive a restart, and
`keycloak-setup` sets the web client's secret and the demo user `demo` /
`demo`, who has the roles `config-writer` and `deadletter-operator`. The
gateway is published on `127.0.0.1:8080`, `config` on `127.0.0.1:8081`,
`deadletter` on `127.0.0.1:8082` and Keycloak on `127.0.0.1:8180`. The ports
are published on 127.0.0.1 only: the local passwords are written in
`compose.yaml` for anyone to read, so nothing should be reachable from
another machine.

| Service | Does | Keeps |
| --- | --- | --- |
| `gateway` | Serves the public API (`api/openapi.yaml`), Swagger UI at `/docs/` and the web page. Calls `calculate`, `history` and `game`, and `deadletter` for the dead-letters page and a user's removal. | Schema `gateway`: web sessions and logins in progress. |
| `calculate` | Evaluates expressions with `internal/expr`. Stores a `CalculationPerformed` event in its outbox; its relay publishes it. | Schema `calculate`: the outbox. |
| `history` | Consumes the events. Lists, gets and clears entries. | Schema `history`: entries, processed event ids and each user's clear watermark. |
| `game` | Keeps each logged-in player's idle game ([ADR 0008](adr/0008-a-game-service-that-keeps-the-score.md)): settles production, takes presses, purchases and refactors, credits a bonus and achievements for each calculation from its own subscription, ranks a leaderboard. Amounts through `magnitude` as WebAssembly. | Schema `game`: players, owned operators, upgrades, achievements, processed event ids and each user's removal watermark. |
| `config` | Serves the runtime settings and stores changes; its relay publishes `ConfigChanged`. Not behind the gateway. | Schema `config`: current values, the change log and the outbox. |
| `deadletter` | Stores the messages history and game gave up on, lists them to an operator, replays one and removes those that carry a user's id at that user's request ([ADR 0011](adr/0011-a-dead-letter-service-for-messages-that-cannot-be-consumed.md)); its relay publishes a replay to the topic the message came from. Not behind the gateway. | Schema `deadletter`: the dead letters and the outbox. |

The gateway calls `calculate`, `history`, `game` and `deadletter` over HTTP/JSON, each through its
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
   publish counts in the row's `attempts` and sets `retry_at` 2^attempts
   seconds ahead, at most a minute; the batch stops there, and later polls skip
   the row until then, so rows written after it go first. The first failure of
   a row is logged at error level and its publish after failures at info
   level; the failures between are not logged. The relays of `config` and
   `deadletter` do the same ([ADR 0003](adr/0003-three-services-and-events-through-an-outbox.md)). Events
   can therefore be published out of order; every consumer accepts any order.
4. `history` receives from the subscription `history-calculations`. In one
   transaction it inserts the event id into `history.processed_events` and the
   entry into `history.entries`, then acks. A known event id is acked with no
   write, and so is an event for a calculation made at or before the user's
   last clear (outcome `cleared`; see below). Any other outcome is nacked, and Pub/Sub redelivers it 10 s to
   10 min later; a message that cannot be decoded is logged at error level as
   `rejected`. After the fifth delivery Pub/Sub moves it to the dead-letter
   topic (see [Dead letters](#dead-letters)).
5. For a logged-in user, `game` receives the same event from
   `game-calculations` and, in one transaction, records the event id, settles
   the player, credits the bonus and any achievement. It acks and nacks as
   `history` does, on its own. An event for a calculation made at or before the user's
   removal pays nothing (outcome `removed`; see [Removing a user's data](#removing-a-users-data)).

   Both keep an event id 120 days after its last delivery, which is longer
   than a dead letter can wait for its replay, and delete older ids every
   hour ([ADR 0003](adr/0003-three-services-and-events-through-an-outbox.md)).

Sequence diagrams: [one calculation](diagrams/calculate-request.md),
[login and tokens](diagrams/login.md), [runtime settings](diagrams/settings.md).

## Eventual consistency

A calculation answers at once and appears in history a moment later, usually
within a second.

- `POST /v1/calculations` returns 201 with the result and a `Location`.
- `GET /v1/calculations/{id}` right after can be a 404. Its detail says the
  calculation may not be recorded yet; a client retries.
- The list is ordered by when the calculation was made, not by when its event
  arrived. A client that is paging through the list can miss an entry whose
  event arrives after the client has passed that position.
- `DELETE /v1/calculations` deletes the entries that have arrived and moves
  the user's watermark in `history.clears` to now, in one transaction. An event
  for a calculation made at or before the watermark writes no entry, whenever
  it arrives; the consumer records its id and logs the outcome `cleared`. A
  calculation made after the clear is recorded as usual. The consumer locks the
  watermark row, so a clear and an event for the same user take turns
  ([ADR 0003](adr/0003-three-services-and-events-through-an-outbox.md)).
- `DELETE /v1/me/data` does the same for the game with `game.removals`; see
  [Removing a user's data](#removing-a-users-data).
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

- The catalogue is `internal/platform/settings`. It lists each key with its
  type, range, default and the services that read it. The keys are `log_level`
  (read by gateway, calculate, history, game and deadletter),
  `calculate.max_length`, `max_depth`, `max_exponent` and `max_factorial`,
  the limits listed under [Expressions](../README.md#expressions), and the
  game's `game.mantissa_places` (read by gateway and game),
  `full_rate_seconds`, `away_cap_hours`, `bonus_every_seconds` and
  `bonus_burst` (see [Game](#game)).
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
  again. A change runs in one transaction. It locks the change log, stores the
  change as the next version with the user id (an unset is stored as `null`),
  updates or deletes the current values, and writes a `ConfigChanged` event
  with the whole snapshot to the outbox. The relay in `config` publishes it to
  `config-changed`, as the relay in `calculate` does for its events.
- The gateway's page `/settings` lets a user with `config-writer` do the same
  in a browser (see [Web page](#web-page)); it calls `config` over its
  contract with the session's token, and `config` checks the role again.
- Every other service uses the client in `internal/platform/settings`. Each
  has one subscription `config-changed-<service>`, made by `pubsub-setup`
  locally and by `deploy/tofu` in the cloud, never by a service. It does not
  expire and keeps an unacknowledged event for 10 min. At start the client
  opens it by name and fails if it is missing. It then fetches the snapshot,
  retrying for 30 s. If there is no answer, or the catalogue refuses a value,
  the replica exits. While running, it applies a newer version when an event
  brings one, and it refetches every 5 min in case an event was lost. The
  replicas of a service share the subscription: one gets each event, and
  the others apply the change at their next refetch, at most 5 min later.
  If `config` is down or sends a bad value, it keeps the last good snapshot
  and logs the problem once. Code reads `Snapshot()` on each use.
- `LOG_LEVEL` from the environment is the level until the first snapshot
  arrives; from then on `log_level` sets it. `config` itself logs at
  `LOG_LEVEL`.
- `precision` is not a setting. It stays a request field in the public
  contract, with a default of 34.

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
  counts it a duplicate. `POST /v1/dead-letters/replay` replays 1 to 100
  ids at once, each in its own transaction, and answers 200 with one outcome
  per id: `replayed`, `already_replayed`, `not_found` or `failed`. All three
  need the realm role `deadletter-operator` (401 without a token, 403 without
  the role).
- The gateway does not route this API; its page `/dead-letters` (see
  [Web page](#web-page)) calls it with the user's token (ADR 0011, proposed
  addition of 2026-12-11).
- `DELETE /v1/me/dead-letters` needs a signed-in user but not the role. It
  deletes the stored messages, replayed or not, and the waiting outbox rows
  whose payload is a JSON object with the caller's id as a string `user_id`; a
  payload that cannot be read that way stays. It answers 204 and logs only
  the counts. The gateway calls it when a user removes their data.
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
- Every read and write is one transaction. It locks the player's row, pays out
  the production since the last settle, then acts. How much is paid depends on
  `active_at`, the time of the last press, purchase or refactor. For 60 s after
  it the rate is full, after that it is half, and from 8 hours on it is zero.
  These are the defaults of `game.full_rate_seconds` and
  `game.away_cap_hours`. Reads and calculation events settle too but leave
  `active_at` alone, so a tab that only polls drops to half rate, like a
  closed one. Settling pays whole milliseconds, so settling often or rarely
  pays the same total. If the clock goes back, nothing is paid.
- Presses are limited to 20 a second. Unused allowance builds up for at most
  10 s. A batch over the limit is accepted in part.
- The state has `rate` (the full rate), and `rate_now` with `presence`
  (`active`, `idle` or `away`). `rate_now` is the rate that applies at the
  settle time, worked out from the same times that `settle` uses to pay. The
  page shows `rate_now`, with a note when it is halved or stopped.
- A price is the first price × 1.15^owned. It is not rounded, in the browser
  game too; by default it is shown to three places below 1000, as `magnitude`
  prints it. A refactor needs the current run to have produced
  1e6 × 10^refactors. It doubles the multiplier and clears the balance,
  operators and upgrades.
- A calculation pays a bonus of 30 s of production plus 10 per digit of the
  result, with a minimum of 25. It is doubled when the result is exact and
  tripled with the upgrade "contract". Bonuses are limited to one every 5 s,
  with up to 12 saved up (`game.bonus_every_seconds`, `game.bonus_burst`),
  measured on the consumer's clock (`bonus_at`). A calculation over the limit
  pays no bonus but still counts. Achievements come only from events and are
  stored once per player. "Show your work" needs an event with 10 or more
  steps. A calculation with more than 32 steps carries no steps (ADR 0001),
  so it never earns it.
- The shop has eleven operators and twelve upgrades (`Operators` and
  `Upgrades` in `internal/game/rules.go`) and the game has thirteen
  achievements (`internal/game/achievements.go`). An operator is discovered
  once the one before it is owned; each upgrade has a condition in code.
- Amounts are `magnitude` values: `{"mantissa", "exponent", "display"}` in
  the contract, two columns in the database (a CHECK constraint keeps them
  non-negative). There is no `float64` arithmetic in Go; a test in
  `internal/game` type-checks the package and fails if it finds any. The crate runs in-process as WebAssembly under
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
- The leaderboard ranks players by their lifetime total of digits produced: non-zero totals
  first, then by exponent, then by mantissa. It shows the username from the
  token. The consumer can create a player, on a calculation event, before that
  person opens the game. Such a player has no username yet and is not listed.

## API

- Public routes: `POST`, `GET` and `DELETE /v1/calculations`,
  `GET /v1/calculations/{id}`, the game's routes under `/v1/game`
  (see [Game](#game)), `DELETE /v1/me/data` (see
  [Removing a user's data](#removing-a-users-data)), `GET /healthz`, `GET /readyz`,
  `GET /openapi.yaml`, `GET /docs/`.
- Login ([ADR 0007](adr/0007-login-with-keycloak-checked-by-every-service.md)):
  every service checks the bearer token itself (issuer, audience
  `calculator-api`, expiry) and the gateway forwards it. At start a service
  waits up to two minutes for the issuer, then exits. Calculating works
  without one; the history routes answer 401 and show only the caller's
  entries. A bad token is a 401 everywhere. `scripts/token.sh` prints a demo
  token. The libraries `go-oidc` and `x/oauth2` handle the protocol, so no JWT
  or OAuth code is written by hand; `go-jose` only signs tokens in tests.
- Internal contracts use the same paths and bodies as the public one for their
  operations, so the gateway can pass a service's 4xx problem to the client
  unchanged.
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

## Removing a user's data

`DELETE /v1/me/data` removes everything the services hold about the caller
([ADR 0003](adr/0003-three-services-and-events-through-an-outbox.md), proposed
addition of 2026-12-16). It has no operator variant.

- The gateway calls three services at once with the caller's token, and each
  removes by the token's subject: `DELETE /v1/calculations` in `history`,
  `DELETE /v1/game` in `game` and `DELETE /v1/me/dead-letters` in
  `deadletter`. When all three answer 204 it deletes every web session of the
  user and answers 204. Otherwise it answers 503; every step is idempotent, so
  repeating the request finishes the job.
- `game` deletes the player (achievements go with it, and so does the
  leaderboard place) and moves the user's watermark in `game.removals` to now,
  in one transaction. The consumer locks that row as `history` locks its
  `clears` row; an event for a calculation made at or before the watermark is
  recorded as processed and pays nothing (outcome `removed`). The next visit
  starts a new player from zero.
- `calculate` keeps nothing per user beyond the outbox row, which the relay
  deletes once it is published.
- What stays: the login account in Keycloak; the watermark rows in
  `history.clears` and `game.removals` (a user id and a time); a config
  writer's id in `config.changes` and on the `settings changed` log line; an
  operator's id in `deadletter.messages.replayed_by`; and a message still in
  Pub/Sub, until it is consumed or expires. A message that is dead-lettered
  after the removal is stored until its retention or a repeated request.

## Calculator core

`internal/expr` turns a line of text into a decimal result
([ADR 0001](adr/0001-exact-decimals-with-a-hand-written-parser.md)). It has no
I/O and no global state; only `calculate` uses it. The syntax tree prints back
in a canonical form, returned as `canonical`. The evaluator records each
operation, function call and constant as a step (its canonical text, its value
rounded to the precision, and whether that value is exact), returned as
`steps`. If there are more than 32 steps, none are returned. Scientific
functions are part of the one engine; there is no second mode. The grammar and measured time bounds
are in `internal/expr/doc.go`.

## Web page

`internal/web`, served by the gateway
([ADR 0005](adr/0005-server-rendered-web-page-with-vendored-htmx.md)): an
expression field with a keypad, radians or degrees, an optional precision, the
result or the marked fault, and the newest 20 entries with a clear button.
Under a result and under each entry with steps, a native `<details>` block
("How") lists them; in an inexact calculation the first rounded step is marked
as where exactness was lost.

- The front page (`GET /`, `home.html`) is the calculator and, below it, four
  numbered sections, drawn like an engineering sheet: hairlines on drafting
  paper with a faint grid (`site.css`). There are two palettes, paper (the
  default) and blueprint, each in light and dark; a picker in the footer sets
  the palette and light, dark or the system's choice, and the choice is kept in
  `localStorage`. `theme.js` loads in the head so the choice is applied before
  the page paints.
  "The route" walks one sum through the stops from the gateway to `history`,
  marking which ones the user waits for. "The parts" is a parts list of the six
  services, then cards on exact decimals, the functions, error positions,
  eventual consistency and contract first. A comparison runs the same sum as
  JavaScript floats in the browser and as exact decimal through the API
  (`floats.html`, `floats.js`), and "Carry the One" (04) teases the game. Terms open in popovers from a
  glossary (`glossary.html`). `how.html` (the "How" steps block), `floats.html`
  (section 03) and `glossary.html` are template partials that the pages
  include; none is a route. Every page loads the scripts `app.js`,
  `keypad.js`, `floats.js` and the game scripts (`charts.js` draws the game's charts), under `internal/web/static`; the vendored
  files are listed in its README.
- Routes: `GET /`, `GET /game`, `GET /web/static/{file}`,
  `POST /web/calculate`, `GET /web/history`, `GET /web/history/{id}`,
  `POST /web/history/clear`, `GET /web/game`, `POST /web/game/presses`,
  `/web/game/purchases` and `/web/game/refactor`, `GET /web/game/leaderboard`,
  `GET /auth/login`, `GET /auth/callback`,
  `POST /auth/logout`, `GET /settings`, `POST /web/settings`,
  `GET /dead-letters`, `POST /web/dead-letters/replay`, `GET /remove-my-data`,
  `POST /web/me/data/remove`.
- Login is the authorization code flow with PKCE and a nonce, as the
  confidential client `calculator-web`. The gateway keeps the session: the
  cookie holds a random id. The database row holds the id's hash and the
  tokens, encrypted with AES-GCM under `SESSION_KEY`. The gateway refreshes the access token near expiry, under a row lock and
  its own 10 s timeout that a cancelled request does not cut short, since the
  issuer may already have rotated the refresh token. A refused refresh ends the
  session. `Sessions.Sweep` deletes expired logins and sessions every minute. Logged out, the page calculates and asks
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
  the realm roles from the access token. The gateway does not check the
  token's signature again, because it received the token straight from the
  issuer; `config` verifies it on every change. The page lists every catalogue entry with its doc, the
  services that read it, its current value, whether it is stored or the
  default, and the snapshot's version. Each setting is a form whose Save or
  "Reset to default" posts to `POST /web/settings` (`action` `set` or
  `reset`, the latter a `null` in the change); htmx swaps the whole list, so
  the version and every row stay current. A value `config` refuses stays in
  its field with `config`'s reason under it. The page has no script of
  its own. Without htmx, the same POST answers with the whole page.
- The dead-letters page `/dead-letters` follows the same pattern for the realm
  role `deadletter-operator`: a link only for them, 403 for anyone else, and
  `deadletter` checks the token again on every call (`DEADLETTER_URL`). It
  lists 50 dead letters at a time, newest first, with source subscription and
  topic, type, event id, received time, delivery attempts and status, never
  the payload, and an "Older" link for the next page. "Replay selected" or
  "Replay all shown" posts to `POST /web/dead-letters/replay`, which makes one
  bulk replay and swaps in the same page with a count of the outcomes and the
  outcome on each row. Without htmx, the same POST answers with the whole
  page. Below 600 px the table stacks into one card per dead letter.
- A logged-in user sees "Remove my data" in the footer. It leads to
  `/remove-my-data`, which lists what goes and what stays and asks for
  confirmation with one button. The form posts to `POST /web/me/data/remove`
  without a script; on success the browser lands on the front page logged out,
  and on failure the same page says that trying again is safe.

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
  steps is answered without the member. An anonymous calculation produces no event. Message attributes are `event_id`
  and `type`, and `traceparent` when the row was written inside a span
  ([Telemetry](#telemetry)); consumers accept messages without it.
- `ConfigChanged` carries `version` and the whole `settings` snapshot.
- Services never create topics or subscriptions. Locally `pubsub-setup` creates
  them, and `deploy/tofu` in the cloud; a service fails at startup when its
  topic or subscription is missing.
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
| `DEADLETTER_URL` | gateway | required; the dead-letters page |
| `DEAD_LETTER_SOURCES` | deadletter | required; `<subscription>=<topic>`, comma separated |
| `PUBSUB_PROJECT_ID` | all | required |
| `PUBSUB_EMULATOR_HOST` | all | unset in the cloud |
| `OIDC_ISSUER_URL`, `OIDC_AUDIENCE` | all | required |
| `OIDC_DISCOVERY_URL` | all | the issuer URL; locally and in the cluster the inside host |
| `DATABASE_URL` | all | required |
| `OIDC_CLIENT_SECRET`, `SESSION_KEY` (32 bytes, base64), `PUBLIC_URL` | gateway | required |
| `OIDC_CLIENT_ID` | gateway | `calculator-web` |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | all | unset: telemetry off; the OTLP/HTTP base URL of a collector |
| `OTEL_TRACES_SAMPLER_ARG` | all | `1`; the share of new traces kept |
| `LOG_TRACE_PROJECT` | all | unset: the trace field is the bare trace id; set to a Google project id it is `projects/<id>/traces/<trace id>`, which Cloud Logging links to Cloud Trace |

## Runtime

- Middleware in every service, outermost first: telemetry (a server span
  named by the route pattern and the request duration), request id
  (`X-Request-Id`, passed on to the services), access log, panic recovery, 10 s deadline,
  64 KiB body limit.
- Each service has `/healthz` (the process runs) and `/readyz`. `calculate`
  is ready when Postgres answers; `history` when Postgres answers and its
  consumer runs; `game` likewise; the gateway when
  `calculate`, `history`, `game` and its own Postgres are ready; `config` when
  Postgres answers; `deadletter` when Postgres answers and its consumers
  run. `calculate` stays ready while Pub/Sub is down. Once a service has
  started, its readiness does not depend on `config`.
- Logs are JSON from `log/slog` on stdout with `severity`, `message`,
  `service`, `version`, `environment` and `request_id`, and inside a span
  `logging.googleapis.com/trace`, `logging.googleapis.com/spanId` and
  `logging.googleapis.com/trace_sampled`. One access line per request, except a
  probe (`/healthz`, `/readyz`) that answers 200; one
  line per consumed message with the event id and outcome. A 500 or 503 that
  the gateway forwards from a service is logged by that service, not again by
  the gateway.
- On SIGTERM a service stops accepting, finishes requests and messages in
  flight, and exits within 10 s.
- Each image holds only the service binary on a minimal base image
  (distroless), with base images pinned by digest. It has a `HEALTHCHECK` that
  probes the service's own `/healthz`, and the `VERSION` build argument is its
  version.

## Telemetry

OpenTelemetry traces and metrics over OTLP/HTTP
([ADR 0012](adr/0012-opentelemetry-in-every-service-with-dashboards-from-the-repo.md)),
from `internal/platform/telemetry`. Spans, metric names and the local stack:
[observability](handbook/observability.md).

- Off unless `OTEL_EXPORTER_OTLP_ENDPOINT` is set. `process.Start` starts it
  after the config check and flushes it on exit, within 5 s.
- HTTP servers and clients propagate W3C trace context, so the gateway and
  the services share one trace per request.
- `calculate` and `config` write the request span's `traceparent` into the
  outbox row in the same transaction; the relay publishes it as a message
  attribute. The relay's span and each consumer's span start new traces,
  linked to that span, never children of it. `deadletter` stores the
  attribute and a replay keeps it.
- Metrics have fixed labels, listed in `metrics.go`; never a user id, event
  id, expression or path. Histograms use the default buckets.
- Dependencies: the OpenTelemetry API and SDK (`go.opentelemetry.io/otel`,
  `sdk`, `sdk/metric`), the vendor-neutral standard that ADR 0012 picks;
  `otlptracehttp` and `otlpmetrichttp`, the exporters for the one protocol
  both the local collector and the cloud one accept, over HTTP so no gRPC
  server is needed in the collector. The HTTP spans are a small middleware of
  our own instead of `otelhttp`, so the span is named by the route pattern
  and the label set stays the one in `metrics.go`.
- Files: `deploy/observability/` holds the Grafana dashboards, provisioned
  into the local stack, and the Prometheus alert rules for the cloud. The
  gate parses them and checks every metric they select against
  `telemetry.PrometheusSeries`. `tools/obscheck` does it with the Prometheus
  PromQL parser (`github.com/prometheus/prometheus/promql/parser`, so an
  expression is read as Prometheus reads it) and `go.yaml.in/yaml/v3` for the
  rule files; both are in the `tools` module only, no service links them. The
  local collector also reads the containers' log files into Loki.

## Cloud

[ADR 0009](adr/0009-deploy-to-gke-autopilot-with-opentofu.md). The same images
run on GKE Autopilot in one namespace; `deploy/tofu` creates the cloud
resources and `deploy/k8s` holds the manifests.

- `gateway`, `calculate`, `history` and `game` run two replicas each.
  `config`, `deadletter`, Keycloak and the collector run one. Every pod asks
  for 50m CPU and 128Mi.
- Each of the four has a topology spread that prefers one replica per zone and
  never blocks a start, and a PodDisruptionBudget (`deploy/k8s/disruption.yaml`)
  that lets one replica of a service be evicted at a time. A pod keeps
  answering for a few seconds after it is told to stop (40 for the gateway).
- Pods reach Keycloak inside the cluster through `OIDC_DISCOVERY_URL`; the
  issuer in every token is the public address.
- `.github/workflows/deploy.yml` runs after the gate passes on `main`, or by
  hand. The first job builds and pushes the six images tagged with the commit,
  renders the manifests with their digests (`scripts/pin-images.sh`) and writes
  the difference against the cluster to the run's summary. The second job
  applies exactly that rendering, and runs in the GitHub environment
  `production`: a required reviewer approves it, and only `main` may use it. It
  then waits for the rollouts and asks the public address for the page and one
  calculation. It signs in through Workload Identity Federation, so no key file
  exists. Infrastructure changes are applied by hand with OpenTofu.
- The alert rule files in `deploy/observability/alerts/` are checked by
  `tools/obscheck`, and `deploy/tofu/alerts.tf` makes one Cloud Monitoring
  alert policy of each, with an e-mail channel only when the owner gives an
  address at apply time. Written, not yet applied ([B-12](backlog.md)).
- The registry deletes images after 30 days and keeps the last ten builds and
  the `demo` tag, what a rollback by an earlier deploy run needs. Written, not
  yet applied ([B-27](backlog.md)).

## Confidential data

What makes the system fit for data that must not leak, in one place. Each
point is decided in the record it links to.

- **Who is asking.** Every service checks the token itself: signature, issuer,
  audience and expiry. None trusts a header set by another service
  ([ADR 0007](adr/0007-login-with-keycloak-checked-by-every-service.md),
  [diagram](diagrams/login.md)). Changing a setting needs the role
  `config-writer`, and reading or replaying a dead letter needs
  `deadletter-operator`.
- **Whose data.** History is stored and read by the user id in the token;
  another user's entry is a 404. A service owns one schema, and in the
  cloud its database role can touch nothing else
  ([ADR 0009](adr/0009-deploy-to-gke-autopilot-with-opentofu.md)).
- **Messages.** Only `calculate` may publish to `calculations`, which is why
  `history` may trust the user id in an event. Each consumer may read only
  its own subscription, and no service may create or delete one
  ([ADR 0010](adr/0010-a-config-service-and-one-way-for-settings-to-reach-services.md)).
- **On the wire.** Only the gateway and the login service are public, with
  managed certificates. The database has a private address and requires TLS.
  A NetworkPolicy lets only the gateway reach `calculate`, `history` and
  `game` (ADR 0009).
- **Secrets.** None is in the repository and no key file exists: OpenTofu
  generates them into Secret Manager, and each service signs in to Google
  with its own identity (ADR 0009). The passwords in `compose.yaml` are for
  the local stack only.
- **Sessions.** The browser holds a random id. The tokens are in the session
  row, encrypted with AES-GCM (ADR 0007).
- **Logs.** No bodies, tokens, passwords or e-mail addresses; the dead-letter
  service logs neither the payload nor the user
  ([rules](handbook/rules.md)).
- **What is kept, and for how long.** History entries until their user
  clears them. A dead letter holds the whole message, for 30 days after a
  replay and 90 days otherwise
  ([ADR 0011](adr/0011-a-dead-letter-service-for-messages-that-cannot-be-consumed.md)).
- **Erasure and encryption at rest.** `DELETE /v1/me/data` and the page's
  "Remove my data" remove the user's history, game and dead letters and end
  their web sessions; what stays is listed under
  [Removing a user's data](#removing-a-users-data). Encryption at rest is the
  provider's, with no key of our own.

## `magnitude`

`magnitude/` is a Rust crate: a number type with an `f64` mantissa and an
`i32` exponent, printed as `1.500K` or `3.20e45`. It is for the idle game's
amounts and large-number display, and never computes a calculator result.
`game` runs it as WebAssembly (crate `magnitude-wasm`, see [Game](#game)). See [magnitude/README.md](../magnitude/README.md).
