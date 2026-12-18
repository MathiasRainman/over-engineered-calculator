# 0012. OpenTelemetry in every service, dashboards from the repo

Status: Accepted. Date: 2026-12-04.

## Context

Today a calculation can be followed only by reading logs: `request_id` joins
the gateway and the services over HTTP, and the event id joins the consumer
lines. Nothing joins the HTTP request to the outbox row, the message and the
two consumers. There are no metrics: nobody can see outbox lag, redeliveries
or the settings version a replica holds. ADR 0009 leaves traces and metrics
open and says logs already have the shape Cloud Logging reads.

## Decision

- **Traces.** Every service uses the OpenTelemetry Go SDK and exports over
  OTLP. HTTP servers and clients are instrumented, so one trace runs from the
  gateway through `calculate`, `history` and `game`. `calculate` adds a
  `traceparent` column to its outbox (and `config` to its own), filled in the
  transaction that writes the row. The relay publishes it as the message
  attribute `traceparent` next to `event_id` and `type`, and the consumers
  start their span from it. The relay and the consumers start new spans linked
  to the one in the message, so a slow consumer does not lengthen the request
  trace. A calculation can then be followed from the page to the history row
  and the game credit. A message without the attribute starts its own trace.
- **Metrics.** Few, with fixed label sets:
  - request rate, errors and duration per service and route pattern (not the
    path);
  - `outbox_oldest_age_seconds` and `outbox_rows`, read at each relay poll in
    `calculate` and `config`;
  - `consumer_messages_total` by service, subscription and `outcome`
    (`recorded` or `credited`, `duplicate`, `rejected`, `failed`), and the
    delivery attempt of each message once ADR 0011 sets a policy, so
    redeliveries show;
  - `settings_version` per replica, so a replica that stopped following
    `config` stands out; the replica is the resource attribute
    `service.instance.id`, not a label;
  - `game_wasm_call_duration_seconds` by operation (`add`, `mul`, `format`,
    and so on).
- **Logs stay `log/slog` JSON on stdout.** The logging package adds the trace
  and span ids to every line whose context has a span, under the fixed names
  Cloud Logging reads for trace correlation: `logging.googleapis.com/trace`,
  `logging.googleapis.com/spanId` and `logging.googleapis.com/trace_sampled`.
  `request_id` stays. Bodies, tokens and e-mail addresses stay out, in spans
  and attributes too: spans carry the route, status, event id and outcome, not
  the expression, the result or the user id.
- **Locally.** `compose.yaml` gets one container, the Grafana LGTM image
  (`grafana/otel-lgtm`, pinned by digest): an OpenTelemetry collector with
  Tempo, Prometheus, Loki and Grafana in one process, one port for OTLP and
  one for Grafana on loopback. It is the cheapest backend that shows traces,
  metrics and logs together, with no setup beyond mounting the repo's files.
  Services get `OTEL_EXPORTER_OTLP_ENDPOINT`; unset, telemetry is off and
  nothing else changes. Logs reach Loki by the collector reading the
  containers, not by a second logging path in the code.
- **In the cloud.** Services export OTLP to a collector in the cluster that
  sends traces to Cloud Trace and metrics to Cloud Monitoring (managed
  Prometheus), with Workload Identity as in ADR 0009; logs keep going to
  Cloud Logging from stdout. Local and cloud differ only in
  `OTEL_EXPORTER_OTLP_ENDPOINT` and the collector's configuration.
- **As files.** `deploy/observability/` holds the Grafana dashboards (JSON,
  provisioned locally) and the alert rules; OpenTofu applies the alert rules
  in the cloud ([B-12](../backlog.md)). First alerts: 5xx rate, `outbox_oldest_age_seconds` over a
  minute, `failed` outcomes, and those of ADR 0011.
- **Cost and cardinality.** No user id, event id, expression or path as a
  metric label; those are allowed in traces and logs, except as above. Traces
  are sampled at 10 % in the cloud (always when an error is recorded, which
  needs [B-15](../backlog.md)) and 100
  % locally. Metric labels come from a short list in the shared telemetry
  package, so a new one is a code change in review. Histograms use the default
  buckets.
- **The gate.** `scripts/check.sh` checks that every dashboard and rule file
  parses, that every metric a dashboard or rule uses is registered in code,
  that a test makes a calculation and finds one trace through the gateway,
  `calculate`, the relay, `history` and `game`, and that logs carry
  the trace id inside a span.

## Alternatives

