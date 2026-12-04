package expr

import (
	"reflect"
	"strings"
	"testing"
)

func TestSteps(t *testing.T) {
	five := DefaultOptions()
	five.Precision = 5
	deg := DefaultOptions()
	deg.Angle = Degrees
	tests := []struct {
		in   string
		opts Options
		want []Step
	}{
		{"2*(3+4)^2", DefaultOptions(), []Step{{"3 + 4", "7", true}, {"(3 + 4)^2", "49", true}, {"2 * (3 + 4)^2", "98", true}}},
		// Exactness is lost at 1/3; the product rounds back to 1 but stays inexact.
		{"1/3*3", five, []Step{{"1 / 3", "0.33333", false}, {"1 / 3 * 3", "1", false}}},
		{"2*pi", five, []Step{{"pi", "3.1416", false}, {"2 * pi", "6.2832", false}}},
		{"sin(30)", deg, []Step{{"sin(30)", "0.5", true}}},
		{"pow(2, 5)!", five, []Step{{"pow(2, 5)", "32", true}, {"pow(2, 5)!", "2.6313e35", false}}},
		{"200*5%", DefaultOptions(), []Step{{"5%", "0.05", true}, {"200 * 5%", "10", true}}},
		// A step rounded only for display can lead to an exact result.
		{"123456 - 123000", Options{Precision: 3, MaxLength: 64, MaxDepth: 8, MaxExponent: 99, MaxFactorial: 0}, []Step{{"123456 - 123000", "456", true}}},
		{"123456*1 - 123000", Options{Precision: 3, MaxLength: 64, MaxDepth: 8, MaxExponent: 99, MaxFactorial: 0},
			[]Step{{"123456 * 1", "123000", false}, {"123456 * 1 - 123000", "456", true}}},
		// A sign on anything but a number literal is a step.
		{"-(1+2)", DefaultOptions(), []Step{{"1 + 2", "3", true}, {"-(1 + 2)", "-3", true}}},
		{"-sin(30)", deg, []Step{{"sin(30)", "0.5", true}, {"-sin(30)", "-0.5", true}}},
		{"-2^2", DefaultOptions(), []Step{{"2^2", "4", true}, {"-2^2", "-4", true}}},
		{"--pi", five, []Step{{"pi", "3.1416", false}, {"-pi", "-3.1416", false}, {"--pi", "3.1416", false}}},
		{"2*-3", DefaultOptions(), []Step{{"2 * -3", "-6", true}}},
		// Signed literals are not steps.
		{"-5", DefaultOptions(), nil},
		{"--5", DefaultOptions(), nil},
		{"0.1234567", five, nil},
	}
	for _, tt := range tests {
		r, err := Evaluate(tt.in, tt.opts)
		if err != nil {
			t.Errorf("%q: %v", tt.in, err)
			continue
		}
		if !reflect.DeepEqual(r.Steps, tt.want) {
			t.Errorf("%q steps:\n got  %v\n want %v", tt.in, r.Steps, tt.want)
		}
	}
}

// The last step is the whole expression, so it matches the result.
func TestLastStepIsTheResult(t *testing.T) {
	deg := DefaultOptions()
	deg.Angle = Degrees
	for _, in := range []string{"0.1+0.2", "1/3", "2^0.5", "1000!", "ln(e)", "cos(pi/3)", "1e40 + 1 - 1e40",
		"-sin(30)", "-2^2", "-(1/3)", "+pi", "--e", "-sin(0)"} {
		e, err := Parse(in, deg)
		if err != nil {
			t.Fatal(err)
		}
		r, err := e.Evaluate(deg)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Steps) == 0 {
			t.Errorf("%q: no steps", in)
			continue
		}
		last := r.Steps[len(r.Steps)-1]
		if last.Text != e.String() || last.Value != r.String() || last.Exact != r.Exact {
			t.Errorf("%q: last step %+v, result %s exact %t", in, last, r, r.Exact)
		}
	}
}

func TestStepsStopAtMaxSteps(t *testing.T) {
	sum := func(terms int) string { return strings.Repeat("1+", terms-1) + "1" }
	r, err := Evaluate(sum(MaxSteps+1), DefaultOptions())
	if err != nil || len(r.Steps) != MaxSteps {
		t.Errorf("%d steps: got %d, %v", MaxSteps, len(r.Steps), err)
	}
	r, err = Evaluate(sum(MaxSteps+2), DefaultOptions())
	if err != nil || r.Steps != nil || r.String() != "34" {
		t.Errorf("%d steps: got %d steps, result %s, %v; want none and 34", MaxSteps+1, len(r.Steps), r, err)
	}
}
