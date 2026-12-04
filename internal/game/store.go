package game

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/MathiasRainman/over-engineered-calculator/internal/game/gamedb"
)

// change locks the player's row, creating it first, runs fn on the player
// and stores the result, all in one transaction. A username that is not ""
// replaces the stored one. fn gets a calc with the rules r; its error, or the
// calc's, rolls back. The player and their achievements are returned as
// stored.
func (s *Service) change(ctx context.Context, r rules, userID, username string, now time.Time,
	fn func(q *gamedb.Queries, c *calc, p *Player) error) (*Player, []gamedb.ListAchievementsRow, error) {
	var (
		p    *Player
		achs []gamedb.ListAchievementsRow
	)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		var err error
		if p, err = lockPlayer(ctx, q, userID, username, now); err != nil {
			return err
		}
		c := &calc{ar: s.ar, rules: r}
		if err := fn(q, c, p); err != nil {
			return err
		}
		if c.err != nil {
			return fmt.Errorf("magnitude: %w", c.err)
		}
		if err := savePlayer(ctx, q, p); err != nil {
			return err
		}
		if achs, err = q.ListAchievements(ctx, userID); err != nil {
			return fmt.Errorf("list achievements: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return p, achs, nil
}

func lockPlayer(ctx context.Context, q *gamedb.Queries, userID, username string, now time.Time) (*Player, error) {
	if err := q.EnsurePlayer(ctx, gamedb.EnsurePlayerParams{UserID: userID, Username: username, Now: now}); err != nil {
		return nil, fmt.Errorf("ensure player: %w", err)
	}
	r, err := q.LockPlayer(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("lock player: %w", err)
	}
	p := &Player{
		UserID:       r.UserID,
		Username:     r.Username,
		Balance:      Amount{r.BalanceMantissa, r.BalanceExponent},
		Produced:     Amount{r.ProducedMantissa, r.ProducedExponent},
		Total:        Amount{r.TotalMantissa, r.TotalExponent},
		Multiplier:   Amount{r.MultiplierMantissa, r.MultiplierExponent},
		Refactors:    r.Refactors,
		Presses:      r.Presses,
		Calculations: r.Calculations,
		Upgrades:     r.Upgrades,
		SettledAt:    r.SettledAt,
		PressAt:      r.PressAt,
		ActiveAt:     r.ActiveAt,
		BonusAt:      r.BonusAt,
	}
	if err := json.Unmarshal(r.Owned, &p.Owned); err != nil {
		return nil, fmt.Errorf("decode operators owned by %s: %w", userID, err)
	}
	return p, nil
}

func savePlayer(ctx context.Context, q *gamedb.Queries, p *Player) error {
	owned, err := json.Marshal(p.Owned)
	if err != nil {
		return fmt.Errorf("encode operators owned: %w", err)
	}
	if p.Owned == nil {
		owned = []byte("{}")
	}
	upgrades := p.Upgrades
	if upgrades == nil {
		upgrades = []string{}
	}
	if err := q.UpdatePlayer(ctx, gamedb.UpdatePlayerParams{
		UserID:             p.UserID,
		BalanceMantissa:    p.Balance.Mantissa,
		BalanceExponent:    p.Balance.Exponent,
		ProducedMantissa:   p.Produced.Mantissa,
		ProducedExponent:   p.Produced.Exponent,
		TotalMantissa:      p.Total.Mantissa,
		TotalExponent:      p.Total.Exponent,
		MultiplierMantissa: p.Multiplier.Mantissa,
		MultiplierExponent: p.Multiplier.Exponent,
		Refactors:          p.Refactors,
		Presses:            p.Presses,
		Calculations:       p.Calculations,
		Owned:              owned,
		Upgrades:           upgrades,
		SettledAt:          p.SettledAt,
		PressAt:            p.PressAt,
		ActiveAt:           p.ActiveAt,
		BonusAt:            p.BonusAt,
	}); err != nil {
		return fmt.Errorf("update player: %w", err)
	}
	return nil
}
