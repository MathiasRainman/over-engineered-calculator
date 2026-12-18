// Package game keeps the score of the idle game "Carry the One" for
// logged-in players (ADR 0008): their state, settled on every read and
// action, presses, purchases, refactors and the leaderboard. Only presses,
// purchases and refactors count as presence. Real
// calculations pay a bonus and earn achievements, from CalculationPerformed
// events. Every amount is a magnitude value. It owns the Postgres schema
// game.
package game

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/api/gameapi"
	"github.com/MathiasRainman/over-engineered-calculator/internal/game/gamedb"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/settings"
)

// Leaderboard sizes.
const (
	defaultLimit = 10
	maxLimit     = 100
)

// The bounds of a batch of presses.
const (
	minPresses = 1
	maxPresses = 1000
)

// Settings is the source of the current runtime settings, read once per
// request or event.
type Settings interface {
	Snapshot() *settings.Snapshot
}

// Service serves the game contract and consumes the calculation events.
type Service struct {
	pool       *pgxpool.Pool
	queries    *gamedb.Queries
	ar         Arithmetic
	settings   Settings
	logger     *slog.Logger
	now        func() time.Time
	subscribed atomic.Bool
}

var _ gameapi.StrictServerInterface = (*Service)(nil)

// New returns a Service on pool, whose migrations have been applied, with
// magnitude as ar, that takes its display places and timings from settings.
func New(pool *pgxpool.Pool, ar Arithmetic, settings Settings, logger *slog.Logger) *Service {
	return &Service{pool: pool, queries: gamedb.New(pool), ar: ar, settings: settings, logger: logger, now: time.Now}
}

// rules reads the current runtime settings; call it once per request or
// event, so all of it uses one snapshot.
func (svc *Service) rules() rules { return rulesFrom(svc.settings.Snapshot()) }

// SetClock replaces the clock, for tests.
func (svc *Service) SetClock(now func() time.Time) { svc.now = now }

// clock is now as Postgres stores it, in microseconds.
func (svc *Service) clock() time.Time { return svc.now().UTC().Truncate(time.Microsecond) }

// GetGame settles and returns the caller's game. A read is not presence:
// it does not restart the full-rate window.
func (svc *Service) GetGame(ctx context.Context, _ gameapi.GetGameRequestObject) (gameapi.GetGameResponseObject, error) {
	user, ok := auth.UserFrom(ctx)
	if !ok {
		return gameapi.GetGame401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauthorized(ctx)}, nil
	}
	now := svc.clock()
	st, err := svc.play(ctx, user, now, func(engine *calc, player *Player) error {
		engine.settle(player, now)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return gameapi.GetGame200JSONResponse(st), nil
}

// RemoveGame deletes the caller's player and achievements and moves their
// watermark, so a late event for an earlier calculation pays nothing.
func (svc *Service) RemoveGame(ctx context.Context, _ gameapi.RemoveGameRequestObject) (gameapi.RemoveGameResponseObject, error) {
	user, ok := auth.UserFrom(ctx)
	if !ok {
		return gameapi.RemoveGame401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauthorized(ctx)}, nil
	}
	if err := svc.remove(ctx, user.ID); err != nil {
		return nil, fmt.Errorf("remove game: %w", err)
	}
	return gameapi.RemoveGame204Response{}, nil
}

// PressEquals records a batch of presses.
func (svc *Service) PressEquals(ctx context.Context, req gameapi.PressEqualsRequestObject) (gameapi.PressEqualsResponseObject, error) {
	user, ok := auth.UserFrom(ctx)
	if !ok {
		return gameapi.PressEquals401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauthorized(ctx)}, nil
	}
	if count := req.Body.Count; count < minPresses || count > maxPresses {
		return gameapi.PressEquals400ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse: invalid(ctx, "count",
			fmt.Sprintf("must be between %d and %d", minPresses, maxPresses))}, nil
	}
	now := svc.clock()
	var accepted int32
	st, err := svc.play(ctx, user, now, func(engine *calc, player *Player) error {
		engine.act(player, now)
		accepted = engine.press(player, req.Body.Count, now)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return gameapi.PressEquals200JSONResponse{Accepted: accepted, Game: st}, nil
}

// BuyItem settles, checks the price and buys, in one transaction.
func (svc *Service) BuyItem(ctx context.Context, req gameapi.BuyItemRequestObject) (gameapi.BuyItemResponseObject, error) {
	user, ok := auth.UserFrom(ctx)
	if !ok {
		return gameapi.BuyItem401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauthorized(ctx)}, nil
	}
	var buy func(engine *calc, player *Player) error
	switch kind, id := req.Body.Kind, req.Body.Id; kind {
	case api.Operator:
		if _, _, ok := operator(id); !ok {
			return gameapi.BuyItem400ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse: invalid(ctx, "id", "is not an operator of the game")}, nil
		}
		buy = func(engine *calc, player *Player) error { return engine.buyOperator(player, id) }
	case api.Upgrade:
		if _, ok := upgrade(id); !ok {
			return gameapi.BuyItem400ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse: invalid(ctx, "id", "is not an upgrade of the game")}, nil
		}
		buy = func(engine *calc, player *Player) error { return engine.buyUpgrade(player, id) }
	default:
		return gameapi.BuyItem400ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse: invalid(ctx, "kind", "must be operator or upgrade")}, nil
	}
	now := svc.clock()
	st, err := svc.play(ctx, user, now, func(engine *calc, player *Player) error {
		engine.act(player, now)
		return buy(engine, player)
	})
	if errors.Is(err, ErrNotPossible) {
		return gameapi.BuyItem409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: conflict(ctx, err)}, nil
	}
	if err != nil {
		return nil, err
	}
	return gameapi.BuyItem200JSONResponse(st), nil
}