- Logs only, with `request_id`: free, but no outbox or consumer in the same
  picture.
- Separate Tempo, Prometheus, Loki and Grafana containers: the same result,
  four images to pin and wire.
- Jaeger alone: traces only; no dashboards and no metrics.
- Cloud-vendor SDKs in the services: the code would differ from local to
  cloud, against the invariant.
- Propagate the trace by making the consumer a child of the request: one long
  trace, but a stuck message would keep it open and distort its duration.

## Consequences

- One trace answers "where did this calculation go"; the dashboards answer
  "is the system healthy" without reading logs.
- Every service gains an SDK dependency (one line of reason each), a collector
  endpoint, a migration for the outbox column in two schemas, and a change
  to the message attributes that consumers must tolerate when absent.
- A heavier local stack: the LGTM image is large and uses about a gigabyte of
  memory, so it sits behind a compose profile and starts only when asked.
- In the cloud, Cloud Monitoring and Cloud Trace bill by volume; the sampling
  and the label rules above keep that small. The measured cost is
  [B-16](../backlog.md).
- Not decided: a service-level objective per route ([B-22](../backlog.md)).

## Addition (2026-12-11): tail sampling in the cloud collector

- **Why.** The head ratio of 10 % in the SDK kept a trace with an error at
  the same 10 % as any other, so most failures had no trace (B-15).
- **What changes.** In the cloud the SDK keeps every trace
  (`OTEL_TRACES_SAMPLER_ARG=1`) and the collector decides: its
  `tail_sampling` processor (in the contrib build already in use) waits 10 s
  after a trace's first span, then keeps the trace when a span has status
  error or the trace lasts more than 1 s, and 10 % of the rest. Spans that
  arrive after the decision follow it. Locally nothing changes: the ratio is
  1 and there is no tail sampler.
- **One collector.** All spans of a trace must reach the same collector, so
  it runs one replica. A second replica needs a first layer that routes by
  trace id (the `loadbalancing` exporter) and is not built. A rollout runs
  two pods for a moment and can split a trace.
- **Costs.** The services send every span to the collector, which holds up
  to 20 000 traces in memory within its 256 MiB limit. Cloud Trace receives
  more than before: every error and every slow trace. Log lines say
  `trace_sampled` for every trace, so a line can link to a dropped trace.

## Addition (proposed, 2026-12-11): alert rules as Cloud Monitoring alert policies

- **Why.** The decision above says OpenTofu applies the alert rules, but not
  how, nor who is told when one fires.
- **What changes.** `deploy/tofu/alerts.tf` reads the rule files at plan
  time and makes one Cloud Monitoring alert policy per alerting rule, with a
  PromQL condition holding the rule's `expr`, `for` and labels. The rule
  files stay the only copy. The metrics already reach Cloud Monitoring
  through the collector's Managed Prometheus exporter, and the restart rule
  reads a series GKE writes there, so a policy evaluates them with nothing
  added to the cluster.
- **Who is told.** An e-mail channel exists only when `alert_email` is given
  at apply time; the variable has no value in the repo. Without it the
  policies open incidents in the Console and notify nobody.
- **Limits.** A rule must be an alerting rule with a `for` of one unit and
  `severity` `page` (policy severity critical) or `ticket` (warning); the
  plan stops otherwise. Only `{{ $labels.x }}` in a summary is translated.
- **Alternative.** Managed Prometheus's rule evaluator with `Rules`
  resources in `deploy/k8s`: the files would apply almost unchanged, but it
  needs managed collection's evaluator and an Alertmanager with its own
  receiver configuration in the cluster, for metrics the collector does not
  scrape that way.

## Addition (proposed, 2026-12-16): a target per route group

Status of this section: Proposed. The rest of this record is accepted; this
part is not decided until a person accepts it. The groups and numbers below
are a proposal, made from the code and ten days of the hosted copy's
metrics.

- **Why.** The decision above leaves a target per route open
  ([B-22](../backlog.md)). `ServerErrorShareHigh` fires on 5 % of 5xx in
  five minutes for a whole service, however few the requests, and nothing
  watches latency.
- **Where it is measured.** At the gateway, the only service a user reaches:
  `http_server_request_duration_seconds` with `service_name="gateway"`, by
  `http_route`, which is the route pattern the gateway's mux matched. Each
  target holds over a rolling 28 days. A failure inside `calculate` or
  `history` reaches the user as the gateway's answer, so it is counted there
  once.
