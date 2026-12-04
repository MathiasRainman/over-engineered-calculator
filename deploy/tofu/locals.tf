locals {
  # The five Go services. Each gets a database role, a Google service account
  # and a Kubernetes service account of the same name.
  services = toset(["gateway", "calculate", "history", "game", "config"])

  # The services that run the config client (ADR 0010); config itself does not.
  config_clients = toset(["gateway", "calculate", "history", "game"])

  # Database roles: one per service, plus Keycloak, which owns its own database.
  database_roles = setunion(local.services, ["keycloak"])

  namespace = "calculator"

  calc_host = "calc.${var.domain}"
  auth_host = "auth.${var.domain}"
}
