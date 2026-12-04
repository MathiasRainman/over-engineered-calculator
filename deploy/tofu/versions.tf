terraform {
  required_version = ">= 1.10"

  # The bucket is created by hand before the first init (README, "Bootstrap")
  # and given with -backend-config="bucket=...".
  backend "gcs" {
    prefix = "over-engineered-calculator"
  }

  required_providers {
    google = {
      source  = "hashicorp/google"
      version = "8.12.0"
    }
    kubernetes = {
      source  = "hashicorp/kubernetes"
      version = "3.6.0"
    }
    random = {
      source  = "hashicorp/random"
      version = "3.9.1"
    }
  }
}
