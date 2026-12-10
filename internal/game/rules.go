package game

import (
	"errors"
	"fmt"
	"slices"
	"time"
	"unicode"

	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/settings"
)

// The rules of "Carry the One", moved from the page's JavaScript (ADR 0008).
// Every amount goes through magnitude; counts are integers.

// Operator produces digits every second.
type Operator struct {
	ID      string
	Cost    Amount // the price of the first one
	Rate    Amount // digits a second, each, before upgrades
	Upgrade string // the upgrade that doubles it, if any
}

// Operators is the shop, in order; each is discovered after the one before.
var Operators = []Operator{
	{"add", amt(10, 0), amt(5, -1), "exact"},
	{"mul", amt(100, 0), amt(4, 0), "prec"},
	{"pow", amt(1200, 0), amt(25, 0), "rassoc"},
	{"fac", amt(13000, 0), amt(140, 0), "bignum"},
	{"relay", amt(140000, 0), amt(800, 0), "skip"},
	{"topic", amt(15, 5), amt(4500, 0), "redeliver"},
	{"svc", amt(2, 7), amt(26000, 0), "replica"},
	{"adr", amt(33, 7), amt(150000, 0), "accepted"},
	{"dlq", amt(51, 8), amt(9, 5), "replay"},
	{"otel", amt(75, 9), amt(54, 5), ""},
	{"gke", amt(11, 11), amt(33, 6), ""},
}

// Upgrade is a one-off multiplier that unlocks as the player plays.
type Upgrade struct {
	ID    string
	Cost  Amount
	ready func(player *Player) bool
}

// Upgrades is every upgrade, in shop order.
var Upgrades = []Upgrade{
	{"carry", amt(50, 0), func(player *Player) bool { return player.Presses >= 5 }},           // presses ×3
	{"exact", amt(300, 0), func(player *Player) bool { return player.Owned["add"] >= 5 }},     // adders ×2
	{"contract", amt(2000, 0), func(player *Player) bool { return player.Calculations >= 2 }}, // calculation bonus ×3
	{"prec", amt(2500, 0), func(player *Player) bool { return player.Owned["mul"] >= 5 }},
	{"rassoc", amt(25000, 0), func(player *Player) bool { return player.Owned["pow"] >= 5 }},
	{"bignum", amt(250000, 0), func(player *Player) bool { return player.Owned["fac"] >= 5 }},
	{"skip", amt(25, 5), func(player *Player) bool { return player.Owned["relay"] >= 5 }},
	{"idem", amt(1, 7), func(player *Player) bool { return player.Owned["topic"] >= 3 }}, // everything ×1.5
	{"redeliver", amt(25, 6), func(player *Player) bool { return player.Owned["topic"] >= 5 }},
	{"replica", amt(3, 8), func(player *Player) bool { return player.Owned["svc"] >= 5 }},
	{"accepted", amt(5, 9), func(player *Player) bool { return player.Owned["adr"] >= 5 }},
	{"replay", amt(8, 10), func(player *Player) bool { return player.Owned["dlq"] >= 5 }},
}

var (
	growth         = amt(115, -2) // each operator owned raises its price by 15%
	discoverShare  = amt(5, -1)   // an operator shows up at half its first price produced
	pressRateShare = amt(5, -2)   // a press pays 1 + 5% of a second's production
	halfRate       = amt(5, -1)   // the idle rate, as a share of the full rate
	halfPerMicro   = amt(5, -7)   // halfRate per microsecond: what settle pays per unit of rate
	idemFactor     = amt(15, -1)
	minBonus       = amt(25, 0)
	refactorFactor = amt(2, 0)
	upgradeFactor  = amt(2, 0)
	carryFactor    = amt(3, 0)
	contractFactor = amt(3, 0)
	exactFactor    = amt(2, 0)
	bonusSeconds   = int64(30)
	bonusPerDigit  = amt(10, 0)
)

// The press allowance of ADR 0008. It stays fixed: the page batches presses
// and tells the player the server counts at most 20 a second.
const (
	pressesPerS = 20
	pressBurst  = 10 * time.Second // the allowance saved up at most
	pressEvery  = time.Second / pressesPerS
)

