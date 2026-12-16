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
// replaces the stored one. fn gets a calc with the rules rule; its error, or the
// calc's, rolls back. The player and their achievements are returned as
// stored.
func (svc *Service) change(ctx context.Context, rule rules, userID, username string, now time.Time,
	fn func(queries *gamedb.Queries, engine *calc, player *Player) error) (*Player, []gamedb.ListAchievementsRow, error) {
	var (
		player *Player
		achs   []gamedb.ListAchievementsRow
	)
	err := pgx.BeginFunc(ctx, svc.pool, func(tx pgx.Tx) error {
		var err error
		player, achs, err = svc.changeIn(ctx, svc.queries.WithTx(tx), rule, userID, username, now, fn)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	return player, achs, nil
}

// changeIn is change inside a transaction the caller holds.
func (svc *Service) changeIn(ctx context.Context, queries *gamedb.Queries, rule rules, userID, username string, now time.Time,
	fn func(queries *gamedb.Queries, engine *calc, player *Player) error) (*Player, []gamedb.ListAchievementsRow, error) {
	player, err := lockPlayer(ctx, queries, userID, username, now)
	if err != nil {
		return nil, nil, err
	}
	engine := &calc{ar: svc.ar, rules: rule}
	if err := fn(queries, engine, player); err != nil {
		return nil, nil, err
	}
	if engine.err != nil {
		return nil, nil, fmt.Errorf("magnitude: %w", engine.err)
	}
	if err := savePlayer(ctx, queries, player); err != nil {
		return nil, nil, err
	}
	achs, err := queries.ListAchievements(ctx, userID)
	if err != nil {
		return nil, nil, fmt.Errorf("list achievements: %w", err)
	}
	return player, achs, nil
}

// remove deletes the user's player and achievements and moves their
// watermark to now, in one transaction.
func (svc *Service) remove(ctx context.Context, userID string) error {
	return pgx.BeginFunc(ctx, svc.pool, func(tx pgx.Tx) error {
		queries := svc.queries.WithTx(tx)
		if err := queries.MarkRemoved(ctx, userID); err != nil {
			return fmt.Errorf("mark removed: %w", err)
		}
		if err := queries.DeletePlayer(ctx, userID); err != nil {
			return fmt.Errorf("delete player: %w", err)
		}
		return nil
	})
}

func lockPlayer(ctx context.Context, queries *gamedb.Queries, userID, username string, now time.Time) (*Player, error) {
	if err := queries.EnsurePlayer(ctx, gamedb.EnsurePlayerParams{UserID: userID, Username: username, Now: now}); err != nil {
		return nil, fmt.Errorf("ensure player: %w", err)
	}
	row, err := queries.LockPlayer(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("lock player: %w", err)
	}
	player := &Player{
		UserID:       row.UserID,
		Username:     row.Username,
		Balance:      Amount{row.BalanceMantissa, row.BalanceExponent},
		Produced:     Amount{row.ProducedMantissa, row.ProducedExponent},
		Total:        Amount{row.TotalMantissa, row.TotalExponent},
		Multiplier:   Amount{row.MultiplierMantissa, row.MultiplierExponent},
		Refactors:    row.Refactors,
		Presses:      row.Presses,
		Calculations: row.Calculations,
		Upgrades:     row.Upgrades,
		SettledAt:    row.SettledAt,
		PressAt:      row.PressAt,
		ActiveAt:     row.ActiveAt,
		BonusAt:      row.BonusAt,
	}
	if err := json.Unmarshal(row.Owned, &player.Owned); err != nil {
		return nil, fmt.Errorf("decode operators owned by %s: %w", userID, err)
	}
	return player, nil
}

func savePlayer(ctx context.Context, queries *gamedb.Queries, player *Player) error {
	owned, err := json.Marshal(player.Owned)
	if err != nil {
		return fmt.Errorf("encode operators owned: %w", err)
	}
	if player.Owned == nil {
		owned = []byte("{}")
	}
	upgrades := player.Upgrades
	if upgrades == nil {
		upgrades = []string{}
	}
	if err := queries.UpdatePlayer(ctx, gamedb.UpdatePlayerParams{
		UserID:             player.UserID,
		BalanceMantissa:    player.Balance.Mantissa,
		BalanceExponent:    player.Balance.Exponent,
		ProducedMantissa:   player.Produced.Mantissa,
		ProducedExponent:   player.Produced.Exponent,
		TotalMantissa:      player.Total.Mantissa,
		TotalExponent:      player.Total.Exponent,
		MultiplierMantissa: player.Multiplier.Mantissa,
		MultiplierExponent: player.Multiplier.Exponent,
		Refactors:          player.Refactors,
		Presses:            player.Presses,
		Calculations:       player.Calculations,
		Owned:              owned,
		Upgrades:           upgrades,
		SettledAt:          player.SettledAt,
		PressAt:            player.PressAt,
		ActiveAt:           player.ActiveAt,
		BonusAt:            player.BonusAt,
	}); err != nil {
		return fmt.Errorf("update player: %w", err)
	}
	return nil
}
