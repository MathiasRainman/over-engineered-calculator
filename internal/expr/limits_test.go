package expr

import (
	"errors"
	"testing"
)

func TestOptionsValidate(test *testing.T) {
	if err := DefaultOptions().Validate(); err != nil {
		test.Fatalf("defaults are invalid: %v", err)
	}
	for _, tc := range []struct {
		name string
		edit func(*Options)
		ok   bool
	}{
		{"precision 0", func(opts *Options) { opts.Precision = 0 }, false},
		{"precision 1", func(opts *Options) { opts.Precision = 1 }, true},
		{"precision max", func(opts *Options) { opts.Precision = maxPrecision }, true},
		{"precision over", func(opts *Options) { opts.Precision = maxPrecision + 1 }, false},
		{"angle degrees", func(opts *Options) { opts.Angle = Degrees }, true},
		{"angle unknown", func(opts *Options) { opts.Angle = 2 }, false},
		{"length 0", func(opts *Options) { opts.MaxLength = 0 }, false},
		{"length max", func(opts *Options) { opts.MaxLength = maxLength }, true},
		{"length over", func(opts *Options) { opts.MaxLength = maxLength + 1 }, false},
		{"depth 0", func(opts *Options) { opts.MaxDepth = 0 }, false},
		{"depth max", func(opts *Options) { opts.MaxDepth = maxDepth }, true},
		{"depth over", func(opts *Options) { opts.MaxDepth = maxDepth + 1 }, false},
		{"exponent 0", func(opts *Options) { opts.MaxExponent = 0 }, false},
		{"exponent max", func(opts *Options) { opts.MaxExponent = maxExponent }, true},
		{"exponent over", func(opts *Options) { opts.MaxExponent = maxExponent + 1 }, false},
		{"factorial 0", func(opts *Options) { opts.MaxFactorial = 0 }, true},
		{"factorial negative", func(opts *Options) { opts.MaxFactorial = -1 }, false},
		{"factorial max", func(opts *Options) { opts.MaxFactorial = maxFactorialArg }, true},
		{"factorial over", func(opts *Options) { opts.MaxFactorial = maxFactorialArg + 1 }, false},
	} {
		opts := DefaultOptions()
		tc.edit(&opts)
		err := opts.Validate()
		if tc.ok && err != nil {
			test.Errorf("%s: %v", tc.name, err)
		}
		if !tc.ok && !errors.Is(err, KindInvalidOptions) {
			test.Errorf("%s: got %v, want invalid options", tc.name, err)
		}
	}
}

// TestHardLimits runs the largest work each limit allows, at its hard cap,
// to show that the caps keep a single evaluation cheap.
func TestHardLimits(test *testing.T) {
	for _, in := range worstCases {
		if _, err := Evaluate(in, hardCaps); err != nil && !errors.Is(err, KindOverflow) && !errors.Is(err, KindLimit) {
			test.Errorf("%q: %v", in, err)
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
