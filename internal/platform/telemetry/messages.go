package telemetry

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
)

// traceparentHeader is the W3C header, and the message attribute, that carries a span.
const traceparentHeader = "traceparent"

// Traceparent returns the W3C traceparent of the span in ctx, or "" when
// there is none or telemetry is off. The outbox stores it with the event.
func Traceparent(ctx context.Context) string {
	carrier := propagation.MapCarrier{}
	otel.GetTextMapPropagator().Inject(ctx, carrier)
	return carrier[traceparentHeader]
}

// linkTo returns a link to the span a traceparent names, or none when it names none.
func linkTo(traceparent string) []trace.Link {
	if traceparent == "" {
		return nil
	}
	ctx := otel.GetTextMapPropagator().Extract(context.Background(), propagation.MapCarrier{traceparentHeader: traceparent})
	link := trace.LinkFromContext(ctx)
	if !link.SpanContext.IsValid() {
		return nil
	}
	return []trace.Link{link}
}

// StartPublish starts the relay's span for one outbox row: a new trace,
// linked to the span that wrote the row when traceparent names one.
func StartPublish(ctx context.Context, topic, eventID, traceparent string) (context.Context, trace.Span) {
	return tracer().Start(ctx, "send "+topic,
		trace.WithNewRoot(),
		trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithLinks(linkTo(traceparent)...),
		trace.WithAttributes(
			semconv.MessagingSystemGCPPubSub,
			semconv.MessagingOperationTypeSend,
			semconv.MessagingDestinationName(topic),
			attribute.String(events.AttrEventID, eventID),
		))
}

// StartConsumer starts the span of one message from subscription: a new
// trace, linked to the span in the message's traceparent attribute when it
// has one. Ctx's own span, if any, is not its parent.
func StartConsumer(ctx context.Context, subscription string, attrs map[string]string) (context.Context, trace.Span) {
	return tracer().Start(ctx, "process "+subscription,
		trace.WithNewRoot(),
		trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithLinks(linkTo(attrs[events.AttrTraceparent])...),
		trace.WithAttributes(
			semconv.MessagingSystemGCPPubSub,
			semconv.MessagingOperationTypeProcess,
			semconv.MessagingDestinationSubscriptionName(subscription),
			attribute.String(events.AttrEventID, attrs[events.AttrEventID]),
			attribute.String(events.AttrType, attrs[events.AttrType]),
		))
}

// End sets the outcome, and the error when there is one, and ends span.
// The error text is the handler's own, never a payload.
func End(span trace.Span, outcome string, err error) {
	if outcome != "" {
		span.SetAttributes(attribute.String(LabelOutcome, outcome))
	}
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
	}
	span.End()
}
