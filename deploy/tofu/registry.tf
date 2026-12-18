resource "google_artifact_registry_repository" "images" {
  repository_id = "calculator"
  location      = var.region
  format        = "DOCKER"
  description   = "Images of the services, pulled by digest."

  # Every build on main pushes the six images, tagged with the commit, and the
  # deploy workflow applies them by digest. A rollback re-runs the deploy job
  # of an earlier run, which applies that run's digests, so recent images must
  # stay whether or not they were ever deployed. A keep policy wins over the
  # delete policy, and an image that an index still references is not deleted.
  cleanup_policy_dry_run = false

  cleanup_policies {
    id     = "delete-older-than-30-days"
    action = "DELETE"
    condition {
      tag_state  = "ANY"
      older_than = "2592000s"
    }
  }

  # One build is up to three versions of a package (the index, the image and
  # its attestation), so 30 versions are at least the last ten builds.
  cleanup_policies {
    id     = "keep-last-ten-builds"
    action = "KEEP"
    most_recent_versions {
      keep_count = 30
    }
  }

  # The tag that deploy/k8s uses for a deploy by hand.
  cleanup_policies {
    id     = "keep-demo"
    action = "KEEP"
    condition {
      tag_state    = "TAGGED"
      tag_prefixes = ["demo"]
    }
  }

  depends_on = [google_project_service.enabled]
}
