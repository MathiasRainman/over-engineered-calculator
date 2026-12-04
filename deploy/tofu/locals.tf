locals {
  # The six Go services. Each gets a database role, a Google service account
  # and a Kubernetes service account of the same name.
  services = toset(["gateway", "calculate", "history", "game", "config", "deadletter"])

  # The services that run the config client (ADR 0010); config itself does not.
  config_clients = toset(["gateway", "calculate", "history", "game", "deadletter"])

  # Dead-letter sources (ADR 0011): consumer subscription = the topic it reads.
  # Everything dead-letter in Pub/Sub and IAM follows from this one map.
  dead_letter_sources = {
    "history-calculations" = "calculations"
    "game-calculations"    = "calculations"
  }

  # The same map as the DEAD_LETTER_SOURCES value of compose.yaml, for the
  # deadletter pod's environment (deploy/k8s).
  dead_letter_sources_env = join(",", [for sub, topic in local.dead_letter_sources : "${sub}=${topic}"])

  # Database roles: one per service, plus Keycloak, which owns its own database.
  database_roles = setunion(local.services, ["keycloak"])

  namespace = "calculator"

  calc_host = "calc.${var.domain}"
  auth_host = "auth.${var.domain}"
}
