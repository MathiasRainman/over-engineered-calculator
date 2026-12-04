resource "google_pubsub_topic" "calculations" {
  name = "calculations"

  depends_on = [google_project_service.enabled]
}

locals {
  # The topic resources the sources may read.
  source_topic_ids = { calculations = google_pubsub_topic.calculations.id }
}

# One consumer subscription per source, forwarding to its dead-letter topic
# after 5 attempts, retried 10 s to 10 min apart (ADR 0011).
resource "google_pubsub_subscription" "source" {
  for_each = local.dead_letter_sources

  name                 = each.key
  topic                = local.source_topic_ids[each.value]
  ack_deadline_seconds = 30

  # Never delete it for lack of a subscriber; the default is after 31 days.
  expiration_policy {
    ttl = ""
  }

  dead_letter_policy {
    dead_letter_topic     = google_pubsub_topic.dead[each.key].id
    max_delivery_attempts = 5
  }

  retry_policy {
    minimum_backoff = "10s"
    maximum_backoff = "600s"
  }
}

# The dead-letter topic of each source.
resource "google_pubsub_topic" "dead" {
  for_each = local.dead_letter_sources

  name = "${each.key}-dead"

  depends_on = [google_project_service.enabled]
}

# What deadletter reads. No dead-letter policy: a dead letter is never
# dead-lettered.
resource "google_pubsub_subscription" "dead" {
  for_each = local.dead_letter_sources

  name                 = "deadletter-${each.key}-dead"
  topic                = google_pubsub_topic.dead[each.key].id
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
