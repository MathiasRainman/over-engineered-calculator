# Every secret is generated here, so it is in the OpenTofu state (ADR 0009):
# the state bucket must stay private. Secret Manager keeps the copy people
# read; the pods read the Kubernetes Secrets below.

resource "random_password" "postgres" {
  length  = 32
  special = false
}

# No special characters: the passwords go into URLs unescaped.
resource "random_password" "database" {
  for_each = local.database_roles

  length  = 32
  special = false
}

# 32 bytes, base64, as the gateway's SESSION_KEY requires.
resource "random_bytes" "session_key" {
  length = 32
}

resource "random_password" "oidc_client_secret" {
  length  = 40
  special = false
}

resource "random_password" "keycloak_admin" {
  length  = 24
  special = false
}

resource "random_password" "demo_user" {
  length  = 16
  special = false
}

locals {
  secret_values = merge(
    {
      "postgres-password"       = random_password.postgres.result
      "gateway-session-key"     = random_bytes.session_key.base64
      "oidc-client-secret"      = random_password.oidc_client_secret.result
      "keycloak-admin-password" = random_password.keycloak_admin.result
      "keycloak-demo-password"  = random_password.demo_user.result
    },
    { for role in local.database_roles : "database-password-${role}" => random_password.database[role].result },
  )
}

resource "google_secret_manager_secret" "generated" {
  # The names are written out: for_each may not iterate over secret values.
  for_each = setunion(
    ["postgres-password", "gateway-session-key", "oidc-client-secret", "keycloak-admin-password", "keycloak-demo-password"],
    [for role in local.database_roles : "database-password-${role}"],
  )

  secret_id = each.value

  replication {
    user_managed {
      replicas {
        location = var.region
      }
    }
  }

  depends_on = [google_project_service.enabled]
}

resource "google_secret_manager_secret_version" "generated" {
  for_each = google_secret_manager_secret.generated

  secret      = each.value.id
  secret_data = local.secret_values[each.key]
}

# The app namespace and the Secrets the pods read as environment variables.
# DATABASE_URL is a secret as a whole because it holds the password.

resource "kubernetes_namespace_v1" "app" {
  metadata {
    name = local.namespace
  }
}

# Only the gateway is a confidential OIDC client and keeps sessions.
locals {
  gateway_secrets = {
    OIDC_CLIENT_SECRET = random_password.oidc_client_secret.result
    SESSION_KEY        = random_bytes.session_key.base64
  }
}

resource "kubernetes_secret_v1" "service" {
  for_each = local.services

  metadata {
    name      = each.value
    namespace = kubernetes_namespace_v1.app.metadata[0].name
  }

  data = merge(
    { DATABASE_URL = local.database_urls[each.value] },
    { for k, v in local.gateway_secrets : k => v if each.value == "gateway" },
  )
}

# What the Keycloak server reads.
resource "kubernetes_secret_v1" "keycloak" {
  metadata {
    name      = "keycloak"
    namespace = kubernetes_namespace_v1.app.metadata[0].name
  }

  data = {
    KC_DB_URL                   = "jdbc:postgresql://${local.database_host}:5432/keycloak?sslmode=require"
    KC_DB_USERNAME              = "keycloak"
    KC_DB_PASSWORD              = random_password.database["keycloak"].result
    KC_BOOTSTRAP_ADMIN_USERNAME = "admin"
    KC_BOOTSTRAP_ADMIN_PASSWORD = random_password.keycloak_admin.result
  }
}

# What a one-shot set-up needs, as keycloak-setup in compose.yaml: the
# admin login, the web client's secret and the demo user's password.
resource "kubernetes_secret_v1" "keycloak_setup" {
  metadata {
    name      = "keycloak-setup"
    namespace = kubernetes_namespace_v1.app.metadata[0].name
  }

  data = {
    KEYCLOAK_ADMIN_USERNAME = "admin"
    KEYCLOAK_ADMIN_PASSWORD = random_password.keycloak_admin.result
    OIDC_CLIENT_SECRET      = random_password.oidc_client_secret.result
    DEMO_PASSWORD           = random_password.demo_user.result
  }
}
