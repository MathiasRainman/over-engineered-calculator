# Backlog

The one list of work that is not done. Each item has an id; the document that
describes the system as it is today is [architecture](architecture.md).

An item is **ready** when it has acceptance criteria and no open decision.
An item that waits for a decision is marked **needs a decision**. Done means
what [making a change](handbook/making-a-change.md) asks: the gate is green,
tests, docs and diagrams change with the code, an ADR records any decision,
and the change merges through a pull request. A change to the hosted copy is
also seen working there.

## Open

### Reliability and tests

- **B-6 Less code for the same behaviour.** No mechanism in the code that the
  standard library or a library already in use provides. Comments that repeat
  the code are cut; a hand-built mechanism is replaced only where the existing
  tests show the same behaviour. The pull request gives the lines before and
  after.

### Observability and cloud

- **B-12 Alert rules applied by OpenTofu.** Written, applied by the owner
  with `tofu apply`: `deploy/tofu/alerts.tf` makes one Cloud Monitoring alert
  policy per rule, read from the rule files, which stay the single source
  (ADR 0012, addition of 2026-12-11). Done once the owner, in `deploy/tofu`,
  has run `tofu init -backend-config="bucket=oec-mathias-test-tofu-state"`,
  `tofu plan -out=plan` (with `TF_VAR_alert_email` set to be notified) and
  `tofu apply plan`, and the five policies show in Monitoring, Alerting.
- **B-15 Tail sampling in the cloud collector.** Written: errors and traces
  over 1 s are kept, 10 % of the rest (ADR 0012, addition of 2026-12-11),
  checked with the collector's `validate`. It takes effect at the next
  deploy; done when the hosted copy shows an error trace in Cloud Trace.
- **B-16 The measured cost, and the hosted copy removed after the review.**
  Read the bill after a week and state the figure in `deploy/tofu/README.md`;
  `tofu destroy` when the review is over.
- **B-21 Metric batches that Google answers with "Internal error" are
  retried.** The Managed Prometheus exporter cannot; this means sending OTLP
  to Google with the collector's own retry and queue, and an addition to
  [ADR 0012](adr/0012-opentelemetry-in-every-service-with-dashboards-from-the-repo.md).
- **B-22 A target per route for latency and errors.** Proposed in
  [ADR 0012](adr/0012-opentelemetry-in-every-service-with-dashboards-from-the-repo.md#addition-proposed-2026-12-16-a-target-per-route-group)
  (addition of 2026-12-16): six route groups measured at the gateway over 28
  days, with burn-rate alerts in
  `deploy/observability/alerts/route-targets.yaml`. The owner accepts the
  groups and numbers, or changes them. **Needs a decision.**
- **B-27 Old images and revisions are pruned.** Written, applied by the owner
  with `tofu apply` (the same plan and apply as B-12): cleanup policies in
  `deploy/tofu/registry.tf` delete images older than 30 days and keep the
  last ten builds and the `demo` tag. Done once applied and, a day later,
  `gcloud artifacts docker images list` shows no image older than that
  besides those. Revisions need nothing: a Deployment keeps ten old
  ReplicaSets, the Kubernetes default.

### Features

- **B-18 Dead letters on the web page, and bulk replay.** The gateway routes
  list and replay for a user with `deadletter-operator`; a replay of many at
  once, for the list a long outage fills. Today both are REST on `deadletter`
  only and replay is one message at a time. Needs an ADR addition.
- **B-19 Implicit multiplication in expressions** (`2pi`, `2(3)`). A parser
  change with an addition to ADR 0001; today both are errors.
- **B-20 A first feature switch, with the feature it switches.** The boolean
  setting kind and `Snapshot.Bool` arrive in the same change; see the
  proposal in [ADR 0010](adr/0010-a-config-service-and-one-way-for-settings-to-reach-services.md#addition-proposed-2026-12-03-feature-switches).
  **Needs a decision**: which feature.
- **B-28 Removing everything about one user on request.** Today clearing the
  history removes the entries; the player's game and the dead letters stay
  until retention removes them.

### Design records and larger ideas

- **B-23 What the split into services costs.** An ADR with the measured delay,
  and a `silly` topology (best guess: one service per operator) to measure it.
- **B-24 The event contract in protobuf,** with a breaking-change check.
- **B-25 `magnitude`: the known small behaviours,** listed in
  [magnitude/README.md](../magnitude/README.md#known-limits), then `magnituded`
  as a gRPC server for display, which `calculate` may ask to format a very
  large result. `game` does not use it ([ADR 0008](adr/0008-a-game-service-that-keeps-the-score.md)).

## Done

- B-1 A service waits two minutes for the issuer at start (ADR 0007).
- B-2 The collector sends each series once per request (`interval` processor).
- B-3 The collector logs JSON with its real level.
- B-4 Probes that answer 200 write no access line.
- B-5 Diagrams for login, settings and the calculation; the confidential-data
  section of the architecture.
- B-7 The web page says six services.
- B-8 ADR 0011 says what was decided.
- B-9 Deploy from CI by digest, behind the approval of the `production`
  environment (ADR 0009). It has run from `main`.
- B-10 Tests for a relay killed between publish and delete and for a slow
  consumer (`cmd/calculate`, `cmd/history`); a row that cannot publish backs
  off and the rest go on (ADR 0003).
- B-11 Event ids are pruned 120 days after their last delivery (ADR 0003).
- B-13 The game state carries `rate_now` and `presence`, and the page shows
  the rate that applies.
- B-17 Metrics and alerts for dead letters: received by source subscription
  and type, the number `dead` and the age of the oldest; two alert rules
  (ADR 0011). The rules take effect in the cloud with B-12.
- B-26 A test harness for the page's JavaScript under `node --test`
  (`internal/web/jstest`); presses survive closing or hiding the page
  (ADR 0005).
- B-29 The gateway acceptance test serves the listener it opened.
