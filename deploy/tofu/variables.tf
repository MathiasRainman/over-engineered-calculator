variable "project_id" {
  description = "The Google Cloud project that holds everything."
  type        = string
}

variable "region" {
  description = "Region of the cluster, the database and the registry."
  type        = string
  default     = "europe-north1"
}

variable "domain" {
  description = "The domain under which calc.<domain> and auth.<domain> are served, for example example.com."
  type        = string
}

variable "github_repository" {
  description = "The GitHub repository, owner/name, whose main branch may deploy."
  type        = string
  default     = "MathiasRainman/over-engineered-calculator"
}

variable "deletion_protection" {
  description = "Block deleting the cluster and the database. Off, so that tofu destroy removes everything."
  type        = bool
  default     = false
}

variable "database_tier" {
  description = "Cloud SQL machine type."
  type        = string
  # db-f1-micro allows 25 connections; five pools and Keycloak can use more.
  default = "db-g1-small"
}

variable "demo_password" {
  description = "Password of the demo user. Known on purpose, as in compose.yaml, so that anyone with the link can log in."
  type        = string
  default     = "demo"
}
