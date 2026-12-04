package game

import (
	"fmt"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/internal/game/gamedb"
)

// amount is a for the contract: normalized, with magnitude's display text.
func (c *calc) amount(a Amount) api.Amount {
	n := c.norm(a)
	return api.Amount{Mantissa: n.Mantissa, Exponent: n.Exponent, Display: c.format(n)}
}

// state is the contract's view of a settled player, by the rules r it was
// settled with.
func (s *Service) state(r rules, p *Player, achs []gamedb.ListAchievementsRow) (api.GameState, error) {
	c := &calc{ar: s.ar, rules: r}
	st := api.GameState{
		Balance:       c.amount(p.Balance),
		Produced:      c.amount(p.Produced),
		TotalProduced: c.amount(p.Total),
		Rate:          c.amount(c.rate(p)),
		RateNow:       c.amount(c.rateNow(p, p.SettledAt)),
		Presence:      api.GameStatePresence(c.presence(p, p.SettledAt)),
		PressYield:    c.amount(c.pressYield(p)),
		Multiplier:    c.amount(p.Multiplier),
		Refactors:     p.Refactors,
		Presses:       p.Presses,
		Calculations:  p.Calculations,
		Operators:     make([]api.GameOperator, 0, len(Operators)),
		Upgrades:      make([]api.GameUpgrade, 0, len(Upgrades)),
		Achievements:  make([]api.GameAchievement, 0, len(achs)),
		Refactor: api.GameRefactor{
			Ready:          c.refactorReady(p),
			Threshold:      c.amount(refactorThreshold(p.Refactors)),
			NextMultiplier: c.amount(c.mul(p.Multiplier, refactorFactor)),
		},
		SettledAt: p.SettledAt,
	}
	for i, op := range Operators {
		price := c.price(p, op)
		st.Operators = append(st.Operators, api.GameOperator{
			Id:         api.GameOperatorId(op.ID),
			Owned:      p.Owned[op.ID],
			Price:      c.amount(price),
			RateEach:   c.amount(c.rateEach(p, op)),
			Rate:       c.amount(c.operatorRate(p, op)),
			Discovered: c.discovered(p, i),
			DiscoverAt: c.amount(c.discoverAt(op)),
			Affordable: !c.less(p.Balance, price),
		})
	}
	for _, u := range Upgrades {
		st.Upgrades = append(st.Upgrades, api.GameUpgrade{
			Id:         api.GameUpgradeId(u.ID),
			Price:      c.amount(u.Cost),
			State:      api.GameUpgradeState(upgradeState(p, u)),
			Affordable: !c.less(p.Balance, u.Cost),
		})
	}
	for _, a := range achs {
		st.Achievements = append(st.Achievements, api.GameAchievement{
			Id: a.Achievement, Title: achievementTitle(a.Achievement), EarnedAt: a.EarnedAt.UTC(),
		})
	}
	if c.err != nil {
		return api.GameState{}, fmt.Errorf("magnitude: %w", c.err)
	}
	return st, nil
}
