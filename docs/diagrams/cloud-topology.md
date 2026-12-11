# Cloud topology

Status: **built**. Prose: [ADR 0009](../adr/0009-deploy-to-gke-autopilot-with-opentofu.md),
[ADR 0012](../adr/0012-opentelemetry-in-every-service-with-dashboards-from-the-repo.md).
Source: `deploy/k8s`, `deploy/tofu`.

```mermaid
flowchart TB
  user["Browser, API client"] --> lb["Load balancer"]
  subgraph front["Public, two hosts"]
    direction LR
    gw["gateway x2"]
    kc["keycloak x1"]
  end
  subgraph inner["Inside the cluster"]
    direction LR
    calc["calculate x2"]
    hist["history x2"]
    game["game x2"]
    cfg["config x1"]
    dl["deadletter x1"]
  end
  subgraph store["Data and messages"]
    direction LR
    sql[("Cloud SQL")]
    ps(["Pub/Sub"])
  end
  subgraph tele["Telemetry"]
    direction LR
    col["collector x1"] --> gcp["Cloud Trace,<br/>Managed Prometheus"]
  end
  lb --> front
  front --> inner
  inner --> store
  inner --> tele
```

1. The load balancer has two hosts: the calculator goes to the gateway and the
   login page goes to Keycloak. Nothing else is public. Everything from the
   gateway down runs in the GKE Autopilot namespace `calculator`.
2. A network policy lets only the gateway call `calculate`, `history` and
   `game`; `config` is called by the gateway for the settings page and by every
   service for its snapshot. `deadletter` is reached from inside the cluster only.
3. Each service has its own database role and schema in one Cloud SQL
   database, its own Google service account, and only the Pub/Sub rights it
   needs. Keycloak has its own database.
4. Every service, the gateway and `deadletter` included, sends OTLP to the
   collector, which sends traces and metrics to Google. Messages go as in the
   [event flow](event-flow.md).
