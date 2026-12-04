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
func (ev *evaluator) trig(call *callNode, operand value) (value, error) {
	prec := int64(ev.ctx.Precision)
	ulp := adjustedExponent(operand.dec) - prec + 1 // exponent of the last digit of operand
	if !operand.exact && !operand.dec.IsZero() && ulp >= 0 {
		return value{}, newError(KindLimit, call.sp,
			"argument of %s is too large for its %d digits to give a result", call.fn, ev.opts.Precision)
	}
	if operand.dec.IsZero() {
		if call.fn == "cos" {
			return value{dec: apd.New(1, 0), exact: operand.exact}, nil
		}
		return value{dec: new(apd.Decimal), exact: operand.exact}, nil
	}
	tooLarge := newError(KindLimit, call.sp, "argument of %s is too large in magnitude", call.fn)

	arg, unit := operand.dec, apd.New(1, toExponent(ulp))
	if ev.opts.Angle == Degrees {
		// Reduce modulo 360 exactly: the quotient must fit in the precision.
		decCtx := apd.BaseContext.WithPrecision(toPrecision(max(adjustedExponent(operand.dec)+1, 0) + operand.dec.NumDigits() + 5))
		full := apd.New(360, 0)
		rem := new(apd.Decimal)
		_, err := decCtx.Rem(rem, operand.dec, full)
		if err == nil && rem.Negative && !rem.IsZero() {
			_, err = decCtx.Add(rem, rem, full)
		}
		if err != nil {
			return value{}, tooLarge
		}
		rem.Negative = false
		if deg, ok := smallInteger(rem); ok {
			str, found := "", false
			switch call.fn {
			case "sin":
				str, found = exactSin[deg]
			case "cos":
				str, found = exactSin[(deg+90)%360]
			case "tan":
				if deg == 90 || deg == 270 {
					return value{}, newError(KindDomain, call.sp, "tan is undefined at this angle")
				}
				str, found = exactTan[deg]
			}
			if found {
				dec, _, _ := apd.NewFromString(str)
				return value{dec: dec, exact: operand.exact}, nil
			}
		}
		arg = rem
		unit = apd.New(175, toExponent(ulp-4)) // u in radians; 0.0175 > pi/180
	}

	// Reducing modulo pi/2 cancels the integer digits of arg, and the
	// remainder can be as small as u, so carry both.
	wp := 2*prec + guardDigits + max(adjustedExponent(arg)+1, 0)
	if wp+2 > constDigits {
		return value{}, tooLarge
	}
	decCtx := ev.ctx.WithPrecision(uint32(wp))
	pi := constantValue(ev.ctx.WithPrecision(uint32(wp+2)), piDigits)
	if ev.opts.Angle == Degrees {
		rad := new(apd.Decimal)
		ed := apd.MakeErrDecimal(decCtx)
		ed.Mul(rad, arg, pi)
		ed.Quo(rad, rad, apd.New(180, 0))
		if ed.Err() != nil {
			return value{}, ev.arithError(call.sp, ed.Flags)
		}
		arg = rad
	}
	sin, co, err := sinCos(decCtx, arg, pi, ev.ctx.Precision+guardDigits)
	if err != nil {
		return value{}, ev.arithError(call.sp, 0)
	}
	if !operand.exact {
		for _, dec := range []*apd.Decimal{sin, co} {
			if new(apd.Decimal).Abs(dec).Cmp(unit) < 0 {
				dec.SetInt64(0)
			}
		}
	}
	dec := sin
	switch call.fn {
	case "cos":
		dec = co
	case "tan":
		if co.IsZero() {
			return value{}, newError(KindDomain, call.sp, "tan is undefined at this angle")
		}
		dec = new(apd.Decimal)
		if _, err := ev.guardCtx().Quo(dec, sin, co); err != nil {
			return value{}, ev.arithError(call.sp, 0)
		}
	}
	if _, err := ev.ctx.Round(dec, dec); err != nil {
		return value{}, ev.arithError(call.sp, 0)
	}
	return value{dec: dec}, nil
}

