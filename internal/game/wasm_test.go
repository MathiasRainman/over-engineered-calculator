package game_test

import (
	"math"
	"testing"

	"github.com/MathiasRainman/over-engineered-calculator/internal/game"
	"github.com/MathiasRainman/over-engineered-calculator/internal/game/magwasm"
)

// A price through magnitude itself, which package magwasm embeds.
func TestPriceWithMagnitude(t *testing.T) {
	m, err := magwasm.New(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close(t.Context()) })
	got, err := game.Price(m, "add", 100)
	// 10 × 1.15^100 = 11743134.507002884...
	if want := 1.1743134507002885; err != nil || got.Exponent != 7 || math.Abs(got.Mantissa-want) > 1e-11*want {
		t.Errorf("hundred-and-first adder %v %v, want about %ve7", got, err, want)
	}
}
