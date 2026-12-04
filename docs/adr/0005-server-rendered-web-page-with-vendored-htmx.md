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
