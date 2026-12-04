package game

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/settings"
)

var t0 = time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

func newPlayer() *Player {
	return &Player{UserID: "u1", Multiplier: one, Owned: map[string]int32{}, SettledAt: t0, PressAt: t0, ActiveAt: t0}
}

func newCalc() *calc { return &calc{ar: bigArith{}, rules: rulesFrom(settings.Defaults())} }

// is reports whether got equals want = m × 10^e, normalized.
func is(t *testing.T, what string, got Amount, m float64, e int32) {
	t.Helper()
	want, err := bigArith{}.Normalize(Amount{m, e})
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

func TestSettle(t *testing.T) {
	for _, tt := range []struct {
		name    string
		elapsed time.Duration
		m       float64
		e       int32
	}{
		{"nothing elapsed", 0, 0, 0},
		{"30 s at full rate", 30 * time.Second, 15, 0},
		{"60 s full, 60 s half", 2 * time.Minute, 45, 0},
		{"capped at 8 hours", 10 * time.Hour, 30 + (8*3600-60)*0.25, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, p := newCalc(), newPlayer()
			p.Owned["add"] = 1 // 0.5 a second
			c.settle(p, t0.Add(tt.elapsed))
			if c.err != nil {
				t.Fatal(c.err)
			}
			is(t, "balance", p.Balance, tt.m, tt.e)
			is(t, "produced", p.Produced, tt.m, tt.e)
			is(t, "total", p.Total, tt.m, tt.e)
			if !p.SettledAt.Equal(t0.Add(tt.elapsed)) {
				t.Errorf("settled at %v", p.SettledAt)
			}
		})
	}
	t.Run("parts of a millisecond carry over", func(t *testing.T) {
		c, p := newCalc(), newPlayer()
		p.Owned["add"] = 1000 // 500 a second, 0.5 a millisecond
		c.settle(p, t0.Add(1500*time.Microsecond))
		if !p.SettledAt.Equal(t0.Add(time.Millisecond)) {
			t.Errorf("settled at %v, want the credited millisecond only", p.SettledAt)
		}
		c.settle(p, t0.Add(3000*time.Microsecond))
		is(t, "balance after 3 ms in two halves", p.Balance, 15, -1)
		if !p.SettledAt.Equal(t0.Add(3 * time.Millisecond)) {
			t.Errorf("settled at %v", p.SettledAt)
		}
	})
	t.Run("past the cap settles to now", func(t *testing.T) {
		c, p := newCalc(), newPlayer()
		now := t0.Add(10*time.Hour + 500*time.Microsecond)
		c.settle(p, now)
		if !p.SettledAt.Equal(now) {
			t.Errorf("settled at %v, want %v", p.SettledAt, now)
		}
	})
	t.Run("clock went back", func(t *testing.T) {
		c, p := newCalc(), newPlayer()
		p.Owned["add"] = 1
		c.settle(p, t0.Add(-time.Minute))
		is(t, "balance", p.Balance, 0, 0)
		if !p.SettledAt.Equal(t0) {
			t.Errorf("settled at moved back to %v", p.SettledAt)
		}
	})
}

// settleEvery settles p from its SettledAt to end in steps of step, the last
// one shorter.
func settleEvery(c *calc, p *Player, step time.Duration, end time.Time) {
	for now := p.SettledAt.Add(step); now.Before(end); now = now.Add(step) {
		c.settle(p, now)
	}
	c.settle(p, end)
}

