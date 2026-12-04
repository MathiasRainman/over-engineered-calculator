package game

import (
	"fmt"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/internal/game/gamedb"
)

// amount is a for the contract: normalized, with magnitude's display text.
func (engine *calc) amount(raw Amount) api.Amount {
	norm := engine.norm(raw)
	return api.Amount{Mantissa: norm.Mantissa, Exponent: norm.Exponent, Display: engine.format(norm)}
}

// state is the contract's view of a settled player, by the rules rule it was
// settled with.
func (svc *Service) state(rule rules, player *Player, achs []gamedb.ListAchievementsRow) (api.GameState, error) {
	engine := &calc{ar: svc.ar, rules: rule}
	st := api.GameState{
		Balance:       engine.amount(player.Balance),
		Produced:      engine.amount(player.Produced),
		TotalProduced: engine.amount(player.Total),
		Rate:          engine.amount(engine.rate(player)),
		RateNow:       engine.amount(engine.rateNow(player, player.SettledAt)),
		Presence:      api.GameStatePresence(engine.presence(player, player.SettledAt)),
		PressYield:    engine.amount(engine.pressYield(player)),
		Multiplier:    engine.amount(player.Multiplier),
		Refactors:     player.Refactors,
		Presses:       player.Presses,
		Calculations:  player.Calculations,
		Operators:     make([]api.GameOperator, 0, len(Operators)),
		Upgrades:      make([]api.GameUpgrade, 0, len(Upgrades)),
		Achievements:  make([]api.GameAchievement, 0, len(achs)),
		Refactor: api.GameRefactor{
			Ready:          engine.refactorReady(player),
			Threshold:      engine.amount(refactorThreshold(player.Refactors)),
			NextMultiplier: engine.amount(engine.mul(player.Multiplier, refactorFactor)),
		},
		SettledAt: player.SettledAt,
	}
	for idx, op := range Operators {
		price := engine.price(player, op)
		st.Operators = append(st.Operators, api.GameOperator{
			Id:         api.GameOperatorId(op.ID),
			Owned:      player.Owned[op.ID],
			Price:      engine.amount(price),
			RateEach:   engine.amount(engine.rateEach(player, op)),
			Rate:       engine.amount(engine.operatorRate(player, op)),
			Discovered: engine.discovered(player, idx),
			DiscoverAt: engine.amount(engine.discoverAt(op)),
			Affordable: !engine.less(player.Balance, price),
		})
	}
	for _, upg := range Upgrades {
		st.Upgrades = append(st.Upgrades, api.GameUpgrade{
			Id:         api.GameUpgradeId(upg.ID),
			Price:      engine.amount(upg.Cost),
			State:      api.GameUpgradeState(upgradeState(player, upg)),
			Affordable: !engine.less(player.Balance, upg.Cost),
		})
	}
	for _, row := range achs {
		st.Achievements = append(st.Achievements, api.GameAchievement{
			Id: row.Achievement, Title: achievementTitle(row.Achievement), EarnedAt: row.EarnedAt.UTC(),
		})
	}
	if engine.err != nil {
		return api.GameState{}, fmt.Errorf("magnitude: %w", engine.err)
	}
	return st, nil
}
