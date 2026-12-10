package game

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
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

// is reports whether got equals want = mantissa × 10^exponent, normalized.
func is(test *testing.T, what string, got Amount, mantissa float64, exponent int32) {
	test.Helper()
	want, err := bigArith{}.Normalize(Amount{mantissa, exponent})
	if err != nil {
		test.Fatal(err)
	}
	if got != want {
		test.Errorf("%s = %v, want %v", what, got, want)
	}
}

func TestSettle(test *testing.T) {
	for _, tt := range []struct {
		name     string
		elapsed  time.Duration
		mantissa float64
		exponent int32
	}{
		{"nothing elapsed", 0, 0, 0},
		{"30 s at full rate", 30 * time.Second, 15, 0},
		{"60 s full, 60 s half", 2 * time.Minute, 45, 0},
		{"capped at 8 hours", 10 * time.Hour, 30 + (8*3600-60)*0.25, 0},
	} {
		test.Run(tt.name, func(test *testing.T) {
			engine, player := newCalc(), newPlayer()
			player.Owned["add"] = 1 // 0.5 a second
			engine.settle(player, t0.Add(tt.elapsed))
			if engine.err != nil {
				test.Fatal(engine.err)
			}
			is(test, "balance", player.Balance, tt.mantissa, tt.exponent)
			is(test, "produced", player.Produced, tt.mantissa, tt.exponent)
			is(test, "total", player.Total, tt.mantissa, tt.exponent)
			if !player.SettledAt.Equal(t0.Add(tt.elapsed)) {
				test.Errorf("settled at %v", player.SettledAt)
			}
		})
	}
	test.Run("parts of a millisecond carry over", func(test *testing.T) {
		engine, player := newCalc(), newPlayer()
		player.Owned["add"] = 1000 // 500 a second, 0.5 a millisecond
		engine.settle(player, t0.Add(1500*time.Microsecond))
		if !player.SettledAt.Equal(t0.Add(time.Millisecond)) {
			test.Errorf("settled at %v, want the credited millisecond only", player.SettledAt)
		}
		engine.settle(player, t0.Add(3000*time.Microsecond))
		is(test, "balance after 3 ms in two halves", player.Balance, 15, -1)
		if !player.SettledAt.Equal(t0.Add(3 * time.Millisecond)) {
			test.Errorf("settled at %v", player.SettledAt)
		}
	})
	test.Run("past the cap settles to now", func(test *testing.T) {
		engine, player := newCalc(), newPlayer()
		now := t0.Add(10*time.Hour + 500*time.Microsecond)
		engine.settle(player, now)
		if !player.SettledAt.Equal(now) {
			test.Errorf("settled at %v, want %v", player.SettledAt, now)
		}
	})
	test.Run("clock went back", func(test *testing.T) {
		engine, player := newCalc(), newPlayer()
		player.Owned["add"] = 1
		engine.settle(player, t0.Add(-time.Minute))
		is(test, "balance", player.Balance, 0, 0)
		if !player.SettledAt.Equal(t0) {
			test.Errorf("settled at moved back to %v", player.SettledAt)
		}
	})
}

// settleEvery settles player from its SettledAt to end in steps of step, the last
// one shorter.
func settleEvery(engine *calc, player *Player, step time.Duration, end time.Time) {
	for now := player.SettledAt.Add(step); now.Before(end); now = now.Add(step) {
		engine.settle(player, now)
	}
	engine.settle(player, end)
}

