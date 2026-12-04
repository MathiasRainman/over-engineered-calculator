package expr

import (
	"errors"
	"testing"
)

type evalCase struct {
	in    string
	want  string
	exact bool
}

func runEval(test *testing.T, opts Options, cases []evalCase) {
	test.Helper()
	for _, tc := range cases {
		got, err := Evaluate(tc.in, opts)
		if err != nil {
			test.Errorf("%q: %v", tc.in, err)
			continue
		}
		if got.String() != tc.want || got.Exact != tc.exact {
			test.Errorf("%q = %s (exact %t), want %s (exact %t)", tc.in, got, got.Exact, tc.want, tc.exact)
		}
	}
}

func TestEvaluateArithmetic(test *testing.T) {
	runEval(test, DefaultOptions(), []evalCase{
		{"0.1+0.2", "0.3", true},
		{"0.1+0.2-0.3", "0", true},
		{"1/3", "0.3333333333333333333333333333333333", false},
		// 1/3 rounds to 34 threes; times 3 that is 34 nines. Every step is
		// rounded once and the result is not 1, which Exact makes visible.
		{"1/3*3", "1", false},
		{"2/3", "0.6666666666666666666666666666666667", false},
		{"1/4", "0.25", true},
		{"10/4", "2.5", true},
		{"1+2*3", "7", true},
		{"(1+2)*3", "9", true},
		{"7-10", "-3", true},
		{"-0", "0", true},
		{"0*-1", "0", true},
		{"-2^2", "-4", true},
		{"(-2)^2", "4", true},
		{"2^3^2", "512", true},
		{"2^-1", "0.5", true},
		{"2^-2^2", "0.0625", true},
		{"50%", "0.5", true},
		{"200*5%", "10", true},
		{"5%%", "0.0005", true},
		{"3!", "6", true},
		{"-3!", "-6", true},
		{"0!", "1", true},
		{"3!!", "720", true},
		{"2^3!", "64", true},
		{"20!", "2432902008176640000", true},
		{"25!", "1.5511210043330985984e25", true},
		// 1000! has 2568 digits; it is rounded to 34.
		{"1000!", "4.02387260077093773543702433923004e2567", false},
		{"1e3", "1000", true},
		{"1.5e10", "15000000000", true},
		{"2E-3", "0.002", true},
		{"123456789012345678901", "123456789012345678901", true},
		{"1234567890123456789012", "1.234567890123456789012e21", true},
		{"0.0000001", "0.0000001", true},
		{"0.00000001", "1e-8", true},
		// 35 significant digits are rounded half even to 34.
		{"1.0000000000000000000000000000000005", "1", false},
		{"1.0000000000000000000000000000000015", "1.000000000000000000000000000000002", false},
		{"pi", "3.141592653589793238462643383279503", false},
		{"e", "2.718281828459045235360287471352662", false},
		{"0^0", "1", true},
		{"0^5", "0", true},
		{"1^1e30", "1", true},
		{"(-1)^1e30", "1", true},
		{"(-1)^(1e30+1)", "-1", true},
		{"(-2)^3", "-8", true},
		{"2^0.5", "1.414213562373095048801688724209698", false},
		{"4^0.5", "2", false}, // apd's non-integer power is not tracked as exact
		{"10^-3", "0.001", true},
		{"2^64", "18446744073709551616", true},
		{"2^100", "1.267650600228229401496703205376e30", true},
		{"2^200", "1.606938044258990275541962092341163e60", false},
		{"1.0001^100000", "22015.45604855219864570145658165872", false},
	})
}

func TestEvaluateFunctions(test *testing.T) {
	runEval(test, DefaultOptions(), []evalCase{
		{"sqrt(16)", "4", true},
		{"sqrt(0)", "0", true},
		{"sqrt(0.25)", "0.5", true},
		{"sqrt(2)", "1.414213562373095048801688724209698", false},
		{"sqrt(1e-100)", "1e-50", true},
		{"exp(0)", "1", true},
		{"exp(1)", "2.718281828459045235360287471352662", false},
		{"exp(-1)", "0.3678794411714423215955237701614609", false},
		{"ln(1)", "0", true},
		// e carries the guard digits, so its rounding error vanishes in the
		// final rounding; the result is still not exact.
		{"ln(e)", "1", false},
		{"cos(pi/3)", "0.5", false},
		{"ln(10)", "2.302585092994045684017991454684364", false},
		{"log10(1000)", "3", true},
		{"log(0.001)", "-3", true},
		{"LOG10(1)", "0", true},
		{"log10(2)", "0.301029995663981195213738894724493", false},
		{"abs(-3.5)", "3.5", true},
		{"abs(2)", "2", true},
		{"pow(2, 10)", "1024", true},
		{"pow(0, 0)", "1", true},
		{"root(27, 3)", "3", true},
		{"root(-8, 3)", "-2", true},
		{"root(16, 4)", "2", true},
		{"root(16, -4)", "0.5", true},
		{"root(0, 5)", "0", true},
		{"root(2, 2)", "1.414213562373095048801688724209698", false},
		{"root(1e30, 3)", "10000000000", true},
		{"root(5, 1)", "5", true},
		{"root(2, 1000)", "1.000693387462580632537568639303859", false},
		{"Sin(0)", "0", true},
		{"cos(0)", "1", true},
		{"tan(0)", "0", true},
		{"asin(0)", "0", true},
		{"acos(1)", "0", true},
		{"atan(0)", "0", true},
		{"asin(1)", "1.570796326794896619231321691639751", false},
		{"acos(-1)", "3.141592653589793238462643383279503", false},
		{"acos(0)", "1.570796326794896619231321691639751", false},
		{"atan(1)", "0.7853981633974483096156608458198757", false},
		{"atan(-1e40)", "-1.570796326794896619231321691639751", false},
		{"sin(pi)", "0", false},
		{"cos(pi/2)", "0", false},
		{"sin(-pi)", "0", false},
		{"cos(pi)", "-1", false},
		{"sin(pi/6)", "0.5", false},
		{"sin(1e22)", "-0.8522008497671888017727058937530294", false},
		// An exact argument is used as written, not snapped to pi: it is
		// just above pi, so the sine is just below zero.
		{"sin(3.141592653589793238462643383279503)", "-1.158028306006248941790250554076922e-34", false},
	})
}

