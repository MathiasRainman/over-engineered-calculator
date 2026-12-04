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
func FuzzEvaluate(f *testing.F) {
	for _, s := range []string{
		"1+2*3", "-2^2", "2^3^2", "2^-1", "50%", "-3!", "sin(pi)",
		"pow(2, 0.5)", "root(-8, 3)", "1/0", "0^0", "(1+2", "2pi",
		"-sin(30)", "--5", "+-(1/3)",
	} {
		f.Add(s, false)
	}
	f.Fuzz(func(t *testing.T, input string, degrees bool) {
		opts := DefaultOptions()
		if degrees {
			opts.Angle = Degrees
		}
		r1, err1 := Evaluate(input, opts)
		r2, err2 := Evaluate(input, opts)
		if err1 != nil {
			var e *Error
			if !errors.As(err1, &e) {
				t.Fatalf("%q: error %v is not an *Error", input, err1)
			}
			if e.Pos < 0 || e.Len < 0 || e.Pos+e.Len > max(len(input), opts.MaxLength) || e.Msg == "" {
				t.Fatalf("%q: bad error %+v", input, e)
			}
			if err2 == nil || err1.Error() != err2.Error() {
				t.Fatalf("%q: not deterministic: %v then %v", input, err1, err2)
			}
		} else {
			checkResult(t, input, r1, opts)
			if err2 != nil || r1.Value.Cmp(r2.Value) != 0 || r1.Exact != r2.Exact || !reflect.DeepEqual(r1.Steps, r2.Steps) {
				t.Fatalf("%q: not deterministic: %s then %s, %v", input, r1, r2, err2)
			}
		}

		e, err := Parse(input, opts)
		if err != nil {
			return
		}
		canon := e.String()
		if err1 == nil {
			if len(r1.Steps) > MaxSteps {
				t.Fatalf("%q: %d steps", input, len(r1.Steps))
			}
			if n := len(r1.Steps); n > 0 && (r1.Steps[n-1].Text != canon || r1.Steps[n-1].Value != r1.String() || r1.Steps[n-1].Exact != r1.Exact) {
				t.Fatalf("%q: last step %+v, result %s exact %t", input, r1.Steps[n-1], r1, r1.Exact)
			}
		}
		e2, err := Parse(canon, opts)
		if err != nil {
			// The canonical form may only be longer than the input by
			// spaces, so the length limit is the one acceptable failure.
			if errors.Is(err, KindLimit) && len(canon) > opts.MaxLength {
				return
			}
			t.Fatalf("%q: canonical form %q does not parse: %v", input, canon, err)
		}
		if again := e2.String(); again != canon {
			t.Fatalf("%q: canonical form is not stable: %q then %q", input, canon, again)
		}
		r3, err3 := e2.Evaluate(opts)
		switch {
		case (err1 == nil) != (err3 == nil):
			t.Fatalf("%q: canonical %q gives %v, input gave %v", input, canon, err3, err1)
		case err1 != nil:
			var a, b *Error
			errors.As(err1, &a)
			errors.As(err3, &b)
			if a.Kind != b.Kind || a.Msg != b.Msg {
				t.Fatalf("%q: canonical %q fails with %v, input with %v", input, canon, err3, err1)
			}
		case r1.Value.Cmp(r3.Value) != 0 || r1.Exact != r3.Exact:
			t.Fatalf("%q: canonical %q = %s, input = %s", input, canon, r3, r1)
		}
	})
}

func checkResult(t *testing.T, input string, r Result, opts Options) {
	t.Helper()
	d := r.Value
	if d == nil || d.Form != apd.Finite {
		t.Fatalf("%q: result is not finite: %v", input, d)
	}
	if d.IsZero() {
		if d.Negative {
			t.Fatalf("%q: negative zero", input)
		}
		return
	}
	var reduced apd.Decimal
	reduced.Reduce(d)
	if reduced.NumDigits() > int64(opts.Precision) {
		t.Fatalf("%q: %s has more than %d digits", input, r, opts.Precision)
	}
	if adj := adjustedExponent(d); adj > int64(opts.MaxExponent) || adj < -int64(opts.MaxExponent) {
		t.Fatalf("%q: %s is out of range", input, r)
	}
	// The printed result must read back as the same value.
	back, err := Evaluate(r.String(), opts)
	if err != nil || back.Value.Cmp(d) != 0 {
		t.Fatalf("%q: printed result %s reads back as %v, %v", input, r, back.Value, err)
	}
}
