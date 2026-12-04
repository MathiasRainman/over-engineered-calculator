# One global address and one certificate map for both host names. The
# Gateway in deploy/k8s names them: spec.addresses NamedAddress
# "calculator-ingress" and the annotation networking.gke.io/certmap: calculator.

resource "google_compute_global_address" "ingress" {
  name = "calculator-ingress"

  depends_on = [google_project_service.enabled]
}

# Load balancer authorization: Google issues the certificate once both
# names resolve to the address above and the load balancer serves them.
resource "google_certificate_manager_certificate" "web" {
  name = "calculator"

  managed {
    domains = [local.calc_host, local.auth_host]
  }

  depends_on = [google_project_service.enabled]
}

resource "google_certificate_manager_certificate_map" "web" {
  name = "calculator"

  depends_on = [google_project_service.enabled]
}

resource "google_certificate_manager_certificate_map_entry" "calc" {
  name         = "calc"
  map          = google_certificate_manager_certificate_map.web.name
  hostname     = local.calc_host
  certificates = [google_certificate_manager_certificate.web.id]
}

resource "google_certificate_manager_certificate_map_entry" "auth" {
  name         = "auth"
  map          = google_certificate_manager_certificate_map.web.name
  hostname     = local.auth_host
  certificates = [google_certificate_manager_certificate.web.id]
}
