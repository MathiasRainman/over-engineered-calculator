package game

import (
	"strconv"
	"strings"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
)

// Achievement is earned once per player, only by real calculations.
type Achievement struct {
	ID    string
	Title string
	// earned tells whether this event, with the player's calculation count
	// after it, earns the achievement. It must not depend on the order of
	// events beyond that count, which only grows.
	earned func(player *Player, ev events.CalculationPerformed) bool
}

// Achievements is every achievement.
var Achievements = []Achievement{
	{"first_calculation", "Hello, world", func(player *Player, _ events.CalculationPerformed) bool { return player.Calculations >= 1 }},
	{"ten_calculations", "Regular", func(player *Player, _ events.CalculationPerformed) bool { return player.Calculations >= 10 }},
	{"hundred_calculations", "Power user", func(player *Player, _ events.CalculationPerformed) bool { return player.Calculations >= 100 }},
	{"exact_result", "Exactly", func(_ *Player, ev events.CalculationPerformed) bool { return ev.Exact }},
	{"inexact_result", "Close enough", func(_ *Player, ev events.CalculationPerformed) bool { return !ev.Exact }},
	{"degrees", "Degrees of freedom", func(_ *Player, ev events.CalculationPerformed) bool { return ev.AngleUnit == "degrees" }},
	{"ten_steps", "Show your work", func(_ *Player, ev events.CalculationPerformed) bool { return len(ev.Steps) >= 10 }},
	{"huge_result", "Astronomical", func(_ *Player, ev events.CalculationPerformed) bool { return decimalExponent(ev.Result) >= 100 }},
	{"thousand_calculations", "Human calculator", func(player *Player, _ events.CalculationPerformed) bool { return player.Calculations >= 1000 }},
	{"zero_result", "Much ado about nothing", func(_ *Player, ev events.CalculationPerformed) bool { return isZero(ev.Result) }},
	{"negative_result", "In the red", func(_ *Player, ev events.CalculationPerformed) bool {
		return strings.HasPrefix(ev.Result, "-") && !isZero(ev.Result)
	}},
	{"factorial", "Getting out of hand", func(_ *Player, ev events.CalculationPerformed) bool { return strings.Contains(ev.Canonical, "!") }},
	{"long_expression", "Run-on sentence", func(_ *Player, ev events.CalculationPerformed) bool { return len(ev.Expression) >= longExpression }},
}

// longExpression is the length, in bytes as typed, that earns "long_expression".
const longExpression = 60

// isZero tells whether a result as the calculator writes it is zero: it has
// a digit and no digit other than 0 before any exponent.
func isZero(str string) bool {
	mant, _, _ := strings.Cut(strings.ToLower(str), "e")
	return strings.ContainsRune(mant, '0') && !strings.ContainsAny(mant, "123456789")
}

func achievementTitle(id string) string {
	for _, achievement := range Achievements {
		if achievement.ID == id {
			return achievement.Title
		}
	}
	return id
}

// earnedBy lists the achievements ev earns; the store keeps each once.
func earnedBy(player *Player, ev events.CalculationPerformed) []string {
	var ids []string
	for _, achievement := range Achievements {
		if achievement.earned(player, ev) {
			ids = append(ids, achievement.ID)
		}
	}
	return ids
}

// decimalExponent is the power of ten of the leading digit of a result as
// the calculator writes it, plain (1234.5) or scientific (1.5e30); 0 for
// zero or text it cannot read. Results can be far past float64's range,
// so the text is read, not parsed as a number.
func decimalExponent(str string) int64 {
	str = strings.TrimLeft(str, "+-")
	mant, exp, _ := strings.Cut(strings.ToLower(str), "e")
	var exponent int64
	if exp != "" {
		count, err := strconv.ParseInt(exp, 10, 64)
		if err != nil {
			return 0
		}
		exponent = count
	}
	intPart, frac, _ := strings.Cut(mant, ".")
	if trimmed := strings.TrimLeft(intPart, "0"); trimmed != "" {
		return exponent + int64(len(trimmed)) - 1
	}
	if trimmed := strings.TrimLeft(frac, "0"); trimmed != "" {
		return exponent - int64(len(frac)-len(trimmed)) - 1
	}
	return 0
}
