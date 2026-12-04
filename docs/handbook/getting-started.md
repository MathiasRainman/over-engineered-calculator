# Getting started

Needed: Go 1.27; Rust through rustup (`magnitude/rust-toolchain.toml` pins
it, and the gate fails without it); Docker or a Postgres in
`TEST_DATABASE_URL`; `curl` and `jq`. Go tools are pinned in `tools/go.mod`
and run as `go tool -modfile=tools/go.mod <name>`; never `go install` them.

1. Run `scripts/setup.sh` once. It enables the hooks: format and Invariants on
   commit, the message format, the full gate before push.
2. Run `scripts/wasm.sh` (or `scripts/generate.sh`, which runs it) once on a
   fresh clone. `internal/game/magwasm/magnitude.wasm` is built, not committed,
   and `go test ./...` fails without it. `scripts/check.sh` builds it too.
3. Run `scripts/check.sh`. If it is red before you start, fix or report that first.
4. Read [architecture](../architecture.md), then one service end to end:
   `internal/history/` and `cmd/history/`.

```sh
scripts/setup.sh               # once: enable the git hooks
scripts/check.sh               # the gate, same as CI
scripts/generate.sh            # regenerate servers, clients, queries, mocks
docker compose up --build      # the whole system on 127.0.0.1:8080, Keycloak on :8180
OTEL_EXPORTER_OTLP_ENDPOINT=http://lgtm:4318 docker compose --profile observability up --build
                               # the same with traces and metrics, Grafana on :3000
go test ./...                  # all tests
go test -race ./cmd/calculate/ # one package
scripts/smoke.sh               # curl checks against BASE_URL; clears demo's history
scripts/token.sh               # an access token for the demo user (demo / demo)
```

Rust, from `magnitude/`: `cargo fmt --check`,
`cargo clippy --all-targets -- -D warnings`, `cargo test`.

Base images are pinned as `tag@sha256:...`. To refresh one, pull the tag, read
the digest with `docker inspect --format '{{index .RepoDigests 0}}' <tag>`
and update the `Dockerfile` or `compose.yaml`. The Postgres image is also in
`internal/platform/pgtest/pgtest.go`; the gate fails if the two differ.
