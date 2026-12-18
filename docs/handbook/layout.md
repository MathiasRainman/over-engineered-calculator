# Layout

| Path | Contents |
| --- | --- |
| `cmd/gateway/`, `cmd/calculate/`, `cmd/history/`, `cmd/game/`, `cmd/config/`, `cmd/deadletter/` | One binary per service. Each holds the service's configuration, its wiring and its acceptance tests. |
| `api/` | The public contract `openapi.yaml`, its generated server, problem helpers, Swagger UI. |
| `api/calculateapi/`, `api/historyapi/`, `api/gameapi/`, `api/configapi/`, `api/deadletterapi/` | The services' contracts, with generated server and client. |
| `api/events/` | Event types, encoded as JSON. |
| `internal/gateway/` | The public API, forwarded to the services. |
| `internal/web/` | The web page, served by the gateway; templates, vendored htmx, login and sessions in schema `gateway`. `jstest/` tests the page's JavaScript with `node --test`, outside the embedded `static/`. |
| `internal/calculate/` | Evaluation, the outbox and its relay; schema `calculate`. |
| `internal/expr/` | The calculator core. Pure, no I/O. |
| `internal/history/` | The consumer, list, get and clear; schema `history`. |
| `internal/game/` | The idle game: rules, store, consumer; schema `game`. `magwasm/` runs the `magnitude` crate as WebAssembly under wazero; its `.wasm` is built by `scripts/wasm.sh`, not committed. `gamedb/` is generated. |
| `internal/config/` | Runtime settings: the snapshot, changes by a `config-writer`, the outbox and its relay; schema `config`. |
| `internal/deadletter/` | Dead letters: the consumer of the dead-letter subscriptions, list and replay for a `deadletter-operator`, the outbox and its relay, retention; schema `deadletter`. |
| `internal/health/` | `/healthz` and `/readyz`. |
| `internal/platform/` | HTTP server and middleware, Postgres and migrations, Pub/Sub, bearer-token checks (`auth`, with a test issuer in `authtest`), the runtime settings catalogue and client (`settings`, with a fake config service in `settingstest`), logging, telemetry (traces and metrics, with an in-memory recorder in `telemetrytest`), problems, startup config, process start and signals, test databases. |
| `deploy/observability/` | Grafana dashboards (JSON, provisioned into the local stack), Prometheus alert rule files for the cloud, and the collector's log reader for the local stack. |
| `internal/flow/` | The one test that runs several services together: a calculation through the gateway, `calculate`, the relay, `history` and `game`, and its trace. |
| `scripts/` | `check.sh`, `generate.sh`, `smoke.sh`, `setup.sh`, `token.sh`, `wasm.sh`, `pin-images.sh`. POSIX sh, no Makefile. |
| `.githooks/` | `pre-commit`, `commit-msg`, `pre-push`. Plain sh, no hook manager. |
| `tools/` | Go module pinning the developer tools; `speclint` checks the contracts and `obscheck` the dashboards and alert rules. |
| `magnitude/` | Rust big-number crate; no calculator arithmetic. |
| `Dockerfile`, `compose.yaml` | One image per `cmd/` binary; the local system. |
| `keycloak/` | The local realm: clients and settings, no secrets. |
| `docs/` | Architecture, ADRs, diagrams, this handbook. |
