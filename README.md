# over-engineered-calculator

A calculator with history, written in Go as six services. It is built larger
than the problem needs, to show clear service boundaries, contracts, events,
tests and decision records. The arithmetic is exact decimal, and a calculation
is kept in a history that fills in through events.

## Hosted copy

A copy runs on GKE at <https://calc.34-117-108-151.sslip.io> while the review
lasts. The host name is the address itself, through sslip.io, so no domain is
involved. Log in as `demo` with password `demo`, as in the local stack.
A change reaches it through `.github/workflows/deploy.yml`. After the gate
passes on `main`, the workflow builds the six images and pins them by digest.
The job that changes the cluster waits until a reviewer approves it in the
GitHub environment `production`. Infrastructure is applied by hand with
OpenTofu. More: [deploy/tofu](deploy/tofu/README.md) and
[deploy/k8s](deploy/k8s/README.md).

## Run

You need Docker with Compose. From the repository root:

```sh
docker compose up --build
```

Then open <http://127.0.0.1:8080/> for the web page, or
<http://127.0.0.1:8080/docs/> for the API in Swagger UI. Both work offline.
Calculating needs no login; the history does. Keycloak, which handles login,
is on <http://localhost:8180/>.

| Login | Password | Can |
| --- | --- | --- |
| `demo` | `demo` | Keep history and play the server game. Has the realm roles `config-writer` (the `/settings` page) and `deadletter-operator` (the `/dead-letters` page and the dead-letter API). |
| Sign up on the page | your own | Keep history and play the server game. Sign-ups survive a restart. |

The ports are published on 127.0.0.1 only: `8080` gateway, `8081` config,
`8082` deadletter, `8180` Keycloak. The passwords in `compose.yaml` are written
in the open and are for this local demo only.

## What to look at

