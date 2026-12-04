# GitHub Actions signs in without a key: its OIDC token is exchanged for the
# deploy service account, but only for the main branch of one repository.

resource "google_iam_workload_identity_pool" "github" {
  workload_identity_pool_id = "github"
  display_name              = "GitHub Actions"

  depends_on = [google_project_service.enabled]
}

resource "google_iam_workload_identity_pool_provider" "github" {
  workload_identity_pool_id          = google_iam_workload_identity_pool.github.workload_identity_pool_id
  workload_identity_pool_provider_id = "github"
  display_name                       = "GitHub Actions"

  attribute_mapping = {
    "google.subject"       = "assertion.sub"
    "attribute.repository" = "assertion.repository"
    "attribute.ref"        = "assertion.ref"
  }
  attribute_condition = "assertion.repository == \"${var.github_repository}\" && assertion.ref == \"refs/heads/main\""

  oidc {
    issuer_uri = "https://token.actions.githubusercontent.com"
  }
}

resource "google_service_account" "deploy" {
  account_id   = "calc-deploy"
  display_name = "Deploy from GitHub Actions"

  depends_on = [google_project_service.enabled]
}

resource "google_service_account_iam_member" "deploy_from_github" {
  service_account_id = google_service_account.deploy.name
  role               = "roles/iam.workloadIdentityUser"
  member             = "principalSet://iam.googleapis.com/${google_iam_workload_identity_pool.github.name}/attribute.repository/${var.github_repository}"
}

# The deploy identity runs tofu apply on this code, which creates service
# accounts and grants roles, so it can give itself any role anyway. Owner
# says that plainly instead of a long list that is no real limit.
resource "google_project_iam_member" "deploy_owner" {
  project = var.project_id
  role    = "roles/owner"
  member  = google_service_account.deploy.member
}
