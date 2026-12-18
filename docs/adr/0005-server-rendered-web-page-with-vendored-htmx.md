# 0005. Server-rendered web page with vendored htmx in the gateway

Status: Accepted. Date: 2026-12-02.

## Context

The calculator should work from a browser. The repository has no Node
tooling, and a page is open to requests other sites make for it.

## Decision

- `internal/web` renders the calculator and game pages and their fragments
  with `html/template`. The gateway serves them and calls the services as the
  API does.
- htmx 2 and Pico CSS 2 are vendored unchanged and embedded. No npm, no build
  step, no CDN. The page's own JavaScript is small, plain and optional for
  the calculator.
- The idle game runs in the browser with its state in `localStorage` when
  logged out; logged in, the `game` service keeps it (ADR 0008).
- A same-origin Content-Security-Policy on every response;
  `http.CrossOriginProtection` refuses a cross-site POST with 403.

## Alternatives

- A single-page app: npm, a build step, far more code.
- htmx from a CDN: a third party on every page load.
- A CSRF token: more state; browser headers cover current browsers.

## Consequences

- Only the Go toolchain is needed; the page needs JavaScript.
- Updating htmx or Pico means replacing the file and its note, sha256 included.
- Logged-out game progress lives in one browser and is lost with its storage.
- Login keeps a session in the gateway (ADR 0007); the cross-site guard and
  the CSP stay as they are, so logout leaves for the issuer through `HX-Redirect`.

## Addition (2026-12-16): the page's JavaScript is tested with Node

Status: Accepted, 2026-12-18.

- **Why.** The page's own scripts had no tests. Presses in the logged-in game
  are batched and sent with a keepalive request when the page is closed or
  hidden; nothing showed that they arrive.
- **What changes.** `internal/web/jstest/` holds tests run by Node's built-in
  runner (`node --test`, `node:assert`). Each loads a script from `static/`
  unchanged into a `node:vm` context with a small hand-written stand-in for
  the browser. No `package.json`, no packages, no jsdom, no bundler.
- **Not changed.** Node is a test tool only: nothing of it is built, served
  or put in an image, and the page still loads no library beyond htmx and
  Pico. The tests sit outside the embedded `static/` directory.
- **Consequences.** "Only the Go toolchain is needed" above no longer holds
  for the gate: it needs Node, and CI pins Node 26 with `actions/setup-node`.
  The stand-in fakes only what the tested scripts use, so it can miss a
  browser behaviour; it is not a browser.