// Settling a span in one step or in many pays the same, to the microsecond,
// across the full-rate window and the cap, with the player's last action
// off the millisecond grid.
func TestSettleOftenOrRarely(t *testing.T) {
	start := func() *Player {
		p := newPlayer()
		p.Owned["add"] = 1 // 0.5 a second
		p.ActiveAt = t0.Add(300 * time.Microsecond)
		return p
	}
	end := t0.Add(9 * time.Hour)
	// Full until ActiveAt+60 s, half until ActiveAt+8 h, whole milliseconds paid:
	// 0.5×60.0003 + 0.25×(28800−60.0003).
	const want = 7215.000075
	for _, step := range []time.Duration{0, 1234567 * time.Microsecond, 2 * time.Second, 7 * time.Minute} {
		c, p := newCalc(), start()
		if step == 0 {
			c.settle(p, end)
		} else {
			settleEvery(c, p, step, end)
		}
		if c.err != nil {
			t.Fatal(c.err)
		}
		is(t, fmt.Sprintf("balance settled every %v", step), p.Balance, want, 0)
		if !p.SettledAt.Equal(end) {
			t.Errorf("every %v: settled at %v", step, p.SettledAt)
		}
	}
	t.Run("before the cap", func(t *testing.T) {
		mid := t0.Add(90*time.Second + 2500*time.Microsecond)
		one, many := newCalc(), newCalc()
		p1, p2 := start(), start()
		one.settle(p1, mid)
		settleEvery(many, p2, 1234567*time.Microsecond, mid)
		if p1.Balance != p2.Balance || !p1.SettledAt.Equal(p2.SettledAt) {
			t.Errorf("one step %v at %v, many %v at %v", p1.Balance, p1.SettledAt, p2.Balance, p2.SettledAt)
		}
		// 90.002 s paid: 60.0003 s full, 30.0017 s half.
		is(t, "balance", p1.Balance, 0.5*60.0003+0.25*30.0017, 0)
	})
}

// An open tab polls every 2 s but nobody presses or buys: after 60 s it is
// half rate, as if nobody looked.
func TestSettleOpenIdleTab(t *testing.T) {
	c, p := newCalc(), newPlayer()
	p.Owned["add"] = 1
	settleEvery(c, p, 2*time.Second, t0.Add(10*time.Minute))
	is(t, "balance after 10 min of polling", p.Balance, 30+540*0.25, 0)
	if !p.ActiveAt.Equal(t0) {
		t.Errorf("a read moved ActiveAt to %v", p.ActiveAt)
	}
	// A press restarts the window.
	c.act(p, t0.Add(10*time.Minute))
	settleEvery(c, p, 2*time.Second, t0.Add(11*time.Minute))
	is(t, "balance a minute after acting", p.Balance, 165+30, 0)
}

// Polling does not get past the 8-hour cap; acting starts production again.
func TestSettleCap(t *testing.T) {
	c, p := newCalc(), newPlayer()
	p.Owned["add"] = 1
	settleEvery(c, p, 2*time.Second, t0.Add(10*time.Hour))
	is(t, "balance after 10 h of polling", p.Balance, 30+(8*3600-60)*0.25, 0)
	if !p.SettledAt.Equal(t0.Add(10 * time.Hour)) {
		t.Errorf("settled at %v", p.SettledAt)
	}
	c.act(p, t0.Add(10*time.Hour))
	c.settle(p, t0.Add(10*time.Hour+30*time.Second))
	is(t, "balance 30 s after acting", p.Balance, 7215+15, 0)
}

// rateNow follows the same times settle pays by: full, half, none.
func TestRateNow(t *testing.T) {
	for _, tt := range []struct {
		at       time.Duration
		presence string
		m        float64
		e        int32
	}{
		{0, presenceActive, 5, -1},
		{59*time.Second + 999*time.Millisecond, presenceActive, 5, -1},
		{60 * time.Second, presenceIdle, 25, -2},
		{8*time.Hour - time.Second, presenceIdle, 25, -2},
		{8 * time.Hour, presenceAway, 0, 0},
	} {
		c, p := newCalc(), newPlayer()
		p.Owned["add"] = 1
		if got := c.presence(p, t0.Add(tt.at)); got != tt.presence {
			t.Errorf("presence at %v = %s, want %s", tt.at, got, tt.presence)
		}
		is(t, fmt.Sprint("rate now at ", tt.at), c.rateNow(p, t0.Add(tt.at)), tt.m, tt.e)
	}
}

func TestBonusAllowance(t *testing.T) {
	c, p := newCalc(), newPlayer() // BonusAt is the zero time: a full allowance
	paid := 0
	for range 20 {
		if c.bonusAllowed(p, t0) {
			paid++
		}
	}
	if paid != bonusBurst {
		t.Errorf("a burst paid %d, want %d", paid, bonusBurst)
	}
	if c.bonusAllowed(p, t0.Add(4*time.Second)) {
		t.Error("paid before 5 s")
	}
	if !c.bonusAllowed(p, t0.Add(5*time.Second)) || c.bonusAllowed(p, t0.Add(5*time.Second)) {
		t.Error("5 s later: want exactly one")
	}
	// A minute or more saves up 12, no more.
	paid = 0
	for range 20 {
		if c.bonusAllowed(p, t0.Add(time.Hour)) {
			paid++
		}
	}
	if paid != bonusBurst {
		t.Errorf("after an hour paid %d, want %d", paid, bonusBurst)
	}
	// A clock that went back pays nothing and keeps BonusAt.
	at := p.BonusAt
	if c.bonusAllowed(p, t0) || !p.BonusAt.Equal(at) {
		t.Errorf("clock back: BonusAt %v", p.BonusAt)
	}
	// One every 5 s for an hour, as a fast hand might: all paid.
	p = newPlayer()
	for i := range 720 {
		if !c.bonusAllowed(p, t0.Add(time.Duration(i)*bonusEvery)) {
			t.Fatalf("calculation %d at 5 s intervals unpaid", i)
		}
	}
}

