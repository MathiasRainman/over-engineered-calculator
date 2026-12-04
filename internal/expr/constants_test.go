package expr

import (
	"math/big"
	"strings"
	"testing"
)

// TestConstantDigits recomputes the stored digits in exact integer
// arithmetic with methods that share no code with the package: Machin's
// formula pi = 16 atan(1/5) - 4 atan(1/239) and e = sum 1/k!.
func TestConstantDigits(t *testing.T) {
	const extra = 20
	unity := new(big.Int).Exp(big.NewInt(10), big.NewInt(constDigits-1+extra), nil)

	pi := new(big.Int).Mul(big.NewInt(16), arctanInverse(5, unity))
	pi.Sub(pi, new(big.Int).Mul(big.NewInt(4), arctanInverse(239, unity)))

	e := new(big.Int)
	term := new(big.Int).Set(unity)
	for k := int64(1); term.Sign() > 0; k++ {
		e.Add(e, term)
		term.Quo(term, big.NewInt(k))
	}

	for _, tc := range []struct {
		name   string
		stored string
		got    *big.Int
	}{
		{"pi", piDigits, pi},
		{"e", eDigits, e},
	} {
		stored := strings.Replace(tc.stored, ".", "", 1)
		if len(stored) != constDigits {
			t.Errorf("%s: %d digits stored, want %d", tc.name, len(stored), constDigits)
		}
		if got := tc.got.String()[:constDigits]; got != stored {
			t.Errorf("%s: stored digits differ from the computed ones", tc.name)
		}
	}
}

// arctanInverse returns atan(1/x) * unity, truncated.
func arctanInverse(x int64, unity *big.Int) *big.Int {
	bx := big.NewInt(x)
	x2 := big.NewInt(x * x)
	power := new(big.Int).Quo(unity, bx) // unity / x^(2k+1)
	sum := new(big.Int).Set(power)
	for k := int64(1); power.Sign() > 0; k++ {
		power.Quo(power, x2)
		term := new(big.Int).Quo(power, big.NewInt(2*k+1))
		if k%2 == 1 {
			sum.Sub(sum, term)
		} else {
			sum.Add(sum, term)
		}
	}
	return sum
}
