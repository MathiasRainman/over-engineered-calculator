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

Container logs are not shipped to Loki yet; read them with
`docker compose logs`.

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
| `outbox_oldest_age_seconds` (s) | `outbox_oldest_age_seconds` | gauge, `calculate` and `config` | none |
| `outbox_rows` | `outbox_rows` | gauge, `calculate` and `config` | none |
| `consumer_messages_total` | `consumer_messages_total` | counter | `subscription`, `outcome` |
| `consumer_delivery_attempt` | `consumer_delivery_attempt` | histogram, buckets 1 to 5 | `subscription`, `outcome` |
| `settings_version` | `settings_version` | gauge, every service with a settings client | none |
| `game_wasm_call_duration_seconds` (s) | `game_wasm_call_duration_seconds` | histogram | `operation` |

- Request rate and errors come from the duration histogram's `_count`, by
  status.
- The outbox gauges are read at each relay poll, every 500 ms.
- `outcome` is `recorded` or `credited`, `duplicate`, `rejected` or `failed`;
  for `deadletter` it is `stored`, `duplicate` or `failed`.
- The delivery attempt is recorded only where the subscription has a
  dead-letter policy, so Pub/Sub counts.
- `operation` is `normalize`, `add`, `sub`, `mul`, `scale`, `cmp` or `format`.
- Duration buckets are the Prometheus defaults, 5 ms to 10 s.

## Settings

| Variable | Default |
| --- | --- |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | unset: telemetry off. The collector's OTLP/HTTP base URL; `/v1/traces` and `/v1/metrics` are added. |
| `OTEL_TRACES_SAMPLER_ARG` | `1`: the share of new traces kept, 0 to 1. A trace started upstream keeps the caller's decision. |

## In tests

`telemetrytest.Start(test)` turns telemetry on for one test and records spans
and metrics in memory. The providers are global, so such a test must not run
in parallel with another one that uses it. `cmd/calculate/telemetry_test.go`
follows one calculation from a gateway stand-in to a consumer.
