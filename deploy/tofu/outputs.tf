output "ingress_address" {
  description = "Point A records for calc.<domain> and auth.<domain> here."
  value       = google_compute_global_address.ingress.address
}

output "ingress_address_name" {
  description = "The address's name, for the Gateway's spec.addresses."
  value       = google_compute_global_address.ingress.name
}

output "certificate_map" {
  description = "For the Gateway annotation networking.gke.io/certmap."
  value       = google_certificate_manager_certificate_map.web.name
}

output "hosts" {
  value = {
    calc = local.calc_host
    auth = local.auth_host
  }
}

output "registry" {
  description = "Image path prefix: <registry>/<service>@sha256:..."
  value       = "${var.region}-docker.pkg.dev/${var.project_id}/${google_artifact_registry_repository.images.repository_id}"
}

output "cluster_name" {
  value = google_container_cluster.main.name
}

output "cluster_location" {
  value = google_container_cluster.main.location
}

output "namespace" {
  value = kubernetes_namespace_v1.app.metadata[0].name
}

output "database_private_address" {
  value = local.database_host
}

output "service_accounts" {
  description = "Google service account of each service, keyed by service."
  value       = { for s in local.services : s => google_service_account.service[s].email }
}

output "deploy_service_account" {
  value = google_service_account.deploy.email
}

output "github_workload_identity_provider" {
  description = "For google-github-actions/auth's workload_identity_provider."
  value       = google_iam_workload_identity_pool_provider.github.name
}
