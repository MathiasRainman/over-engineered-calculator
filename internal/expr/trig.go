package expr

import "github.com/cockroachdb/apd/v3"

// Exact values at whole degrees in [0, 360); tan has poles at 90 and 270.
var (
	exactSin = map[int64]string{0: "0", 30: "0.5", 90: "1", 150: "0.5", 180: "0", 210: "-0.5", 270: "-1", 330: "-0.5"}
	exactTan = map[int64]string{0: "0", 45: "1", 135: "-1", 180: "0", 225: "1", 315: "-1"}
)

// trig computes sin, cos and tan by reducing modulo pi/2 and summing Taylor
// series. An inexact argument is known only to within its last digit u, so a
// sine or cosine below u is indistinguishable from zero and returned as 0:
// sin(pi) is 0 and tan(pi/2) a pole. Exact arguments are used as written.
func (ev *evaluator) trig(n *callNode, x value) (value, error) {
	p := int64(ev.ctx.Precision)
	ulp := adjustedExponent(x.d) - p + 1 // exponent of the last digit of x
	if !x.exact && !x.d.IsZero() && ulp >= 0 {
		return value{}, newError(KindLimit, n.sp,
			"argument of %s is too large for its %d digits to give a result", n.fn, ev.opts.Precision)
	}
	if x.d.IsZero() {
		if n.fn == "cos" {
			return value{d: apd.New(1, 0), exact: x.exact}, nil
		}
		return value{d: new(apd.Decimal), exact: x.exact}, nil
	}
	tooLarge := newError(KindLimit, n.sp, "argument of %s is too large in magnitude", n.fn)

	arg, unit := x.d, apd.New(1, toExponent(ulp))
	if ev.opts.Angle == Degrees {
		// Reduce modulo 360 exactly: the quotient must fit in the precision.
		c := apd.BaseContext.WithPrecision(toPrecision(max(adjustedExponent(x.d)+1, 0) + x.d.NumDigits() + 5))
		full := apd.New(360, 0)
		r := new(apd.Decimal)
		_, err := c.Rem(r, x.d, full)
		if err == nil && r.Negative && !r.IsZero() {
			_, err = c.Add(r, r, full)
		}
		if err != nil {
			return value{}, tooLarge
		}
		r.Negative = false
		if deg, ok := smallInteger(r); ok {
			s, found := "", false
			switch n.fn {
			case "sin":
				s, found = exactSin[deg]
			case "cos":
				s, found = exactSin[(deg+90)%360]
			case "tan":
				if deg == 90 || deg == 270 {
					return value{}, newError(KindDomain, n.sp, "tan is undefined at this angle")
				}
				s, found = exactTan[deg]
			}
			if found {
				d, _, _ := apd.NewFromString(s)
				return value{d: d, exact: x.exact}, nil
			}
		}
		arg = r
		unit = apd.New(175, toExponent(ulp-4)) // u in radians; 0.0175 > pi/180
	}

	// Reducing modulo pi/2 cancels the integer digits of arg, and the
	// remainder can be as small as u, so carry both.
	wp := 2*p + guardDigits + max(adjustedExponent(arg)+1, 0)
	if wp+2 > constDigits {
		return value{}, tooLarge
	}
	c := ev.ctx.WithPrecision(uint32(wp))
	pi := constantValue(ev.ctx.WithPrecision(uint32(wp+2)), piDigits)
	if ev.opts.Angle == Degrees {
		rad := new(apd.Decimal)
		ed := apd.MakeErrDecimal(c)
		ed.Mul(rad, arg, pi)
		ed.Quo(rad, rad, apd.New(180, 0))
		if ed.Err() != nil {
			return value{}, ev.arithError(n.sp, ed.Flags)
		}
		arg = rad
	}
	s, co, err := sinCos(c, arg, pi, ev.ctx.Precision+guardDigits)
	if err != nil {
		return value{}, ev.arithError(n.sp, 0)
	}
	if !x.exact {
		for _, d := range []*apd.Decimal{s, co} {
			if new(apd.Decimal).Abs(d).Cmp(unit) < 0 {
				d.SetInt64(0)
			}
		}
	}
	d := s
	switch n.fn {
	case "cos":
		d = co
	case "tan":
		if co.IsZero() {
			return value{}, newError(KindDomain, n.sp, "tan is undefined at this angle")
		}
		d = new(apd.Decimal)
		if _, err := ev.guardCtx().Quo(d, s, co); err != nil {
			return value{}, ev.arithError(n.sp, 0)
		}
	}
	if _, err := ev.ctx.Round(d, d); err != nil {
		return value{}, ev.arithError(n.sp, 0)
	}
	return value{d: d}, nil
}

