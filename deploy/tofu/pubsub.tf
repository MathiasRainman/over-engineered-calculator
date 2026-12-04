resource "google_pubsub_topic" "calculations" {
  name = "calculations"

  depends_on = [google_project_service.enabled]
}

resource "google_pubsub_subscription" "history_calculations" {
  name                 = "history-calculations"
  topic                = google_pubsub_topic.calculations.id
  ack_deadline_seconds = 30

  # Never delete it for lack of a subscriber; the default is after 31 days.
  expiration_policy {
    ttl = ""
  }
}

resource "google_pubsub_subscription" "game_calculations" {
  name                 = "game-calculations"
  topic                = google_pubsub_topic.calculations.id
  ack_deadline_seconds = 30

  expiration_policy {
    ttl = ""
  }
}

resource "google_pubsub_topic" "config_changed" {
  name = "config-changed"

  depends_on = [google_project_service.enabled]
}

# One subscription per service that reads settings (ADR 0010), made here and
# never by a service. It does not expire and keeps an event for 10 minutes.
resource "google_pubsub_subscription" "config_changed" {
  for_each = local.config_clients

  name                       = "config-changed-${each.value}"
  topic                      = google_pubsub_topic.config_changed.id
  ack_deadline_seconds       = 10
  message_retention_duration = "600s"

  expiration_policy {
    ttl = ""
  }
}