// RefactorGame resets the run for a doubled multiplier, in one transaction.
func (svc *Service) RefactorGame(ctx context.Context, _ gameapi.RefactorGameRequestObject) (gameapi.RefactorGameResponseObject, error) {
	user, ok := auth.UserFrom(ctx)
	if !ok {
		return gameapi.RefactorGame401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauthorized(ctx)}, nil
	}
	now := svc.clock()
	st, err := svc.play(ctx, user, now, func(engine *calc, player *Player) error {
		engine.act(player, now)
		return engine.refactor(player)
	})
	if errors.Is(err, ErrNotPossible) {
		return gameapi.RefactorGame409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: conflict(ctx, err)}, nil
	}
	if err != nil {
		return nil, err
	}
	return gameapi.RefactorGame200JSONResponse(st), nil
}

// GetLeaderboard ranks the players with a username by digits produced over
// all runs.
func (svc *Service) GetLeaderboard(ctx context.Context, req gameapi.GetLeaderboardRequestObject) (gameapi.GetLeaderboardResponseObject, error) {
	if _, ok := auth.UserFrom(ctx); !ok {
		return gameapi.GetLeaderboard401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauthorized(ctx)}, nil
	}
	limit := int32(defaultLimit)
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	if limit < 1 || limit > maxLimit {
		return gameapi.GetLeaderboard400ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse: invalid(ctx, "limit",
			fmt.Sprintf("must be between 1 and %d", maxLimit))}, nil
	}
	rows, err := svc.queries.Leaderboard(ctx, limit)
	if err != nil {
		return nil, fmt.Errorf("read leaderboard: %w", err)
	}
	engine := &calc{ar: svc.ar, rules: svc.rules()}
	board := gameapi.GetLeaderboard200JSONResponse{Entries: []api.LeaderboardEntry{}}
	for idx, row := range rows {
		board.Entries = append(board.Entries, api.LeaderboardEntry{
			Rank:          int32(idx + 1),
			Username:      row.Username,
			TotalProduced: engine.amount(Amount{row.TotalMantissa, row.TotalExponent}),
		})
	}
	if engine.err != nil {
		return nil, fmt.Errorf("magnitude: %w", engine.err)
	}
	return board, nil
}

// GetHealthz answers as long as the process serves HTTP.
func (svc *Service) GetHealthz(context.Context, gameapi.GetHealthzRequestObject) (gameapi.GetHealthzResponseObject, error) {
	return gameapi.GetHealthz200JSONResponse{Status: "ok"}, nil
}

// GetReadyz answers 200 while the consumer runs and Postgres answers.
func (svc *Service) GetReadyz(ctx context.Context, _ gameapi.GetReadyzRequestObject) (gameapi.GetReadyzResponseObject, error) {
	if !svc.subscribed.Load() {
		return gameapi.GetReadyz503ApplicationProblemPlusJSONResponse(
			api.NewProblem(ctx, http.StatusServiceUnavailable, "the consumer is not running")), nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := svc.pool.Ping(ctx); err != nil {
		// A warning, not an error: it is expected while the database starts.
		svc.logger.WarnContext(ctx, "not ready: database does not answer", logging.KeyError, err.Error())
		return gameapi.GetReadyz503ApplicationProblemPlusJSONResponse(
			api.NewProblem(ctx, http.StatusServiceUnavailable, "the database does not answer")), nil
	}
	return gameapi.GetReadyz200JSONResponse{Status: "ok"}, nil
}

// play changes the caller's game and returns its state. The token's
// preferred_username is kept for the leaderboard.
func (svc *Service) play(ctx context.Context, user auth.User, now time.Time, fn func(engine *calc, player *Player) error) (api.GameState, error) {
	rule := svc.rules()
	player, achs, err := svc.change(ctx, rule, user.ID, user.Name, now, func(_ *gamedb.Queries, engine *calc, player *Player) error {
		return fn(engine, player)
	})
	if err != nil {
		return api.GameState{}, err
	}
	return svc.state(rule, player, achs)
}

func unauthorized(ctx context.Context) gameapi.UnauthorizedApplicationProblemPlusJSONResponse {
	return gameapi.UnauthorizedApplicationProblemPlusJSONResponse{
		Body:    api.NewProblem(ctx, http.StatusUnauthorized, "log in to keep a game"),
		Headers: gameapi.UnauthorizedResponseHeaders{WWWAuthenticate: new("Bearer")},
	}
}

func invalid(ctx context.Context, field, detail string) gameapi.ValidationErrorApplicationProblemPlusJSONResponse {
	return gameapi.ValidationErrorApplicationProblemPlusJSONResponse(
		api.NewValidationProblem(ctx, api.FieldError{Field: field, Detail: detail}))
}

func conflict(ctx context.Context, err error) gameapi.ConflictApplicationProblemPlusJSONResponse {
	return gameapi.ConflictApplicationProblemPlusJSONResponse(api.NewProblem(ctx, http.StatusConflict, err.Error()))
}
