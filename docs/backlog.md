# Backlog

What comes next, in the order it should be done. What is planned in outline
is in [architecture-planned.md](architecture-planned.md); this file turns it,
and what the hosted copy has shown, into work that fits a sprint.

## How the work is cut

- A sprint is two weeks. It starts with planning, where stories are taken
  from the top of this file until the sprint is full, and it ends with a
  review of what runs and a short look back at how the work went.
- A story says who wants something and why, and how to tell that it is done.
  Its size is in points: 1 is an hour or two, 2 half a day, 3 a day, 5 two to
  three days. A story larger than 5 is cut in two before it enters a sprint.
- **Ready** means the story has acceptance criteria, a size, and no open
  decision. A story that waits for a decision is marked **needs a decision**
  and stays out of the sprint until a person has made it.
- **Done** means what [making a change](handbook/making-a-change.md) asks:
  the gate is green, tests, docs and diagrams changed with the code, an ADR
  for any decision, merged through a pull request. For a story that changes
  the hosted copy, done also means it was seen working there.
- No speed has been measured yet. The two sprints below are filled by guess,
  with about 15 points each; the first review corrects that number.
- The order below is a proposal. Planning may change it; a story moves, it is
  not rewritten.

## What the first week of the hosted copy showed

The hosted copy ran from 2026-12-05 to 2026-12-10 without anyone tending it.
The figures are from Cloud Logging, read on 2026-12-10.

| Seen | What happened | Story |
| --- | --- | --- |
| The page, the login and a calculation answered on 2026-12-10. Among the newest 5,000 gateway requests (2026-12-08 to 2026-12-10, probes left out) none ended in a 5xx. | Nothing to fix. | |
| History recorded and game credited every calculation event; no message ended as `rejected` or `failed`. | Nothing to fix. The traffic was small: one busy day of about 4,800 requests, nearly all of them the game. | |
| On 2026-12-07 the database was away for 17 seconds. | The relays failed and retried, readiness went red, and everything recovered alone. This is the designed behaviour. | |
| On 2026-12-05 and 2026-12-09 every service that checks tokens exited at start, 26 times in all, with "discover the issuer: 503". | The pods started while the login service could not yet be reached. A service asks for the issuer once and exits when that fails; Kubernetes restarted them until it worked. | B-1 |
| The collector dropped 25 batches of metrics. | 17 times Google answered "internal error, retry", and the collector does not retry. 8 times it sent the same series twice in one request; the cause is not known. | B-2 |
| All 273 log lines of the collector are stored as errors, the informational ones too. | It writes plain text to standard error. | B-3 |
| The gateway writes an access line for every probe, about one every second or two. | Probes are measured and not traced, and they are still logged. They are most of the log volume. | B-4 |
| Every pod reports the version `demo`. | The images are pushed under one tag, so a log line or a metric cannot say which build it came from. | B-9 |

Not looked at: what the hosted copy costs a day, and why all pods restarted
on 2026-12-09.

## Sprint 1 (proposed): steady in the cloud, honest in the docs

Goal: the hosted copy starts cleanly in any order and its telemetry can be
trusted, and the documents show the system as it is.

### B-1 Start survives a login service that is late (2 points)

As an operator, I want a service to wait for the issuer at start, so that a
restart of the whole cluster does not end in a crash loop.

- A service retries the issuer discovery (30 seconds at first, two minutes since B-14), as the settings
  client does for its first snapshot, and exits only after that.
- Each failed attempt is not logged; the exit is logged once, with the last
  error.
- An acceptance test starts a service before its issuer and sees it become
  ready.

### B-2 The collector loses no metrics it could have sent (3 points)

As a developer reading a dashboard, I want every metric batch to arrive, so
that a gap in a graph means the service was silent.

- First find why one request held a series twice, and write the cause into
  [observability](handbook/observability.md).
- The exporter retries an answer that says "retry", with a queue that has a
  limit. Not possible with this exporter, which has no retry setting; the
  duplicates are fixed, the retry moves to "Later".
- On the hosted copy, a day passes without "Dropping data" in the
  collector's log.

### B-3 The collector's log lines carry their real level (1 point)

As an operator, I want an error filter to show errors only.

- The collector logs JSON, and Cloud Logging stores an informational line as
  informational.

### B-4 Probes stay out of the access log (1 point)

