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
	{"topic", amt(15, 5), amt(4500, 0), ""},
	{"svc", amt(2, 7), amt(26000, 0), ""},
	{"adr", amt(33, 7), amt(150000, 0), ""},
}

// Upgrade is a one-off multiplier that unlocks as the player plays.
type Upgrade struct {
	ID    string
	Cost  Amount
	ready func(p *Player) bool
}

// Upgrades is every upgrade, in shop order.
var Upgrades = []Upgrade{
	{"carry", amt(50, 0), func(p *Player) bool { return p.Presses >= 5 }},           // presses ×3
	{"exact", amt(300, 0), func(p *Player) bool { return p.Owned["add"] >= 5 }},     // adders ×2
	{"contract", amt(2000, 0), func(p *Player) bool { return p.Calculations >= 2 }}, // calculation bonus ×3
	{"prec", amt(2500, 0), func(p *Player) bool { return p.Owned["mul"] >= 5 }},
	{"rassoc", amt(25000, 0), func(p *Player) bool { return p.Owned["pow"] >= 5 }},
	{"bignum", amt(250000, 0), func(p *Player) bool { return p.Owned["fac"] >= 5 }},
	{"skip", amt(25, 5), func(p *Player) bool { return p.Owned["relay"] >= 5 }},
	{"idem", amt(1, 7), func(p *Player) bool { return p.Owned["topic"] >= 3 }}, // everything ×1.5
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

// The defaults of the rules that runtime settings change (ADR 0010), the
// values of ADR 0008. The catalogue's defaults are the same, which a test
// checks; the rules read the current values from calc.rules, never these.
//
// The calculation bonus allowance: one paid bonus every 5 s, saved up to 12.
// A person calculating by hand stays inside it; a script earns at most 12 a
// minute. A calculation beyond it pays nothing but still counts.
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

// rulesFrom reads the rules from s. The catalogue's ranges keep the
// full-rate window below the away cap and the bonus allowance at least one.
func rulesFrom(s *settings.Snapshot) rules {
	return rules{
		places:      uint32(s.Int(settings.GameMantissaPlaces)), //nolint:gosec // 0 to 20, the catalogue's range
		fullRateFor: time.Duration(s.Int(settings.GameFullRateSeconds)) * time.Second,
		awayCap:     time.Duration(s.Int(settings.GameAwayCapHours)) * time.Hour,
		bonusEvery:  time.Duration(s.Int(settings.GameBonusEverySeconds)) * time.Second,
		bonusBurst:  s.Int(settings.GameBonusBurst),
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

// fullUntil is when full rate ends; stopAt is when production ends.
//
// Both come from the current settings, not from the ones that held when the
// player acted, so a change applies to every player's time not yet settled,
// from their next settle. That is safe: settle pays only from SettledAt, so
// time already paid is never paid again or taken back, and it pays a
// non-negative share of the elapsed time whatever the two values are. A
// longer cap pays an absent player's unsettled time up to the new cap; a
// shorter one stops it at the new cap.
func (c *calc) fullUntil(p *Player) time.Time { return p.ActiveAt.Add(c.rules.fullRateFor) }
func (c *calc) stopAt(p *Player) time.Time    { return p.ActiveAt.Add(c.rules.awayCap) }

// presence is the player's presence at t; settle pays by the same two times.
func (c *calc) presence(p *Player, t time.Time) string {
	switch {
	case !t.Before(c.stopAt(p)):
		return presenceAway
	case !t.Before(c.fullUntil(p)):
		return presenceIdle
	}
	return presenceActive
}

// rateNow is the production a second that applies at t: the rate, halved
// when idle and nothing when away.
func (c *calc) rateNow(p *Player, t time.Time) Amount {
	switch c.presence(p, t) {
	case presenceAway:
		return zero
	case presenceIdle:
		return c.mul(c.rate(p), halfRate)
	}
	return c.rate(p)
}

func (p *Player) has(upgrade string) bool { return slices.Contains(p.Upgrades, upgrade) }

// ErrNotPossible is a purchase or refactor the game's state does not allow;
// the service answers 409.
var ErrNotPossible = errors.New("not possible now")

func notPossible(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrNotPossible}, args...)...)
}