- **What counts.** A request is good unless the answer is a 5xx; a 4xx is the
  caller's and counts as good, as in the logging rule. A request is fast when
  it is at or under the group's bucket boundary (`le`), which is one of the
  histogram's default boundaries, so the share is read exactly from the
  buckets, not estimated. Every request of a group counts for latency,
  failed ones too.
- **Groups.** By what the user is doing, from the routes in `api/openapi.yaml`
  and `internal/web`. The health probes and the fallback pattern `/` (404 and
  405 for paths no route has) have no target.

  | Group | Routes | No 5xx | Fast |
  | --- | --- | --- | --- |
  | calculate | `POST /v1/calculations`, `POST /web/calculate` | 99.5 % | 99 % under 0.25 s |
  | history | `GET /v1/calculations`, `GET /v1/calculations/{id}`, `DELETE /v1/calculations`, `GET /web/history`, `GET /web/history/{id}`, `POST /web/history/clear` | 99.5 % | 99 % under 0.25 s |
  | game | `GET /v1/game`, `POST /v1/game/presses`, `POST /v1/game/purchases`, `POST /v1/game/refactor`, `GET /v1/game/leaderboard` and the same five under `/web/game` | 99.5 % | 99 % under 0.25 s |
  | settings | `GET /settings`, `POST /web/settings` | 99.5 % | 99 % under 0.25 s |
  | pages | `GET /{$}`, `GET /game`, `GET /web/static/{file}`, `GET /docs/`, `GET /openapi.yaml` | 99.9 % | 99 % under 0.1 s |
  | login | `GET /auth/login`, `GET /auth/callback`, `POST /auth/logout` | 99 % | 99 % under 1 s |

- **What the hosted copy does today.** Managed Prometheus holds data from
  2026-12-06, ten days, read on 2026-12-16:

  | Group | Requests | 5xx | Under its boundary |
  | --- | --- | --- | --- |
  | calculate | 1955 | 1 | 100 % (99.5 % under 0.1 s) |
  | history | 11 | 0 | 100 % |
  | game | 4567 | 0 | 100 % (99.3 % under 0.1 s) |
  | settings | 2 | 0 | 100 % |
  | pages | 3133 | 0 | 99.97 % |
  | login | 19 | 0 | 100 % (5 callbacks, 0.05 to 0.5 s) |

  These are thin. Almost all calculate requests came in one burst on
  2026-12-11 and almost all game requests on 2026-12-10; history, settings
  and login have too few to show anything. The numbers say the targets are
  not already broken; they do not show that the targets are right.
- **Why these numbers.** Groups that call a service behind the gateway get
  0.25 s: today they are under 0.1 s about 99.3 to 99.5 % of the time and
  all under 0.25 s; at 0.1 s the target would have almost no room. Pages are
  answered by the gateway alone (the home page's history read shows its
  failure in the page, not as a 5xx), so they get 0.1 s and 99.9 %. Login
  waits on the login server's token endpoint, one more service that can be
  slow or down, so it gets 1 s and 99 %. At an even load, 99.5 % allows
  about three hours of full failure in 28 days.
- **Alerts.** `deploy/observability/alerts/route-targets.yaml` holds four
  rules per group, two per target, with multi-window burn rates: the budget
  burning 14.4 times the allowed rate over both 1 h and 5 min pages, and 6
  times over both 6 h and 30 min opens a ticket. Each rule also needs 100
  requests in its long window, so one failure in a quiet hour cannot page.
  For pages, with the smallest budget, one failure among fewer than 167
  requests in six hours can still open a ticket.
  At today's traffic that keeps the rules silent most of the time: in the ten
  days only calculate (3 hours), game (6) and pages (5) had an hour with 100
  requests. `ServerErrorShareHigh` stays as the alert for a service that
  fails outright.
- **The buckets stay.** The default boundaries give sensible targets here. A
  target between two boundaries, such as 0.3 s, needs the buckets changed
  first.
- **Dashboard.** Calculator: requests shows each group's share without a 5xx
  and its share under the boundary, over 28 days.
- **Alternatives.** A target per route: most routes have a handful of
  requests a day. A target per service, at each service: misses the
  gateway's own failures and the time the user waits. A quantile from
  `histogram_quantile`: an estimate between boundaries, not an exact share.
  Recording rules for the ratios: shorter rules, but they would need a rule
  evaluator, and an alert policy in Cloud Monitoring holds only an alerting
  rule.
