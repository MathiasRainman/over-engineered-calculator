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

func (ev *evaluator) call(invocation *callNode, args []value) (value, error) {
	arg := args[0]
	one := apd.New(1, 0)
	var op func(dec, arg *apd.Decimal) (apd.Condition, error)
	switch invocation.fn {
	case "abs":
		return value{dec: new(apd.Decimal).Abs(arg.dec), exact: arg.exact}, nil
	case "pow":
		return ev.power(invocation.sp, arg, args[1])
	case "root":
		return ev.root(invocation, arg, args[1])
	case "sin", "cos", "tan":
		return ev.trig(invocation, arg)
	case "asin", "acos", "atan":
		return ev.inverseTrig(invocation, arg)
	case "sqrt":
		if arg.dec.Sign() < 0 {
			return value{}, newError(KindDomain, invocation.sp, "sqrt is undefined for negative numbers")
		}
		dec := new(apd.Decimal)
		if cond, err := ev.ctx.Sqrt(dec, arg.dec); err != nil {
			return value{}, ev.arithError(invocation.sp, cond)
		}
		// apd may round a perfect square's root through ...999; squaring back decides.
		return value{dec: dec, exact: arg.exact && isExactRoot(dec, arg.dec, 2)}, nil
	case "exp":
		if arg.dec.IsZero() {
			return value{dec: one, exact: arg.exact}, nil
		}
		// apd's cost grows with the argument, so refuse results out of range
		// first: |arg| > (MaxExponent+2) * 2.31 > (MaxExponent+2) * ln(10).
		bound := apd.New(int64(ev.opts.MaxExponent)+2, 0)
		if _, err := ev.ctx.Mul(bound, bound, apd.New(231, -2)); err != nil {
			return value{}, ev.arithError(invocation.sp, 0)
		}
		if new(apd.Decimal).Abs(arg.dec).Cmp(bound) > 0 {
			return value{}, ev.rangeError(invocation.sp, arg.dec.Sign() > 0)
		}
		op = ev.ctx.Exp
	case "ln", "log10":
		if arg.dec.Sign() <= 0 {
			return value{}, newError(KindDomain, invocation.sp, "%s is defined only for positive numbers", invocation.fn)
		}
		if arg.dec.Cmp(one) == 0 {
			return value{dec: new(apd.Decimal), exact: arg.exact}, nil
		}
		op = ev.ctx.Ln
		if invocation.fn == "log10" {
			if reduced, _ := new(apd.Decimal).Reduce(arg.dec); reduced.Coeff.Cmp(apd.NewBigInt(1)) == 0 {
				return value{dec: apd.New(int64(reduced.Exponent), 0), exact: arg.exact}, nil
			}
			op = ev.ctx.Log10
		}
	default:
		return value{}, newError(KindUnknownName, invocation.sp, "unknown function %s", invocation.fn)
	}
	dec := new(apd.Decimal)
	if cond, err := op(dec, arg.dec); err != nil {
		return value{}, ev.arithError(invocation.sp, cond)
	}
	return value{dec: dec}, nil
}

// root computes the degree-th root for a nonzero integer degree.
func (ev *evaluator) root(call *callNode, arg, deg value) (value, error) {
	degree, ok := smallInteger(deg.dec)
	if !ok || degree == 0 {
		return value{}, newError(KindDomain, call.args[1].nodeSpan(), "root degree must be a nonzero integer")
	}
	if arg.dec.Sign() < 0 && degree%2 == 0 {
		return value{}, newError(KindDomain, call.sp, "even root of a negative number")
	}
	if arg.dec.IsZero() {
		if degree < 0 {
			return value{}, newError(KindDivisionByZero, call.sp, "negative root of zero")
		}
		return value{dec: new(apd.Decimal), exact: arg.exact}, nil
	}

	// |arg|^(1/degree) = exp(ln|arg| / degree), with guard digits, then rounded once.
	dec := new(apd.Decimal).Abs(arg.dec)
	ed := apd.MakeErrDecimal(ev.guardCtx())
	ed.Ln(dec, dec)
	ed.Quo(dec, dec, apd.New(degree, 0))
	ed.Exp(dec, dec)
	if err := ed.Err(); err != nil {
		return value{}, ev.arithError(call.sp, ed.Flags)
	}
	if _, err := ev.ctx.Round(dec, dec); err != nil {
		return value{}, ev.arithError(call.sp, 0)
	}
	dec.Negative = arg.dec.Negative
	return value{dec: dec, exact: arg.exact && deg.exact && isExactRoot(dec, arg.dec, degree)}, nil
}

// isExactRoot reports whether root^degree == power exactly, trying only |degree| <= 64, where it is cheap.
func isExactRoot(root, power *apd.Decimal, degree int64) bool {
	if degree < -64 || degree > 64 || degree == 0 {
		return false
	}
	neg := degree < 0
	degree = max(degree, -degree)
	reduced, _ := new(apd.Decimal).Reduce(root)
	// Enough digits for every product below to be exact.
	decCtx := apd.BaseContext.WithPrecision(toPrecision(reduced.NumDigits()*degree + power.NumDigits() + 2))
	product := apd.New(1, 0)
	for range degree {
		if _, err := decCtx.Mul(product, product, reduced); err != nil {
			return false
		}
	}
	if !neg {
		return product.Cmp(power) == 0
	}
	// root^-degree == power  <=>  root^degree * power == 1
	if _, err := decCtx.Mul(product, product, power); err != nil {
		return false
	}
	return product.Cmp(apd.New(1, 0)) == 0
}