// sinCos returns sin arg and cos arg rounded to prec digits. decCtx must carry
// enough digits for the reduction of arg modulo pi/2, and pi as many.
func sinCos(decCtx *apd.Context, arg, pi *apd.Decimal, prec uint32) (sin, co *apd.Decimal, err error) {
	ed := apd.MakeErrDecimal(decCtx)
	halfPi := new(apd.Decimal)
	ed.Quo(halfPi, pi, apd.New(2, 0))

	// quarters = round(arg / (pi/2)), rem = arg - quarters*pi/2, so |rem| <= pi/4.
	quarters := new(apd.Decimal)
	ed.Quo(quarters, arg, halfPi)
	ed.RoundToIntegralValue(quarters, quarters)
	rem := new(apd.Decimal)
	ed.Mul(rem, quarters, halfPi)
	ed.Sub(rem, arg, rem)
	if err := ed.Err(); err != nil {
		return nil, nil, err
	}

	sc := decCtx.WithPrecision(prec)
	sr, err := taylor(sc, rem, rem, 2)
	if err != nil {
		return nil, nil, err
	}
	cr, err := taylor(sc, apd.New(1, 0), rem, 1)
	if err != nil {
		return nil, nil, err
	}

	// sin(rem + quarters*pi/2) rotates through sin rem, cos rem, -sin rem, -cos rem.
	var quadrant apd.Decimal
	if _, err := decCtx.Rem(&quadrant, quarters, apd.New(4, 0)); err != nil {
		return nil, nil, err
	}
	quarter, _ := quadrant.Int64()
	switch (quarter + 4) % 4 {
	case 0:
		return sr, cr, nil
	case 1:
		return cr, sr.Neg(sr), nil
	case 2:
		return sr.Neg(sr), cr.Neg(cr), nil
	}
	return cr.Neg(cr), sr, nil
}

// taylor sums the sine (order = 2) or cosine (order = 1) series from its first term:
// each term is the previous one times -arg^2 / (order(order+1)), order growing by 2.
func taylor(decCtx *apd.Context, first, arg *apd.Decimal, order int64) (*apd.Decimal, error) {
	sum := new(apd.Decimal).Set(first)
	if arg.IsZero() {
		return sum, nil
	}
	ed := apd.MakeErrDecimal(decCtx)
	x2 := new(apd.Decimal)
	ed.Mul(x2, arg, arg)
	term := new(apd.Decimal).Set(first)
	for ; ed.Err() == nil; order += 2 {
		ed.Mul(term, term, x2)
		ed.Quo(term, term, apd.New(order*(order+1), 0))
		term.Negative = !term.Negative
		if negligible(term, sum, decCtx.Precision) {
			break
		}
		ed.Add(sum, sum, term)
	}
	return sum, ed.Err()
}

