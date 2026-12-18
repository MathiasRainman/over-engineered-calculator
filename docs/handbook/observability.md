# Observability

Traces and metrics from OpenTelemetry
([ADR 0012](../adr/0012-opentelemetry-in-every-service-with-dashboards-from-the-repo.md)).
The code is in `internal/platform/telemetry`. Telemetry is off unless
`OTEL_EXPORTER_OTLP_ENDPOINT` is set; while it is off nothing is recorded or
exported and nothing else changes.

## Start the local stack

```sh
OTEL_EXPORTER_OTLP_ENDPOINT=http://lgtm:4318 docker compose --profile observability up --build
```

The profile adds the `lgtm` container (`grafana/otel-lgtm`: a collector,
Tempo, Prometheus, Loki and Grafana). The variable points every service at it.
Without both, `docker compose up` runs as before, with telemetry off. The image
is large and uses about a gigabyte of memory.

- Grafana: <http://127.0.0.1:3000>, no login.
- OTLP over HTTP: `127.0.0.1:4318`, for a service run outside compose with
  `OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:4318`.

The collector also reads the containers' log files, mounted read-only from
`/var/lib/docker/containers` (not the Docker socket), and sends the lines to
Loki: `deploy/observability/collector-logs.yaml`, added through the image's
`OTELCOL_EXTRA_ARGS`. This needs a Docker engine that keeps its containers
under that path, the Linux default. The lines arrive as they are, with the
service name inside the JSON, so in Grafana Explore pick Loki and query
`{service_name="unknown_service"} | json | service="gateway"`; add
`| logging_googleapis_com_trace="<trace id>"` for one trace.

## Dashboards

`deploy/observability/dashboards/` holds two Grafana dashboards as JSON, each
with a stable `uid` and no `id`. Compose mounts them read-only into the
`lgtm` container, with `deploy/observability/dashboards.yaml` as the
provisioning file, so they appear in Grafana under the folder Calculator with
the stack. Open <http://127.0.0.1:3000/dashboards> and pick one.

| Dashboard (uid) | Panels |
| --- | --- |
| Calculator: requests (`calculator-requests`) | Request rate and 5xx share by service and by route; duration p50 and p95 by route; per route group, the share without a 5xx and the share under its latency boundary over 28 days. Variables: service, route (the route group panels ignore them). |
| Calculator: events (`calculator-events`) | Outbox rows and oldest row age; consumer outcomes, redeliveries and delivery attempts by subscription; settings version per replica; wasm call duration by operation. |

They read the data source with uid `prometheus`. Panels with no data are
usually idle: the 5xx share is 0 and the redeliveries are 0 until something
fails.

To change a dashboard, edit the JSON in the repo; the file provider reloads
it within a few seconds, and edits in the Grafana UI are not kept.

## Alert rules

