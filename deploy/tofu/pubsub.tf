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

# Each replica's config client creates its own subscription here at start
# (ADR 0010); OpenTofu creates none.
resource "google_pubsub_topic" "config_changed" {
  name = "config-changed"

  depends_on = [google_project_service.enabled]
}
