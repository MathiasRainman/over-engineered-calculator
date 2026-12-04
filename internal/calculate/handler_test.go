package calculate

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/api/calculateapi"
	"github.com/MathiasRainman/over-engineered-calculator/internal/expr"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/settings"
)

// defaults is a settings source at the catalogue's defaults.
type defaults struct{}

func (defaults) Snapshot() *settings.Snapshot { return settings.Defaults() }

// create calls the handler without a database; only requests that fail before the outbox write may use it.
func create(t *testing.T, body api.CalculationRequest) calculateapi.CreateCalculationResponseObject {
	t.Helper()
	ctx := logging.WithRequestID(context.Background(), "req-1")
	resp, err := NewHandler(nil, defaults{}, nil).CreateCalculation(ctx, calculateapi.CreateCalculationRequestObject{Body: &body})
	if err != nil {
		t.Fatalf("CreateCalculation: %v", err)
	}
	return resp
}

func TestHandlerValidation(t *testing.T) {
	for _, tt := range []struct {
		body  api.CalculationRequest
		field string
	}{
		{api.CalculationRequest{Expression: "1", Precision: new(int32(0))}, "precision"},
		{api.CalculationRequest{Expression: "1", Precision: new(int32(101))}, "precision"},
		{api.CalculationRequest{Expression: "1", AngleUnit: new(api.AngleUnit("turns"))}, "angle_unit"},
	} {
		resp := create(t, tt.body)
		got, ok := resp.(calculateapi.CreateCalculation400ApplicationProblemPlusJSONResponse)
		if !ok {
			t.Fatalf("%+v: response %T, want 400", tt.body, resp)
		}
		if len(got.Errors) != 1 || got.Errors[0].Field != tt.field || got.Status != 400 || got.RequestID != "req-1" {
			t.Errorf("%+v: problem %+v", tt.body, got)
		}
	}
}

func TestHandlerExpressionProblem(t *testing.T) {
	for _, tt := range []struct {
		input       string
		kind        api.ExpressionProblemKind
		pos, length int32
	}{
		{"1 +", api.Syntax, 3, 0},
		{"2 * foo", api.UnknownName, 4, 3},
		{"sqrt(1, 2)", api.ArgumentCount, 0, 10},
		{"1/0", api.DivisionByZero, 2, 1},
		{"ln(0)", api.Domain, 0, 5},
		{"10^7000", api.Overflow, 0, 7},
		{strings.Repeat("1", 1025), api.Limit, 1024, 1},
		// "é" is two bytes but one code point.
		{"é + 1", api.Syntax, 0, 1},
		{"1 + é", api.Syntax, 4, 1},
	} {
		resp := create(t, api.CalculationRequest{Expression: tt.input})
		got, ok := resp.(calculateapi.CreateCalculation422ApplicationProblemPlusJSONResponse)
		if !ok {
			t.Fatalf("%.20q: response %T, want 422", tt.input, resp)
		}
		if got.Kind != string(tt.kind) || got.Position != tt.pos || got.Length != tt.length || got.Status != 422 || got.Detail == "" {
			t.Errorf("%.20q: got %+v, want %s %d %d", tt.input, got, tt.kind, tt.pos, tt.length)
		}
	}
}

func TestCodePoints(t *testing.T) {
	for _, tt := range []struct {
		s            string
		pos, length  int
		wantP, wantN int32
	}{
		{"abc", 1, 1, 1, 1},
		{"éa", 2, 1, 1, 1},
		{"éa", 0, 2, 0, 1},
		{"abc", 3, 0, 3, 0},
		{"abc", 10, 5, 3, 0},
		{"abc", -1, 2, 0, 2},
		{strings.Repeat("a", 1023) + "€", 1024, 2, 1023, 1},
		{"a€b", 2, 0, 1, 1},
		{"a€b", 1, 1, 1, 1},
		{"a€b", 3, 5, 1, 2},
	} {
		p, n := codePoints(tt.s, tt.pos, tt.length)
		if p != tt.wantP || n != tt.wantN {
			t.Errorf("codePoints(%.20q, %d, %d) = %d, %d; want %d, %d", tt.s, tt.pos, tt.length, p, n, tt.wantP, tt.wantN)
		}
	}
}

func TestInvalidOptionsHasNoContractName(t *testing.T) {
	if _, ok := kindName(expr.KindInvalidOptions); ok {
		t.Error("KindInvalidOptions is the server's fault, not the caller's")
	}
}

// Anonymous calculations write no event, so this one needs no database.
func TestHandlerAnonymousWritesNoEvent(t *testing.T) {
	resp := create(t, api.CalculationRequest{Expression: "1 + 1"})
	if got, ok := resp.(calculateapi.CreateCalculation201JSONResponse); !ok || got.Result != "2" {
		t.Fatalf("response %+v, want 201 with 2", resp)
	}
}

func TestHandlerSteps(t *testing.T) {
	resp := create(t, api.CalculationRequest{Expression: "2*pi", Precision: new(int32(5))})
	got, ok := resp.(calculateapi.CreateCalculation201JSONResponse)
	want := []api.CalculationStep{{Text: "pi", Value: "3.1416", Exact: false}, {Text: "2 * pi", Value: "6.2832", Exact: false}}
	if !ok || !reflect.DeepEqual(got.Steps, want) {
		t.Fatalf("response %+v, want steps %+v", resp, want)
	}
	// A bare number has no steps, and the body says nothing about them.
	b, err := json.Marshal(create(t, api.CalculationRequest{Expression: "7"}))
	if err != nil || strings.Contains(string(b), "steps") {
		t.Errorf("body %s, %v: want no steps member", b, err)
	}
}