// Settling a span in one step or in many pays the same, to the microsecond,
// across the full-rate window and the cap, with the player's last action
// off the millisecond grid.
func TestSettleOftenOrRarely(test *testing.T) {
	start := func() *Player {
		player := newPlayer()
		player.Owned["add"] = 1 // 0.5 a second
		player.ActiveAt = t0.Add(300 * time.Microsecond)
		return player
	}
	end := t0.Add(9 * time.Hour)
	// Full until ActiveAt+60 s, half until ActiveAt+8 h, whole milliseconds paid:
	// 0.5×60.0003 + 0.25×(28800−60.0003).
	const want = 7215.000075
	for _, step := range []time.Duration{0, 1234567 * time.Microsecond, 2 * time.Second, 7 * time.Minute} {
		engine, player := newCalc(), start()
		if step == 0 {
			engine.settle(player, end)
		} else {
			settleEvery(engine, player, step, end)
		}
		if engine.err != nil {
			test.Fatal(engine.err)
		}
		is(test, fmt.Sprintf("balance settled every %v", step), player.Balance, want, 0)
		if !player.SettledAt.Equal(end) {
			test.Errorf("every %v: settled at %v", step, player.SettledAt)
		}
	}
	test.Run("before the cap", func(test *testing.T) {
		mid := t0.Add(90*time.Second + 2500*time.Microsecond)
		one, many := newCalc(), newCalc()
		p1, p2 := start(), start()
		one.settle(p1, mid)
		settleEvery(many, p2, 1234567*time.Microsecond, mid)
		if p1.Balance != p2.Balance || !p1.SettledAt.Equal(p2.SettledAt) {
			test.Errorf("one step %v at %v, many %v at %v", p1.Balance, p1.SettledAt, p2.Balance, p2.SettledAt)
		}
		// 90.002 s paid: 60.0003 s full, 30.0017 s half.
		is(test, "balance", p1.Balance, 0.5*60.0003+0.25*30.0017, 0)
	})
}

// An open tab polls every 2 s but nobody presses or buys: after 60 s it is
// half rate, as if nobody looked.
func TestSettleOpenIdleTab(test *testing.T) {
	engine, player := newCalc(), newPlayer()
	player.Owned["add"] = 1
	settleEvery(engine, player, 2*time.Second, t0.Add(10*time.Minute))
	is(test, "balance after 10 min of polling", player.Balance, 30+540*0.25, 0)
	if !player.ActiveAt.Equal(t0) {
		test.Errorf("a read moved ActiveAt to %v", player.ActiveAt)
	}
	// A press restarts the window.
	engine.act(player, t0.Add(10*time.Minute))
	settleEvery(engine, player, 2*time.Second, t0.Add(11*time.Minute))
	is(test, "balance a minute after acting", player.Balance, 165+30, 0)
}

// Polling does not get past the 8-hour cap; acting starts production again.
func TestSettleCap(test *testing.T) {
	engine, player := newCalc(), newPlayer()
	player.Owned["add"] = 1
	settleEvery(engine, player, 2*time.Second, t0.Add(10*time.Hour))
	is(test, "balance after 10 h of polling", player.Balance, 30+(8*3600-60)*0.25, 0)
	if !player.SettledAt.Equal(t0.Add(10 * time.Hour)) {
		test.Errorf("settled at %v", player.SettledAt)
	}
	engine.act(player, t0.Add(10*time.Hour))
	engine.settle(player, t0.Add(10*time.Hour+30*time.Second))
	is(test, "balance 30 s after acting", player.Balance, 7215+15, 0)
}

// rateNow follows the same times settle pays by: full, half, none.
func TestRateNow(test *testing.T) {
	for _, tt := range []struct {
		at       time.Duration
		presence string
		mantissa float64
		exponent int32
	}{
		{0, presenceActive, 5, -1},
		{59*time.Second + 999*time.Millisecond, presenceActive, 5, -1},
		{60 * time.Second, presenceIdle, 25, -2},
		{8*time.Hour - time.Second, presenceIdle, 25, -2},
		{8 * time.Hour, presenceAway, 0, 0},
	} {
		engine, player := newCalc(), newPlayer()
		player.Owned["add"] = 1
		if got := engine.presence(player, t0.Add(tt.at)); got != tt.presence {
			test.Errorf("presence at %v = %s, want %s", tt.at, got, tt.presence)
		}
		is(test, fmt.Sprint("rate now at ", tt.at), engine.rateNow(player, t0.Add(tt.at)), tt.mantissa, tt.exponent)
	}
}

