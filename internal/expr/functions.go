package expr

import (
	"strings"

	"github.com/cockroachdb/apd/v3"
)

// functions maps each function name to its number of arguments.
var functions = map[string]int{
	"sqrt": 1, "exp": 1, "ln": 1, "log10": 1, "abs": 1,
	"sin": 1, "cos": 1, "tan": 1, "asin": 1, "acos": 1, "atan": 1,
	"pow": 2, "root": 2,
}

// lookupFunction returns the canonical name of a function, ignoring case.
func lookupFunction(name string) (string, bool) {
	name = strings.ToLower(name)
	if name == "log" {
		name = "log10"
	}
	_, ok := functions[name]
	return name, ok
}

func (ev *evaluator) call(n *callNode, args []value) (value, error) {
	x := args[0]
	one := apd.New(1, 0)
	var op func(d, x *apd.Decimal) (apd.Condition, error)
	switch n.fn {
	case "abs":
		return value{d: new(apd.Decimal).Abs(x.d), exact: x.exact}, nil
	case "pow":
		return ev.power(n.sp, x, args[1])
	case "root":
		return ev.root(n, x, args[1])
	case "sin", "cos", "tan":
		return ev.trig(n, x)
	case "asin", "acos", "atan":
		return ev.inverseTrig(n, x)
	case "sqrt":
		if x.d.Sign() < 0 {
			return value{}, newError(KindDomain, n.sp, "sqrt is undefined for negative numbers")
		}
		d := new(apd.Decimal)
		if cond, err := ev.ctx.Sqrt(d, x.d); err != nil {
			return value{}, ev.arithError(n.sp, cond)
		}
		// apd may round a perfect square's root through ...999; squaring back decides.
		return value{d: d, exact: x.exact && isExactRoot(d, x.d, 2)}, nil
	case "exp":
		if x.d.IsZero() {
			return value{d: one, exact: x.exact}, nil
		}
		// apd's cost grows with the argument, so refuse results out of range
		// first: |x| > (MaxExponent+2) * 2.31 > (MaxExponent+2) * ln(10).
		bound := apd.New(int64(ev.opts.MaxExponent)+2, 0)
		if _, err := ev.ctx.Mul(bound, bound, apd.New(231, -2)); err != nil {
			return value{}, ev.arithError(n.sp, 0)
		}
		if new(apd.Decimal).Abs(x.d).Cmp(bound) > 0 {
			return value{}, ev.rangeError(n.sp, x.d.Sign() > 0)
		}
		op = ev.ctx.Exp
	case "ln", "log10":
		if x.d.Sign() <= 0 {
			return value{}, newError(KindDomain, n.sp, "%s is defined only for positive numbers", n.fn)
		}
		if x.d.Cmp(one) == 0 {
			return value{d: new(apd.Decimal), exact: x.exact}, nil
		}
		op = ev.ctx.Ln
		if n.fn == "log10" {
			if r, _ := new(apd.Decimal).Reduce(x.d); r.Coeff.Cmp(apd.NewBigInt(1)) == 0 {
				return value{d: apd.New(int64(r.Exponent), 0), exact: x.exact}, nil
			}
			op = ev.ctx.Log10
		}
	default:
		return value{}, newError(KindUnknownName, n.sp, "unknown function %s", n.fn)
	}
	d := new(apd.Decimal)
	if cond, err := op(d, x.d); err != nil {
		return value{}, ev.arithError(n.sp, cond)
	}
	return value{d: d}, nil
}

// root computes the k-th root for a nonzero integer k.
func (ev *evaluator) root(n *callNode, x, deg value) (value, error) {
	k, ok := smallInteger(deg.d)
	if !ok || k == 0 {
		return value{}, newError(KindDomain, n.args[1].nodeSpan(), "root degree must be a nonzero integer")
	}
	if x.d.Sign() < 0 && k%2 == 0 {
		return value{}, newError(KindDomain, n.sp, "even root of a negative number")
	}
	if x.d.IsZero() {
		if k < 0 {
			return value{}, newError(KindDivisionByZero, n.sp, "negative root of zero")
		}
		return value{d: new(apd.Decimal), exact: x.exact}, nil
	}

	// |x|^(1/k) = exp(ln|x| / k), with guard digits, then rounded once.
	d := new(apd.Decimal).Abs(x.d)
	ed := apd.MakeErrDecimal(ev.guardCtx())
	ed.Ln(d, d)
	ed.Quo(d, d, apd.New(k, 0))
	ed.Exp(d, d)
	if err := ed.Err(); err != nil {
		return value{}, ev.arithError(n.sp, ed.Flags)
	}
	if _, err := ev.ctx.Round(d, d); err != nil {
		return value{}, ev.arithError(n.sp, 0)
	}
	d.Negative = x.d.Negative
	return value{d: d, exact: x.exact && deg.exact && isExactRoot(d, x.d, k)}, nil
}

// isExactRoot reports whether r^k == x exactly, trying only |k| <= 64, where it is cheap.
func isExactRoot(r, x *apd.Decimal, k int64) bool {
	if k < -64 || k > 64 || k == 0 {
		return false
	}
	neg := k < 0
	k = max(k, -k)
	reduced, _ := new(apd.Decimal).Reduce(r)
	// Enough digits for every product below to be exact.
	c := apd.BaseContext.WithPrecision(toPrecision(reduced.NumDigits()*k + x.NumDigits() + 2))
	p := apd.New(1, 0)
	for range k {
		if _, err := c.Mul(p, p, reduced); err != nil {
			return false
		}
	}
	if !neg {
		return p.Cmp(x) == 0
	}
	// r^-k == x  <=>  r^k * x == 1
	if _, err := c.Mul(p, p, x); err != nil {
		return false
	}
	return p.Cmp(apd.New(1, 0)) == 0
}