| Where | What |
| --- | --- |
| `/` | The calculator: keypad, radians or degrees, precision, a "How" block with the steps, and the newest 20 history entries (when logged in). |
| `/docs/` | Swagger UI for `api/openapi.yaml`. See also the [API example](#api-example) and [`postman/`](postman/). |
| `/game` | An idle game. Logged out it runs in the browser; logged in, the `game` service keeps it and real calculations pay into it. |
| `/settings` | Runtime settings (calculator limits, the game's decimal places and timings, the log level). Only for `demo`. |
| `/dead-letters` | Messages that history or game gave up on, without their bodies; replay the selected ones or all shown. Only for `demo`. |
| `/remove-my-data` | Remove your history, game and dead letters and log out everywhere, after a confirmation. Linked from the footer when logged in. |
| `127.0.0.1:8082/v1/dead-letters` | Messages that history or game gave up on, with `POST /v1/dead-letters/{id}/replay` and `POST /v1/dead-letters/replay` for many. REST on `deadletter`, not through the gateway, with `demo`'s token from `scripts/token.sh`. |

History is eventually consistent: a calculation answers at once and appears in
the history a moment later. [Why, and what that means](docs/architecture.md#eventual-consistency).

## Architecture in brief

| Service | Does |
| --- | --- |
| `gateway` | Public API, Swagger UI, the web page and sessions. |
| `calculate` | Evaluates expressions with the pure package `internal/expr` and publishes an event. |
| `history` | Consumes the events; lists, gets and clears entries. |
| `game` | Keeps the idle game's score. Runs [`magnitude/`](magnitude/README.md) as WebAssembly. |
| `config` | Holds the runtime settings and publishes changes. |
| `deadletter` | Stores messages no consumer could handle and replays them on request. |

Each service has its own contract (`api/`), its own Postgres schema and no
imports from another service. Events go through an outbox and Pub/Sub. Read
[architecture](docs/architecture.md) first, then the
[decision records](docs/adr/README.md) for the reasons and the
[diagrams](docs/diagrams/README.md).

## Expressions

| | |
| --- | --- |
| Numbers | `12`, `0.5`, `.5`, `1.5e10`, `2E-3` |
| Operators | `+`, `-`, `*`, `/`, `^`, unary `+` and `-`, parentheses |
| Postfix | `!` factorial, `%` percent (`200*5%` is `10`) |
| Precedence | Loosest to tightest: `+ -`, `* /`, unary sign, `^`, `! %`. `^` is right-associative: `-2^2` is `-4`, `2^3^2` is `512`. |
| Functions | `sqrt`, `exp`, `ln`, `log10` (alias `log`), `abs`, `sin`, `cos`, `tan`, `asin`, `acos`, `atan`, `pow(x, y)`, `root(x, n)` |
| Constants | `pi`, `e` |
| Angles | `angle_unit` is `radians` (default) or `degrees`. In degrees, multiples of 30 and 45 are exact: `sin(30)` is `0.5`. |
| Precision | `precision` is 1 to 100 significant digits, default 34. `exact` is false when any step rounded; `steps` shows each step and which ones rounded. |
| Not supported | Implicit multiplication: `2pi` and `2(3)` are errors. |
| Limits | By default 1024 bytes of input, nesting depth 64, factorial up to 1000, and non-zero values between `1e-6144` and just under `1e6145`. These limits are runtime settings: see [Runtime settings](docs/architecture.md#runtime-settings). |

Names are case-insensitive. Arithmetic is exact decimal, never binary floating
point ([ADR 0001](docs/adr/0001-exact-decimals-with-a-hand-written-parser.md)).
The grammar is in `internal/expr/doc.go`.

## API example

```sh
curl -i -X POST localhost:8080/v1/calculations -H 'Content-Type: application/json' \
  -d '{"expression": "2 * (3 + 4)^2"}'
```

```
HTTP/1.1 201 Created
Location: /v1/calculations/01a23289-5584-73c1-ba1f-8378bb381279

{"angle_unit":"radians","canonical":"2 * (3 + 4)^2","created_at":"2026-12-01T16:56:30.852238Z","exact":true,"expression":"2 * (3 + 4)^2","id":"01a23289-5584-73c1-ba1f-8378bb381279","precision":34,"result":"98","steps":[{"exact":true,"text":"3 + 4","value":"7"},{"exact":true,"text":"(3 + 4)^2","value":"49"},{"exact":true,"text":"2 * (3 + 4)^2","value":"98"}]}
```

`steps` shows how the result came about: every operation, function call and
constant, innermost first, with its value at the chosen precision and whether
that value is exact. It is left out when there are none (a bare number), when
there are more than 32, and for calculations stored before steps existed.

An expression that cannot be evaluated is a 422 problem (RFC 9457) whose
`position` and `length`, in code points, mark the fault:

```sh
curl -X POST localhost:8080/v1/calculations -H 'Content-Type: application/json' \
  -d '{"expression": "2 * (3 +"}'
```

```json
{"detail":"unexpected end of input","instance":"/v1/calculations","kind":"syntax","length":0,"position":8,"request_id":"556f57a6-fd7e-42d3-9ed2-95de5813c682","status":422,"title":"The expression cannot be evaluated","type":"urn:problem:calculator:expression"}
```

Without a token a calculation is answered but not kept. With the demo user's
token from `scripts/token.sh` it is kept, and the answer has a `Location`.
Read your history, newest first; pass `next_cursor` as `cursor` for the next
page:

```sh
TOKEN=$(scripts/token.sh)
curl -H "Authorization: Bearer $TOKEN" 'localhost:8080/v1/calculations?limit=2'
curl -H "Authorization: Bearer $TOKEN" localhost:8080/v1/calculations/01a23289-5584-73c1-ba1f-8378bb381279
curl -H "Authorization: Bearer $TOKEN" -X DELETE localhost:8080/v1/calculations
```

Remove everything the services hold about you: your history, your game and
leaderboard place, the dead letters that carry your id and every web session.
The login account stays.

```sh
curl -i -H "Authorization: Bearer $TOKEN" -X DELETE localhost:8080/v1/me/data
```

Every route, status and field is in `api/openapi.yaml`.

A Postman collection is in [`postman/`](postman/). It covers health, calculations, the game and the config service's settings, and the error cases of those; it has no requests for the `deadletter` service.

## Tests

```sh
scripts/check.sh     # the gate; CI runs the same script
scripts/smoke.sh     # a running system, from outside, with curl
```

- Unit tests cover the calculator core (table, property, fuzz, and reference
  tests against GNU `bc`), every service's logic and handlers with generated
  mocks, and the platform packages.
- Stores, migrations, the outbox relay, the consumer and each service's
  acceptance tests run against a real Postgres: the one in `TEST_DATABASE_URL`, or a
  container if Docker is running. With neither, they are skipped
  ([ADR 0006](docs/adr/0006-tests-against-a-real-postgres.md)).
- `scripts/smoke.sh` needs the stack up. It runs as anonymous and as the demo
  user, changes two settings and puts them back, and sends one undecodable
  message to check that it reaches the dead letters.

The gate runs gofmt, `go vet`, golangci-lint, govulncheck and the tests with
the race detector and without the test cache. It checks that generated code is
up to date, builds `magnitude` as WebAssembly for `game`, lints every OpenAPI
contract, checks that the two copies of the Invariants list match, and runs
actionlint. For `magnitude/` it runs `cargo fmt`, `clippy` and `test`. In CI
(`.github/workflows/check.yml`), a skipped test fails the gate.

A plain `go test ./...` needs `scripts/wasm.sh` run once first. Prerequisites
and every command: [getting started](docs/handbook/getting-started.md).

## Documentation

- [Architecture](docs/architecture.md): what is built.
- [Backlog](docs/backlog.md): the work that is not done.
- [Decisions](docs/adr/README.md) and [diagrams](docs/diagrams/README.md).
- [Handbook](docs/handbook/README.md): how to work here, for people and coding agents.
- [`magnitude/`](magnitude/README.md): the Rust big-number crate behind the
  idle game. It never computes a calculator result.

## Go experience

I have used Go in production on two projects:

- **Enversion (2023–2025):** built a Go backend designed for high throughput
  and introduced Redpanda (Kafka-compatible) for event streaming.
- **XploR XR (2022):** sole developer of a custom Go server that drives FFmpeg
  to render a personalised patient video in under a minute.

The rest of my backend work has been mostly TypeScript/Node.js, with some Java.
