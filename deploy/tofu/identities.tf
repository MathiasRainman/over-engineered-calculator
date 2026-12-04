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

  subscription = google_pubsub_subscription.source["history-calculations"].id
  role         = each.value
  member       = google_service_account.service["history"].member
}

resource "google_pubsub_subscription_iam_member" "game_consumes" {
  for_each = toset(["roles/pubsub.subscriber", "roles/pubsub.viewer"])

  subscription = google_pubsub_subscription.source["game-calculations"].id
  role         = each.value
  member       = google_service_account.service["game"].member
}

# The config client (internal/platform/settings) reads its service's own
# subscription on config-changed, looked up first (pubsub.subscriptions.get).

resource "google_pubsub_subscription_iam_member" "config_consumes" {
  for_each = {
    for pair in setproduct(local.config_clients, ["roles/pubsub.subscriber", "roles/pubsub.viewer"]) :
    "${pair[0]}-${pair[1]}" => { service = pair[0], role = pair[1] }
  }

  subscription = google_pubsub_subscription.config_changed[each.value.service].id
  role         = each.value.role
  member       = google_service_account.service[each.value.service].member
}

# Forwarding (ADR 0011): the Pub/Sub service agent publishes to each
# dead-letter topic and acks on each source subscription.

locals {
  pubsub_agent = "serviceAccount:service-${data.google_project.this.number}@gcp-sa-pubsub.iam.gserviceaccount.com"
}

resource "google_pubsub_topic_iam_member" "agent_forwards" {
  for_each = local.dead_letter_sources

  topic  = google_pubsub_topic.dead[each.key].id
  role   = "roles/pubsub.publisher"
  member = local.pubsub_agent
}

resource "google_pubsub_subscription_iam_member" "agent_acks" {
  for_each = local.dead_letter_sources

  subscription = google_pubsub_subscription.source[each.key].id
  role         = "roles/pubsub.subscriber"
  member       = local.pubsub_agent
}

# deadletter reads only its own dead-letter subscriptions, looked up first
# (pubsub.subscriptions.get).

resource "google_pubsub_subscription_iam_member" "deadletter_consumes" {
  for_each = {
    for pair in setproduct(keys(local.dead_letter_sources), ["roles/pubsub.subscriber", "roles/pubsub.viewer"]) :
    "${pair[0]}-${pair[1]}" => { source = pair[0], role = pair[1] }
  }

  subscription = google_pubsub_subscription.dead[each.value.source].id
  role         = each.value.role
  member       = google_service_account.service["deadletter"].member
}

# Replay: deadletter's relay publishes to the topic of each source.

resource "google_pubsub_topic_iam_member" "deadletter_replays" {
  for_each = {
    for pair in setproduct(toset(values(local.dead_letter_sources)), ["roles/pubsub.publisher", "roles/pubsub.viewer"]) :
    "${pair[0]}-${pair[1]}" => { topic = pair[0], role = pair[1] }
  }

  topic  = local.source_topic_ids[each.value.topic]
  role   = each.value.role
  member = google_service_account.service["deadletter"].member
}
