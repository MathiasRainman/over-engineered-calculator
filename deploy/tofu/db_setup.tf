# The instance has only a private address, so the SQL that creates roles,
# databases and schemas runs inside the cluster as a Job, started by
# OpenTofu. It runs in its own namespace so that the postgres password never
# sits next to the services.

locals {
  db_setup_sql = templatefile("${path.module}/db_setup.sql", {
    roles    = sort(local.database_roles)
    services = sort(local.services)
  })
}

resource "kubernetes_namespace_v1" "db_setup" {
  metadata {
    name = "db-setup"
  }
}

resource "kubernetes_config_map_v1" "db_setup" {
  metadata {
    name      = "db-setup"
    namespace = kubernetes_namespace_v1.db_setup.metadata[0].name
  }

  data = {
    "setup.sql" = local.db_setup_sql
  }
}

resource "kubernetes_secret_v1" "db_setup" {
  metadata {
    name      = "db-setup"
    namespace = kubernetes_namespace_v1.db_setup.metadata[0].name
  }

  data = merge(
    {
      PGHOST     = local.database_host
      PGUSER     = "postgres"
      PGPASSWORD = random_password.postgres.result
      PGDATABASE = "postgres"
      PGSSLMODE  = "require"
    },
    { for role in local.database_roles : "PASSWORD_${upper(role)}" => random_password.database[role].result },
  )
}

resource "kubernetes_job_v1" "db_setup" {
  metadata {
    name      = "db-setup"
    namespace = kubernetes_namespace_v1.db_setup.metadata[0].name
  }

  spec {
    backoff_limit = 4

    template {
      metadata {}

      spec {
        restart_policy                  = "Never"
        automount_service_account_token = false

        container {
          name = "psql"
          # The same image as compose.yaml.
          image   = "postgres:18.7@sha256:64c8b0d31e4ab6ea665e8426ea406a94bf52de3c05b3a4a8bf713704eefa9328"
          command = ["psql", "-f", "/sql/setup.sql"]

          env_from {
            secret_ref {
              name = kubernetes_secret_v1.db_setup.metadata[0].name
            }
          }

          volume_mount {
            name       = "sql"
            mount_path = "/sql"
            read_only  = true
          }
        }

        volume {
          name = "sql"
          config_map {
            name = kubernetes_config_map_v1.db_setup.metadata[0].name
          }
        }
      }
    }
  }

  wait_for_completion = true

  timeouts {
    create = "10m"
    update = "10m"
  }

  # A Job cannot be changed once created; run it again whenever the SQL or a
  # password changes.
  lifecycle {
    replace_triggered_by = [
      kubernetes_config_map_v1.db_setup,
      kubernetes_secret_v1.db_setup,
    ]
  }
}
