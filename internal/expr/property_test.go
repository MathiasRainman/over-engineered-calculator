package expr

import (
	"fmt"
	"testing"

	"github.com/cockroachdb/apd/v3"
)

// propertyInputs are arguments spread over several magnitudes and signs.
var propertyInputs = []string{
	"0.001", "0.1", "0.5", "1", "1.234567", "2", "3", "10", "-0.7", "-5",
	"100", "12345.678", "1e10", "-3e15", "7.5e-8", "pi/3", "e^2",
}

// within reports whether got equals want within ulps units in the last of
// prec digits of want's magnitude, or absolutely when want is near zero.
func within(got, want *apd.Decimal, prec uint32, ulps int64) bool {
	diff := new(apd.Decimal)
	decCtx := apd.BaseContext.WithPrecision(prec + 20)
	if _, err := decCtx.Sub(diff, got, want); err != nil {
		return false
	}
	diff.Abs(diff)
	scale := adjustedExponent(want)
	if want.IsZero() || scale < 0 {
		scale = 0
	}
	tol := apd.New(ulps, toExponent(scale-int64(prec)+1))
	return diff.Cmp(tol) <= 0
}

func evalOK(test *testing.T, in string, opts Options) *apd.Decimal {
	test.Helper()
	result, err := Evaluate(in, opts)
	if err != nil {
		test.Fatalf("%q: %v", in, err)
	}
	return result.Value
}

func TestPropertySinCos(test *testing.T) {
	for _, angle := range []AngleUnit{Radians, Degrees} {
		opts := DefaultOptions()
		opts.Angle = angle
		for _, input := range propertyInputs {
			in := fmt.Sprintf("sin(%[1]s)^2 + cos(%[1]s)^2", input)
			if got := evalOK(test, in, opts); !within(got, apd.New(1, 0), opts.Precision, 3) {
				test.Errorf("angle %d: %s = %s", angle, in, formatDecimal(got))
			}
			// tan = sin/cos where cos is not zero.
			tan, err := Evaluate(fmt.Sprintf("tan(%s)", input), opts)
			if err != nil {
				continue
			}
			ratio := evalOK(test, fmt.Sprintf("sin(%[1]s)/cos(%[1]s)", input), opts)
			if !within(tan.Value, ratio, opts.Precision, 3) {
				test.Errorf("angle %d: tan(%s) = %s, sin/cos = %s", angle, input, tan, formatDecimal(ratio))
			}
		}
	}
}

func TestPropertyInverses(test *testing.T) {
	opts := DefaultOptions()
	for _, input := range propertyInputs {
		actual := evalOK(test, input, opts)
		if actual.Sign() > 0 && adjustedExponent(actual) < 3 {
			if got := evalOK(test, fmt.Sprintf("exp(ln(%s))", input), opts); !within(got, actual, opts.Precision, 5) {
				test.Errorf("exp(ln(%s)) = %s", input, formatDecimal(got))
			}
		}
		if actual.Sign() > 0 {
			if got := evalOK(test, fmt.Sprintf("10^log10(%s)", input), opts); !within(got, actual, opts.Precision, 5) {
				test.Errorf("10^log10(%s) = %s", input, formatDecimal(got))
			}
			if got := evalOK(test, fmt.Sprintf("sqrt(%s)^2", input), opts); !within(got, actual, opts.Precision, 2) {
				test.Errorf("sqrt(%s)^2 = %s", input, formatDecimal(got))
			}
			if got := evalOK(test, fmt.Sprintf("root(%s, 7)^7", input), opts); !within(got, actual, opts.Precision, 10) {
				test.Errorf("root(%s, 7)^7 = %s", input, formatDecimal(got))
			}
		}
		if new(apd.Decimal).Abs(actual).Cmp(apd.New(1, 0)) <= 0 {
			for _, template := range []string{"sin(asin(%s))", "cos(acos(%s))"} {
				in := fmt.Sprintf(template, input)
				if got := evalOK(test, in, opts); !within(got, actual, opts.Precision, 3) {
					test.Errorf("%s = %s", in, formatDecimal(got))
				}
			}
		}
		// tan(atan(input)) magnifies the rounding of atan(input) by about |input|, so it
		// is only a tight check for small input.
		if new(apd.Decimal).Abs(actual).Cmp(apd.New(2, 0)) <= 0 {
			if got := evalOK(test, fmt.Sprintf("tan(atan(%s))", input), opts); !within(got, actual, opts.Precision, 5) {
				test.Errorf("tan(atan(%s)) = %s", input, formatDecimal(got))
			}
		}
	}
}

// TestPropertyIdentities checks relations between functions at several
// precisions.
func TestPropertyIdentities(test *testing.T) {
	for _, prec := range []uint32{10, 34, 60} {
		opts := DefaultOptions()
		opts.Precision = prec
		for _, tc := range []struct{ left, right string }{
			{"asin(0.3) + acos(0.3)", "pi/2"},
			{"atan(3) + atan(1/3)", "pi/2"},
			{"4*atan(1)", "pi"},
			{"sin(2*0.7)", "2*sin(0.7)*cos(0.7)"},
			{"ln(6)", "ln(2) + ln(3)"},
			{"exp(1)", "e"},
			{"pow(2, 0.5)", "sqrt(2)"},
			{"root(2, 3)", "2^(1/3)"},
		} {
			left := evalOK(test, tc.left, opts)
			right := evalOK(test, tc.right, opts)
			if !within(left, right, prec, 4) {
				test.Errorf("p=%d: %s = %s, %s = %s", prec, tc.left, formatDecimal(left), tc.right, formatDecimal(right))
			}
		}
	}
}