// sinCos returns sin x and cos x rounded to prec digits. c must carry
// enough digits for the reduction of x modulo pi/2, and pi as many.
func sinCos(c *apd.Context, x, pi *apd.Decimal, prec uint32) (s, co *apd.Decimal, err error) {
	ed := apd.MakeErrDecimal(c)
	halfPi := new(apd.Decimal)
	ed.Quo(halfPi, pi, apd.New(2, 0))

	// k = round(x / (pi/2)), r = x - k*pi/2, so |r| <= pi/4.
	k := new(apd.Decimal)
	ed.Quo(k, x, halfPi)
	ed.RoundToIntegralValue(k, k)
	r := new(apd.Decimal)
	ed.Mul(r, k, halfPi)
	ed.Sub(r, x, r)
	if err := ed.Err(); err != nil {
		return nil, nil, err
	}

	sc := c.WithPrecision(prec)
	sr, err := taylor(sc, r, r, 2)
	if err != nil {
		return nil, nil, err
	}
	cr, err := taylor(sc, apd.New(1, 0), r, 1)
	if err != nil {
		return nil, nil, err
	}

	// sin(r + k*pi/2) rotates through sin r, cos r, -sin r, -cos r.
	var quadrant apd.Decimal
	if _, err := c.Rem(&quadrant, k, apd.New(4, 0)); err != nil {
		return nil, nil, err
	}
	q, _ := quadrant.Int64()
	switch (q + 4) % 4 {
	case 0:
		return sr, cr, nil
	case 1:
		return cr, sr.Neg(sr), nil
	case 2:
		return sr.Neg(sr), cr.Neg(cr), nil
	}
	return cr.Neg(cr), sr, nil
}

// taylor sums the sine (n = 2) or cosine (n = 1) series from its first term:
// each term is the previous one times -x^2 / (n(n+1)), n growing by 2.
func taylor(c *apd.Context, first, x *apd.Decimal, n int64) (*apd.Decimal, error) {
	sum := new(apd.Decimal).Set(first)
	if x.IsZero() {
		return sum, nil
	}
	ed := apd.MakeErrDecimal(c)
	x2 := new(apd.Decimal)
	ed.Mul(x2, x, x)
	term := new(apd.Decimal).Set(first)
	for ; ed.Err() == nil; n += 2 {
		ed.Mul(term, term, x2)
		ed.Quo(term, term, apd.New(n*(n+1), 0))
		term.Negative = !term.Negative
		if negligible(term, sum, c.Precision) {
			break
		}
		ed.Add(sum, sum, term)
	}
	return sum, ed.Err()
}