func TestBonusAllowance(test *testing.T) {
	engine, player := newCalc(), newPlayer() // BonusAt is the zero time: a full allowance
	paid := 0
	for range 20 {
		if engine.bonusAllowed(player, t0) {
			paid++
		}
	}
	if paid != bonusBurst {
		test.Errorf("a burst paid %d, want %d", paid, bonusBurst)
	}
	if engine.bonusAllowed(player, t0.Add(4*time.Second)) {
		test.Error("paid before 5 s")
	}
	if !engine.bonusAllowed(player, t0.Add(5*time.Second)) || engine.bonusAllowed(player, t0.Add(5*time.Second)) {
		test.Error("5 s later: want exactly one")
	}
	// A minute or more saves up 12, no more.
	paid = 0
	for range 20 {
		if engine.bonusAllowed(player, t0.Add(time.Hour)) {
			paid++
		}
	}
	if paid != bonusBurst {
		test.Errorf("after an hour paid %d, want %d", paid, bonusBurst)
	}
	// A clock that went back pays nothing and keeps BonusAt.
	at := player.BonusAt
	if engine.bonusAllowed(player, t0) || !player.BonusAt.Equal(at) {
		test.Errorf("clock back: BonusAt %v", player.BonusAt)
	}
	// One every 5 s for an hour, as a fast hand might: all paid.
	player = newPlayer()
	for idx := range 720 {
		if !engine.bonusAllowed(player, t0.Add(time.Duration(idx)*bonusEvery)) {
			test.Fatalf("calculation %d at 5 s intervals unpaid", idx)
		}
	}
}

func TestRate(test *testing.T) {
	engine, player := newCalc(), newPlayer()
	player.Owned["add"], player.Owned["mul"] = 4, 1 // 2 + 4
	is(test, "rate", engine.rate(player), 6, 0)
	player.Upgrades = []string{"exact"} // adders ×2
	is(test, "with exact", engine.rate(player), 8, 0)
	player.Upgrades = append(player.Upgrades, "idem") // everything ×1.5
	is(test, "with idem", engine.rate(player), 12, 0)
	player.Multiplier = amt(4, 0)
	is(test, "with multiplier", engine.rate(player), 48, 0)
	is(test, "press yield", engine.pressYield(player), 1+48*0.05, 0)
	if engine.err != nil {
		test.Fatal(engine.err)
	}
}

func TestPrice(test *testing.T) {
	engine, player := newCalc(), newPlayer()
	add := Operators[0]
	is(test, "first adder", engine.price(player, add), 10, 0)
	player.Owned["add"] = 2
	is(test, "third adder", engine.price(player, add), 13.225, 0)
	player.Owned["add"] = 100
	near(test, "hundred-and-first adder", engine.price(player, add), 1.1743134507002885, 7) // 10 × 1.15^100
	player.Owned["add"] = 10000
	near(test, "price past float64", engine.price(player, add), 9.514884835391835, 607) // 10 × 1.15^10000
	if engine.err != nil {
		test.Fatal(engine.err)
	}
}

// near reports whether got is mantissa × 10^exponent, mantissa in [1, 10), to about 12 digits.
func near(test *testing.T, what string, got Amount, mantissa float64, exponent int32) {
	test.Helper()
	if got.Exponent != exponent || math.Abs(got.Mantissa-mantissa) > 1e-11*mantissa {
		test.Errorf("%s = %v, want about %ve%d", what, got, mantissa, exponent)
	}
}

func TestPress(test *testing.T) {
	engine, player := newCalc(), newPlayer()
	if pressed := engine.press(player, 30, t0.Add(time.Second)); pressed != 20 {
		test.Errorf("first second: %d accepted, want 20", pressed)
	}
	if pressed := engine.press(player, 5, t0.Add(time.Second)); pressed != 0 {
		test.Errorf("same instant: %d accepted, want 0", pressed)
	}
	if pressed := engine.press(player, 10, t0.Add(1500*time.Millisecond)); pressed != 10 {
		test.Errorf("half a second later: %d accepted, want 10", pressed)
	}
	if pressed := engine.press(player, 1000, t0.Add(time.Hour)); pressed != 200 {
		test.Errorf("after an hour: %d accepted, want 200 (10 s saved up)", pressed)
	}
	if player.Presses != 230 {
		test.Errorf("presses %d", player.Presses)
	}
	is(test, "balance", player.Balance, 230, 0)
	player.Upgrades = []string{"carry"}
	engine.press(player, 1, t0.Add(time.Hour+time.Second))
	is(test, "balance after a carried press", player.Balance, 233, 0)
}

