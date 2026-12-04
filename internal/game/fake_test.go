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

func toBig(amount Amount) *big.Float {
	num := new(big.Float).SetPrec(bigPrec).SetFloat64(amount.Mantissa)
	exp := int64(amount.Exponent)
	pow := new(big.Float).SetPrec(bigPrec).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(max(exp, -exp)), nil))
	if exp >= 0 {
		return num.Mul(num, pow)
	}
	return num.Quo(num, pow)
}

func fromBig(num *big.Float) (Amount, error) {
	if num.Sign() == 0 {
		return Amount{}, nil
	}
	mant, exp, _ := strings.Cut(num.Text('e', 14), "e")
	mantissa, err := strconv.ParseFloat(mant, 64)
	if err != nil {
		return Amount{}, err
	}
	exponent, err := strconv.ParseInt(exp, 10, 32)
	if err != nil {
		return Amount{}, err
	}
	return Amount{Mantissa: mantissa, Exponent: int32(exponent)}, nil
}

func check(as ...Amount) error {
	for _, amount := range as {
		if math.IsNaN(amount.Mantissa) || math.IsInf(amount.Mantissa, 0) {
			return fmt.Errorf("%w: not finite: %v", ErrArithmetic, amount)
		}
	}
	return nil
}

func (bigArith) Normalize(amount Amount) (Amount, error) {
	if err := check(amount); err != nil {
		return Amount{}, err
	}
	return fromBig(toBig(amount))
}

func (bigArith) Add(left, right Amount) (Amount, error) {
	if err := check(left, right); err != nil {
		return Amount{}, err
	}
	return fromBig(new(big.Float).SetPrec(bigPrec).Add(toBig(left), toBig(right)))
}

func (bigArith) Sub(left, right Amount) (Amount, error) {
	if err := check(left, right); err != nil {
		return Amount{}, err
	}
	return fromBig(new(big.Float).SetPrec(bigPrec).Sub(toBig(left), toBig(right)))
}

func (bigArith) Mul(left, right Amount) (Amount, error) {
	if err := check(left, right); err != nil {
		return Amount{}, err
	}
	return fromBig(new(big.Float).SetPrec(bigPrec).Mul(toBig(left), toBig(right)))
}

func (arith bigArith) Scale(amount Amount, factor float64) (Amount, error) {
	scaled, err := strconv.ParseFloat(strconv.FormatFloat(factor, 'g', -1, 64), 64)
	if err != nil {
		return Amount{}, err
	}
	return arith.Mul(amount, Amount{Mantissa: scaled})
}

func (bigArith) Cmp(left, right Amount) (int, error) {
	if err := check(left, right); err != nil {
		return 0, err
	}
	return toBig(left).Cmp(toBig(right)), nil
}

func (bigArith) Format(amount Amount, places uint32) (string, error) {
	norm, err := fromBig(toBig(amount))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%.*fe%d", places, norm.Mantissa, norm.Exponent), nil
}
