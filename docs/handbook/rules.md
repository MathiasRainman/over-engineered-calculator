# Rules

These apply to every change, whoever or whatever makes it.

## Ownership

- Whoever opens a pull request owns every line in it and can defend it,
  whether they typed it or a tool produced it.
- Tool-assisted work goes through the same gate and review as any other.
- Keep a change small enough to review in one sitting.
- Unsure, blocked, or about to guess: stop and say so. Never weaken a test,
  skip a check or invent a decision to get to green.
- Agents propose ADRs with status Proposed; a person accepts them.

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

## Code style

- No identifier is a single letter. Tests name `*testing.T` `test`,
  `*testing.B` `bench` and `*testing.F` `fuzz`; handlers name `http.ResponseWriter`
  `res` and `*http.Request` `req`.
- Text changes (docs, comments) and code changes go in separate commits.

## Commit messages

`type(scope): summary`, at most 72 characters, for example
`feat(history): add list endpoint`.

- `type`: `feat`, `fix`, `docs`, `test`, `refactor`, `perf`, `build`, `ci`,
  `chore` or `revert`. A `!` after the scope marks a breaking change.
- `scope`: lowercase letters, digits and hyphens; the service or area.
- `summary`: imperative, starts lowercase or with a digit, no full stop.

Subjects git writes itself (`Merge`, `Revert`, `fixup!`, `squash!`) pass.

## Do not

- Add a dependency without one line in the change saying why.
- Put secrets or personal data in logs or in the repository.
- Bypass the hooks or the gate (`--no-verify`). Fix a wrong hook in its own change.
- Commit unless asked.
