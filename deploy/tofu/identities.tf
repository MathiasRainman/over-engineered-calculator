# One Google service account per service, used by the pods through Workload
# Identity Federation for GKE: the Kubernetes service account of the same
# name in the app namespace may act as it.

resource "google_service_account" "service" {
  for_each = local.services

  account_id   = "calc-${each.value}"
  display_name = "Service ${each.value}"

  depends_on = [google_project_service.enabled]
}

resource "kubernetes_service_account_v1" "service" {
  for_each = local.services

  metadata {
    name      = each.value
    namespace = kubernetes_namespace_v1.app.metadata[0].name
    annotations = {
      "iam.gke.io/gcp-service-account" = google_service_account.service[each.value].email
    }
  }
}

resource "google_service_account_iam_member" "workload_identity" {
  for_each = local.services

  service_account_id = google_service_account.service[each.value].name
  role               = "roles/iam.workloadIdentityUser"
  member             = "serviceAccount:${var.project_id}.svc.id.goog[${local.namespace}/${each.value}]"

  # The identity pool exists once the cluster does.
  depends_on = [google_container_cluster.main]
}

# Publishers. The client looks the topic up before publishing
# (internal/platform/pubsub), which needs pubsub.topics.get: roles/pubsub.viewer.

resource "google_pubsub_topic_iam_member" "calculate_publishes" {
  for_each = toset(["roles/pubsub.publisher", "roles/pubsub.viewer"])

  topic  = google_pubsub_topic.calculations.id
  role   = each.value
  member = google_service_account.service["calculate"].member
}

resource "google_pubsub_topic_iam_member" "config_publishes" {
  for_each = toset(["roles/pubsub.publisher", "roles/pubsub.viewer"])

  topic  = google_pubsub_topic.config_changed.id
  role   = each.value
  member = google_service_account.service["config"].member
}

# Consumers: each reads its own subscription, looked up first
# (pubsub.subscriptions.get).

resource "google_pubsub_subscription_iam_member" "history_consumes" {
  for_each = toset(["roles/pubsub.subscriber", "roles/pubsub.viewer"])

  subscription = google_pubsub_subscription.history_calculations.id
  role         = each.value
  member       = google_service_account.service["history"].member
}

resource "google_pubsub_subscription_iam_member" "game_consumes" {
  for_each = toset(["roles/pubsub.subscriber", "roles/pubsub.viewer"])

  subscription = google_pubsub_subscription.game_calculations.id
  role         = each.value
  member       = google_service_account.service["game"].member
}

# The config client (internal/platform/settings) gets the topic
# config-changed, creates a subscription named config-changed-<service>-<random>,
# pulls from it and deletes it on shutdown. On the topic that needs
# pubsub.topics.get and pubsub.topics.attachSubscription.

resource "google_pubsub_topic_iam_member" "config_client_viewer" {
  for_each = local.config_clients

  topic  = google_pubsub_topic.config_changed.id
  role   = "roles/pubsub.viewer"
  member = google_service_account.service[each.value].member
}

resource "google_pubsub_topic_iam_member" "config_client_attach" {
  for_each = local.config_clients

  topic  = google_pubsub_topic.config_changed.id
  role   = "roles/pubsub.subscriber"
  member = google_service_account.service[each.value].member
}

# Creating, pulling from and deleting a subscription whose name is not known
# in advance can only be granted on the project: Pub/Sub does not support IAM
# conditions on resource names. So these four can also pull from and delete
# every other subscription in the project, history-calculations and
# game-calculations included.
resource "google_project_iam_custom_role" "config_client" {
  role_id     = "calculatorConfigClient"
  title       = "Config client subscription"
  description = "Create, pull from and delete a per-replica subscription on config-changed (ADR 0010)."
  permissions = [
    "pubsub.subscriptions.create",
    "pubsub.subscriptions.consume",
    "pubsub.subscriptions.delete",
  ]

  depends_on = [google_project_service.enabled]
}

resource "google_project_iam_member" "config_client" {
  for_each = local.config_clients

  project = var.project_id
  role    = google_project_iam_custom_role.config_client.id
  member  = google_service_account.service[each.value].member
}
