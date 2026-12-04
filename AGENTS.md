# Agent guide

A calculator with history in Go, built as six services (`gateway`,
`calculate`, `history`, `config` for runtime settings, `game` for the idle
game, and `deadletter` for messages no consumer could handle) joined by HTTP
contracts and Pub/Sub. Start with the
[README](README.md) and [architecture](docs/architecture.md).

The rules are in [`docs/handbook/`](docs/handbook/README.md), one set for
people and agents. Read [rules](docs/handbook/rules.md) and
[making a change](docs/handbook/making-a-change.md) before changing anything.

The Invariants below are a copy of those in `docs/handbook/rules.md`;
`scripts/check.sh` fails if the two differ.

## Invariants

- `scripts/check.sh` passes before a change is done.
- Each service is `internal/<service>/` plus a `cmd/<service>/` that only
  reads the configuration and wires the parts together. The gateway also owns `internal/web`; `calculate` alone uses
  `internal/expr`.
- Services never import each other's packages; they talk over their contracts
  in `api/`.
- Interfaces are defined by the package that consumes them.
- A service owns one Postgres schema and never touches another's.
- An event leaves a service only through its outbox. A consumer skips an event
  id it has already processed and does not assume events arrive in order.
- Services never create Pub/Sub topics or subscriptions. They fail at startup
  if one is missing. The one exception is the config client: it creates its
  own subscription on `config-changed` for each replica, with an expiry, and
  still fails at start if the topic is missing. Local and cloud differ only in
  configuration. `PUBSUB_EMULATOR_HOST` selects the emulator.
  `OIDC_DISCOVERY_URL` is the address services use to reach the login server
  when it differs from the issuer's public address.
- No `float64` in calculator arithmetic. `magnitude` is for game amounts and
  display only.
- Generated code is never edited by hand; change the source and run
  `scripts/generate.sh`.
- Every architecture decision gets an ADR in the same change as the code.
- Logging: `log/slog`, JSON on stdout, fixed field names. An error is logged
  once, where it is handled; a 4xx is not an error. Never log bodies, tokens,
  passwords or e-mail addresses.
- Bootstrap values and secrets come from the environment; runtime settings
  come from the `config` service. Both are validated once at start, and a wrong
  value stops the start. A wrong runtime value that arrives later is rejected
  and the last good one is kept. No code branches on the environment name.
- Commit messages follow "Commit messages" in `docs/handbook/rules.md`; the
  `commit-msg` hook checks them.

## Gate

```sh
scripts/check.sh
```

Unsure, blocked, or about to guess at a decision: stop and say so. Never
commit unless asked.
