# The collector (deploy/k8s/collector.yaml) sends traces to Cloud Trace and
# metrics to Managed Service for Prometheus. It has its own Google service
# account, bound to the Kubernetes service account `collector` in the app
# namespace in the same way as the services in identities.tf.

resource "google_service_account" "collector" {
  account_id   = "calc-collector"
  display_name = "Telemetry collector"

  depends_on = [google_project_service.enabled]
}

resource "kubernetes_service_account_v1" "collector" {
  metadata {
    name      = "collector"
    namespace = kubernetes_namespace_v1.app.metadata[0].name
    annotations = {
      "iam.gke.io/gcp-service-account" = google_service_account.collector.email
    }
  }
}

resource "google_service_account_iam_member" "collector_workload_identity" {
  service_account_id = google_service_account.collector.name
  role               = "roles/iam.workloadIdentityUser"
  member             = "serviceAccount:${var.project_id}.svc.id.goog[${local.namespace}/collector]"

  # The identity pool exists once the cluster does.
  depends_on = [google_container_cluster.main]
}

resource "google_project_iam_member" "collector_writes" {
  for_each = toset(["roles/cloudtrace.agent", "roles/monitoring.metricWriter"])

  project = var.project_id
  role    = each.value
  member  = google_service_account.collector.member
}
