# 0007. Login with Keycloak, the token checked by every service

Status: Accepted. Date: 2026-12-03.

## Context

History and the game need an owner; calculating should stay open to anyone.
The services should be fit for confidential data, so none may trust another to
have checked the caller. ADR 0005 left the web session to this record.

## Decision

- Keycloak, realm `calculator`, does sign-up (open), login and password reset.
  Open without login: `POST /v1/calculations`, the pages, the docs, health.
  History, clearing it and the game need login. The page's "members only"
  locks are a joke and enforce nothing.
- The API takes a bearer token. The gateway, `calculate`, `history`, `game` and `config`
  each verify it with `coreos/go-oidc`: signature from the JWKS, issuer,
  audience `calculator-api`, expiry. The gateway forwards it unchanged. A bad
  token is a 401 problem on every route; a missing one only where login is needed.
- The user id is the token's `sub`. History rows and `CalculationPerformed`
  carry `user_id`, which leads the index. Clearing clears your
  own; another user's entry is a 404. An anonymous calculation answers 201
  without `Location` and writes no event. The migration drops existing entries.
- The page uses the authorization-code flow with PKCE through `x/oauth2`; the
  gateway is the confidential client `calculator-web`. State, nonce and
  verifier are kept server-side against a short-lived cookie.
- Sessions are rows in schema `gateway`. The cookie holds only a random id
  (HttpOnly, SameSite=Lax, Secure when `PUBLIC_URL` is https); the row holds
  its hash and the tokens, encrypted with AES-GCM under `SESSION_KEY`. The
  gateway refreshes near expiry under a row lock; the row ends with the refresh
  token (30 min idle, 10 h at most). A refused refresh deletes the row and the
  request goes on anonymous; Keycloak unreachable is a 503. Logout is a POST:
  delete the row, then Keycloak's end-session.
- Compose runs a pinned Keycloak in dev mode, importing `keycloak/realm.json`
  with no secrets in it. Its data is in Postgres schema `keycloak`, so sign-ups
  survive a restart; a one-shot `keycloak-setup` sets the client secret and
  the demo user. `scripts/token.sh` prints a demo token via public client `calculator-cli`.
- A service fails at startup when the issuer cannot be reached.

## Alternatives

- Check only in the gateway, pass a trusted user header: anyone inside the network can be anyone.
- Sessions in an encrypted cookie: no table, but no real logout, and the tokens near the 4 KB cookie limit.
- A simpler provider or our own accounts: we would write password storage, reset mail and sign-up.
- Hand-written JWT checks: easy to get subtly wrong; go-oidc handles discovery and key rotation.

## Consequences

- Every service gets `OIDC_ISSUER_URL` and `OIDC_AUDIENCE`. Locally the browser
  and the containers reach Keycloak by different hosts, so discovery and keys
  come from `OIDC_DISCOVERY_URL`.
- The gateway now keeps data and needs Postgres.
- The cross-site guard stays as in ADR 0005; logout is a POST under it. The
  API ignores the cookie, so it needs no guard.
- `history` trusts the `user_id` in an event: only `calculate` may publish to the topic.
- Keycloak is slow to start; compose waits for its health check.
- Logging out of Keycloak elsewhere ends our session at the next refresh. One realm role, `config-writer` (ADR 0010).

## Addition (accepted, 2026-12-10): a service waits for the issuer at start

- **Why.** In the hosted copy every pod started at the same time as Keycloak,
  twice. Discovery got a 503, each service exited at once, and Kubernetes
  restarted them 26 times before the issuer answered.
- **What changes.** A service retries discovery for 30 seconds, one second
  apart, each attempt bounded to five seconds: the timings of the settings
  client (ADR 0010). It exits only after that, and the error names the wait
  and the last answer. This replaces "fails at startup when the issuer cannot
  be reached" above.
- **Logging.** A failed attempt is not logged; the exit is logged once, where
  the process handles it.
- **Not changed.** A wrong issuer URL still stops the start, 30 seconds later.
  After the start, the keys are fetched on demand as before.

## Addition (accepted, 2026-12-10): the wait is two minutes

- **Why.** On 2026-12-10 a node was removed with Keycloak and one replica of
  every service on it. Keycloak needed about 90 seconds to start; each service
  gave up after 30, twice, and calculating answered 503 for about 100 seconds.
- **What changes.** The wait is two minutes: longer than Keycloak's start,
  shorter than the three minutes the startup probe allows. A wrong issuer URL
  stops the start two minutes later.
- **Found by evicting a node's pods.** Each `cmd` wrapped the wait in its own
  60 seconds for start-up connections, so three services gave up before
  Keycloak was back. The issuer wait now stands alone; the 60 seconds bound
  the database only.

## Addition (accepted, 2026-12-11): expired rows are swept, and a refresh outlives its request

- **Why.** Expired logins and sessions were deleted when someone logged in,
  so rows from logins never finished stayed until the next one. A refresh
  cut short by a cancelled request could lose the new refresh token that the
  issuer had already issued.
- **What changes.** The gateway deletes expired logins and sessions at start
  and then every minute (`Sessions.Sweep`). A refresh runs under its own
  10-second timeout, detached from the request, and still under the row lock.
- **Not changed.** Lifetimes, the encrypted tokens and what a refused refresh
  does.
