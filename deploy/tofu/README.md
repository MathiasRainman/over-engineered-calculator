# deploy/tofu

OpenTofu code for every Google Cloud resource of the system, as decided in
[ADR 0009](../../docs/adr/0009-deploy-to-gke-autopilot-with-opentofu.md).
The Kubernetes Deployments, Services and the Gateway are not here; they are
in [`deploy/k8s`](../k8s/README.md).

## What it creates

| File | Resources |
| --- | --- |
| `apis.tf` | The Google APIs the rest needs. |
| `network.tf` | A VPC, one subnet in the region, and private services access for Cloud SQL. |
| `cluster.tf` | A GKE Autopilot cluster with the Gateway API on, and its own node service account that may pull from the registry. |
| `database.tf` | Cloud SQL for PostgreSQL 18, Enterprise edition, smallest shared-core tier that fits, one zone, no backups, private address only, TLS required. |
| `db_setup.tf`, `db_setup.sql` | A Kubernetes Job that creates the databases, roles and schemas (see below). |
| `pubsub.tf` | Topics `calculations` and `config-changed`; one subscription per dead-letter source (`history-calculations`, `game-calculations`) with its dead-letter topic `<subscription>-dead` and the subscription `deadletter-<subscription>-dead`; and `config-changed-<service>` for each service that reads settings. |
| `identities.tf` | One Google service account per service, bound to the Kubernetes service account of the same name through Workload Identity Federation for GKE, and the Pub/Sub roles each needs, also for the Pub/Sub service agent that forwards dead letters. |
| `telemetry.tf` | The collector's Google service account `calc-collector` with `roles/cloudtrace.agent` and `roles/monitoring.metricWriter`, and the Kubernetes service account `collector` it is bound to (ADR 0012). The collector itself is in `deploy/k8s`. |
| `secrets.tf` | Generated secrets in Secret Manager, copied into Kubernetes Secrets in namespace `calculator`. |
| `alerts.tf` | One Cloud Monitoring alert policy per rule in `deploy/observability/alerts`, and an e-mail notification channel when `alert_email` is set (see below). |
| `registry.tf` | An Artifact Registry Docker repository with cleanup policies (see below). |
| `ingress.tf` | One global static address and a Certificate Manager map with a Google-managed certificate for `calc.<domain>` and `auth.<domain>`. |
| `github.tf` | Workload Identity Federation for GitHub Actions: only the `main` branch of the repository may act as the deploy service account. |

### Dead letters

`dead_letter_sources` in `locals.tf` is the one list of `<subscription> =
<topic>` (ADR 0011). Add or remove a consumer there and the topics,
subscriptions, policies and rights follow. A source subscription forwards
after 5 attempts, retried 10 s to 10 min apart. `deadletter` may read only
its own subscriptions and publish to the source topics for a replay.
`local.dead_letter_sources_env` is the same list as the `DEAD_LETTER_SOURCES`
value; the pod's environment is in `deploy/k8s/deadletter.yaml`.

### Databases, roles and schemas

The instance has no public address, so OpenTofu cannot connect to it. The
SQL in `db_setup.sql` runs instead as a Job in the cluster, in its own
namespace `db-setup`, as the instance's `postgres` user. OpenTofu starts it
and waits until it finishes. It runs again whenever the SQL or a password
changes; it is safe to run again.

It creates:

- database `calculator`, with one login role per service (`gateway`,
  `calculate`, `history`, `game`, `config`, `deadletter`). Each role owns the schema of its
  name and may only connect to the database: it cannot create another schema
  or read another service's tables. The services still run their migrations at
  start; `postgres.Migrate` finds the schema there and does not create it.
- database `keycloak`, owned by role `keycloak`, which cannot connect to
  `calculator`.

Limits:

- The roles are made in SQL, not with `google_sql_user`, so OpenTofu does not
  know them. Removing a service from `locals.tf` does not drop its role.
- If the Job fails, `tofu apply` fails after 10 minutes. Read the reason with
  `kubectl -n db-setup logs job/db-setup`.
- The image comes from Docker Hub, so the nodes need to reach it.

### Kubernetes Secrets in namespace `calculator`

| Secret | Keys |
| --- | --- |
| `gateway` | `DATABASE_URL`, `OIDC_CLIENT_SECRET`, `SESSION_KEY` |
| `calculate`, `history`, `game`, `config`, `deadletter` | `DATABASE_URL` |
| `keycloak` | `KC_DB_URL`, `KC_DB_USERNAME`, `KC_DB_PASSWORD`, `KC_BOOTSTRAP_ADMIN_USERNAME`, `KC_BOOTSTRAP_ADMIN_PASSWORD` |
| `keycloak-setup` | `KEYCLOAK_ADMIN_USERNAME`, `KEYCLOAK_ADMIN_PASSWORD`, `OIDC_CLIENT_SECRET`, `DEMO_PASSWORD` |

The database URLs use `sslmode=require`: the connection is encrypted, but the
server's certificate is not checked.

### Alert policies

`alerts.tf` reads the Prometheus rule files in `deploy/observability/alerts`
at plan time; they are the only copy of the rules. Each alerting rule becomes
one alert policy named after the rule, with a PromQL condition:

