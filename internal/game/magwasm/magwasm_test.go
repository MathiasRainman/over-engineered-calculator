package magwasm

import (
	"errors"
	"math"
	"sync"
	"testing"

	"github.com/MathiasRainman/over-engineered-calculator/internal/game"
)

func newMag(t *testing.T) *Magnitude {
	t.Helper()
	m, err := New(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close(t.Context()) })
	return m
}

func a(m float64, e int32) game.Amount { return game.Amount{Mantissa: m, Exponent: e} }

func TestArithmetic(t *testing.T) {
	m := newMag(t)
	for _, tt := range []struct {
		name string
		f    func() (game.Amount, error)
		want game.Amount
	}{
		{"normalize", func() (game.Amount, error) { return m.Normalize(a(1500, 0)) }, a(1.5, 3)},
		{"normalize zero", func() (game.Amount, error) { return m.Normalize(a(0, 7)) }, a(0, 0)},
		{"add", func() (game.Amount, error) { return m.Add(a(1, 3), a(5, 2)) }, a(1.5, 3)},
		{"sub", func() (game.Amount, error) { return m.Sub(a(1.5, 3), a(5, 2)) }, a(1, 3)},
		{"sub to zero", func() (game.Amount, error) { return m.Sub(a(1.5, 3), a(1.5, 3)) }, a(0, 0)},
		{"mul past float64", func() (game.Amount, error) { return m.Mul(a(5, 300), a(4, 300)) }, a(2, 601)},
		{"scale", func() (game.Amount, error) { return m.Scale(a(2, 0), 0.5) }, a(1, 0)},
	} {
		got, err := tt.f()
		if err != nil || got != tt.want {
			t.Errorf("%s: got %v %v, want %v", tt.name, got, err, tt.want)
		}
	}
}

func TestCmp(t *testing.T) {
	m := newMag(t)
	for _, tt := range []struct {
		x, y game.Amount
		want int
	}{
		{a(1, 3), a(999, 0), 1},
		{a(1000, 0), a(1, 3), 0},
		{a(0, 0), a(1, -5), -1},
		{a(9, 400), a(1, 401), -1},
	} {
		if got, err := m.Cmp(tt.x, tt.y); err != nil || got != tt.want {
			t.Errorf("Cmp(%v, %v) = %d %v, want %d", tt.x, tt.y, got, err, tt.want)
		}
	}
	if _, err := m.Cmp(a(math.NaN(), 0), a(1, 0)); err == nil {
		t.Error("Cmp of NaN: no error")
	}
}

func TestFormat(t *testing.T) {
	m := newMag(t)
	for _, tt := range []struct {
		in   game.Amount
		want string
	}{
		{a(1.5, 3), "1.500K"},
		{a(1.2345, 7), "12.345M"},
		{a(0, 0), "0"},
		{a(3.2, 45), "3.200e45"},
	} {
		if got, err := m.Format(tt.in, 3); err != nil || got != tt.want {
			t.Errorf("Format(%v) = %q %v, want %q", tt.in, got, err, tt.want)
		}
	}
}

func TestStatusErrors(t *testing.T) {
	m := newMag(t)
	if _, err := m.Add(a(math.Inf(1), 0), a(1, 0)); !errors.Is(err, ErrNotFinite) {
		t.Errorf("infinite input: %v", err)
	}
	if _, err := m.Mul(a(1, math.MaxInt32), a(1, math.MaxInt32)); !errors.Is(err, ErrRange) {
		t.Errorf("exponent overflow: %v", err)
	}
	if _, err := m.Format(a(1, 0), 21); !errors.Is(err, ErrArg) {
		t.Errorf("places 21: %v", err)
	}
	// The instance still works after failures.
	if got, err := m.Add(a(1, 0), a(1, 0)); err != nil || got != a(2, 0) {
		t.Errorf("after errors: %v %v", got, err)
	}
}

func TestConcurrentCalls(t *testing.T) {
	m := newMag(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 200 {
				if got, err := m.Add(a(1, 0), a(2, 0)); err != nil || got != a(3, 0) {
					t.Errorf("got %v %v", got, err)
					return
				}
			}
		})
	}
	wg.Wait()
}

// A trap drops the instance; the next call runs on a new one.
func TestTrapRecovery(t *testing.T) {
	m := newMag(t)
	m.inst.out = math.MaxUint32 - 8 // past the module's memory: the write traps
	_, err := m.Normalize(a(1, 0))
	var trap *trapError
	if !errors.As(err, &trap) || errors.Is(err, game.ErrArithmetic) {
		t.Fatalf("out-of-bounds write: %v, want a trap", err)
	}
	if m.inst != nil {
		t.Error("the trapped instance was kept")
	}
	if got, err := m.Add(a(1, 0), a(1, 0)); err != nil || got != a(2, 0) {
		t.Errorf("after the trap: %v %v", got, err)
	}
}

func TestPermanentErrorsAreArithmetic(t *testing.T) {
	for _, err := range []error{ErrNotFinite, ErrRange, ErrArg} {
		if !errors.Is(err, game.ErrArithmetic) {
			t.Errorf("%v does not wrap game.ErrArithmetic", err)
		}
	}
}