func TestEvaluateDegrees(test *testing.T) {
	opts := DefaultOptions()
	opts.Angle = Degrees
	runEval(test, opts, []evalCase{
		{"sin(30)", "0.5", true},
		{"sin(0)", "0", true},
		{"sin(90)", "1", true},
		{"sin(180)", "0", true},
		{"sin(-30)", "-0.5", true},
		{"sin(390)", "0.5", true},
		{"sin(210)", "-0.5", true},
		{"sin(1e30)", "-0.984807753012208059366743024589523", false},
		{"cos(1e600)", "0.1736481776669303488517166267693148", false},
		{"cos(0)", "1", true},
		{"cos(60)", "0.5", true},
		{"cos(90)", "0", true},
		{"cos(120)", "-0.5", true},
		{"cos(-360)", "1", true},
		{"tan(45)", "1", true},
		{"tan(135)", "-1", true},
		{"tan(180)", "0", true},
		{"tan(-45)", "-1", true},
		{"sin(45)", "0.707106781186547524400844362104849", false},
		{"cos(30)", "0.8660254037844386467637231707529362", false},
		{"tan(60)", "1.732050807568877293527446341505872", false},
		{"sin(0.5)", "0.008726535498373934964888213973584423", false},
		{"asin(0.5)", "30", true},
		{"asin(-1)", "-90", true},
		{"acos(0.5)", "60", true},
		{"acos(-1)", "180", true},
		{"acos(0)", "90", true},
		{"atan(1)", "45", true},
		{"atan(-1)", "-45", true},
		{"asin(0.3)", "17.45760312372209229024604579244494", false},
		// sqrt(3) is rounded, so its arctangent is not exactly 60.
		{"atan(sqrt(3))", "60", false},
		// An inexact argument near 180 degrees snaps to zero.
		{"sin(180 + 1e-50)", "0", false},
	})
}

func TestEvaluatePrecision(test *testing.T) {
	opts := DefaultOptions()
	opts.Precision = 5
	runEval(test, opts, []evalCase{
		{"1/3", "0.33333", false},
		{"2/3", "0.66667", false},
		{"pi", "3.1416", false},
		{"123456", "123460", false},
		{"0.125+0.0005", "0.1255", true},
		{"sin(1)", "0.84147", false},
		{"0.00025*2", "0.0005", true},
	})
	opts.Precision = 1
	runEval(test, opts, []evalCase{
		{"2.5", "2", false}, // half even
		{"3.5", "4", false},
		{"1/3", "0.3", false},
	})
	opts.Precision = 100
	runEval(test, opts, []evalCase{
		{"1/7", "0.1428571428571428571428571428571428571428571428571428571428571428571428571428571428571428571428571429", false},
	})
}

func TestEvaluateLimits(test *testing.T) {
	opts := DefaultOptions()
	opts.MaxExponent = 10
	opts.MaxFactorial = 5
	runEval(test, opts, []evalCase{
		{"99999999999", "99999999999", true},
		{"1e-10", "1e-10", true},
		{"5!", "120", true},
	})
	for _, in := range []string{"1e11", "1e-11", "10^11", "6!", "exp(30)", "1e20 / 1e15"} {
		if _, err := Evaluate(in, opts); err == nil {
			test.Errorf("%q: no error with MaxExponent 10, MaxFactorial 5", in)
		}
	}
	// An intermediate value is checked too, even when the final one fits.
	if _, err := Evaluate("1e11 / 10", opts); !errors.Is(err, KindOverflow) {
		test.Errorf("intermediate overflow: got %v", err)
	}
}

func TestExprEvaluateOptions(test *testing.T) {
	expr, err := Parse("sin(90) + 1/3", DefaultOptions())
	if err != nil {
		test.Fatal(err)
	}
	opts := DefaultOptions()
	opts.Angle = Degrees
	opts.Precision = 10
	got, err := expr.Evaluate(opts)
	if err != nil {
		test.Fatal(err)
	}
	if got.String() != "1.333333333" {
		test.Errorf("got %s", got)
	}
	if _, err := expr.Evaluate(Options{}); !errors.Is(err, KindInvalidOptions) {
		test.Errorf("zero Options: got %v", err)
	}
}

func TestResultString(test *testing.T) {
	if got := (Result{}).String(); got != "0" {
		test.Errorf("zero Result = %q", got)
	}
}
