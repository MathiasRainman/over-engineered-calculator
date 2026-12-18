# deploy/k8s

The Kubernetes manifests of the system on GKE Autopilot, as decided in
[ADR 0009](../../docs/adr/0009-deploy-to-gke-autopilot-with-opentofu.md).
Run `deploy/tofu` first: it creates the namespace, the Secrets, the service
accounts, the address and the certificate map these manifests use.

Everything that differs per installation is in `params.env`: project, image
registry and the two host names. `kustomization.yaml` copies the
values into the manifests. The image tag for a deploy by hand is in its
`images` list.

`keycloak/realm.json` is a copy of the one at the repository root, because
kustomize reads no file outside this directory. Change both together.

## From GitHub Actions

`.github/workflows/deploy.yml` is the usual way. After the gate passes on
`main` it builds the images, tags them with the commit, and shows in the
run's summary what would change in the cluster. The job that applies the
change waits until a reviewer of the environment `production` approves it.
The images are deployed by digest. The rest of this page is the same by
hand, which uses the tag `demo` instead.

## Build and push the images

One image per service, from the root of the repository:

```sh
REGISTRY=europe-north1-docker.pkg.dev/oec-mathias-test/calculator
gcloud auth configure-docker europe-north1-docker.pkg.dev
for service in gateway calculate history game config deadletter; do
  docker buildx build --platform linux/amd64 --build-arg CMD=$service \
    --build-arg VERSION=demo -t $REGISTRY/$service:demo --push .
done
```

## Apply

```sh
gcloud container clusters get-credentials calculator \
  --region europe-north1 --project oec-mathias-test
kubectl -n calculator delete job keycloak-setup --ignore-not-found
kubectl apply -k deploy/k8s
```

A Job cannot be changed in place, so the old `keycloak-setup` is deleted
first. Running it again is harmless.

After new images are pushed under the same tag, restart the services; each
pod pulls its image when it starts:

```sh
kubectl -n calculator rollout restart deployment \
  gateway calculate history game config deadletter
```

`gateway`, `calculate`, `history` and `game` run two replicas, in two zones
when there is room,
and a PodDisruptionBudget in `disruption.yaml` lets one of them be evicted at
a time. A rollout starts a
new pod before it stops an old one.

## Telemetry

`collector.yaml` is an OpenTelemetry collector that receives OTLP over HTTP
on port 4318 and sends traces to Cloud Trace and metrics to Managed Service
for Prometheus ([ADR 0012](../../docs/adr/0012-opentelemetry-in-every-service-with-dashboards-from-the-repo.md)).
Its image is the contrib build, pinned by digest. It acts as Google service
account `calc-collector`, which `deploy/tofu` creates with the Kubernetes
service account `collector`; run `deploy/tofu` first.

The `services` ConfigMap gives every service `OTEL_EXPORTER_OTLP_ENDPOINT`,
`OTEL_TRACES_SAMPLER_ARG=1` (every trace; the collector keeps errors, traces over 1 s and 10 % of the rest) and `LOG_TRACE_PROJECT` (from `PROJECT_ID`, so Cloud Logging links log
lines to traces). Environment variables are read at start: after the first
apply, restart the services (`kubectl -n calculator rollout restart
deployment gateway calculate history game config deadletter`).

The collector's configuration is a ConfigMap and a change does not restart
it by itself: change the `calculator/collector-config` annotation of its
Deployment in the same change, so the deploy restarts it, or run
`kubectl -n calculator rollout restart deployment collector`. It runs one
replica, since tail sampling needs every span of a trace in one collector.

`network-policy.yaml` lets only the six services reach the collector, and
lets the collector reach DNS, the metadata server and port 443 outside the
private ranges, which is where the Google APIs are.

If nothing arrives, read `kubectl -n calculator logs deploy/collector`: a
permission error means the Workload Identity binding or the APIs are missing.

## Watch it come up

```sh
kubectl -n calculator get pods --watch
kubectl -n calculator logs job/keycloak-setup --follow
kubectl -n calculator describe gateway calculator
```

Keycloak takes a few minutes on its first start. The other services restart
until Keycloak and `config` answer. The certificate is issued once both host
names resolve to the address; until then HTTPS fails.

`config` and `deadletter` are not public. Reach them with
`kubectl -n calculator port-forward svc/config 8081:8080`.

## Delete

```sh
kubectl delete -k deploy/k8s
```

Do this before `tofu destroy`, so the load balancer lets go of the address.