func TestRate(t *testing.T) {
	c, p := newCalc(), newPlayer()
	p.Owned["add"], p.Owned["mul"] = 4, 1 // 2 + 4
	is(t, "rate", c.rate(p), 6, 0)
	p.Upgrades = []string{"exact"} // adders ×2
	is(t, "with exact", c.rate(p), 8, 0)
	p.Upgrades = append(p.Upgrades, "idem") // everything ×1.5
	is(t, "with idem", c.rate(p), 12, 0)
	p.Multiplier = amt(4, 0)
	is(t, "with multiplier", c.rate(p), 48, 0)
	is(t, "press yield", c.pressYield(p), 1+48*0.05, 0)
	if c.err != nil {
		t.Fatal(c.err)
	}
}

func TestPrice(t *testing.T) {
	c, p := newCalc(), newPlayer()
	add := Operators[0]
	is(t, "first adder", c.price(p, add), 10, 0)
	p.Owned["add"] = 2
	is(t, "third adder", c.price(p, add), 13.225, 0)
	p.Owned["add"] = 100
	near(t, "hundred-and-first adder", c.price(p, add), 1.1743134507002885, 7) // 10 × 1.15^100
	p.Owned["add"] = 10000
	near(t, "price past float64", c.price(p, add), 9.514884835391835, 607) // 10 × 1.15^10000
	if c.err != nil {
		t.Fatal(c.err)
	}
}

// near reports whether got is m × 10^e, m in [1, 10), to about 12 digits.
func near(t *testing.T, what string, got Amount, m float64, e int32) {
	t.Helper()
	if got.Exponent != e || math.Abs(got.Mantissa-m) > 1e-11*m {
		t.Errorf("%s = %v, want about %ve%d", what, got, m, e)
	}
}

func TestPress(t *testing.T) {
	c, p := newCalc(), newPlayer()
	if n := c.press(p, 30, t0.Add(time.Second)); n != 20 {
		t.Errorf("first second: %d accepted, want 20", n)
	}
	if n := c.press(p, 5, t0.Add(time.Second)); n != 0 {
		t.Errorf("same instant: %d accepted, want 0", n)
	}
	if n := c.press(p, 10, t0.Add(1500*time.Millisecond)); n != 10 {
		t.Errorf("half a second later: %d accepted, want 10", n)
	}
	if n := c.press(p, 1000, t0.Add(time.Hour)); n != 200 {
		t.Errorf("after an hour: %d accepted, want 200 (10 s saved up)", n)
	}
	if p.Presses != 230 {
		t.Errorf("presses %d", p.Presses)
	}
	is(t, "balance", p.Balance, 230, 0)
	p.Upgrades = []string{"carry"}
	c.press(p, 1, t0.Add(time.Hour+time.Second))
	is(t, "balance after a carried press", p.Balance, 233, 0)
}

func TestBuyOperator(t *testing.T) {
	c, p := newCalc(), newPlayer()
	if err := c.buyOperator(p, "add"); !errors.Is(err, ErrNotPossible) {
		t.Fatalf("short balance: %v", err)
	}
	p.Balance = amt(25, 0)
	if err := c.buyOperator(p, "add"); err != nil {
		t.Fatal(err)
	}
	is(t, "balance", p.Balance, 15, 0)
	if p.Owned["add"] != 1 {
		t.Errorf("owned %v", p.Owned)
	}
	p.Balance = amt(1, 9)
	if err := c.buyOperator(p, "pow"); !errors.Is(err, ErrNotPossible) {
		t.Errorf("undiscovered operator: %v", err)
	}
	if err := c.buyOperator(p, "mul"); err != nil {
		t.Errorf("the one after an owned operator: %v", err)
	}
}