// Defaults of the rules that runtime settings change (ADR 0010). They match
// the catalogue's defaults; the rules read calc.rules, not these.
//
// The bonus allowance, one every 5 s saved up to 12, fits a person
// calculating by hand. A calculation beyond it pays nothing but still counts.
const (
	fullRateFor = 60 * time.Second // full rate this long after the player last acted
	awayCap     = 8 * time.Hour    // no production this long after the player last acted
	bonusEvery  = 5 * time.Second
	bonusBurst  = 12
)

// rules are the rules that runtime settings change, read from one snapshot
// for a whole request or event.
type rules struct {
	places      uint32 // of every display text
	fullRateFor time.Duration
	awayCap     time.Duration
	bonusEvery  time.Duration
	bonusBurst  int
}

// rulesFrom reads the rules from snap. The catalogue's ranges keep them valid.
func rulesFrom(snap *settings.Snapshot) rules {
	return rules{
		places:      uint32(snap.Int(settings.GameMantissaPlaces)), //nolint:gosec // 0 to 20, the catalogue's range
		fullRateFor: time.Duration(snap.Int(settings.GameFullRateSeconds)) * time.Second,
		awayCap:     time.Duration(snap.Int(settings.GameAwayCapHours)) * time.Hour,
		bonusEvery:  time.Duration(snap.Int(settings.GameBonusEverySeconds)) * time.Second,
		bonusBurst:  snap.Int(settings.GameBonusBurst),
	}
}

// refactorThreshold is the run's production needed for refactor number
// refactors+1: 1e6, then ten times more each time.
func refactorThreshold(refactors int64) Amount {
	// A refactor at least doubles the multiplier, so a count near this is
	// out of reach; the cap only keeps the exponent an int32.
	const most = 1 << 20
	refactors = max(0, min(refactors, most))
	return amt(1, int32(6+refactors))
}

// Player is one player's state.
type Player struct {
	UserID       string
	Username     string
	Balance      Amount
	Produced     Amount // this run
	Total        Amount // over all runs
	Multiplier   Amount
	Refactors    int64
	Presses      int64
	Calculations int64
	Owned        map[string]int32
	Upgrades     []string
	SettledAt    time.Time
	PressAt      time.Time
	ActiveAt     time.Time // the last press, purchase or refactor
	BonusAt      time.Time
}

// The presence of a player at a moment, from ActiveAt (ADR 0008).
const (
	presenceActive = "active" // full rate
	presenceIdle   = "idle"   // half rate
	presenceAway   = "away"   // no production
)

// fullUntil is when full rate ends; stopAt is when production ends. A changed
// setting applies to time not yet settled.
func (engine *calc) fullUntil(player *Player) time.Time {
	return player.ActiveAt.Add(engine.rules.fullRateFor)
}
func (engine *calc) stopAt(player *Player) time.Time {
	return player.ActiveAt.Add(engine.rules.awayCap)
}

// presence is the player's presence at instant; settle pays by the same two times.
func (engine *calc) presence(player *Player, instant time.Time) string {
	switch {
	case !instant.Before(engine.stopAt(player)):
		return presenceAway
	case !instant.Before(engine.fullUntil(player)):
		return presenceIdle
	}
	return presenceActive
}

// rateNow is the production a second that applies at instant: the rate, halved
// when idle and nothing when away.
func (engine *calc) rateNow(player *Player, instant time.Time) Amount {
	switch engine.presence(player, instant) {
	case presenceAway:
		return zero
	case presenceIdle:
		return engine.mul(engine.rate(player), halfRate)
	}
	return engine.rate(player)
}

func (player *Player) has(upgrade string) bool { return slices.Contains(player.Upgrades, upgrade) }

// ErrNotPossible is a purchase or refactor the game's state does not allow;
// the service answers 409.
var ErrNotPossible = errors.New("not possible now")

func notPossible(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrNotPossible}, args...)...)
}

// operator returns the catalogue entry and its index.
func operator(id string) (Operator, int, bool) {
	for idx, op := range Operators {
		if op.ID == id {
			return op, idx, true
		}
	}
	return Operator{}, 0, false
}

func upgrade(id string) (Upgrade, bool) {
	for _, upg := range Upgrades {
		if upg.ID == id {
			return upg, true
		}
	}
	return Upgrade{}, false
}

