package magwasm

import (
	"errors"
	"math"
	"sync"
	"testing"

	"github.com/MathiasRainman/over-engineered-calculator/internal/game"
)

func newMag(test *testing.T) *Magnitude {
	test.Helper()
	mag, err := New(test.Context())
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { _ = mag.Close(test.Context()) })
	return mag
}

func amount(mantissa float64, exponent int32) game.Amount {
	return game.Amount{Mantissa: mantissa, Exponent: exponent}
}

func TestArithmetic(test *testing.T) {
	mag := newMag(test)
	for _, tt := range []struct {
		name string
		call func() (game.Amount, error)
		want game.Amount
	}{
		{"normalize", func() (game.Amount, error) { return mag.Normalize(amount(1500, 0)) }, amount(1.5, 3)},
		{"normalize zero", func() (game.Amount, error) { return mag.Normalize(amount(0, 7)) }, amount(0, 0)},
		{"add", func() (game.Amount, error) { return mag.Add(amount(1, 3), amount(5, 2)) }, amount(1.5, 3)},
		{"sub", func() (game.Amount, error) { return mag.Sub(amount(1.5, 3), amount(5, 2)) }, amount(1, 3)},
		{"sub to zero", func() (game.Amount, error) { return mag.Sub(amount(1.5, 3), amount(1.5, 3)) }, amount(0, 0)},
		{"mul past float64", func() (game.Amount, error) { return mag.Mul(amount(5, 300), amount(4, 300)) }, amount(2, 601)},
		{"scale", func() (game.Amount, error) { return mag.Scale(amount(2, 0), 0.5) }, amount(1, 0)},
	} {
		got, err := tt.call()
		if err != nil || got != tt.want {
			test.Errorf("%s: got %v %v, want %v", tt.name, got, err, tt.want)
		}
	}
}

func TestCmp(test *testing.T) {
	mag := newMag(test)
	for _, tt := range []struct {
		left, right game.Amount
		want        int
	}{
		{amount(1, 3), amount(999, 0), 1},
		{amount(1000, 0), amount(1, 3), 0},
		{amount(0, 0), amount(1, -5), -1},
		{amount(9, 400), amount(1, 401), -1},
	} {
		if got, err := mag.Cmp(tt.left, tt.right); err != nil || got != tt.want {
			test.Errorf("Cmp(%v, %v) = %d %v, want %d", tt.left, tt.right, got, err, tt.want)
		}
	}
	if _, err := mag.Cmp(amount(math.NaN(), 0), amount(1, 0)); err == nil {
		test.Error("Cmp of NaN: no error")
	}
}

func TestFormat(test *testing.T) {
	mag := newMag(test)
	for _, tt := range []struct {
		in   game.Amount
		want string
	}{
		{amount(1.5, 3), "1.500K"},
		{amount(1.2345, 7), "12.345M"},
		{amount(0, 0), "0"},
		{amount(3.2, 45), "3.200e45"},
	} {
		if got, err := mag.Format(tt.in, 3); err != nil || got != tt.want {
			test.Errorf("Format(%v) = %q %v, want %q", tt.in, got, err, tt.want)
		}
	}
}

func TestStatusErrors(test *testing.T) {
	mag := newMag(test)
	if _, err := mag.Add(amount(math.Inf(1), 0), amount(1, 0)); !errors.Is(err, ErrNotFinite) {
		test.Errorf("infinite input: %v", err)
	}
	if _, err := mag.Mul(amount(1, math.MaxInt32), amount(1, math.MaxInt32)); !errors.Is(err, ErrRange) {
		test.Errorf("exponent overflow: %v", err)
	}
	if _, err := mag.Format(amount(1, 0), 21); !errors.Is(err, ErrArg) {
		test.Errorf("places 21: %v", err)
	}
	// The instance still works after failures.
	if got, err := mag.Add(amount(1, 0), amount(1, 0)); err != nil || got != amount(2, 0) {
		test.Errorf("after errors: %v %v", got, err)
	}
}

func TestConcurrentCalls(test *testing.T) {
	mag := newMag(test)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 200 {
				if got, err := mag.Add(amount(1, 0), amount(2, 0)); err != nil || got != amount(3, 0) {
					test.Errorf("got %v %v", got, err)
					return
				}
			}
		})
	}
	wg.Wait()
}

// A trap drops the instance; the next call runs on a new one.
func TestTrapRecovery(test *testing.T) {
	mag := newMag(test)
	mag.inst.out = math.MaxUint32 - 8 // past the module's memory: the write traps
	_, err := mag.Normalize(amount(1, 0))
	var trap *trapError
	if !errors.As(err, &trap) || errors.Is(err, game.ErrArithmetic) {
		test.Fatalf("out-of-bounds write: %v, want a trap", err)
	}
	if mag.inst != nil {
		test.Error("the trapped instance was kept")
	}
	if got, err := mag.Add(amount(1, 0), amount(1, 0)); err != nil || got != amount(2, 0) {
		test.Errorf("after the trap: %v %v", got, err)
	}
}

func TestPermanentErrorsAreArithmetic(test *testing.T) {
	for _, err := range []error{ErrNotFinite, ErrRange, ErrArg} {
		if !errors.Is(err, game.ErrArithmetic) {
			test.Errorf("%v does not wrap game.ErrArithmetic", err)
		}
	}
}
