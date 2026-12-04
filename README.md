# over-engineered-calculator

A calculator with history, written in Go as six services: `gateway`,
`calculate`, `history`, `config`, which holds the runtime settings,
`game`, which keeps the idle game's score, and `deadletter`, which keeps the
messages no consumer could handle. It is built larger than the problem needs, to show
clear service boundaries, contracts, events, tests and decision records.

## Run

From the repository root:

```sh
docker compose up --build
```

Then open <http://127.0.0.1:8080/> for the web page (its idle game is at
`/game`; logged in, the `game` service keeps it and real calculations pay
into it), or
<http://127.0.0.1:8080/docs/> for the API in Swagger UI. Both work offline.
Calculating needs no login; the history does. Log in on the page as `demo` /
`demo`, or sign up (sign-ups are kept across restarts). `demo` also has the
realm role `config-writer`, so it sees the runtime settings page at
`/settings` (the calculator's limits, the game's decimal places and its
timings, the log level); a user who signs up does not. Keycloak, which handles login, runs on <http://localhost:8180/>. The ports
are published on 127.0.0.1 only, so other machines cannot reach them. The
passwords in `compose.yaml` are written in the open and are for this local demo
only.

## The brief

| Must-have | Where |
| --- | --- |
| A calculator with history | `POST /v1/calculations` evaluates; `GET` and `DELETE /v1/calculations` read and clear the history. |
| Clear separation of logic | Six services with their own contracts and schemas; the arithmetic is a pure package, `internal/expr`. See [architecture](docs/architecture.md). |
| All logic covered by unit tests | [Tests](#tests). |
| A REST interface that runs with one command | `docker compose up --build`. |
| The API documented and easy to test | `api/openapi.yaml`, Swagger UI at `/docs/`, the [example](#api-example) below, `scripts/smoke.sh`. |
| Public source with a README | This file. |
| A note on Go experience | [Go experience](#go-experience). |

Optional parts:

| Part | Status |
| --- | --- |
| Microservices joined by Pub/Sub | built |
| A web page (server-rendered, htmx) | built |
| CI running the full gate | built |
| Login (Keycloak) | built |
| Runtime settings (`config` service) | built |
| Idle game kept on the server (`game` service, [ADR 0008](docs/adr/0008-a-game-service-that-keeps-the-score.md)) | built |
| Dead letters stored, listed and replayed (`deadletter` service, [ADR 0011](docs/adr/0011-a-dead-letter-service-for-messages-that-cannot-be-consumed.md)) | built; metrics, alerts and a page planned |
| Cloud deploy and telemetry | planned |

History is eventually consistent: a calculation answers at once and appears in
the history a moment later. [Why, and what that means](docs/architecture.md#eventual-consistency).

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

Every route, status and field is in `api/openapi.yaml`.

A Postman collection with every route is in [`postman/`](postman/).

## Tests

```sh
go test ./...        # all tests
scripts/check.sh     # the gate; CI runs the same script
```

- Unit tests cover the calculator core (table, property, fuzz, and reference
  tests against GNU `bc`), every service's logic and handlers with generated
  mocks, and the platform packages.
- Stores, migrations, the outbox relay, the consumer and each service's
  acceptance tests run against a real Postgres: the one in `TEST_DATABASE_URL`, or a
  container if Docker is running. With neither, they are skipped
  ([ADR 0006](docs/adr/0006-tests-against-a-real-postgres.md)).
- `scripts/smoke.sh` checks a running system from outside with curl, as
  anonymous and as the demo user.

The gate runs gofmt, `go vet`, golangci-lint, govulncheck and the tests with
the race detector and without the test cache. It checks that generated code is
up to date, builds `magnitude` as WebAssembly for `game`, lints every OpenAPI
contract, checks that the two copies of the Invariants list match, and runs
actionlint. For `magnitude/` it runs `cargo fmt`, `clippy` and `test`. In CI, a
skipped test fails the gate.

CI (`.github/workflows/check.yml`) keeps three things between runs: the Go
modules and build output, which include the linters built from `tools/`;
golangci-lint's results; and the Rust crates with their build output. It pulls the two test images in the background while the
linters run. The caches only save time: a run with empty caches does the same
checks.

Prerequisites and every command: [getting started](docs/handbook/getting-started.md).

## `magnitude/`

A Rust crate with a big-number type for the idle game's amounts and for
displaying very large results. It never computes a calculator result. The
`game` service runs it as WebAssembly: `scripts/wasm.sh` builds it into
`internal/game/magwasm/` (not tracked by git), and the image builds its own. See
[magnitude/README.md](magnitude/README.md).

## Documentation

- [Architecture](docs/architecture.md): what is built.
- [Planned](docs/architecture-planned.md): what is not built yet.
- [Decisions](docs/adr/README.md) and [diagrams](docs/diagrams/README.md).
- [Handbook](docs/handbook/README.md): how to work here, for people and coding agents.

## Go experience

I have used Go in production on two projects:

- **Enversion (2023–2025):** built a Go backend designed for high throughput
  and introduced Redpanda (Kafka-compatible) for event streaming.
- **XploR XR (2022):** sole developer of a custom Go server that drives FFmpeg
  to render a personalised patient video in under a minute.

The rest of my backend work has been mostly TypeScript/Node.js, with some Java.
