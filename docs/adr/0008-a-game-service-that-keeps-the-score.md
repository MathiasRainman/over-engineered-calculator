# 0008. A `game` service that keeps the score

Status: Accepted. Date: 2026-12-03.

## Context

The idle game keeps its state in the browser, where a player can edit it.
Logged-in players should keep their game across browsers and share a
leaderboard. Real calculations should matter to the game, and the game needs
amounts far past what a `float64` holds. The invariants allow `magnitude` for
game amounts and forbid `float64` there.

## Decision

- A fourth service, `game`, with schema `game` and contract
  `api/gameapi/openapi.yaml`. The gateway exposes it as `/v1/game/...` to the
  API and `/web/game/...` to the page. Every route needs login (ADR 0007).
- The server decides the score. A player's state is what they own, their
  balance, the last-settled time and the last-active time. Every request
  settles first: it pays the production since the last settle, at the rate
  the presence rule below gives. A purchase settles, checks the price and buys in one transaction.
- Presses of `=` arrive in counted batches; 20 a second are accepted, with an
  allowance saved up for at most 10 s, so one batch after a pause can take 200.
- An operator's price is its first price times 1.15 to the power of the number
  owned, computed in `magnitude` and not rounded; upgrades have fixed prices.
  The browser game does the same and shows a price to three places below 1000,
  as `magnitude` does, so a price is never shown rounded below what it costs.
- Calculations are quests. `game` consumes `CalculationPerformed` on its own
  subscription, `game-calculations`, idempotent on the event id and assuming no
  ordering. Achievements are derived from that stream and earned only by real
  calculations; each is recorded once per player, so a repeated or late event
  changes nothing. "Show your work" is earned by a calculation whose event
  carries 10 or more steps; a calculation with more than 32 steps carries
  none (ADR 0001), so it does not count (`internal/game/achievements.go`). A bonus is credited to the event's `user_id` by the current
  game's formula.
- Prestige is called "refactor". A player may reset their progress for a
  permanent multiplier on production. The reset and the new multiplier are
  one transaction.
- The leaderboard ranks digits produced and shows the Keycloak username, kept
  from the token's `preferred_username`; never the e-mail.
- Every game amount (balance, prices, rates, bonus, multiplier) is a
  `magnitude` value, never a `float64`. In the database it is two columns,
  `mantissa double precision` and `exponent integer`; in the contract it is an
  object `{"mantissa": 1.5, "exponent": 3}`, with display text made by
  `magnitude` in its suffix style. The page never does arithmetic on amounts.
- Without login the page's game runs in the browser and is saved only there
  (`localStorage`); nothing is uploaded at login.
- Presence is a press, a purchase or a refactor that goes through; each sets
  the player's last-active time (`active_at`). The full-rate window and the
  8-hour cap run from it, not from the last settle: production is full rate
  until 60 s after it, half rate after that, and nothing from 8 hours after
  it. Reads and calculation events settle production but do not move it, so
  an open tab that polls, or a script that reads, goes to half rate after a
  minute and stops at 8 hours like a closed one. Settling pays whole
  milliseconds counted by the microsecond, so settling often or rarely pays
  the same. The state carries `rate_now` and `presence` (`active`, `idle`,
  `away`), worked out by the same times settling pays by, so the page shows
  the rate that applies now and says when it is halved or stopped.
- Calculation bonuses have an allowance per player, built like the one for
  presses: one paid bonus every 5 s, saved up to 12 (`bonus_at`). A person
  calculating by hand stays inside it; a script earns at most 12 bonuses a
  minute. A calculation beyond it pays nothing but still counts toward the
  calculation total and achievements. The allowance runs on the consumer's
  clock when the event arrives, not the event's time, so order does not
  matter, and a redelivered event is still recognised by its id.

## How the game service reaches magnitude

`magnitude` is a Rust crate and `game` is Go. Settling and buying need its
arithmetic and its display.

The crate is compiled to WebAssembly and run
in the `game` process with `wazero`. No network and no cgo, so `game` stays
a pure-Go static build like the other services. The cost is a second build
target for the crate in the gate and the image build, and a call overhead
through the guest's memory.

Not chosen:

- The gRPC `magnituded` service (backlog B-25): every settle becomes a network
  call, and `game` fails when `magnituded` is down.
- cgo against a static library: fastest, but it needs a C toolchain in every
  build and image, and it drops Go's easy cross-compiling.
- Port the arithmetic to Go, checked against the crate's test vectors: a
  second implementation to keep equal to the first.

## Alternatives

- Browser state uploaded to the server: anyone posts any score; the leaderboard means nothing.
- The game inside `history`: one consumer fewer, but one service with two unrelated sets of rules.
- A request per press: honest but chatty; capped batches are as fair.
- `float64` amounts: simple, but they stop at about 1e308 and break the invariant.

## Consequences

- Each event goes to two subscriptions; `history` and `game` ack on their own.
- A bonus or achievement lands a moment after the answer, like history; the page shows it on its next read.
- The rules move from the page's JavaScript to Go, with tests; the page only shows and sends.
- `magnitude` keeps about 15 significant digits, so amounts are not exact; fine for a counter, wrong for money.
- Amount columns cannot be summed or ordered in SQL as one number. Game
  amounts are never negative, so the leaderboard orders non-zero first, then
  exponent, then mantissa; that order is wrong for negative amounts.