func TestDiscovered(t *testing.T) {
	c, p := newCalc(), newPlayer()
	if !c.discovered(p, 0) || c.discovered(p, 1) {
		t.Error("only the first operator is known at the start")
	}
	p.Total = amt(50, 0) // half the multiplier's price
	if !c.discovered(p, 1) || c.discovered(p, 2) {
		t.Error("the multiplier shows up at 50 digits produced")
	}
}

func TestUpgrades(t *testing.T) {
	c, p := newCalc(), newPlayer()
	p.Balance = amt(1000, 0)
	if err := c.buyUpgrade(p, "carry"); !errors.Is(err, ErrNotPossible) {
		t.Fatalf("locked upgrade: %v", err)
	}
	p.Presses = 5
	if err := c.buyUpgrade(p, "carry"); err != nil {
		t.Fatal(err)
	}
	is(t, "balance", p.Balance, 950, 0)
	if err := c.buyUpgrade(p, "carry"); !errors.Is(err, ErrNotPossible) {
		t.Errorf("bought twice: %v", err)
	}
	p.Calculations = 2
	p.Balance = amt(1999, 0)
	if err := c.buyUpgrade(p, "contract"); !errors.Is(err, ErrNotPossible) {
		t.Errorf("short balance: %v", err)
	}
	if upgradeState(p, Upgrades[2]) != upgradeAvailable {
		t.Errorf("contract state %s", upgradeState(p, Upgrades[2]))
	}
}

func TestRefactor(t *testing.T) {
	c, p := newCalc(), newPlayer()
	p.Produced, p.Total, p.Balance = amt(999999, 0), amt(5, 6), amt(7, 5)
	if err := c.refactor(p); !errors.Is(err, ErrNotPossible) {
		t.Fatalf("below the threshold: %v", err)
	}
	p.Produced = amt(1, 6)
	p.Owned["add"], p.Upgrades, p.Presses, p.Calculations = 5, []string{"carry"}, 9, 3
	if err := c.refactor(p); err != nil {
		t.Fatal(err)
	}
	is(t, "multiplier", p.Multiplier, 2, 0)
	is(t, "balance", p.Balance, 0, 0)
	is(t, "produced", p.Produced, 0, 0)
	is(t, "total stays", p.Total, 5, 6)
	if len(p.Owned) != 0 || len(p.Upgrades) != 0 || p.Refactors != 1 || p.Presses != 9 || p.Calculations != 3 {
		t.Errorf("after refactor %+v", p)
	}
	is(t, "next threshold", refactorThreshold(p.Refactors), 1, 7)
}

func TestBonus(t *testing.T) {
	c, p := newCalc(), newPlayer()
	ev := events.CalculationPerformed{Result: "98", Exact: true}
	is(t, "the minimum, doubled", c.bonus(p, ev), 50, 0)
	ev.Exact = false
	ev.Result = "0.3333333333"
	is(t, "ten per digit", c.bonus(p, ev), 110, 0)
	p.Owned["add"] = 10 // 5 a second
	is(t, "30 s of production", c.bonus(p, ev), 150+110, 0)
	p.Upgrades = []string{"contract"}
	is(t, "contract", c.bonus(p, ev), 3*260, 0)
}

func TestAchievements(t *testing.T) {
	p := newPlayer()
	p.Calculations = 1
	got := earnedBy(p, events.CalculationPerformed{Result: "1.5e300", Exact: true, AngleUnit: "degrees", Steps: make([]events.Step, 10)})
	want := []string{"first_calculation", "exact_result", "degrees", "ten_steps", "huge_result"}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	p.Calculations = 100
	got = earnedBy(p, events.CalculationPerformed{Result: "2", AngleUnit: "radians"})
	want = []string{"first_calculation", "ten_calculations", "hundred_calculations", "inexact_result"}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestDecimalExponent(t *testing.T) {
	for in, want := range map[string]int64{
		"0": 0, "7": 0, "98": 1, "-1234.5": 3, "0.005": -3, "1.5e30": 30, "15e30": 31,
		"1" + string(make([]byte, 0)) + "e-7": -7, "0.0": 0, "x": 0, "1e999999999999": 999999999999,
	} {
		if got := decimalExponent(in); got != want {
			t.Errorf("decimalExponent(%q) = %d, want %d", in, got, want)
		}
	}
}
