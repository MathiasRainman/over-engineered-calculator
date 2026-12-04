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
	q          *gamedb.Queries
	ar         Arithmetic
	settings   Settings
	logger     *slog.Logger
	now        func() time.Time
	subscribed atomic.Bool
}

var _ gameapi.StrictServerInterface = (*Service)(nil)

// New returns a Service on pool, whose migrations have been applied, with
// magnitude as ar, that takes its display places and timings from s.
func New(pool *pgxpool.Pool, ar Arithmetic, s Settings, logger *slog.Logger) *Service {
	return &Service{pool: pool, q: gamedb.New(pool), ar: ar, settings: s, logger: logger, now: time.Now}
}

// rules reads the current runtime settings; call it once per request or
// event, so all of it uses one snapshot.
func (s *Service) rules() rules { return rulesFrom(s.settings.Snapshot()) }

// SetClock replaces the clock, for tests.
func (s *Service) SetClock(now func() time.Time) { s.now = now }

// clock is now as Postgres stores it, in microseconds.
func (s *Service) clock() time.Time { return s.now().UTC().Truncate(time.Microsecond) }

// GetGame settles and returns the caller's game. A read is not presence:
// it does not restart the full-rate window.
func (s *Service) GetGame(ctx context.Context, _ gameapi.GetGameRequestObject) (gameapi.GetGameResponseObject, error) {
	user, ok := auth.UserFrom(ctx)
	if !ok {
		return gameapi.GetGame401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauthorized(ctx)}, nil
	}
	now := s.clock()
	st, err := s.play(ctx, user, now, func(c *calc, p *Player) error {
		c.settle(p, now)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return gameapi.GetGame200JSONResponse(st), nil
}

// PressEquals records a batch of presses.
func (s *Service) PressEquals(ctx context.Context, req gameapi.PressEqualsRequestObject) (gameapi.PressEqualsResponseObject, error) {
	user, ok := auth.UserFrom(ctx)
	if !ok {
		return gameapi.PressEquals401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauthorized(ctx)}, nil
	}
	if n := req.Body.Count; n < minPresses || n > maxPresses {
		return gameapi.PressEquals400ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse: invalid(ctx, "count",
			fmt.Sprintf("must be between %d and %d", minPresses, maxPresses))}, nil
	}
	now := s.clock()
	var accepted int32
	st, err := s.play(ctx, user, now, func(c *calc, p *Player) error {
		c.act(p, now)
		accepted = c.press(p, req.Body.Count, now)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return gameapi.PressEquals200JSONResponse{Accepted: accepted, Game: st}, nil
}

// BuyItem settles, checks the price and buys, in one transaction.
func (s *Service) BuyItem(ctx context.Context, req gameapi.BuyItemRequestObject) (gameapi.BuyItemResponseObject, error) {
	user, ok := auth.UserFrom(ctx)
	if !ok {
		return gameapi.BuyItem401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauthorized(ctx)}, nil
	}
	var buy func(c *calc, p *Player) error
	switch kind, id := req.Body.Kind, req.Body.Id; kind {
	case api.Operator:
		if _, _, ok := operator(id); !ok {
			return gameapi.BuyItem400ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse: invalid(ctx, "id", "is not an operator of the game")}, nil
		}
		buy = func(c *calc, p *Player) error { return c.buyOperator(p, id) }
	case api.Upgrade:
		if _, ok := upgrade(id); !ok {
			return gameapi.BuyItem400ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse: invalid(ctx, "id", "is not an upgrade of the game")}, nil
		}
		buy = func(c *calc, p *Player) error { return c.buyUpgrade(p, id) }
	default:
		return gameapi.BuyItem400ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse: invalid(ctx, "kind", "must be operator or upgrade")}, nil
	}
	now := s.clock()
	st, err := s.play(ctx, user, now, func(c *calc, p *Player) error {
		c.act(p, now)
		return buy(c, p)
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
func (s *Service) RefactorGame(ctx context.Context, _ gameapi.RefactorGameRequestObject) (gameapi.RefactorGameResponseObject, error) {
	user, ok := auth.UserFrom(ctx)
	if !ok {
		return gameapi.RefactorGame401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauthorized(ctx)}, nil
	}
	now := s.clock()
	st, err := s.play(ctx, user, now, func(c *calc, p *Player) error {
		c.act(p, now)
		return c.refactor(p)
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
func (s *Service) GetLeaderboard(ctx context.Context, req gameapi.GetLeaderboardRequestObject) (gameapi.GetLeaderboardResponseObject, error) {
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
	rows, err := s.q.Leaderboard(ctx, limit)
	if err != nil {
		return nil, fmt.Errorf("read leaderboard: %w", err)
	}
	c := &calc{ar: s.ar, rules: s.rules()}
	board := gameapi.GetLeaderboard200JSONResponse{Entries: []api.LeaderboardEntry{}}
	for i, r := range rows {
		board.Entries = append(board.Entries, api.LeaderboardEntry{
			Rank:          int32(i + 1),
			Username:      r.Username,
			TotalProduced: c.amount(Amount{r.TotalMantissa, r.TotalExponent}),
		})
	}
	if c.err != nil {
		return nil, fmt.Errorf("magnitude: %w", c.err)
	}
	return board, nil
}

// GetHealthz answers as long as the process serves HTTP.
func (s *Service) GetHealthz(context.Context, gameapi.GetHealthzRequestObject) (gameapi.GetHealthzResponseObject, error) {
	return gameapi.GetHealthz200JSONResponse{Status: "ok"}, nil
}

// GetReadyz answers 200 while the consumer runs and Postgres answers.
func (s *Service) GetReadyz(ctx context.Context, _ gameapi.GetReadyzRequestObject) (gameapi.GetReadyzResponseObject, error) {
	if !s.subscribed.Load() {
		return gameapi.GetReadyz503ApplicationProblemPlusJSONResponse(
			api.NewProblem(ctx, http.StatusServiceUnavailable, "the consumer is not running")), nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := s.pool.Ping(ctx); err != nil {
		// A warning, not an error: it is expected while the database starts.
		s.logger.WarnContext(ctx, "not ready: database does not answer", logging.KeyError, err.Error())
		return gameapi.GetReadyz503ApplicationProblemPlusJSONResponse(
			api.NewProblem(ctx, http.StatusServiceUnavailable, "the database does not answer")), nil
	}
	return gameapi.GetReadyz200JSONResponse{Status: "ok"}, nil
}

// play changes the caller's game and returns its state. The token's
// preferred_username is kept for the leaderboard.
func (s *Service) play(ctx context.Context, user auth.User, now time.Time, fn func(c *calc, p *Player) error) (api.GameState, error) {
	r := s.rules()
	p, achs, err := s.change(ctx, r, user.ID, user.Name, now, func(_ *gamedb.Queries, c *calc, p *Player) error {
		return fn(c, p)
	})
	if err != nil {
		return api.GameState{}, err
	}
	return s.state(r, p, achs)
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
