package expr

import "github.com/cockroachdb/apd/v3"

// power computes left^right for the '^' operator and pow(left, right).
func (ev *evaluator) power(sp span, left, right value) (value, error) {
	exact := left.exact && right.exact
	one := apd.New(1, 0)
	switch {
	case right.dec.IsZero():
		// 0^0 is 1, as in IEEE 754 pow and most calculators.
		return value{dec: one, exact: exact}, nil
	case left.dec.IsZero():
		if right.dec.Sign() < 0 {
			return value{}, newError(KindDivisionByZero, sp, "zero to a negative power")
		}
		return value{dec: new(apd.Decimal), exact: exact}, nil
	case left.dec.Cmp(one) == 0:
		// Handled here because the size estimate below is 0 for any right,
		// and apd would expand a huge integer right digit by digit.
		return value{dec: one, exact: exact}, nil
	}

	yInt := isInteger(right.dec)
	if left.dec.Sign() < 0 && !yInt {
		return value{}, newError(KindDomain, sp, "a negative number to a non-integer power is not a real number")
	}
	if left.dec.Cmp(apd.New(-1, 0)) == 0 {
		// The parity of an integer right is that of its integer coefficient.
		var integ apd.Decimal
		right.dec.Modf(&integ, nil)
		odd := right.dec.Exponent <= 0 && integ.Coeff.Bit(0) == 1
		if odd {
			return value{dec: apd.New(-1, 0), exact: exact}, nil
		}
		return value{dec: one, exact: exact}, nil
	}

	// Refuse results far out of range before the real work, using
	// log10|left^right| = right*log10|left| at a few digits: apd squares left once per bit of
	// an integer right, so this bounds the cost.
	est := ev.ctx.WithPrecision(12)
	size := new(apd.Decimal).Abs(left.dec)
	ed := apd.MakeErrDecimal(est)
	ed.Log10(size, size)
	ed.Mul(size, size, right.dec)
	if err := ed.Err(); err != nil {
		return value{}, ev.arithError(sp, ed.Flags)
	}
	bound := apd.New(int64(ev.opts.MaxExponent)+2, 0)
	if size.Cmp(bound) > 0 {
		return value{}, ev.rangeError(sp, true)
	}
	if size.Cmp(bound.Neg(bound)) < 0 {
		return value{}, ev.rangeError(sp, false)
	}

	// apd's Pow needs an integer right to fit in the precision; widen, then round once.
	decCtx := ev.ctx
	if digits := adjustedExponent(right.dec) + 1; yInt && digits > int64(ev.ctx.Precision) {
		decCtx = ev.ctx.WithPrecision(toPrecision(digits + guardDigits))
	}
	dec := new(apd.Decimal)
	cond, err := decCtx.Pow(dec, left.dec, right.dec)
	if err != nil {
		return value{}, ev.arithError(sp, cond)
	}
	if decCtx != ev.ctx {
		rc, err := ev.ctx.Round(dec, dec)
		if err != nil {
			return value{}, ev.arithError(sp, rc)
		}
		cond |= rc
	}
	return value{dec: dec, exact: exact && !cond.Inexact()}, nil
}

// factorial computes n! for an integer 0 <= n <= MaxFactorial.
func (ev *evaluator) factorial(postfix *postfixNode, arg value) (value, error) {
	if !isInteger(arg.dec) || arg.dec.Sign() < 0 {
		return value{}, newError(KindDomain, postfix.sp, "factorial is defined only for non-negative integers")
	}
	if arg.dec.Cmp(apd.New(int64(ev.opts.MaxFactorial), 0)) > 0 {
		return value{}, newError(KindLimit, postfix.sp, "factorial argument is larger than %d", ev.opts.MaxFactorial)
	}
	count, _ := arg.dec.Int64() // fits: at most MaxFactorial
	dec := apd.New(1, 0)
	exact := arg.exact
	limit := int64(ev.opts.MaxExponent)
	for factor := int64(2); factor <= count; factor++ {
		cond, err := ev.ctx.Mul(dec, dec, apd.New(factor, 0))
		if err != nil {
			return value{}, ev.arithError(postfix.sp, cond)
		}
		exact = exact && !cond.Inexact()
		if adjustedExponent(dec) > limit {
			return value{}, ev.rangeError(postfix.sp, true)
		}
	}
	return value{dec: dec, exact: exact}, nil
}

// isInteger reports whether dec has no fractional part.
func isInteger(dec *apd.Decimal) bool {
	var frac apd.Decimal
	dec.Modf(nil, &frac)
	return frac.IsZero()
}

// smallInteger returns dec as an int64 when it is an integer that fits.
func smallInteger(dec *apd.Decimal) (int64, bool) {
	if !isInteger(dec) {
		return 0, false
	}
	val, err := dec.Int64()
	return val, err == nil
}

// toPrecision and toExponent clamp to apd's range so conversions cannot wrap.
func toPrecision(digits int64) uint32 { return uint32(min(max(digits, 1), apd.MaxExponent)) }

func toExponent(exp int64) int32 { return int32(min(max(exp, apd.MinExponent), apd.MaxExponent)) }