func TestBuyOperator(test *testing.T) {
	engine, player := newCalc(), newPlayer()
	if err := engine.buyOperator(player, "add"); !errors.Is(err, ErrNotPossible) {
		test.Fatalf("short balance: %v", err)
	}
	player.Balance = amt(25, 0)
	if err := engine.buyOperator(player, "add"); err != nil {
		test.Fatal(err)
	}
	is(test, "balance", player.Balance, 15, 0)
	if player.Owned["add"] != 1 {
		test.Errorf("owned %v", player.Owned)
	}
	player.Balance = amt(1, 9)
	if err := engine.buyOperator(player, "pow"); !errors.Is(err, ErrNotPossible) {
		test.Errorf("undiscovered operator: %v", err)
	}
	if err := engine.buyOperator(player, "mul"); err != nil {
		test.Errorf("the one after an owned operator: %v", err)
	}
}

func TestDiscovered(test *testing.T) {
	engine, player := newCalc(), newPlayer()
	if !engine.discovered(player, 0) || engine.discovered(player, 1) {
		test.Error("only the first operator is known at the start")
	}
	player.Total = amt(50, 0) // half the multiplier's price
	if !engine.discovered(player, 1) || engine.discovered(player, 2) {
		test.Error("the multiplier shows up at 50 digits produced")
	}
}

func TestUpgrades(test *testing.T) {
	engine, player := newCalc(), newPlayer()
	player.Balance = amt(1000, 0)
	if err := engine.buyUpgrade(player, "carry"); !errors.Is(err, ErrNotPossible) {
		test.Fatalf("locked upgrade: %v", err)
	}
	player.Presses = 5
	if err := engine.buyUpgrade(player, "carry"); err != nil {
		test.Fatal(err)
	}
	is(test, "balance", player.Balance, 950, 0)
	if err := engine.buyUpgrade(player, "carry"); !errors.Is(err, ErrNotPossible) {
		test.Errorf("bought twice: %v", err)
	}
	player.Calculations = 2
	player.Balance = amt(1999, 0)
	if err := engine.buyUpgrade(player, "contract"); !errors.Is(err, ErrNotPossible) {
		test.Errorf("short balance: %v", err)
	}
	if upgradeState(player, Upgrades[2]) != upgradeAvailable {
		test.Errorf("contract state %s", upgradeState(player, Upgrades[2]))
	}
}

func TestRefactor(test *testing.T) {
	engine, player := newCalc(), newPlayer()
	player.Produced, player.Total, player.Balance = amt(999999, 0), amt(5, 6), amt(7, 5)
	if err := engine.refactor(player); !errors.Is(err, ErrNotPossible) {
		test.Fatalf("below the threshold: %v", err)
	}
	player.Produced = amt(1, 6)
	player.Owned["add"], player.Upgrades, player.Presses, player.Calculations = 5, []string{"carry"}, 9, 3
	if err := engine.refactor(player); err != nil {
		test.Fatal(err)
	}
	is(test, "multiplier", player.Multiplier, 2, 0)
	is(test, "balance", player.Balance, 0, 0)
	is(test, "produced", player.Produced, 0, 0)
	is(test, "total stays", player.Total, 5, 6)
	if len(player.Owned) != 0 || len(player.Upgrades) != 0 || player.Refactors != 1 || player.Presses != 9 || player.Calculations != 3 {
		test.Errorf("after refactor %+v", player)
	}
	is(test, "next threshold", refactorThreshold(player.Refactors), 1, 7)
}

