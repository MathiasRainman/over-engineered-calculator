package game

import "errors"

// Amount is a magnitude value, Mantissa × 10^Exponent (ADR 0008). Go never
// computes with it: every operation goes through Arithmetic, which is
// magnitude itself. The float64 is only carried, between the database, the
// module and JSON. Game amounts are never negative.
type Amount struct {
	Mantissa float64
	Exponent int32
}

// Arithmetic is the part of magnitude the game needs. The service runs
// magnitude compiled to WebAssembly (package magwasm); tests may use a fake.
// Results are normalized: the mantissa is in [1, 10) by absolute value, or
// the amount is the zero (0, 0).
type Arithmetic interface {
	Normalize(a Amount) (Amount, error)
	Add(a, b Amount) (Amount, error)
	Sub(a, b Amount) (Amount, error)
	Mul(a, b Amount) (Amount, error)
	// Scale multiplies by a plain number, read by its shortest decimal digits.
	Scale(a Amount, factor float64) (Amount, error)
	// Cmp returns -1, 0 or 1.
	Cmp(a, b Amount) (int, error)
	// Format is magnitude's suffix style: 1.500K, 12.345M, 3.200e45.
	Format(a Amount, places uint32) (string, error)
}

// ErrArithmetic marks an Arithmetic error that no retry changes: a result
// out of range, an input that is not finite, an invalid argument. An
// Arithmetic wraps it in such errors; any other error may be transient.
var ErrArithmetic = errors.New("magnitude")

// amt builds an amount from integers, m × 10^e.
func amt(m int64, e int32) Amount { return Amount{Mantissa: float64(m), Exponent: e} }

var (
	zero = amt(0, 0)
	one  = amt(1, 0)
)

// calc runs a sequence of Arithmetic calls and keeps the first error, so the
// rules read as formulas. After an error every result is the zero; the
// caller checks err once at the end. rules are the runtime settings of the
// request or event it serves.
type calc struct {
	ar    Arithmetic
	err   error
	rules rules
}

func (c *calc) do(f func() (Amount, error)) Amount {
	if c.err != nil {
		return zero
	}
	r, err := f()
	if err != nil {
		c.err = err
		return zero
	}
	return r
}

func (c *calc) norm(a Amount) Amount {
	return c.do(func() (Amount, error) { return c.ar.Normalize(a) })
}
func (c *calc) add(a, b Amount) Amount { return c.do(func() (Amount, error) { return c.ar.Add(a, b) }) }
func (c *calc) sub(a, b Amount) Amount { return c.do(func() (Amount, error) { return c.ar.Sub(a, b) }) }
func (c *calc) mul(a, b Amount) Amount { return c.do(func() (Amount, error) { return c.ar.Mul(a, b) }) }

// times multiplies by a count.
func (c *calc) times(a Amount, n int64) Amount {
	return c.do(func() (Amount, error) { return c.ar.Scale(a, float64(n)) })
}

func (c *calc) cmp(a, b Amount) int {
	if c.err != nil {
		return 0
	}
	r, err := c.ar.Cmp(a, b)
	if err != nil {
		c.err = err
	}
	return r
}

func (c *calc) less(a, b Amount) bool { return c.cmp(a, b) < 0 }

func (c *calc) max(a, b Amount) Amount {
	if c.less(a, b) {
		return b
	}
	return a
}

// pow returns base^n for n >= 0 by square-and-multiply: magnitude's ABI has
// no power function.
func (c *calc) pow(base Amount, n int64) Amount {
	result := one
	for ; n > 0; n >>= 1 {
		if n&1 == 1 {
			result = c.mul(result, base)
		}
		if n > 1 {
			base = c.mul(base, base)
		}
	}
	return result
}

func (c *calc) format(a Amount) string {
	if c.err != nil {
		return ""
	}
	s, err := c.ar.Format(a, c.rules.places)
	if err != nil {
		c.err = err
	}
	return s
}

// displayPlaces is the default places of every display text, magnitude's
// default; the setting game.mantissa_places changes it. Every display text
// the service makes goes through format, so state, prices and the
// leaderboard always show the same places; none is stored or read back.
const displayPlaces = 3