// inverseTrig computes asin, acos and atan, exactly where the angle is a
// whole number of degrees.
func (ev *evaluator) inverseTrig(n *callNode, x value) (value, error) {
	one := apd.New(1, 0)
	if n.fn != "atan" && new(apd.Decimal).Abs(x.d).Cmp(one) > 0 {
		return value{}, newError(KindDomain, n.sp, "%s is defined only from -1 to 1", n.fn)
	}

	c := ev.guardCtx()
	pi := constantValue(c.WithPrecision(c.Precision+2), piDigits)
	ed := apd.MakeErrDecimal(c)
	d := new(apd.Decimal)

	// The table arguments -1, -0.5, 0, 0.5 and 1 are where 2x is an integer from -2 to 2.
	deg, exact := int64(0), false
	twice := new(apd.Decimal)
	if _, err := apd.BaseContext.Mul(twice, x.d, apd.New(2, 0)); err == nil {
		if k, ok := smallInteger(twice); ok && -2 <= k && k <= 2 {
			deg, exact = [...]int64{-90, -30, 0, 30, 90}[k+2], true
			switch n.fn {
			case "acos":
				deg = 90 - deg
			case "atan":
				deg, exact = 45*k/2, k%2 == 0
			}
		}
	}

	if exact {
		if ev.opts.Angle == Degrees || deg == 0 {
			return value{d: apd.New(deg, 0), exact: x.exact}, nil
		}
		ed.Mul(d, pi, apd.New(deg, 0))
		ed.Quo(d, d, apd.New(180, 0))
	} else {
		switch n.fn {
		case "asin":
			// asin x = atan(x / sqrt((1-x)(1+x))); the product keeps precision near |x| = 1.
			t, u := new(apd.Decimal), new(apd.Decimal)
			ed.Sub(t, one, x.d)
			ed.Add(u, one, x.d)
			ed.Mul(t, t, u)
			ed.Sqrt(t, t)
			ed.Quo(d, x.d, t)
		case "acos":
			// acos x = 2 atan(sqrt((1-x)/(1+x))) does not cancel near x = 1, as pi/2 - asin x would.
			t, u := new(apd.Decimal), new(apd.Decimal)
			ed.Sub(t, one, x.d)
			ed.Add(u, one, x.d)
			ed.Quo(t, t, u)
			ed.Sqrt(d, t)
		default:
			d.Set(x.d)
		}
		if err := ed.Err(); err != nil {
			return value{}, ev.arithError(n.sp, ed.Flags)
		}
		a, err := atan(c, d, pi)
		if err != nil {
			return value{}, ev.arithError(n.sp, 0)
		}
		d = a
		if n.fn == "acos" {
			ed.Mul(d, d, apd.New(2, 0))
		}
		if ev.opts.Angle == Degrees {
			ed.Mul(d, d, apd.New(180, 0))
			ed.Quo(d, d, pi)
		}
	}
	if err := ed.Err(); err != nil {
		return value{}, ev.arithError(n.sp, ed.Flags)
	}
	if _, err := ev.ctx.Round(d, d); err != nil {
		return value{}, ev.arithError(n.sp, 0)
	}
	return value{d: d}, nil
}

// atan returns atan x with the precision of c. It reduces |x| > 1 with
// pi/2 - atan(1/x), halves with atan x = 2 atan(x / (1 + sqrt(1 + x^2)))
// until |x| <= 0.1, and sums the series.
func atan(c *apd.Context, x, pi *apd.Decimal) (*apd.Decimal, error) {
	ed := apd.MakeErrDecimal(c)
	one := apd.New(1, 0)
	a := new(apd.Decimal).Abs(x)

	invert := a.Cmp(one) > 0
	if invert {
		ed.Quo(a, one, a)
	}
	tenth := apd.New(1, -1)
	doublings := int64(0)
	t := new(apd.Decimal)
	for a.Cmp(tenth) > 0 {
		ed.Mul(t, a, a)
		ed.Add(t, t, one)
		ed.Sqrt(t, t)
		ed.Add(t, t, one)
		ed.Quo(a, a, t)
		doublings++
		if ed.Err() != nil {
			return nil, ed.Err()
		}
	}

	// atan a = a - a^3/3 + a^5/5 - ...
	sum := new(apd.Decimal).Set(a)
	if !a.IsZero() {
		a2 := new(apd.Decimal)
		ed.Mul(a2, a, a)
		pow := new(apd.Decimal).Set(a)
		term := new(apd.Decimal)
		for k := int64(3); ; k += 2 {
			ed.Mul(pow, pow, a2)
			pow.Negative = !pow.Negative
			ed.Quo(term, pow, apd.New(k, 0))
			if negligible(term, sum, c.Precision) || ed.Err() != nil {
				break
			}
			ed.Add(sum, sum, term)
		}
	}
	ed.Mul(sum, sum, apd.New(1<<doublings, 0))
	if invert {
		ed.Quo(t, pi, apd.New(2, 0))
		ed.Sub(sum, t, sum)
	}
	sum.Negative = x.Negative && !sum.IsZero()
	return sum, ed.Err()
}

// negligible reports whether adding term to sum changes nothing at prec digits.
func negligible(term, sum *apd.Decimal, prec uint32) bool {
	return term.IsZero() || adjustedExponent(term) < adjustedExponent(sum)-int64(prec)-1
}