func TestBonus(test *testing.T) {
	engine, player := newCalc(), newPlayer()
	ev := events.CalculationPerformed{Result: "98", Exact: true}
	is(test, "the minimum, doubled", engine.bonus(player, ev), 50, 0)
	ev.Exact = false
	ev.Result = "0.3333333333"
	is(test, "ten per digit", engine.bonus(player, ev), 110, 0)
	player.Owned["add"] = 10 // 5 a second
	is(test, "30 s of production", engine.bonus(player, ev), 150+110, 0)
	player.Upgrades = []string{"contract"}
	is(test, "contract", engine.bonus(player, ev), 3*260, 0)
}

func TestAchievements(test *testing.T) {
	player := newPlayer()
	player.Calculations = 1
	got := earnedBy(player, events.CalculationPerformed{Result: "1.5e300", Exact: true, AngleUnit: "degrees", Steps: make([]events.Step, 10)})
	want := []string{"first_calculation", "exact_result", "degrees", "ten_steps", "huge_result"}
	if !slices.Equal(got, want) {
		test.Errorf("got %v, want %v", got, want)
	}
	player.Calculations = 100
	got = earnedBy(player, events.CalculationPerformed{Result: "2", AngleUnit: "radians"})
	want = []string{"first_calculation", "ten_calculations", "hundred_calculations", "inexact_result"}
	if !slices.Equal(got, want) {
		test.Errorf("got %v, want %v", got, want)
	}
}

func TestDecimalExponent(test *testing.T) {
	for in, want := range map[string]int64{
		"0": 0, "7": 0, "98": 1, "-1234.5": 3, "0.005": -3, "1.5e30": 30, "15e30": 31,
		"1" + string(make([]byte, 0)) + "e-7": -7, "0.0": 0, "x": 0, "1e999999999999": 999999999999,
	} {
		if got := decimalExponent(in); got != want {
			test.Errorf("decimalExponent(%q) = %d, want %d", in, got, want)
		}
	}
}

// Every operator's upgrade is in the shop, and no two operators share one.
func TestOperatorUpgradesExist(test *testing.T) {
	seen := map[string]string{}
	for _, op := range Operators {
		if op.Upgrade == "" {
			continue
		}
		if _, ok := upgrade(op.Upgrade); !ok {
			test.Errorf("operator %s names upgrade %s, which is not in Upgrades", op.ID, op.Upgrade)
		}
		if other, taken := seen[op.Upgrade]; taken {
			test.Errorf("operators %s and %s share upgrade %s", other, op.ID, op.Upgrade)
		}
		seen[op.Upgrade] = op.ID
	}
}

func TestOperatorUpgradeDoubles(test *testing.T) {
	engine, player := newCalc(), newPlayer()
	player.Owned["dlq"] = 2
	is(test, "two dead-letter queues", engine.rate(player), 18, 5)
	player.Upgrades = []string{"replay"}
	is(test, "with replay", engine.rate(player), 36, 5)
	if engine.err != nil {
		test.Fatal(engine.err)
	}
}

func TestAchievementsOfTheResult(test *testing.T) {
	cases := []struct {
		name string
		ev   events.CalculationPerformed
		want []string
	}{
		{"zero", events.CalculationPerformed{Result: "0", Exact: true}, []string{"zero_result"}},
		{"zero with places", events.CalculationPerformed{Result: "0.00", Exact: true}, []string{"zero_result"}},
		{"negative zero", events.CalculationPerformed{Result: "-0", Exact: true}, []string{"zero_result"}},
		{"negative", events.CalculationPerformed{Result: "-0.5", Exact: true}, []string{"negative_result"}},
		{"ten to a power", events.CalculationPerformed{Result: "1e10", Exact: true}, nil},
		{"factorial", events.CalculationPerformed{Result: "6", Canonical: "3!", Exact: true}, []string{"factorial"}},
		{"long", events.CalculationPerformed{Result: "2", Expression: strings.Repeat("1+", 30) + "1", Exact: true}, []string{"long_expression"}},
		{"short", events.CalculationPerformed{Result: "2", Expression: "1+1", Exact: true}, nil},
	}
	for _, tc := range cases {
		got := earnedBy(newPlayer(), tc.ev)
		got = slices.DeleteFunc(got, func(id string) bool { return id == "exact_result" })
		if !slices.Equal(got, tc.want) {
			test.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