// rateEach is one operator's production a second with every multiplier.
func (engine *calc) rateEach(player *Player, op Operator) Amount {
	result := engine.mul(op.Rate, player.Multiplier)
	if op.Upgrade != "" && player.has(op.Upgrade) {
		result = engine.mul(result, upgradeFactor)
	}
	if player.has("idem") {
		result = engine.mul(result, idemFactor)
	}
	return result
}

func (engine *calc) operatorRate(player *Player, op Operator) Amount {
	return engine.times(engine.rateEach(player, op), int64(player.Owned[op.ID]))
}

// rate is the production a second.
func (engine *calc) rate(player *Player) Amount {
	sum := zero
	for _, op := range Operators {
		sum = engine.add(sum, engine.operatorRate(player, op))
	}
	return sum
}

// pressYield is what one press of "=" pays.
func (engine *calc) pressYield(player *Player) Amount {
	yield := engine.add(one, engine.mul(engine.rate(player), pressRateShare))
	if player.has("carry") {
		yield = engine.mul(yield, carryFactor)
	}
	return yield
}

func (engine *calc) price(player *Player, op Operator) Amount {
	return engine.mul(op.Cost, engine.pow(growth, int64(player.Owned[op.ID])))
}

func (engine *calc) discoverAt(op Operator) Amount { return engine.mul(op.Cost, discoverShare) }

// discovered: the first operator, any owned one, the one after an owned
// one, and any whose discovery point the player's lifetime production
// reached.
func (engine *calc) discovered(player *Player, idx int) bool {
	op := Operators[idx]
	if idx == 0 || player.Owned[op.ID] > 0 || player.Owned[Operators[idx-1].ID] > 0 {
		return true
	}
	return !engine.less(player.Total, engine.discoverAt(op))
}

// The states of an upgrade.
const (
	upgradeLocked    = "locked"
	upgradeAvailable = "available"
	upgradeOwned     = "owned"
)

func upgradeState(player *Player, upg Upgrade) string {
	switch {
	case player.has(upg.ID):
		return upgradeOwned
	case upg.ready(player):
		return upgradeAvailable
	}
	return upgradeLocked
}

// earn credits digits to the balance and to both production counters.
func (engine *calc) earn(player *Player, amount Amount) {
	player.Balance = engine.add(player.Balance, amount)
	player.Produced = engine.add(player.Produced, amount)
	player.Total = engine.add(player.Total, amount)
}

// settle pays the production since SettledAt. The rate depends on the time
// since ActiveAt, the player's last action: full for 60 s, half beyond,
// nothing from 8 hours on, by default. Time before ActiveAt, at most the unpaid part of
// a millisecond when the player acted, counts as full. It pays whole
// milliseconds, each by the microsecond, and moves SettledAt by as many, so
// the remainder counts next time and settling often or rarely pays the
// same. Once now reaches the cap it moves to now: there is nothing more to
// pay until the player acts. A clock that went back pays nothing and keeps
// SettledAt.
func (engine *calc) settle(player *Player, now time.Time) {
	if !now.After(player.SettledAt) {
		return
	}
	stop := engine.stopAt(player)
	var elapsed time.Duration
	if end := minTime(now, stop); end.After(player.SettledAt) {
		elapsed = end.Sub(player.SettledAt).Truncate(time.Millisecond)
	}
	if elapsed > 0 {
		from, to := player.SettledAt, player.SettledAt.Add(elapsed)
		var full time.Duration
		if fullUntil := engine.fullUntil(player); fullUntil.After(from) {
			full = minTime(to, fullUntil).Sub(from)
		}
		half := elapsed - full
		// In half-rate microseconds: a full-rate one counts twice.
		units := 2*full.Microseconds() + half.Microseconds()
		engine.earn(player, engine.mul(engine.times(engine.rate(player), units), halfPerMicro))
	}
	if now.Before(stop) {
		player.SettledAt = player.SettledAt.Add(elapsed)
	} else {
		player.SettledAt = now
	}
}

func minTime(left, right time.Time) time.Time {
	if right.Before(left) {
		return right
	}
	return left
}

// act settles and marks the player present: a press, purchase or refactor
// restarts the full-rate window and the 8-hour cap. Reads and calculation
// events settle without it.
func (engine *calc) act(player *Player, now time.Time) {
	engine.settle(player, now)
	if now.After(player.ActiveAt) {
		player.ActiveAt = now
	}
}

