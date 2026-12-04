resource "google_artifact_registry_repository" "images" {
  repository_id = "calculator"
  location      = var.region
  format        = "DOCKER"
  description   = "Images of the services, pulled by digest."

  depends_on = [google_project_service.enabled]
}
