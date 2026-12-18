package expr

import (
	"errors"
	"reflect"
	"testing"

	"github.com/cockroachdb/apd/v3"
)

// FuzzEvaluate checks, for any input:
//   - Evaluate returns either an *Error or a finite result within the
//     precision and exponent limits, and never panics;
//   - evaluating twice gives the same result;
//   - the canonical form of a parsed expression parses again, prints the
//     same way, and evaluates to the same result or error kind;
//   - the steps are deterministic, at most MaxSteps, and when there are any
//     the last is the whole expression with the result's value and exactness.
//
// The seed corpus is in testdata/fuzz/FuzzEvaluate.
func FuzzEvaluate(fuzz *testing.F) {
	for _, str := range []string{
		"1+2*3", "-2^2", "2^3^2", "2^-1", "50%", "-3!", "sin(pi)",
		"pow(2, 0.5)", "root(-8, 3)", "1/0", "0^0", "(1+2", "2pi", "1/2pi",
		"(1+2)(3+4)", "2 3", "pi(2)", "2e3e", "3!2", "7%(2)", "2sin(30)^2",
		"1/2pi*4", "-2pi", "2^3pi", "6/2(1+2)", "1/2(1/2(1/2pi))",
		"-sin(30)", "--5", "+-(1/3)",
	} {
		fuzz.Add(str, false)
	}
	fuzz.Fuzz(func(test *testing.T, input string, degrees bool) {
		opts := DefaultOptions()
		if degrees {
			opts.Angle = Degrees
		}
		r1, err1 := Evaluate(input, opts)
		r2, err2 := Evaluate(input, opts)
		if err1 != nil {
			var exprErr *Error
			if !errors.As(err1, &exprErr) {
				test.Fatalf("%q: error %v is not an *Error", input, err1)
			}
			if exprErr.Pos < 0 || exprErr.Len < 0 || exprErr.Pos+exprErr.Len > max(len(input), opts.MaxLength) || exprErr.Msg == "" {
				test.Fatalf("%q: bad error %+v", input, exprErr)
			}
			if err2 == nil || err1.Error() != err2.Error() {
				test.Fatalf("%q: not deterministic: %v then %v", input, err1, err2)
			}
		} else {
			checkResult(test, input, r1, opts)
			if err2 != nil || r1.Value.Cmp(r2.Value) != 0 || r1.Exact != r2.Exact || !reflect.DeepEqual(r1.Steps, r2.Steps) {
				test.Fatalf("%q: not deterministic: %s then %s, %v", input, r1, r2, err2)
			}
		}

		expr, err := Parse(input, opts)
		if err != nil {
			return
		}
		canon := expr.String()
		if err1 == nil {
			if len(r1.Steps) > MaxSteps {
				test.Fatalf("%q: %d steps", input, len(r1.Steps))
			}
			if count := len(r1.Steps); count > 0 && (r1.Steps[count-1].Text != canon || r1.Steps[count-1].Value != r1.String() || r1.Steps[count-1].Exact != r1.Exact) {
				test.Fatalf("%q: last step %+v, result %s exact %t", input, r1.Steps[count-1], r1, r1.Exact)
			}
		}
		e2, err := Parse(canon, opts)
		if err != nil {
			// The canonical form may only be longer than the input by
			// spaces and by the '*' and parentheses of an implied product, so
			// the length limit is the one acceptable failure.
			if errors.Is(err, KindLimit) && len(canon) > opts.MaxLength {
				return
			}
			test.Fatalf("%q: canonical form %q does not parse: %v", input, canon, err)
		}
		if again := e2.String(); again != canon {
			test.Fatalf("%q: canonical form is not stable: %q then %q", input, canon, again)
		}
		r3, err3 := e2.Evaluate(opts)
		switch {
		case (err1 == nil) != (err3 == nil):
			test.Fatalf("%q: canonical %q gives %v, input gave %v", input, canon, err3, err1)
		case err1 != nil:
			var left, right *Error
			errors.As(err1, &left)
			errors.As(err3, &right)
			if left.Kind != right.Kind || left.Msg != right.Msg {
				test.Fatalf("%q: canonical %q fails with %v, input with %v", input, canon, err3, err1)
			}
		case r1.Value.Cmp(r3.Value) != 0 || r1.Exact != r3.Exact:
			test.Fatalf("%q: canonical %q = %s, input = %s", input, canon, r3, r1)
		}
	})
}

func checkResult(test *testing.T, input string, result Result, opts Options) {
	test.Helper()
	dec := result.Value
	if dec == nil || dec.Form != apd.Finite {
		test.Fatalf("%q: result is not finite: %v", input, dec)
	}
	if dec.IsZero() {
		if dec.Negative {
			test.Fatalf("%q: negative zero", input)
		}
		return
	}
	var reduced apd.Decimal
	reduced.Reduce(dec)
	if reduced.NumDigits() > int64(opts.Precision) {
		test.Fatalf("%q: %s has more than %d digits", input, result, opts.Precision)
	}
	if adj := adjustedExponent(dec); adj > int64(opts.MaxExponent) || adj < -int64(opts.MaxExponent) {
		test.Fatalf("%q: %s is out of range", input, result)
	}
	// The printed result must read back as the same value.
	back, err := Evaluate(result.String(), opts)
	if err != nil || back.Value.Cmp(dec) != 0 {
		test.Fatalf("%q: printed result %s reads back as %v, %v", input, result, back.Value, err)
	}
}