// press accepts up to 20 presses a second. The allowance is the time since
// PressAt, counted from at most 10 s back; each accepted press uses 50 ms
// of it, so presses spread over batches are never lost to rounding.
func (engine *calc) press(player *Player, count int32, now time.Time) int32 {
	from := player.PressAt
	if earliest := now.Add(-pressBurst); from.Before(earliest) {
		from = earliest
	}
	allowance := int64(0)
	if now.After(from) {
		allowance = int64(now.Sub(from) / pressEvery)
	}
	accepted := min(int64(count), allowance)
	player.PressAt = from.Add(time.Duration(accepted) * pressEvery)
	if accepted > 0 {
		engine.earn(player, engine.times(engine.pressYield(player), accepted))
		player.Presses += accepted
	}
	return int32(accepted) //nolint:gosec // at most count, an int32
}

// buyOperator buys one; the player must have discovered it and afford it.
func (engine *calc) buyOperator(player *Player, id string) error {
	op, idx, _ := operator(id)
	if !engine.discovered(player, idx) {
		return notPossible("operator %s is not discovered yet", id)
	}
	return engine.pay(player, engine.price(player, op), func() {
		if player.Owned == nil {
			player.Owned = map[string]int32{}
		}
		player.Owned[id]++
	})
}

// buyUpgrade buys an available upgrade the player can afford.
func (engine *calc) buyUpgrade(player *Player, id string) error {
	upg, _ := upgrade(id)
	switch upgradeState(player, upg) {
	case upgradeOwned:
		return notPossible("upgrade %s is already bought", id)
	case upgradeLocked:
		return notPossible("upgrade %s is not unlocked yet", id)
	}
	return engine.pay(player, upg.Cost, func() { player.Upgrades = append(player.Upgrades, id) })
}

func (engine *calc) pay(player *Player, price Amount, take func()) error {
	if engine.less(player.Balance, price) {
		if engine.err != nil {
			return engine.err
		}
		return notPossible("the balance is short of the price")
	}
	player.Balance = engine.sub(player.Balance, price)
	if engine.err != nil {
		return engine.err
	}
	take()
	return nil
}

func (engine *calc) refactorReady(player *Player) bool {
	return !engine.less(player.Produced, refactorThreshold(player.Refactors))
}

// refactor resets the run for a doubled multiplier: balance, run
// production, operators and upgrades go; lifetime production, presses,
// calculations and achievements stay.
func (engine *calc) refactor(player *Player) error {
	if !engine.refactorReady(player) {
		if engine.err != nil {
			return engine.err
		}
		return notPossible("the run has not produced enough digits to refactor")
	}
	player.Multiplier = engine.mul(player.Multiplier, refactorFactor)
	player.Balance, player.Produced = zero, zero
	player.Owned, player.Upgrades = map[string]int32{}, nil
	player.Refactors++
	return engine.err
}

// bonusAllowed takes one bonus from the allowance: one per bonusEvery since
// BonusAt, saved up to bonusBurst. False when it is used up. It runs on the
// consumer's clock, so the order of events does not matter.
func (engine *calc) bonusAllowed(player *Player, now time.Time) bool {
	every := engine.rules.bonusEvery
	saved := time.Duration(engine.rules.bonusBurst) * every // the allowance saved up at most
	from := player.BonusAt
	if earliest := now.Add(-saved); from.Before(earliest) {
		from = earliest
	}
	if now.Sub(from) < every {
		return false
	}
	player.BonusAt = from.Add(every)
	return true
}

// bonus is what a real calculation pays: 30 s of production plus 10 per
// digit of the result, at least 25; doubled when exact, tripled with the
// "contract" upgrade.
func (engine *calc) bonus(player *Player, ev events.CalculationPerformed) Amount {
	var digits int64
	for _, char := range ev.Result {
		if unicode.IsDigit(char) {
			digits++
		}
	}
	total := engine.add(engine.times(engine.rate(player), bonusSeconds), engine.times(bonusPerDigit, digits))
	total = engine.max(total, minBonus)
	if ev.Exact {
		total = engine.mul(total, exactFactor)
	}
	if player.has("contract") {
		total = engine.mul(total, contractFactor)
	}
	return total
}
