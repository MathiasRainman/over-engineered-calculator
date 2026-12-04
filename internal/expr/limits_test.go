package expr

import (
	"errors"
	"testing"
)

func TestOptionsValidate(t *testing.T) {
	if err := DefaultOptions().Validate(); err != nil {
		t.Fatalf("defaults are invalid: %v", err)
	}
	for _, tc := range []struct {
		name string
		edit func(*Options)
		ok   bool
	}{
		{"precision 0", func(o *Options) { o.Precision = 0 }, false},
		{"precision 1", func(o *Options) { o.Precision = 1 }, true},
		{"precision max", func(o *Options) { o.Precision = maxPrecision }, true},
		{"precision over", func(o *Options) { o.Precision = maxPrecision + 1 }, false},
		{"angle degrees", func(o *Options) { o.Angle = Degrees }, true},
		{"angle unknown", func(o *Options) { o.Angle = 2 }, false},
		{"length 0", func(o *Options) { o.MaxLength = 0 }, false},
		{"length max", func(o *Options) { o.MaxLength = maxLength }, true},
		{"length over", func(o *Options) { o.MaxLength = maxLength + 1 }, false},
		{"depth 0", func(o *Options) { o.MaxDepth = 0 }, false},
		{"depth max", func(o *Options) { o.MaxDepth = maxDepth }, true},
		{"depth over", func(o *Options) { o.MaxDepth = maxDepth + 1 }, false},
		{"exponent 0", func(o *Options) { o.MaxExponent = 0 }, false},
		{"exponent max", func(o *Options) { o.MaxExponent = maxExponent }, true},
		{"exponent over", func(o *Options) { o.MaxExponent = maxExponent + 1 }, false},
		{"factorial 0", func(o *Options) { o.MaxFactorial = 0 }, true},
		{"factorial negative", func(o *Options) { o.MaxFactorial = -1 }, false},
		{"factorial max", func(o *Options) { o.MaxFactorial = maxFactorialArg }, true},
		{"factorial over", func(o *Options) { o.MaxFactorial = maxFactorialArg + 1 }, false},
	} {
		o := DefaultOptions()
		tc.edit(&o)
		err := o.Validate()
		if tc.ok && err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
		if !tc.ok && !errors.Is(err, KindInvalidOptions) {
			t.Errorf("%s: got %v, want invalid options", tc.name, err)
		}
	}
}

// TestHardLimits runs the largest work each limit allows, at its hard cap,
// to show that the caps keep a single evaluation cheap.
func TestHardLimits(t *testing.T) {
	for _, in := range worstCases {
		if _, err := Evaluate(in, hardCaps); err != nil && !errors.Is(err, KindOverflow) && !errors.Is(err, KindLimit) {
			t.Errorf("%q: %v", in, err)
		}
	}
}

var hardCaps = Options{
	Precision: maxPrecision, MaxLength: maxLength, MaxDepth: maxDepth,
	MaxExponent: maxExponent, MaxFactorial: maxFactorialArg,
}

// worstCases do the most work per byte; the benchmarks share them.
var worstCases = []string{
	"10000!",
	"3000!",
	"1.0000001^99999999999",
	"pow(1.1, 96000)",
	"exp(20700)",
	"exp(-20700)",
	"ln(1e-9000)",
	"root(7, 999999999)",
	"sin(1e380)",
	"tan(1e380)",
	"atan(1e9000)",
	"asin(0.99999999999)",
	"sqrt(2e8999)",
}
