package game_test

import (
	"math"
	"testing"

	"github.com/MathiasRainman/over-engineered-calculator/internal/game"
	"github.com/MathiasRainman/over-engineered-calculator/internal/game/magwasm"
)

// A price through magnitude itself, which package magwasm embeds.
func TestPriceWithMagnitude(test *testing.T) {
	mag, err := magwasm.New(test.Context())
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { _ = mag.Close(test.Context()) })
	got, err := game.Price(mag, "add", 100)
	// 10 × 1.15^100 = 11743134.507002884...
	if want := 1.1743134507002885; err != nil || got.Exponent != 7 || math.Abs(got.Mantissa-want) > 1e-11*want {
		test.Errorf("hundred-and-first adder %v %v, want about %ve7", got, err, want)
	}
}
