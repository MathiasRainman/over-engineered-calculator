# Cloud topology

Status: **built**. Prose: [ADR 0009](../adr/0009-deploy-to-gke-autopilot-with-opentofu.md),
[ADR 0012](../adr/0012-opentelemetry-in-every-service-with-dashboards-from-the-repo.md).
Source: `deploy/k8s`, `deploy/tofu`.

```mermaid
flowchart LR
  user["browser, API client"] -->|"https CALC_HOST, AUTH_HOST"| lb["Gateway API load balancer<br/>HTTPRoutes, TLS certificates"]
  subgraph cluster["GKE Autopilot, namespace calculator"]
    direction LR
    lb -->|calc| gw["gateway x2"]
    lb -->|auth| kc["keycloak x1"]
    gw -->|"token keys, code exchange"| kc
    subgraph behind["called by the gateway"]
      direction TB
      calc["calculate x2"]
      hist["history x2"]
      game["game x2"]
      cfg["config x1"]
    end
    dl["deadletter x1"]
    gw -->|"HTTP; network policy: only the gateway reaches calculate, history, game"| behind
    gw & behind & dl -->|"OTLP :4318"| col["collector x1"]
  end
  gw & behind & dl -->|"private IP, role and schema each"| sql[("Cloud SQL, database calculator")]
  kc -->|"role keycloak"| sqlk[("database keycloak")]
  calc & cfg -->|publish| ps(["Pub/Sub"])
  dl -->|"publish replays"| ps
  ps -->|"consume"| hist & game & dl
  col -->|"Workload Identity"| gcp["Cloud Trace,<br/>Managed Prometheus"]
```

Only the gateway and Keycloak have a public host. A network policy lets only the
gateway reach `calculate`, `history` and `game`; `config` and `deadletter` are
reached inside the cluster only, and the collector accepts OTLP from the six
services alone. Each service has its own Google service account (Workload
Identity) with only the Pub/Sub rights it needs, and its own database role.
Every service also reads its `config-changed-*` subscription, and `deadletter`
reads the `*-dead` subscriptions and publishes replays; those arrows are in the
[overview](overview.svg).