| Rule file | Alert policy |
| --- | --- |
| `alert` | display name and `alert_rule` |
| group `name` | `rule_group` |
| `expr` | the PromQL query |
| `for` (`30s`, `5m`, `1h`; absent is 0) | `duration` |
| `labels` | the condition's labels |
| `labels.severity`: `page` or `ticket` | severity `CRITICAL` or `WARNING` |
| `annotations.summary` | the notification's subject, `{{ $labels.x }}` written as `${metric.label.x}` |

The plan stops on a rule without `alert` (a recording rule, which an alert
policy cannot hold), an alert name used twice, a `for` with more than one
unit, or another severity. A change to a rule file reaches Google Cloud only
with the next `tofu apply`. Metric validation is off for these conditions,
so a rule may name a series that nothing has written yet; the gate already
checks that every name is registered.

The notification channel is optional and the address is never in the repo.
`alert_email` has no value by default and is marked sensitive; without it
the policies exist, open incidents in the Console (Monitoring, Alerting) and
notify nobody. To be notified, set it for the apply, in `terraform.tfvars`
(ignored by git) or in the environment:

```sh
TF_VAR_alert_email='<address>' tofu plan -out=plan
```

Leaving it unset in a later apply removes the channel again.

### Old images

The repository deletes an image version 30 days after it was pushed, except:

- the 30 most recent versions of each image, which are at least the last ten
  builds (a build pushes up to three versions: the index, the image and its
  attestation). A rollback re-runs the deploy job of an earlier run, which
  applies that run's digests, so these must exist;
- any version tagged `demo`, the tag of a deploy by hand;
- a version that an index still references.

Google runs the policies about once a day. A digest that is still running is
not protected as such: it goes if it is older than 30 days and ten newer
builds were pushed without being deployed. Deploy, or re-run the last deploy,
before that happens.

## The state holds secrets

OpenTofu generates every password and key, so they are written in plain text
in the state. The state is in a private, versioned bucket. Only the project
administrators and the deploy service account may read it. Never copy the
state anywhere else.

## Before you start

- A Google Cloud project with billing. The project of this deployment has
  the id and the name `oec-mathias-test` (`oec` for over-engineered
  calculator).
- A domain whose DNS you can change.
- `gcloud` and `tofu` (see `required_version` in `versions.tf`).
- You are an owner of the project. The first apply creates the deploy
  identity, so it cannot run from GitHub Actions.

## Bootstrap: the state bucket

Once per project. The bucket is not managed by this code, so `tofu destroy`
keeps it.

```sh
gcloud auth login
gcloud auth application-default login

PROJECT=oec-mathias-test
BUCKET=$PROJECT-tofu-state

gcloud storage buckets create gs://$BUCKET --project=$PROJECT \
  --location=europe-north1 --uniform-bucket-level-access \
  --public-access-prevention
gcloud storage buckets update gs://$BUCKET --versioning
```

## Apply

```sh
cd deploy/tofu
cp terraform.tfvars.example terraform.tfvars   # then set project_id and domain
tofu init -backend-config="bucket=$BUCKET"
tofu plan -out=plan
tofu apply plan
```

This code is applied by hand, to one project:

- A first apply takes roughly 20 minutes; the Cloud SQL instance and the
  Autopilot cluster take most of it.
- The Kubernetes provider is configured from the cluster that the same apply
  creates (`providers.tf`), so its resources wait for the cluster.

Without a domain: create the address first with
`tofu apply -target=google_compute_global_address.ingress`, then set `domain`
to `<address with dashes>.sslip.io`, for example `34-117-108-151.sslip.io`.
The two names then resolve to the address with no DNS records.

Then point DNS at the address:

```sh
tofu output ingress_address
```

Create A records for `calc.<domain>` and `auth.<domain>` with that address.
Google issues the certificate only after both names resolve to it and the
Gateway serves them. That took about ten minutes here; it can take up to an hour.

Other outputs: `registry` (where to push images), `cluster_name` and
`cluster_location` (for `gcloud container clusters get-credentials`),
`service_accounts`, `deploy_service_account` and
`github_workload_identity_provider` (for the GitHub Actions workflow).

## Destroy

```sh
kubectl delete -k deploy/k8s      # first, so the load balancer lets go of the address
cd deploy/tofu
tofu destroy
```

This removes everything except the state bucket. Some things stay behind
for a while:

- Google keeps a deleted workload identity pool for 30 days. Applying again
  in that time can fail on the same name.

## What costs money while it is up

- The Cloud SQL instance, all the time, whether used or not.
- The GKE Autopilot cluster fee, and the CPU and memory the pods request.
  The free tier of GKE covers the fee of one cluster per billing account.
- The load balancer's forwarding rule, once the Gateway exists, and its
  traffic.
- The static address, if it is reserved but not in use.
- Cloud Trace and Managed Service for Prometheus bill by volume: every trace with an
  error or over 1 s, 10 % of the rest, and a few metrics with fixed labels. The cost has not been measured ([B-16](../../docs/backlog.md)).
- Small amounts: Artifact Registry storage, Secret Manager versions, Pub/Sub
  messages, Cloud Logging above the free quota.
- Alert policies with a PromQL condition: Cloud Monitoring bills alerting by
  condition and by time series returned; five conditions with a few series
  each.
