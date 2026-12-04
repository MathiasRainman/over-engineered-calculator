package game

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
)

// bigArith is Arithmetic in math/big, to 15 significant digits like
// magnitude, for the unit tests of the rules. The real module is tested in
// package magwasm and by cmd/game's acceptance test.
type bigArith struct{}

const bigPrec = 512

func toBig(a Amount) *big.Float {
	f := new(big.Float).SetPrec(bigPrec).SetFloat64(a.Mantissa)
	e := int64(a.Exponent)
	p := new(big.Float).SetPrec(bigPrec).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(max(e, -e)), nil))
	if e >= 0 {
		return f.Mul(f, p)
	}
	return f.Quo(f, p)
}

func fromBig(f *big.Float) (Amount, error) {
	if f.Sign() == 0 {
		return Amount{}, nil
	}
	mant, exp, _ := strings.Cut(f.Text('e', 14), "e")
	m, err := strconv.ParseFloat(mant, 64)
	if err != nil {
		return Amount{}, err
	}
	e, err := strconv.ParseInt(exp, 10, 32)
	if err != nil {
		return Amount{}, err
	}
	return Amount{Mantissa: m, Exponent: int32(e)}, nil
}

func check(as ...Amount) error {
	for _, a := range as {
		if math.IsNaN(a.Mantissa) || math.IsInf(a.Mantissa, 0) {
			return fmt.Errorf("%w: not finite: %v", ErrArithmetic, a)
		}
	}
	return nil
}

func (bigArith) Normalize(a Amount) (Amount, error) {
	if err := check(a); err != nil {
		return Amount{}, err
	}
	return fromBig(toBig(a))
}

func (bigArith) Add(a, b Amount) (Amount, error) {
	if err := check(a, b); err != nil {
		return Amount{}, err
	}
	return fromBig(new(big.Float).SetPrec(bigPrec).Add(toBig(a), toBig(b)))
}

func (bigArith) Sub(a, b Amount) (Amount, error) {
	if err := check(a, b); err != nil {
		return Amount{}, err
	}
	return fromBig(new(big.Float).SetPrec(bigPrec).Sub(toBig(a), toBig(b)))
}

func (bigArith) Mul(a, b Amount) (Amount, error) {
	if err := check(a, b); err != nil {
		return Amount{}, err
	}
	return fromBig(new(big.Float).SetPrec(bigPrec).Mul(toBig(a), toBig(b)))
}

func (x bigArith) Scale(a Amount, factor float64) (Amount, error) {
	f, err := strconv.ParseFloat(strconv.FormatFloat(factor, 'g', -1, 64), 64)
	if err != nil {
		return Amount{}, err
	}
	return x.Mul(a, Amount{Mantissa: f})
}

func (bigArith) Cmp(a, b Amount) (int, error) {
	if err := check(a, b); err != nil {
		return 0, err
	}
	return toBig(a).Cmp(toBig(b)), nil
}

func (bigArith) Format(a Amount, places uint32) (string, error) {
	n, err := fromBig(toBig(a))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%.*fe%d", places, n.Mantissa, n.Exponent), nil
}
