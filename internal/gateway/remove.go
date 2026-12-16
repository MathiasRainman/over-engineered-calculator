package gateway

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/api/deadletterapi"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
)

// sessionStore ends every web session of a user.
type sessionStore interface {
	DeleteUserSessions(ctx context.Context, userID string) error
}

// ErrNoUser is returned by RemoveUserData for a caller without login.
var ErrNoUser = errors.New("no user is logged in")

// WithRemoval lets the gateway remove a user's data: their dead letters
// through dl and their web sessions in sessions.
func (gate *Gateway) WithRemoval(dl *deadletterapi.ClientWithResponses, sessions sessionStore) *Gateway {
	gate.dl, gate.sessions = dl, sessions
	return gate
}

// RemoveUserData removes everything the services hold about the caller:
// history, game and dead letters at once, each with the caller's token,
// then, when all of them succeeded, every web session of the caller. Each
// part is idempotent, so after an error a repeat finishes the job. The
// error is not logged here.
func (gate *Gateway) RemoveUserData(ctx context.Context) error {
	user, ok := auth.UserFrom(ctx)
	if !ok {
		return ErrNoUser
	}
	if gate.dl == nil || gate.sessions == nil {
		return errors.New("removal is not wired")
	}
	steps := []func(context.Context) error{gate.removeHistory, gate.removeGame, gate.removeDeadLetters}
	errs := make([]error, len(steps))
	var wait sync.WaitGroup
	for index, step := range steps {
		wait.Go(func() { errs[index] = step(ctx) })
	}
	wait.Wait()
	if err := errors.Join(errs...); err != nil {
		return err
	}
	if err := gate.sessions.DeleteUserSessions(ctx, user.ID); err != nil {
		return fmt.Errorf("sessions: %w", err)
	}
	return nil
}

func (gate *Gateway) removeHistory(ctx context.Context) error {
	resp, err := gate.hist.ClearCalculationsWithResponse(ctx)
	if err != nil {
		return fmt.Errorf("history: %w", err)
	}
	return removed("history", resp.StatusCode())
}

func (gate *Gateway) removeGame(ctx context.Context) error {
	resp, err := gate.game.RemoveGameWithResponse(ctx)
	if err != nil {
		return fmt.Errorf("game: %w", err)
	}
	return removed("game", resp.StatusCode())
}

func (gate *Gateway) removeDeadLetters(ctx context.Context) error {
	resp, err := gate.dl.RemoveMyDeadLettersWithResponse(ctx)
	if err != nil {
		return fmt.Errorf("deadletter: %w", err)
	}
	return removed("deadletter", resp.StatusCode())
}

// removed is nil when service answered 204.
func removed(service string, status int) error {
	if status != http.StatusNoContent {
		return fmt.Errorf("%s answered %d", service, status)
	}
	return nil
}

// RemoveMyData removes everything about the caller; see RemoveUserData.
func (gate *Gateway) RemoveMyData(ctx context.Context, _ api.RemoveMyDataRequestObject) (api.RemoveMyDataResponseObject, error) {
	err := gate.RemoveUserData(ctx)
	switch {
	case err == nil:
		return api.RemoveMyData204Response{}, nil
	case errors.Is(err, ErrNoUser):
		problem := api.NewProblem(ctx, http.StatusUnauthorized, "log in to remove your data")
		return api.RemoveMyData401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: api.UnauthorizedApplicationProblemPlusJSONResponse{
			Body: problem, Headers: api.UnauthorizedResponseHeaders{WWWAuthenticate: new("Bearer")},
		}}, nil
	}
	gate.logger.ErrorContext(ctx, "remove user data", logging.KeyError, err.Error())
	problem := api.NewProblem(ctx, http.StatusServiceUnavailable, "not everything could be removed; sending the request again is safe and finishes the job")
	return api.RemoveMyData503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: api.UnavailableApplicationProblemPlusJSONResponse(problem)}, nil
}