// operator returns the catalogue entry and its index.
func operator(id string) (Operator, int, bool) {
	for i, op := range Operators {
		if op.ID == id {
			return op, i, true
		}
	}
	return Operator{}, 0, false
}

func upgrade(id string) (Upgrade, bool) {
	for _, u := range Upgrades {
		if u.ID == id {
			return u, true
		}
	}
	return Upgrade{}, false
}

// rateEach is one operator's production a second with every multiplier.
func (c *calc) rateEach(p *Player, op Operator) Amount {
	r := c.mul(op.Rate, p.Multiplier)
	if op.Upgrade != "" && p.has(op.Upgrade) {
		r = c.mul(r, upgradeFactor)
	}
	if p.has("idem") {
		r = c.mul(r, idemFactor)
	}
	return r
}

func (c *calc) operatorRate(p *Player, op Operator) Amount {
	return c.times(c.rateEach(p, op), int64(p.Owned[op.ID]))
}

// rate is the production a second.
func (c *calc) rate(p *Player) Amount {
	sum := zero
	for _, op := range Operators {
		sum = c.add(sum, c.operatorRate(p, op))
	}
	return sum
}

// pressYield is what one press of "=" pays.
func (c *calc) pressYield(p *Player) Amount {
	y := c.add(one, c.mul(c.rate(p), pressRateShare))
	if p.has("carry") {
		y = c.mul(y, carryFactor)
	}
	return y
}

func (c *calc) price(p *Player, op Operator) Amount {
	return c.mul(op.Cost, c.pow(growth, int64(p.Owned[op.ID])))
}

func (c *calc) discoverAt(op Operator) Amount { return c.mul(op.Cost, discoverShare) }

// discovered: the first operator, any owned one, the one after an owned
// one, and any whose discovery point the player's lifetime production
// reached.
func (c *calc) discovered(p *Player, i int) bool {
	op := Operators[i]
	if i == 0 || p.Owned[op.ID] > 0 || p.Owned[Operators[i-1].ID] > 0 {
		return true
	}
	return !c.less(p.Total, c.discoverAt(op))
}

// The states of an upgrade.
const (
	upgradeLocked    = "locked"
	upgradeAvailable = "available"
	upgradeOwned     = "owned"
)

func upgradeState(p *Player, u Upgrade) string {
	switch {
	case p.has(u.ID):
		return upgradeOwned
	case u.ready(p):
		return upgradeAvailable
	}
	return upgradeLocked
}

