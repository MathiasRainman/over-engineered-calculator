package telemetry

import (
	"context"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// The only metric label names. The service and the replica are resource
// attributes (service.name, service.instance.id), never labels. A user id,
// event id, expression or path is never a label.
const (
	LabelRoute        = "http.route"
	LabelMethod       = "http.request.method"
	LabelStatus       = "http.response.status_code"
	LabelSubscription = "subscription"
	LabelOutcome      = "outcome"
	LabelOperation    = "operation"
	LabelSource       = "source_subscription"
	LabelType         = "type"
)

// The metric names, as registered.
const (
	MetricHTTPDuration    = "http.server.request.duration"
	MetricOutboxAge       = "outbox_oldest_age_seconds"
	MetricOutboxRows      = "outbox_rows"
	MetricConsumed        = "consumer_messages_total"
	MetricDeliveryAttempt = "consumer_delivery_attempt"
	MetricSettingsVersion = "settings_version"
	MetricWasmDuration    = "game_wasm_call_duration_seconds"
	MetricDeadReceived    = "deadletter_received_total"
	MetricDeadRows        = "deadletter_dead_rows"
	MetricDeadAge         = "deadletter_oldest_dead_age_seconds"
)

// durationBuckets are the default buckets of every duration histogram, in
// seconds: those of the Prometheus clients.
var durationBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

// attemptBuckets count deliveries up to the dead-letter policy's five (ADR 0011).
var attemptBuckets = []float64{1, 2, 3, 4, 5}

func meter() metric.Meter { return otel.Meter(scope) }

// report passes an instrument error to the global error handler; the instrument still works.
func report(err error) {
	if err != nil {
		otel.Handle(err)
	}
}

func durationHistogram(name, desc string) metric.Float64Histogram {
	hist, err := meter().Float64Histogram(name, metric.WithUnit("s"), metric.WithDescription(desc),
		metric.WithExplicitBucketBoundaries(durationBuckets...))
	report(err)
	return hist
}

// httpMetrics are the request rate, errors and duration by route, method and status.
type httpMetrics struct {
	duration metric.Float64Histogram
}

func newHTTPMetrics() httpMetrics {
	return httpMetrics{duration: durationHistogram(MetricHTTPDuration, "Duration of HTTP requests served, by route pattern.")}
}

func (met httpMetrics) record(ctx context.Context, route, method string, status int, elapsed time.Duration) {
	met.duration.Record(ctx, elapsed.Seconds(), metric.WithAttributes(
		attribute.String(LabelRoute, route),
		attribute.String(LabelMethod, method),
		attribute.Int(LabelStatus, status),
	))
}

// Outbox records the outbox's size and the age of its oldest row.
type Outbox struct {
	age  metric.Float64Gauge
	rows metric.Int64Gauge
}

// NewOutbox returns the outbox gauges.
func NewOutbox() *Outbox {
	age, err := meter().Float64Gauge(MetricOutboxAge, metric.WithUnit("s"),
		metric.WithDescription("Age of the oldest outbox row at the relay's last poll; 0 when empty."))
	report(err)
	rows, err := meter().Int64Gauge(MetricOutboxRows, metric.WithUnit("{row}"),
		metric.WithDescription("Rows in the outbox at the relay's last poll."))
	report(err)
	return &Outbox{age: age, rows: rows}
}

// Enabled reports whether a reading would go anywhere, so the relay can skip the query.
func (box *Outbox) Enabled(ctx context.Context) bool {
	return Enabled() && box.rows.Enabled(ctx)
}

// Record sets both gauges.
func (box *Outbox) Record(ctx context.Context, rows int64, oldest time.Duration) {
	box.rows.Record(ctx, rows)
	box.age.Record(ctx, oldest.Seconds())
}

// Consumed counts the messages of one subscription by outcome, with their delivery attempt.
type Consumed struct {
	subscription string
	messages     metric.Int64Counter
	attempts     metric.Int64Histogram
}

// NewConsumed returns the consumer metrics of subscription.
func NewConsumed(subscription string) *Consumed {
	messages, err := meter().Int64Counter(MetricConsumed, metric.WithUnit("{message}"),
		metric.WithDescription("Messages handled, by subscription and outcome."))
	report(err)
	attempts, err := meter().Int64Histogram(MetricDeliveryAttempt, metric.WithUnit("{attempt}"),
		metric.WithDescription("Pub/Sub's delivery attempt of each message handled, by subscription and outcome."),
		metric.WithExplicitBucketBoundaries(attemptBuckets...))
	report(err)
	return &Consumed{subscription: subscription, messages: messages, attempts: attempts}
}

// Record counts one message; attempt 0, a subscription without a dead-letter policy, is not recorded as an attempt.
func (con *Consumed) Record(ctx context.Context, outcome string, attempt int) {
	labels := metric.WithAttributes(attribute.String(LabelSubscription, con.subscription), attribute.String(LabelOutcome, outcome))
	con.messages.Add(ctx, 1, labels)
	if attempt > 0 {
		con.attempts.Record(ctx, int64(attempt), labels)
	}
}

// SettingsVersion is the runtime settings version this replica holds.
type SettingsVersion struct {
	gauge metric.Int64Gauge
}

// NewSettingsVersion returns the settings version gauge.
func NewSettingsVersion() *SettingsVersion {
	gauge, err := meter().Int64Gauge(MetricSettingsVersion, metric.WithUnit("{version}"),
		metric.WithDescription("Runtime settings version applied by this replica."))
	report(err)
	return &SettingsVersion{gauge: gauge}
}

// Record sets the version.
func (ver *SettingsVersion) Record(ctx context.Context, version int64) {
	ver.gauge.Record(ctx, version)
}

// WasmCalls is the duration of calls into the game's WebAssembly module by operation.
type WasmCalls struct {
	duration metric.Float64Histogram
}

// NewWasmCalls returns the wasm call histogram.
func NewWasmCalls() *WasmCalls {
	return &WasmCalls{duration: durationHistogram(MetricWasmDuration, "Duration of calls into the magnitude WebAssembly module, by operation.")}
}

// Record adds one call of operation.
func (calls *WasmCalls) Record(ctx context.Context, operation string, elapsed time.Duration) {
	calls.duration.Record(ctx, elapsed.Seconds(), metric.WithAttributes(attribute.String(LabelOperation, operation)))
}

// DeadLetters counts new dead letters and records those still `dead` (ADR 0011).
type DeadLetters struct {
	received metric.Int64Counter
	rows     metric.Int64Gauge
	age      metric.Float64Gauge
}

// NewDeadLetters returns the dead-letter metrics.
func NewDeadLetters() *DeadLetters {
	received, err := meter().Int64Counter(MetricDeadReceived, metric.WithUnit("{message}"),
		metric.WithDescription("Dead letters stored, by source subscription and event type; a redelivery is not counted."))
	report(err)
	rows, err := meter().Int64Gauge(MetricDeadRows, metric.WithUnit("{message}"),
		metric.WithDescription("Dead letters with status dead at the relay's last poll."))
	report(err)
	age, err := meter().Float64Gauge(MetricDeadAge, metric.WithUnit("s"),
		metric.WithDescription("Age of the oldest dead letter with status dead at the relay's last poll; 0 when none."))
	report(err)
	return &DeadLetters{received: received, rows: rows, age: age}
}

// Received counts one new dead letter of source with eventType, which the caller bounds to known types.
func (dead *DeadLetters) Received(ctx context.Context, source, eventType string) {
	dead.received.Add(ctx, 1, metric.WithAttributes(attribute.String(LabelSource, source), attribute.String(LabelType, eventType)))
}

// Enabled reports whether a reading would go anywhere, so the relay can skip the query.
func (dead *DeadLetters) Enabled(ctx context.Context) bool {
	return Enabled() && dead.rows.Enabled(ctx)
}

// Record sets the number of dead letters waiting and the age of the oldest.
func (dead *DeadLetters) Record(ctx context.Context, rows int64, oldest time.Duration) {
	dead.rows.Record(ctx, rows)
	dead.age.Record(ctx, oldest.Seconds())
}
