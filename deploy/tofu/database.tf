resource "google_sql_database_instance" "main" {
  name = "calculator"
  # Same major version as compose.yaml.
  database_version = "POSTGRES_18"
  region           = var.region

  root_password       = random_password.postgres.result
  deletion_protection = var.deletion_protection

  settings {
    # PostgreSQL 16 and later default to Enterprise Plus, which has no small tiers.
    edition           = "ENTERPRISE"
    tier              = var.database_tier
    availability_type = "ZONAL"
    disk_type         = "PD_SSD"
    disk_size         = 10

    deletion_protection_enabled = var.deletion_protection

    ip_configuration {
      ipv4_enabled    = false
      private_network = google_compute_network.main.id
      # TLS is required; client certificates are not.
      ssl_mode = "ENCRYPTED_ONLY"
    }

    backup_configuration {
      enabled = false
    }
  }

  depends_on = [google_service_networking_connection.private_services]
}

# The databases, roles and schemas are created by the db-setup Job
# (db_setup.tf), not by google_sql_database and google_sql_user: users made
# through the API join cloudsqlsuperuser, and the instance has no address
# that OpenTofu itself can reach.

locals {
  database_host = google_sql_database_instance.main.private_ip_address

  # sslmode=require encrypts but does not check the server's certificate.
  database_urls = {
    for role in local.services :
    role => "postgres://${role}:${random_password.database[role].result}@${local.database_host}:5432/calculator?sslmode=require"
  }
}