// inverseTrig computes asin, acos and atan, exactly where the angle is a
// whole number of degrees.
func (ev *evaluator) inverseTrig(call *callNode, arg value) (value, error) {
	one := apd.New(1, 0)
	if call.fn != "atan" && new(apd.Decimal).Abs(arg.dec).Cmp(one) > 0 {
		return value{}, newError(KindDomain, call.sp, "%s is defined only from -1 to 1", call.fn)
	}

	decCtx := ev.guardCtx()
	pi := constantValue(decCtx.WithPrecision(decCtx.Precision+2), piDigits)
	ed := apd.MakeErrDecimal(decCtx)
	dec := new(apd.Decimal)

	// The table arguments -1, -0.5, 0, 0.5 and 1 are where 2x is an integer from -2 to 2.
	deg, exact := int64(0), false
	twice := new(apd.Decimal)
	if _, err := apd.BaseContext.Mul(twice, arg.dec, apd.New(2, 0)); err == nil {
		if whole, ok := smallInteger(twice); ok && -2 <= whole && whole <= 2 {
			deg, exact = [...]int64{-90, -30, 0, 30, 90}[whole+2], true
			switch call.fn {
			case "acos":
				deg = 90 - deg
			case "atan":
				deg, exact = 45*whole/2, whole%2 == 0
			}
		}
	}

	if exact {
		if ev.opts.Angle == Degrees || deg == 0 {
			return value{dec: apd.New(deg, 0), exact: arg.exact}, nil
		}
		ed.Mul(dec, pi, apd.New(deg, 0))
		ed.Quo(dec, dec, apd.New(180, 0))
	} else {
		switch call.fn {
		case "asin":
			// asin arg = atan(arg / sqrt((1-arg)(1+arg))); the product keeps precision near |arg| = 1.
			diff, sum := new(apd.Decimal), new(apd.Decimal)
			ed.Sub(diff, one, arg.dec)
			ed.Add(sum, one, arg.dec)
			ed.Mul(diff, diff, sum)
			ed.Sqrt(diff, diff)
			ed.Quo(dec, arg.dec, diff)
		case "acos":
			// acos arg = 2 atan(sqrt((1-arg)/(1+arg))) does not cancel near arg = 1, as pi/2 - asin arg would.
			diff, sum := new(apd.Decimal), new(apd.Decimal)
			ed.Sub(diff, one, arg.dec)
			ed.Add(sum, one, arg.dec)
			ed.Quo(diff, diff, sum)
			ed.Sqrt(dec, diff)
		default:
			dec.Set(arg.dec)
		}
		if err := ed.Err(); err != nil {
			return value{}, ev.arithError(call.sp, ed.Flags)
		}
		angle, err := atan(decCtx, dec, pi)
		if err != nil {
			return value{}, ev.arithError(call.sp, 0)
		}
		dec = angle
		if call.fn == "acos" {
			ed.Mul(dec, dec, apd.New(2, 0))
		}
		if ev.opts.Angle == Degrees {
			ed.Mul(dec, dec, apd.New(180, 0))
			ed.Quo(dec, dec, pi)
		}
	}
	if err := ed.Err(); err != nil {
		return value{}, ev.arithError(call.sp, ed.Flags)
	}
	if _, err := ev.ctx.Round(dec, dec); err != nil {
		return value{}, ev.arithError(call.sp, 0)
	}
	return value{dec: dec}, nil
}

// atan returns atan arg with the precision of decCtx. It reduces |arg| > 1 with
// pi/2 - atan(1/arg), halves with atan arg = 2 atan(arg / (1 + sqrt(1 + arg^2)))
// until |arg| <= 0.1, and sums the series.
func atan(decCtx *apd.Context, arg, pi *apd.Decimal) (*apd.Decimal, error) {
	ed := apd.MakeErrDecimal(decCtx)
	one := apd.New(1, 0)
	abs := new(apd.Decimal).Abs(arg)

	invert := abs.Cmp(one) > 0
	if invert {
		ed.Quo(abs, one, abs)
	}
	tenth := apd.New(1, -1)
	doublings := int64(0)
	scratch := new(apd.Decimal)
	for abs.Cmp(tenth) > 0 {
		ed.Mul(scratch, abs, abs)
		ed.Add(scratch, scratch, one)
		ed.Sqrt(scratch, scratch)
		ed.Add(scratch, scratch, one)
		ed.Quo(abs, abs, scratch)
		doublings++
		if ed.Err() != nil {
			return nil, ed.Err()
		}
	}

	// atan abs = abs - abs^3/3 + abs^5/5 - ...
	sum := new(apd.Decimal).Set(abs)
	if !abs.IsZero() {
		a2 := new(apd.Decimal)
		ed.Mul(a2, abs, abs)
		pow := new(apd.Decimal).Set(abs)
		term := new(apd.Decimal)
		for odd := int64(3); ; odd += 2 {
			ed.Mul(pow, pow, a2)
			pow.Negative = !pow.Negative
			ed.Quo(term, pow, apd.New(odd, 0))
			if negligible(term, sum, decCtx.Precision) || ed.Err() != nil {
				break
			}
			ed.Add(sum, sum, term)
		}
	}
	ed.Mul(sum, sum, apd.New(1<<doublings, 0))
	if invert {
		ed.Quo(scratch, pi, apd.New(2, 0))
		ed.Sub(sum, scratch, sum)
	}
	sum.Negative = arg.Negative && !sum.IsZero()
	return sum, ed.Err()
}

// negligible reports whether adding term to sum changes nothing at prec digits.
func negligible(term, sum *apd.Decimal, prec uint32) bool {
	return term.IsZero() || adjustedExponent(term) < adjustedExponent(sum)-int64(prec)-1
}
