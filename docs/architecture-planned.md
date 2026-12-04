# Architecture: planned

What is not built yet. What is built is in [architecture.md](architecture.md). Each part
gets its ADR in the change that builds it. **decided** means an ADR says how;
**planned** means decided in outline; **open** means not decided, with a best
guess.

## Game service

- **planned**: pruning old rows of `game.processed_events`.

## `magnituded`

**planned.** A gRPC server around the crate in `magnitude/`. `calculate` may
ask it to format a very large result with a suffix, for display only.

- **decided**: `game` does not go through `magnituded`. It runs the crate
  in-process as WebAssembly, see
  [ADR 0008](adr/0008-a-game-service-that-keeps-the-score.md).

## Config service

- **planned**: feature switches, once there is a feature to switch; proposed
  in [ADR 0010](adr/0010-a-config-service-and-one-way-for-settings-to-reach-services.md#addition-proposed-feature-switches).

## Dead-letter service

Built, see [Dead letters](architecture.md#dead-letters). Still to come from
[ADR 0011](adr/0011-a-dead-letter-service-for-messages-that-cannot-be-consumed.md):

- **decided**: metrics (messages received by source subscription and type,
  the number stored `dead`, the age of the oldest) and their alert files; they
  follow telemetry.
- **decided**: the dead-letter topics, subscriptions and policies, and the
  service's rights, in the cloud deploy.
- **planned**: list and replay on the web page through the gateway; today
  they are REST on `deadletter` only.

## Cloud deploy

**decided**, see [ADR 0009](adr/0009-deploy-to-gke-autopilot-with-opentofu.md);
not built yet. GKE Autopilot, infrastructure in OpenTofu, deploy from CI
without key files. One Cloud SQL instance with a role per service that owns
only its schema. Real Pub/Sub, where each service gets only the permissions it needs. Keycloak in the
cluster. Secrets in Secret Manager, never in the repository.

- **open**: the domain. A real one is needed, since TLS and login depend on it.

## Telemetry

Traces and metrics are built, see [Telemetry](architecture.md#telemetry).
Still to come from
[ADR 0012](adr/0012-opentelemetry-in-every-service-with-dashboards-from-the-repo.md):

- **decided**: Grafana dashboards and alert rules as files in
  `deploy/observability/`, and the gate's checks that they parse and use only
  registered metrics.
- **decided**: tail sampling in the cloud collector, so a trace with an error
  is always kept. The collector, Cloud Trace, Managed Service for Prometheus
  and 10 % head sampling are built, see
  [observability](handbook/observability.md#in-the-cloud); head and tail
  sampling do not combine, so this replaces the SDK ratio.
- **decided**: the alert rules applied by OpenTofu in the cloud.
- **decided**: container logs into the local Loki through the collector.

## Other

- **planned**: a `silly` topology: the system split into more services than
  makes sense (best guess: one per operator), with the cost measured and
  reported in the README.
- **planned**: pruning old rows of `history.processed_events`.
- **planned**: failure tests for a relay killed mid-batch and a slow consumer.
