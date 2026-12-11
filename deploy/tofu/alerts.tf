# The Prometheus rule files in deploy/observability/alerts are the one source
# of the alert rules (ADR 0012). Each alerting rule becomes a Cloud Monitoring
# alert policy with a PromQL condition, which reads the same series that the
# collector writes to Managed Service for Prometheus and the series GKE
# reports. Nothing runs in the cluster for it.

locals {
  alert_rule_dir = "${path.module}/../observability/alerts"

  alert_rule_groups = flatten([
    for file in sort(fileset(local.alert_rule_dir, "*.yaml")) :
    yamldecode(file("${local.alert_rule_dir}/${file}")).groups
  ])

  # Keyed by alert name. A rule without `alert` (a recording rule) or a name
  # used twice stops the plan, so no rule is left out without notice.
  alert_rules = {
    for entry in flatten([
      for group in local.alert_rule_groups : [
        for rule in group.rules : merge(rule, {
          group    = group.name
          for_text = try(rule["for"], "0s")
        })
      ]
    ]) : entry.alert => entry
  }

  # Prometheus `for` as seconds. Only one number and one unit, such as 5m;
  # anything else stops the plan.
  duration_unit_seconds = { s = 1, m = 60, h = 3600 }

  # The rule's `severity` label as the policy's severity; another value stops
  # the plan.
  alert_severity = {
    page   = "CRITICAL"
    ticket = "WARNING"
  }
}

# Set only when alert_email is given; without it the policies exist and
# notify nobody.
resource "google_monitoring_notification_channel" "email" {
  count = nonsensitive(var.alert_email == null) ? 0 : 1

  display_name = "Calculator alerts"
  type         = "email"
  labels = {
    email_address = var.alert_email
  }

  depends_on = [google_project_service.enabled]
}

resource "google_monitoring_alert_policy" "rule" {
  for_each = local.alert_rules

  display_name          = each.key
  combiner              = "OR"
  severity              = local.alert_severity[each.value.labels.severity]
  notification_channels = google_monitoring_notification_channel.email[*].id

  conditions {
    display_name = each.key

    condition_prometheus_query_language {
      query = trimspace(each.value.expr)
      duration = format("%ds",
        tonumber(regex("^([0-9]+)([smh])$", each.value.for_text)[0]) *
        local.duration_unit_seconds[regex("^([0-9]+)([smh])$", each.value.for_text)[1]]
      )
      labels     = each.value.labels
      rule_group = each.value.group
      alert_rule = each.key
      # The gate (tools/obscheck) already checks that every series a rule names
      # is registered; a series nobody has written yet must not fail the apply.
      disable_metric_validation = true
    }
  }

  documentation {
    # {{ $labels.name }} in a rule is ${metric.label.name} in Cloud Monitoring.
    subject   = replace(each.value.annotations.summary, "/\\{\\{ *\\$labels\\.([a-zA-Z0-9_]+) *\\}\\}/", "$${metric.label.$1}")
    content   = "Rule ${each.key} in deploy/observability/alerts (group ${each.value.group})."
    mime_type = "text/markdown"
  }

  depends_on = [google_project_service.enabled]
}