`deploy/observability/alerts/` holds Prometheus rule files, the only copy of
the rules. Locally nothing evaluates them, and `tools/obscheck` checks them.
In the cloud, `deploy/tofu/alerts.tf` turns each alerting rule into a Cloud
Monitoring alert policy with the same PromQL, `for` and labels; see
[`deploy/tofu/README.md`](../../deploy/tofu/README.md#alert-policies) for
the mapping and the optional e-mail channel. A changed rule reaches the cloud
with the next `tofu apply`. Until the owner runs that apply, no policy exists
([B-12](../backlog.md)).

Write a rule so that an alert policy can hold it: an alerting rule (no
recording rules), a `for` of one number and one unit, and `severity` `page`
or `ticket`. The plan stops otherwise. In `summary`, only `{{ $labels.x }}`
is translated; other template functions appear as written.

| Alert | Fires when |
| --- | --- |
| `ServerErrorShareHigh` | a service answers more than 5 % of its requests with a 5xx status for 5 minutes |
| `OutboxOldestRowTooOld` | `outbox_oldest_age_seconds` is over 60 s for a minute |
| `ConsumerMessagesFailed` | a subscription has a `failed` outcome in the last 5 minutes |
| `MessageReachedLastDeliveryAttempt` | a message was handled on delivery attempt 5, the last before the dead-letter topic (ADR 0011) |
| `DeadLetterWaiting` | a dead letter has had status `dead` for more than 15 minutes (a ticket: list it and replay it) |
| `DeadLetterSubscriptionNotRead` | a `deadletter-<subscription>-dead` subscription holds a message unacked for more than 5 minutes: `deadletter` is down or cannot store |
| `ContainerRestartsInALoop` | a container in the `calculator` namespace restarted three times or more in 15 minutes |
| `<Group>ErrorBudgetFastBurn`, `<Group>LatencyBudgetFastBurn` | a route group's 28-day budget burns 14.4 times the allowed rate over both 1 h and 5 min, with 100 requests in the hour (page) |
| `<Group>ErrorBudgetSlowBurn`, `<Group>LatencyBudgetSlowBurn` | the same at 6 times over both 6 h and 30 min, with 100 requests in the six hours (ticket) |

`DeadLetterSubscriptionNotRead` reads
`pubsub_googleapis_com:subscription_oldest_unacked_message_age`, which
Pub/Sub reports and the services do not; `DeadLetterWaiting` reads a gauge
that the `deadletter` relay sets at each poll, so it does not fire while
`deadletter` is down, and the other rule does.

`OutboxOldestRowTooOld` reads a gauge that the relay sets at each poll; if
the relay itself stops, the series goes stale after 5 minutes and the alert
resolves, so a missing series is its own signal in the cloud.

A row that Pub/Sub refuses waits with a backoff of up to a minute while later
rows go, so the oldest-row age keeps growing and the alert fires for it; the
relay logs the row's first failure at error level and its publish after
failures at info level, with the number of failed attempts.

`ContainerRestartsInALoop` reads `kubernetes_io:container_restart_count`,
which GKE reports and the services do not. One or two restarts are a
dependency that came up late (ADR 0007); on 2026-12-10 a wrong setting made
Keycloak restart six times in 15 minutes, which this rule would have paged
for, while the services that restarted twice beside it would not.

## Targets per route group

Proposed in
[ADR 0012](../adr/0012-opentelemetry-in-every-service-with-dashboards-from-the-repo.md#addition-proposed-2026-12-16-a-target-per-route-group)
([B-22](../backlog.md)). Each target is measured at the
gateway (`service_name="gateway"`) over 28 days. A request is good unless
the answer is a 5xx; a 4xx counts as good. A request is fast when it is in
the bucket `le` of the group's boundary, so the share is exact. The health
probes and the fallback pattern `/` have no target.

| Group (`<Group>` in the alert names) | Routes | No 5xx | Fast |
| --- | --- | --- | --- |
| `Calculate` | `POST /v1/calculations`, `POST /web/calculate` | 99.5 % | 99 % under 0.25 s |
| `History` | `GET /v1/calculations`, `DELETE /v1/calculations`, `GET /v1/calculations/{id}`, `GET /web/history`, `GET /web/history/{id}`, `POST /web/history/clear` | 99.5 % | 99 % under 0.25 s |
| `Game` | `GET /v1/game`, `POST /v1/game/presses`, `POST /v1/game/purchases`, `POST /v1/game/refactor`, `GET /v1/game/leaderboard`, and the same five under `/web/game` | 99.5 % | 99 % under 0.25 s |
| `Settings` | `GET /settings`, `POST /web/settings` | 99.5 % | 99 % under 0.25 s |
| `Pages` | `GET /{$}`, `GET /game`, `GET /web/static/{file}`, `GET /docs/`, `GET /openapi.yaml` | 99.9 % | 99 % under 0.1 s |
| `Login` | `GET /auth/login`, `GET /auth/callback`, `POST /auth/logout` | 99 % | 99 % under 1 s |

The rules are in `deploy/observability/alerts/route-targets.yaml`, four per
group. A rule needs 100 requests in its long window, so a single failure in
a quiet hour does not page; at the hosted copy's traffic most hours have
fewer, and the rules stay silent. `ServerErrorShareHigh` still fires for a
service that fails outright. A route added to the gateway belongs in a
group: add it to the group's `http_route` pattern in the rule file and the
dashboard.

## The gate

`scripts/check.sh` checks these files and the tests behind this page:

- `tools/obscheck` parses every dashboard (JSON, `uid`, no `id`) and every
  rule file (the rule format, durations, one of `alert` or `record`), parses
  each PromQL expression with the Prometheus parser, and fails when a
  selector names a series that is not registered. The registered series come
  from `telemetry.PrometheusSeries` in `internal/platform/telemetry/names.go`,
  the one place that maps a registered name to what Prometheus shows;
  `TestMetricsAreRegistered` keeps that list equal to what the instruments
  register. Add a metric to `metrics.go` and to `Metrics()`, then use it.
  A series the platform reports is allowed when
  `deploy/observability/platform-series` lists it.
- `internal/flow` `TestOneTraceFollowsACalculation` makes a calculation
  through the gateway, `calculate`, the relay, `history` and `game`, and finds
  the request trace and the linked spans of the relay and both consumers.
- `internal/platform/logging` `TestTraceFieldsInsideSpan` checks that a log
  line inside a span carries the trace id. The gate fails when either test did
  not run.

## Find a trace

1. Make a calculation on <http://127.0.0.1:8080> while logged in.
2. In Grafana, open Explore, pick Tempo, and search by service name
   `gateway` and span name `POST /web/calculate` (`POST /v1/calculations`
   through the API; any route pattern works).
3. The trace holds the gateway's span, its `POST` client span, and
   `calculate`'s `POST /v1/calculations`.
4. The relay's `send calculations` span and the consumers'
   `process history-calculations` and `process game-calculations` spans are
   separate traces. Each carries a link to `calculate`'s span; follow the
   link from the span's Links tab. Search by span name to find them.

A log line written inside a span carries `logging.googleapis.com/trace` and
`logging.googleapis.com/spanId`, the names Cloud Logging reads. Search the
logs for the trace id to get every line of a request.

## Spans

| Span | Kind | Where |
| --- | --- | --- |
| the route pattern, such as `POST /v1/calculations` | server | every service; not for `GET /healthz` and `GET /readyz` |
| the method, such as `POST` | client | the gateway's calls to the services, the settings client's calls to `config` |
| `send <topic>` | producer | the relays of `calculate`, `config` and `deadletter`; a new trace linked to the span that wrote the outbox row |
| `process <subscription>` | consumer | `history`, `game`, the settings client, `deadletter`; a new trace linked to the message's `traceparent` |

Spans carry the route, method, status, event id, event type and outcome.
Never the body, token, e-mail address, expression, result or user id.

## Metrics

Names as registered, then as Prometheus shows them. The service is the
resource attribute `service.name` (Prometheus `job`), the replica
`service.instance.id` (Prometheus `instance`); neither is a label. The labels
are the constants in `internal/platform/telemetry/metrics.go`; add one there
only, in review.

| Registered | Prometheus | Type | Labels |
| --- | --- | --- | --- |
| `http.server.request.duration` (s) | `http_server_request_duration_seconds` | histogram | `http_route`, `http_request_method`, `http_response_status_code` |
| `outbox_oldest_age_seconds` (s) | `outbox_oldest_age_seconds` | gauge, `calculate`, `config` and `deadletter` | none |
| `outbox_rows` | `outbox_rows` | gauge, `calculate`, `config` and `deadletter` | none |
| `consumer_messages_total` | `consumer_messages_total` | counter | `subscription`, `outcome` |
| `consumer_delivery_attempt` | `consumer_delivery_attempt` | histogram, buckets 1 to 5 | `subscription`, `outcome` |
| `settings_version` | `settings_version` | gauge, every service with a settings client | none |
| `game_wasm_call_duration_seconds` (s) | `game_wasm_call_duration_seconds` | histogram | `operation` |
| `deadletter_received_total` | `deadletter_received_total` | counter, `deadletter` | `source_subscription`, `type` |
| `deadletter_dead_rows` | `deadletter_dead_rows` | gauge, `deadletter` | none |
| `deadletter_oldest_dead_age_seconds` (s) | `deadletter_oldest_dead_age_seconds` | gauge, `deadletter` | none |

- Request rate and errors come from the duration histogram's `_count`, by
  status.
- The outbox gauges are read at each relay poll, every 500 ms. In
  `deadletter` the outbox holds replays waiting to be published, and the same
  poll reads the dead-letter gauges: the rows with status `dead` and the age
  of the oldest, 0 when there are none.
- `outcome` is `recorded` or `credited`, `duplicate`, `cleared` (`history` only:
  the event is for a calculation the user has since cleared), `removed`
  (`game` only: the event is for a calculation made before the user removed
  their data), `rejected` or `failed`;
  for `deadletter` it is `stored`, `duplicate` or `failed`.
- The delivery attempt is recorded only where the subscription has a
  dead-letter policy, so Pub/Sub counts.
- `deadletter_received_total` counts a dead letter once, when it is stored;
  a redelivery is not counted. `source_subscription` is the consumer
  subscription it came from (`history-calculations`), `type` its event type
  if it is one of ours, else `unknown`: the attribute is the sender's.
- A replay is a request: its outcome is the status of
  `POST /v1/dead-letters/{id}/replay` in the request histogram (202, 404,
  409), and its publish is the `deadletter` outbox.
- `operation` is `normalize`, `add`, `sub`, `mul`, `scale`, `cmp` or `format`.
- Duration buckets are the Prometheus defaults, 5 ms to 10 s.

## Settings

| Variable | Default |
| --- | --- |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | unset: telemetry off. The collector's OTLP/HTTP base URL; `/v1/traces` and `/v1/metrics` are added. |
| `OTEL_TRACES_SAMPLER_ARG` | `1`: the share of new traces kept, 0 to 1. A trace started upstream keeps the caller's decision. |

## In the cloud

`deploy/k8s/collector.yaml` runs an OpenTelemetry collector (the contrib
build, pinned by digest) in the `calculator` namespace. Every service gets
`OTEL_EXPORTER_OTLP_ENDPOINT=http://collector:4318` from the `services`
ConfigMap, so only that variable and the collector's configuration differ
from the local stack.

- **Traces** go to Cloud Trace (Console, Trace explorer). The services send
  every trace (`OTEL_TRACES_SAMPLER_ARG=1`) and the collector samples by
  tail: its `tail_sampling` processor holds a trace for 10 s after its first
  span, then keeps it when a span has status error (a 5xx, a failed call or
  a failed message) or the trace lasts more than 1 s, and keeps 10 % of the
  rest. A span that arrives later follows the decision made for its trace.
  The relay and consumer spans are traces of their own (see Spans), so each
  is judged on its own.
- **Metrics** go to Managed Service for Prometheus (Console, Metrics
  Explorer, PromQL). Names and labels are as in the table above. The service
  is `job` and also `service_name`, the replica `instance` and also
  `service_instance_id`, so a query can group by either.
- **Logs** stay on stdout and reach Cloud Logging. `LOG_TRACE_PROJECT` is set
  to the project id, so the trace field is `projects/<id>/traces/<trace id>`
  and Cloud Logging links each line to its trace.
- **Two points of one series.** A replica that stops sends its last numbers
  at once, usually seconds after a periodic export. The collector's batch put
  both in one request, and Managed Prometheus rejects a request that holds a
  series twice ("Duplicate TimeSeries encountered"): nine batches from
  2026-12-05 to 2026-12-10, each 0 to 5 seconds after the named pod logged
  "shutting down". The `interval` processor now keeps the latest point of
  each series per 10 seconds, ahead of the 5 second batch, so a request holds
  a series once. A point is at most 10 seconds later than before.
- **No retry.** The `googlemanagedprometheus` exporter has no
  `retry_on_failure` setting; its client retries what Google marks as
  retryable, and an "Internal error" answer is dropped (17 batches in the
  same days). Retrying those needs another exporter ([B-21](../backlog.md)).
- **The collector's own log** is JSON on stdout with its level in `level`.
- The collector's Google service account, `calc-collector`, holds
  `roles/cloudtrace.agent` and `roles/monitoring.metricWriter`, bound to the
  Kubernetes service account `collector` by Workload Identity
  (`deploy/tofu/telemetry.tf`).

Tail sampling needs every span of a trace in one collector, so the collector
runs one replica; a second one needs a load-balancing layer that routes by
trace id first. During a rollout two pods run for a moment and a trace can be
split between them. Log lines carry `logging.googleapis.com/trace_sampled`
true for every trace, since the SDK keeps them all, so a line can link to a
trace the collector dropped. The collector configuration is a ConfigMap: the
pod restarts on a deploy only when the `calculator/collector-config`
annotation in `deploy/k8s/collector.yaml` changes with it.
The alert rules become Cloud Monitoring alert policies through OpenTofu,
not through Managed Prometheus's rule evaluator: the metrics already reach
Cloud Monitoring, so a policy reads them with nothing more in the cluster
([B-12](../backlog.md) until applied), and the cost has not been measured ([B-16](../backlog.md)).

## In tests

`telemetrytest.Start(test)` turns telemetry on for one test and records spans
and metrics in memory. The providers are global, so such a test must not run
in parallel with another one that uses it. `cmd/calculate/telemetry_test.go`
follows one calculation from a gateway stand-in to a consumer;
`internal/flow` does it with the real gateway handler, `calculate`, the relay,
`history` and `game` in one process, and is the only package that imports
more than one service.
