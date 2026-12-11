# Deploy pipeline

Status: **built**. Prose: [ADR 0009](../adr/0009-deploy-to-gke-autopilot-with-opentofu.md).
Source: `.github/workflows/check.yml` and `deploy.yml`.

```mermaid
flowchart TD
  push["push to main"] --> check["workflow check: scripts/check.sh gate"]
  check -->|"workflow_run, success"| build
  manual["workflow_dispatch"] --> build
  subgraph job1["job build"]
    build["build and push six images<br/>tagged with the commit"] --> pin["pin by digest<br/>scripts/pin-images.sh"]
    pin --> diff["kubectl diff against the cluster<br/>shown in the run summary"]
  end
  diff --> approve{{"reviewer approves<br/>environment production, main only"}}
  subgraph job2["job apply"]
    approve --> apply["kubectl apply, server-side<br/>the same rendered manifests"]
    apply --> roll["wait for the six rollouts"]
    roll --> pub["public check: page and (1+2)*3! = 18"]
  end
  tofu["tofu apply, by hand<br/>cluster, Cloud SQL, Pub/Sub, IAM"] -.->|"rare, outside the workflow"| cluster[("GKE Autopilot")]
  apply --> cluster
```

The workflow signs in to Google Cloud with its OIDC token, so there is no key.
Images go to the registry and the manifests change only after approval.
Infrastructure in `deploy/tofu` is not part of the workflow.
