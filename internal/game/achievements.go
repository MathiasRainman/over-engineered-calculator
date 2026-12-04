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
	earned func(p *Player, ev events.CalculationPerformed) bool
}

// Achievements is every achievement.
var Achievements = []Achievement{
	{"first_calculation", "Hello, world", func(p *Player, _ events.CalculationPerformed) bool { return p.Calculations >= 1 }},
	{"ten_calculations", "Regular", func(p *Player, _ events.CalculationPerformed) bool { return p.Calculations >= 10 }},
	{"hundred_calculations", "Power user", func(p *Player, _ events.CalculationPerformed) bool { return p.Calculations >= 100 }},
	{"exact_result", "Exactly", func(_ *Player, ev events.CalculationPerformed) bool { return ev.Exact }},
	{"inexact_result", "Close enough", func(_ *Player, ev events.CalculationPerformed) bool { return !ev.Exact }},
	{"degrees", "Degrees of freedom", func(_ *Player, ev events.CalculationPerformed) bool { return ev.AngleUnit == "degrees" }},
	{"ten_steps", "Show your work", func(_ *Player, ev events.CalculationPerformed) bool { return len(ev.Steps) >= 10 }},
	{"huge_result", "Astronomical", func(_ *Player, ev events.CalculationPerformed) bool { return decimalExponent(ev.Result) >= 100 }},
}

func achievementTitle(id string) string {
	for _, a := range Achievements {
		if a.ID == id {
			return a.Title
		}
	}
	return id
}

// earnedBy lists the achievements ev earns; the store keeps each once.
func earnedBy(p *Player, ev events.CalculationPerformed) []string {
	var ids []string
	for _, a := range Achievements {
		if a.earned(p, ev) {
			ids = append(ids, a.ID)
		}
	}
	return ids
}

// decimalExponent is the power of ten of the leading digit of a result as
// the calculator writes it, plain (1234.5) or scientific (1.5e30); 0 for
// zero or text it cannot read. Results can be far past float64's range,
// so the text is read, not parsed as a number.
func decimalExponent(s string) int64 {
	s = strings.TrimLeft(s, "+-")
	mant, exp, _ := strings.Cut(strings.ToLower(s), "e")
	var e int64
	if exp != "" {
		n, err := strconv.ParseInt(exp, 10, 64)
		if err != nil {
			return 0
		}
		e = n
	}
	intPart, frac, _ := strings.Cut(mant, ".")
	if t := strings.TrimLeft(intPart, "0"); t != "" {
		return e + int64(len(t)) - 1
	}
	if t := strings.TrimLeft(frac, "0"); t != "" {
		return e - int64(len(frac)-len(t)) - 1
	}
	return 0
}
