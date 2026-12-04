package expr

import "github.com/cockroachdb/apd/v3"

// power computes x^y for the '^' operator and pow(x, y).
func (ev *evaluator) power(sp span, x, y value) (value, error) {
	exact := x.exact && y.exact
	one := apd.New(1, 0)
	switch {
	case y.d.IsZero():
		// 0^0 is 1, as in IEEE 754 pow and most calculators.
		return value{d: one, exact: exact}, nil
	case x.d.IsZero():
		if y.d.Sign() < 0 {
			return value{}, newError(KindDivisionByZero, sp, "zero to a negative power")
		}
		return value{d: new(apd.Decimal), exact: exact}, nil
	case x.d.Cmp(one) == 0:
		// Handled here because the size estimate below is 0 for any y,
		// and apd would expand a huge integer y digit by digit.
		return value{d: one, exact: exact}, nil
	}

	yInt := isInteger(y.d)
	if x.d.Sign() < 0 && !yInt {
		return value{}, newError(KindDomain, sp, "a negative number to a non-integer power is not a real number")
	}
	if x.d.Cmp(apd.New(-1, 0)) == 0 {
		// The parity of an integer y is that of its integer coefficient.
		var integ apd.Decimal
		y.d.Modf(&integ, nil)
		odd := y.d.Exponent <= 0 && integ.Coeff.Bit(0) == 1
		if odd {
			return value{d: apd.New(-1, 0), exact: exact}, nil
		}
		return value{d: one, exact: exact}, nil
	}

	// Refuse results far out of range before the real work, using
	// log10|x^y| = y*log10|x| at a few digits: apd squares x once per bit of
	// an integer y, so this bounds the cost.
	est := ev.ctx.WithPrecision(12)
	size := new(apd.Decimal).Abs(x.d)
	ed := apd.MakeErrDecimal(est)
	ed.Log10(size, size)
	ed.Mul(size, size, y.d)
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

	// apd's Pow needs an integer y to fit in the precision; widen, then round once.
	c := ev.ctx
	if digits := adjustedExponent(y.d) + 1; yInt && digits > int64(ev.ctx.Precision) {
		c = ev.ctx.WithPrecision(toPrecision(digits + guardDigits))
	}
	d := new(apd.Decimal)
	cond, err := c.Pow(d, x.d, y.d)
	if err != nil {
		return value{}, ev.arithError(sp, cond)
	}
	if c != ev.ctx {
		rc, err := ev.ctx.Round(d, d)
		if err != nil {
			return value{}, ev.arithError(sp, rc)
		}
		cond |= rc
	}
	return value{d: d, exact: exact && !cond.Inexact()}, nil
}

// factorial computes n! for an integer 0 <= n <= MaxFactorial.
func (ev *evaluator) factorial(n *postfixNode, x value) (value, error) {
	if !isInteger(x.d) || x.d.Sign() < 0 {
		return value{}, newError(KindDomain, n.sp, "factorial is defined only for non-negative integers")
	}
	if x.d.Cmp(apd.New(int64(ev.opts.MaxFactorial), 0)) > 0 {
		return value{}, newError(KindLimit, n.sp, "factorial argument is larger than %d", ev.opts.MaxFactorial)
	}
	count, _ := x.d.Int64() // fits: at most MaxFactorial
	d := apd.New(1, 0)
	exact := x.exact
	limit := int64(ev.opts.MaxExponent)
	for i := int64(2); i <= count; i++ {
		cond, err := ev.ctx.Mul(d, d, apd.New(i, 0))
		if err != nil {
			return value{}, ev.arithError(n.sp, cond)
		}
		exact = exact && !cond.Inexact()
		if adjustedExponent(d) > limit {
			return value{}, ev.rangeError(n.sp, true)
		}
	}
	return value{d: d, exact: exact}, nil
}

// isInteger reports whether d has no fractional part.
func isInteger(d *apd.Decimal) bool {
	var frac apd.Decimal
	d.Modf(nil, &frac)
	return frac.IsZero()
}

// smallInteger returns d as an int64 when it is an integer that fits.
func smallInteger(d *apd.Decimal) (int64, bool) {
	if !isInteger(d) {
		return 0, false
	}
	i, err := d.Int64()
	return i, err == nil
}

// toPrecision and toExponent clamp to apd's range so conversions cannot wrap.
func toPrecision(digits int64) uint32 { return uint32(min(max(digits, 1), apd.MaxExponent)) }

func toExponent(e int64) int32 { return int32(min(max(e, apd.MinExponent), apd.MaxExponent)) }
