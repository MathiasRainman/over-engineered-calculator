package calculate

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
	"uuid"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/expr"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/settings"
)

func TestEvaluate(t *testing.T) {
	tests := []struct {
		name string
		req  api.CalculationRequest
		want events.CalculationPerformed
	}{
		{"defaults", api.CalculationRequest{Expression: "2*(3+4)^2"},
			events.CalculationPerformed{Canonical: "2 * (3 + 4)^2", Result: "98", Exact: true, AngleUnit: "radians", Precision: 34,
				Steps: []events.Step{{Text: "3 + 4", Value: "7", Exact: true}, {Text: "(3 + 4)^2", Value: "49", Exact: true}, {Text: "2 * (3 + 4)^2", Value: "98", Exact: true}}}},
		{"decimal, not binary, arithmetic", api.CalculationRequest{Expression: "0.1 + 0.2"},
			events.CalculationPerformed{Canonical: "0.1 + 0.2", Result: "0.3", Exact: true, AngleUnit: "radians", Precision: 34,
				Steps: []events.Step{{Text: "0.1 + 0.2", Value: "0.3", Exact: true}}}},
		{"degrees", api.CalculationRequest{Expression: "sin(30)", AngleUnit: new(api.Degrees)},
			events.CalculationPerformed{Canonical: "sin(30)", Result: "0.5", Exact: true, AngleUnit: "degrees", Precision: 34,
				Steps: []events.Step{{Text: "sin(30)", Value: "0.5", Exact: true}}}},
		{"explicit radians and precision", api.CalculationRequest{Expression: "sqrt(2)", AngleUnit: new(api.Radians), Precision: new(int32(10))},
			events.CalculationPerformed{Canonical: "sqrt(2)", Result: "1.414213562", AngleUnit: "radians", Precision: 10,
				Steps: []events.Step{{Text: "sqrt(2)", Value: "1.414213562", Exact: false}}}},
		{"a literal has no steps", api.CalculationRequest{Expression: "42"},
			events.CalculationPerformed{Canonical: "42", Result: "42", Exact: true, AngleUnit: "radians", Precision: 34}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := evaluate(context.Background(), tt.req, expr.DefaultOptions())
			if err != nil {
				t.Fatalf("evaluate: %v", err)
			}
			if got.ID[6]>>4 != 7 || got.CreatedAt.Location() != time.UTC || got.CreatedAt.Nanosecond()%1000 != 0 {
				t.Errorf("id %v, created_at %v: want a UUIDv7 and UTC microseconds", got.ID, got.CreatedAt)
			}
			tt.want.Expression = tt.req.Expression
			got.ID, got.CreatedAt = uuid.Nil(), time.Time{}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

func TestEvaluateGivesUpWhenTheContextEnds(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), -time.Second)
	defer cancel()
	if _, err := evaluate(ctx, api.CalculationRequest{Expression: "1 + 2"}, expr.DefaultOptions()); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want the context's error", err)
	}
}

// The runtime settings set the limits; the request sets precision and angle.
func TestLimitsFromSettings(t *testing.T) {
	if got := limits(settings.Defaults()); got != expr.DefaultOptions() {
		t.Fatalf("defaults give %+v", got)
	}
	s, err := settings.NewSnapshot(1, map[string]string{"calculate.max_length": "4", "calculate.max_factorial": "3"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = evaluate(context.Background(), api.CalculationRequest{Expression: "1 + 2"}, limits(s))
	if e, ok := errors.AsType[*expr.Error](err); !ok || e.Kind != expr.KindLimit {
		t.Errorf("length: %v, want a limit error", err)
	}
	_, err = evaluate(context.Background(), api.CalculationRequest{Expression: "4!"}, limits(s))
	if e, ok := errors.AsType[*expr.Error](err); !ok || e.Kind != expr.KindLimit {
		t.Errorf("factorial: %v, want a limit error", err)
	}
	if _, err := evaluate(context.Background(), api.CalculationRequest{Expression: "3!"}, limits(s)); err != nil {
		t.Errorf("3!: %v", err)
	}
}
