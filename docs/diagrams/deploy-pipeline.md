# Deploy pipeline

Status: **built**. Prose: [ADR 0009](../adr/0009-deploy-to-gke-autopilot-with-opentofu.md).
Source: `.github/workflows/check.yml` and `deploy.yml`.

```mermaid
flowchart TB
  subgraph one["1 · Check, on main"]
    direction LR
    push["Push"] --> check["Gate"]
  end
  subgraph two["2 · Build job"]
    direction LR
    build["Build images"] --> pin["Pin digests"] --> diff["Diff"]
  end
  approve{{"Reviewer approves"}}
  subgraph three["3 · Deploy job"]
    direction LR
    apply["Apply"] --> roll["Rollouts"] --> pub["Public check"]
  end
  one --> two
  two --> approve --> three
  subgraph hand["By hand"]
    tofu["tofu apply"]
  end
  classDef gate fill:#9a6700,stroke:#633c01,color:#ffffff
  class approve gate
```

1. A push to `main` runs the gate, `scripts/check.sh`. When it passes, the
   deploy workflow starts (`workflow_run`); it can also be started by hand.
2. The build job builds and pushes the six images, tagged with the commit,
   renders the manifests with each image's digest (`scripts/pin-images.sh`) and
   shows `kubectl diff` against the cluster in the run summary.
3. The deploy job waits for a reviewer in the `production` environment, which
   accepts only `main`. It applies the same rendered manifests, waits for the six
   rollouts, then asks the public address for the page and for `(1+2)*3!`, which
   must be 18.

The workflow signs in to Google Cloud with its OIDC token, so there is no key.
`tofu apply` for the cluster, Cloud SQL, Pub/Sub and IAM is not part of it.
