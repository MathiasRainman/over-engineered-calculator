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
	Normalize(amount Amount) (Amount, error)
	Add(left, right Amount) (Amount, error)
	Sub(left, right Amount) (Amount, error)
	Mul(left, right Amount) (Amount, error)
	// Scale multiplies by a plain number, read by its shortest decimal digits.
	Scale(amount Amount, factor float64) (Amount, error)
	// Cmp returns -1, 0 or 1.
	Cmp(left, right Amount) (int, error)
	// Format is magnitude's suffix style: 1.500K, 12.345M, 3.200e45.
	Format(amount Amount, places uint32) (string, error)
}

// ErrArithmetic marks an Arithmetic error that no retry changes: a result
// out of range, an input that is not finite, an invalid argument. An
// Arithmetic wraps it in such errors; any other error may be transient.
var ErrArithmetic = errors.New("magnitude")

// amt builds an amount from integers, mantissa × 10^exponent.
func amt(mantissa int64, exponent int32) Amount {
	return Amount{Mantissa: float64(mantissa), Exponent: exponent}
}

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

func (engine *calc) do(fn func() (Amount, error)) Amount {
	if engine.err != nil {
		return zero
	}
	result, err := fn()
	if err != nil {
		engine.err = err
		return zero
	}
	return result
}

func (engine *calc) norm(amount Amount) Amount {
	return engine.do(func() (Amount, error) { return engine.ar.Normalize(amount) })
}
func (engine *calc) add(left, right Amount) Amount {
	return engine.do(func() (Amount, error) { return engine.ar.Add(left, right) })
}
func (engine *calc) sub(left, right Amount) Amount {
	return engine.do(func() (Amount, error) { return engine.ar.Sub(left, right) })
}
func (engine *calc) mul(left, right Amount) Amount {
	return engine.do(func() (Amount, error) { return engine.ar.Mul(left, right) })
}

// times multiplies by a count.
func (engine *calc) times(amount Amount, count int64) Amount {
	return engine.do(func() (Amount, error) { return engine.ar.Scale(amount, float64(count)) })
}

func (engine *calc) cmp(left, right Amount) int {
	if engine.err != nil {
		return 0
	}
	order, err := engine.ar.Cmp(left, right)
	if err != nil {
		engine.err = err
	}
	return order
}

func (engine *calc) less(left, right Amount) bool { return engine.cmp(left, right) < 0 }

func (engine *calc) max(left, right Amount) Amount {
	if engine.less(left, right) {
		return right
	}
	return left
}

// pow returns base^count for count >= 0 by square-and-multiply: magnitude's ABI has
// no power function.
func (engine *calc) pow(base Amount, count int64) Amount {
	result := one
	for ; count > 0; count >>= 1 {
		if count&1 == 1 {
			result = engine.mul(result, base)
		}
		if count > 1 {
			base = engine.mul(base, base)
		}
	}
	return result
}

func (engine *calc) format(amount Amount) string {
	if engine.err != nil {
		return ""
	}
	str, err := engine.ar.Format(amount, engine.rules.places)
	if err != nil {
		engine.err = err
	}
	return str
}

// displayPlaces is the default for game.mantissa_places. Every display text
// goes through format, so all of them show the same places.
const displayPlaces = 3