// earn credits digits to the balance and to both production counters.
func (c *calc) earn(p *Player, n Amount) {
	p.Balance = c.add(p.Balance, n)
	p.Produced = c.add(p.Produced, n)
	p.Total = c.add(p.Total, n)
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
func (c *calc) settle(p *Player, now time.Time) {
	if !now.After(p.SettledAt) {
		return
	}
	stop := c.stopAt(p)
	var elapsed time.Duration
	if end := minTime(now, stop); end.After(p.SettledAt) {
		elapsed = end.Sub(p.SettledAt).Truncate(time.Millisecond)
	}
	if elapsed > 0 {
		from, to := p.SettledAt, p.SettledAt.Add(elapsed)
		var full time.Duration
		if fullUntil := c.fullUntil(p); fullUntil.After(from) {
			full = minTime(to, fullUntil).Sub(from)
		}
		half := elapsed - full
		// In half-rate microseconds: a full-rate one counts twice.
		units := 2*full.Microseconds() + half.Microseconds()
		c.earn(p, c.mul(c.times(c.rate(p), units), halfPerMicro))
	}
	if now.Before(stop) {
		p.SettledAt = p.SettledAt.Add(elapsed)
	} else {
		p.SettledAt = now
	}
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// act settles and marks the player present: a press, purchase or refactor
// restarts the full-rate window and the 8-hour cap. Reads and calculation
// events settle without it.
func (c *calc) act(p *Player, now time.Time) {
	c.settle(p, now)
	if now.After(p.ActiveAt) {
		p.ActiveAt = now
	}
}

// press accepts up to 20 presses a second. The allowance is the time since
// PressAt, counted from at most 10 s back; each accepted press uses 50 ms
// of it, so presses spread over batches are never lost to rounding.
func (c *calc) press(p *Player, count int32, now time.Time) int32 {
	from := p.PressAt
	if earliest := now.Add(-pressBurst); from.Before(earliest) {
		from = earliest
	}
	allowance := int64(0)
	if now.After(from) {
		allowance = int64(now.Sub(from) / pressEvery)
	}
	accepted := min(int64(count), allowance)
	p.PressAt = from.Add(time.Duration(accepted) * pressEvery)
	if accepted > 0 {
		c.earn(p, c.times(c.pressYield(p), accepted))
		p.Presses += accepted
	}
	return int32(accepted) //nolint:gosec // at most count, an int32
}

// buyOperator buys one; the player must have discovered it and afford it.
func (c *calc) buyOperator(p *Player, id string) error {
	op, i, _ := operator(id)
	if !c.discovered(p, i) {
		return notPossible("operator %s is not discovered yet", id)
	}
	return c.pay(p, c.price(p, op), func() {
		if p.Owned == nil {
			p.Owned = map[string]int32{}
		}
		p.Owned[id]++
	})
}

// buyUpgrade buys an available upgrade the player can afford.
func (c *calc) buyUpgrade(p *Player, id string) error {
	u, _ := upgrade(id)
	switch upgradeState(p, u) {
	case upgradeOwned:
		return notPossible("upgrade %s is already bought", id)
	case upgradeLocked:
		return notPossible("upgrade %s is not unlocked yet", id)
	}
	return c.pay(p, u.Cost, func() { p.Upgrades = append(p.Upgrades, id) })
}

func (c *calc) pay(p *Player, price Amount, take func()) error {
	if c.less(p.Balance, price) {
		if c.err != nil {
			return c.err
		}
		return notPossible("the balance is short of the price")
	}
	p.Balance = c.sub(p.Balance, price)
	if c.err != nil {
		return c.err
	}
	take()
	return nil
}

func (c *calc) refactorReady(p *Player) bool {
	return !c.less(p.Produced, refactorThreshold(p.Refactors))
}

// refactor resets the run for a doubled multiplier: balance, run
// production, operators and upgrades go; lifetime production, presses,
// calculations and achievements stay.
func (c *calc) refactor(p *Player) error {
	if !c.refactorReady(p) {
		if c.err != nil {
			return c.err
		}
		return notPossible("the run has not produced enough digits to refactor")
	}
	p.Multiplier = c.mul(p.Multiplier, refactorFactor)
	p.Balance, p.Produced = zero, zero
	p.Owned, p.Upgrades = map[string]int32{}, nil
	p.Refactors++
	return c.err
}

// bonusAllowed takes one bonus from the allowance, the time since BonusAt
// counted from at most bonusBurst × bonusEvery back (60 s by default),
// bonusEvery (5 s) a bonus; false when it is used up. It runs on the
// consumer's clock, so the order of events does not matter.
//
// Both values come from the current settings and are safe to change: the
// allowance is worked out from BonusAt and now on every call, so a new
// interval or burst only changes how much of the time since BonusAt counts.
// It is never negative, and a bonus paid moved BonusAt past its share.
func (c *calc) bonusAllowed(p *Player, now time.Time) bool {
	every := c.rules.bonusEvery
	saved := time.Duration(c.rules.bonusBurst) * every // the allowance saved up at most
	from := p.BonusAt
	if earliest := now.Add(-saved); from.Before(earliest) {
		from = earliest
	}
	if now.Sub(from) < every {
		return false
	}
	p.BonusAt = from.Add(every)
	return true
}

// bonus is what a real calculation pays: 30 s of production plus 10 per
// digit of the result, at least 25; doubled when exact, tripled with the
// "contract" upgrade.
func (c *calc) bonus(p *Player, ev events.CalculationPerformed) Amount {
	var digits int64
	for _, r := range ev.Result {
		if unicode.IsDigit(r) {
			digits++
		}
	}
	b := c.add(c.times(c.rate(p), bonusSeconds), c.times(bonusPerDigit, digits))
	b = c.max(b, minBonus)
	if ev.Exact {
		b = c.mul(b, exactFactor)
	}
	if p.has("contract") {
		b = c.mul(b, contractFactor)
	}
	return b
}
