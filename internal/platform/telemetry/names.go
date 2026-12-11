package telemetry

import "strings"

// Metric is a registered metric: its name, unit and whether it is a histogram.
type Metric struct {
	Name      string
	Unit      string
	Histogram bool
}

// Metrics lists every metric the services register. TestMetricsAreRegistered
// keeps it equal to what the instruments produce.
func Metrics() []Metric {
	return []Metric{
		{MetricHTTPDuration, "s", true},
		{MetricOutboxAge, "s", false},
		{MetricOutboxRows, "{row}", false},
		{MetricConsumed, "{message}", false},
		{MetricDeliveryAttempt, "{attempt}", true},
		{MetricSettingsVersion, "{version}", false},
		{MetricWasmDuration, "s", true},
		{MetricDeadReceived, "{message}", false},
		{MetricDeadRows, "{message}", false},
		{MetricDeadAge, "s", false},
	}
}

// PrometheusSeries returns the series names Prometheus shows for the
// registered metrics: dots become underscores, a unit of seconds is appended
// unless the name ends in it, and a histogram has _bucket, _count and _sum.
func PrometheusSeries() []string {
	var names []string
	for _, metric := range Metrics() {
		name := strings.ReplaceAll(metric.Name, ".", "_")
		if metric.Unit == "s" && !strings.HasSuffix(name, "_seconds") {
			name += "_seconds"
		}
		if !metric.Histogram {
			names = append(names, name)
			continue
		}
		names = append(names, name+"_bucket", name+"_count", name+"_sum")
	}
	return names
}