As an operator, I want the log to hold requests somebody made, so that
reading it and paying for it are both cheaper.

- `GET /healthz` and `GET /readyz` write no access line when they answer
  200; a failing probe is still logged.
- Their metrics stay.

### B-5 Diagrams for login, settings and the calculation as built (3 points)

As a new developer, I want a diagram for each flow that crosses services, so
that I can follow one without reading the code first.

- New: the login and token flow, and the settings flow from a change to
  every replica.
- `calculate-request.md` shows the token check, the steps, and the
  dead-letter path as built, not as planned.
- The overview has the arrows to `config` and to the login service.
- `architecture.md` has one section on what makes the system fit for
  confidential data, linking to the ADRs that decide it.

### B-6 Less code for the same behaviour (5 points)

As a reviewer, I want no mechanism in the code that the standard library or
a library already in use provides, so that there is less to read and defend.

- Comments that repeat the code are cut.
- A hand-built mechanism is replaced only where the replacement behaves the
  same, shown by the tests that already exist.
- The pull request gives the lines of code before and after.

### B-7 The web page counts its services correctly (1 point)

- The home page, the footer and the page description say six services, and
  the sentence about one sum crossing "three services" is checked against
  the request diagram.

### B-8 ADR 0011 says what was decided (done)

The dead-letter service is built and merged. Its ADR was accepted on
2026-12-10.

## Sprint 2 (proposed): changes reach the cloud without hands

Goal: a merge to `main` can become the hosted copy, and the event path is
shown to hold when parts of it die.

### B-9 Deploy from CI, by digest (5 points, written, not yet run)

As a developer, I want a merged change deployed by the pipeline, so that the
hosted copy always matches a commit.

- GitHub Actions signs in with Workload Identity Federation; no key file
  exists.
- Images are deployed by digest, and `service.version` is the commit.
- The step that changes the cluster waits for a person's approval.
- Written: `.github/workflows/deploy.yml`. It can only run from `main`, so
  its first run is the test; the story is done when that run has rolled out.

### B-10 Tests for a relay killed mid-batch and a slow consumer (3 points)

As a developer, I want the at-least-once promise tested where it is most
likely to break.

- A relay killed between publish and delete sends the event again, and
  history holds it once.
- A consumer slower than the ack deadline gets the message again and stores
  it once.

### B-11 Old event ids are pruned (2 points)

As an operator, I want `history.processed_events` and
`game.processed_events` to stop growing.

- Rows older than a period stated in the ADR are deleted on a timer.
- The period is longer than the longest redelivery Pub/Sub can make, and a
  test shows a redelivery inside it is still recognised.

### B-12 An alert when a service restarts in a loop (2 points, rule written)

As an operator, I want to be told about the crash loop of B-1 the next time
something like it happens.

- An alert rule file for restarts per pod, checked by the gate like the
  others.
- Written: `deploy/observability/alerts/restarts.yaml`. Like the other
  rules it is not evaluated anywhere until OpenTofu applies them.

### B-13 The game page shows the rate that applies (3 points, needs a decision)

As a player, I want the rate on the page to be the rate my balance grows at.

- Needs deciding first: whether a press the server refuses counts as
  presence, and whether the logged-out game follows the presence rule.
- The game contract gains the current rate; the page prints it.

## Later, not ordered

- Metric batches that Google answers with "Internal error" are retried: the
  Managed Prometheus exporter cannot, so this means sending OTLP to Google
  with the collector's own retry and queue, and an addition to ADR 0012.
- A first feature switch, together with the feature it switches
  ([ADR 0010](adr/0010-a-config-service-and-one-way-for-settings-to-reach-services.md)).
- A target per route for latency and errors (left open in
  [ADR 0012](adr/0012-opentelemetry-in-every-service-with-dashboards-from-the-repo.md)),
  tail sampling, and the alert rules applied by OpenTofu.
- Metrics and alerts for dead letters; dead letters on the web page; bulk
  replay.
- An ADR on what the split into services costs, with the measured delay.
- The event contract in protobuf, with a breaking-change check.
- `magnitude`: the known small behaviours, then `magnituded` as a gRPC
  server for display.
- A test harness for the page's JavaScript, starting with presses that must
  survive closing the page.
- The cost of the hosted copy per day, measured, and the hosted copy removed
  after the review.
- Implicit multiplication in expressions (`2pi`).
