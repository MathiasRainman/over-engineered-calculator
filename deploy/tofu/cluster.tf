# The nodes run as their own account instead of the Compute Engine default,
# which may hold Editor on the project.
resource "google_service_account" "nodes" {
  account_id   = "calc-gke-nodes"
  display_name = "GKE nodes"

  depends_on = [google_project_service.enabled]
}

resource "google_project_iam_member" "nodes_default" {
  project = var.project_id
  role    = "roles/container.defaultNodeServiceAccount"
  member  = google_service_account.nodes.member
}

resource "google_artifact_registry_repository_iam_member" "nodes_pull" {
  location   = google_artifact_registry_repository.images.location
  repository = google_artifact_registry_repository.images.name
  role       = "roles/artifactregistry.reader"
  member     = google_service_account.nodes.member
}

# Autopilot always has Workload Identity Federation for GKE turned on; its
# pool is <project>.svc.id.goog.
resource "google_container_cluster" "main" {
  name             = "calculator"
  location         = var.region
  enable_autopilot = true

  network    = google_compute_network.main.id
  subnetwork = google_compute_subnetwork.main.id

  ip_allocation_policy {
    cluster_secondary_range_name  = "pods"
    services_secondary_range_name = "services"
  }

  release_channel {
    channel = "REGULAR"
  }

  gateway_api_config {
    channel = "CHANNEL_STANDARD"
  }

  cluster_autoscaling {
    auto_provisioning_defaults {
      service_account = google_service_account.nodes.email
      oauth_scopes    = ["https://www.googleapis.com/auth/cloud-platform"]
    }
  }

  deletion_protection = var.deletion_protection

  depends_on = [
    google_project_iam_member.nodes_default,
  ]
}
