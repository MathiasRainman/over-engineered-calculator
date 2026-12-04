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
	c := apd.BaseContext.WithPrecision(prec + 20)
	if _, err := c.Sub(diff, got, want); err != nil {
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

func evalOK(t *testing.T, in string, opts Options) *apd.Decimal {
	t.Helper()
	r, err := Evaluate(in, opts)
	if err != nil {
		t.Fatalf("%q: %v", in, err)
	}
	return r.Value
}

func TestPropertySinCos(t *testing.T) {
	for _, angle := range []AngleUnit{Radians, Degrees} {
		opts := DefaultOptions()
		opts.Angle = angle
		for _, x := range propertyInputs {
			in := fmt.Sprintf("sin(%[1]s)^2 + cos(%[1]s)^2", x)
			if got := evalOK(t, in, opts); !within(got, apd.New(1, 0), opts.Precision, 3) {
				t.Errorf("angle %d: %s = %s", angle, in, formatDecimal(got))
			}
			// tan = sin/cos where cos is not zero.
			tan, err := Evaluate(fmt.Sprintf("tan(%s)", x), opts)
			if err != nil {
				continue
			}
			ratio := evalOK(t, fmt.Sprintf("sin(%[1]s)/cos(%[1]s)", x), opts)
			if !within(tan.Value, ratio, opts.Precision, 3) {
				t.Errorf("angle %d: tan(%s) = %s, sin/cos = %s", angle, x, tan, formatDecimal(ratio))
			}
		}
	}
}

func TestPropertyInverses(t *testing.T) {
	opts := DefaultOptions()
	for _, x := range propertyInputs {
		r := evalOK(t, x, opts)
		if r.Sign() > 0 && adjustedExponent(r) < 3 {
			if got := evalOK(t, fmt.Sprintf("exp(ln(%s))", x), opts); !within(got, r, opts.Precision, 5) {
				t.Errorf("exp(ln(%s)) = %s", x, formatDecimal(got))
			}
		}
		if r.Sign() > 0 {
			if got := evalOK(t, fmt.Sprintf("10^log10(%s)", x), opts); !within(got, r, opts.Precision, 5) {
				t.Errorf("10^log10(%s) = %s", x, formatDecimal(got))
			}
			if got := evalOK(t, fmt.Sprintf("sqrt(%s)^2", x), opts); !within(got, r, opts.Precision, 2) {
				t.Errorf("sqrt(%s)^2 = %s", x, formatDecimal(got))
			}
			if got := evalOK(t, fmt.Sprintf("root(%s, 7)^7", x), opts); !within(got, r, opts.Precision, 10) {
				t.Errorf("root(%s, 7)^7 = %s", x, formatDecimal(got))
			}
		}
		if new(apd.Decimal).Abs(r).Cmp(apd.New(1, 0)) <= 0 {
			for _, f := range []string{"sin(asin(%s))", "cos(acos(%s))"} {
				in := fmt.Sprintf(f, x)
				if got := evalOK(t, in, opts); !within(got, r, opts.Precision, 3) {
					t.Errorf("%s = %s", in, formatDecimal(got))
				}
			}
		}
		// tan(atan(x)) magnifies the rounding of atan(x) by about |x|, so it
		// is only a tight check for small x.
		if new(apd.Decimal).Abs(r).Cmp(apd.New(2, 0)) <= 0 {
			if got := evalOK(t, fmt.Sprintf("tan(atan(%s))", x), opts); !within(got, r, opts.Precision, 5) {
				t.Errorf("tan(atan(%s)) = %s", x, formatDecimal(got))
			}
		}
	}
}

// TestPropertyIdentities checks relations between functions at several
// precisions.
func TestPropertyIdentities(t *testing.T) {
	for _, prec := range []uint32{10, 34, 60} {
		opts := DefaultOptions()
		opts.Precision = prec
		for _, tc := range []struct{ a, b string }{
			{"asin(0.3) + acos(0.3)", "pi/2"},
			{"atan(3) + atan(1/3)", "pi/2"},
			{"4*atan(1)", "pi"},
			{"sin(2*0.7)", "2*sin(0.7)*cos(0.7)"},
			{"ln(6)", "ln(2) + ln(3)"},
			{"exp(1)", "e"},
			{"pow(2, 0.5)", "sqrt(2)"},
			{"root(2, 3)", "2^(1/3)"},
		} {
			a := evalOK(t, tc.a, opts)
			b := evalOK(t, tc.b, opts)
			if !within(a, b, prec, 4) {
				t.Errorf("p=%d: %s = %s, %s = %s", prec, tc.a, formatDecimal(a), tc.b, formatDecimal(b))
			}
		}
	}
}
