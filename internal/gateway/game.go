package gateway

import (
	"context"
	"fmt"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/api/gameapi"
)

// The game's operations forward to the game service (ADR 0008).

// GetGame forwards to game.
func (gate *Gateway) GetGame(ctx context.Context, _ api.GetGameRequestObject) (api.GetGameResponseObject, error) {
	resp, err := gate.game.GetGameWithResponse(ctx)
	if err != nil {
		problem, err := gate.unavailable(ctx, "game", err)
		return api.GetGame503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: problem}, err
	}
	switch {
	case resp.JSON200 != nil:
		return api.GetGame200JSONResponse(*resp.JSON200), nil
	case resp.ApplicationproblemJSON401 != nil:
		return api.GetGame401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauthorized(resp.HTTPResponse, *resp.ApplicationproblemJSON401)}, nil
	case resp.ApplicationproblemJSON503 != nil:
		return api.GetGame503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: api.UnavailableApplicationProblemPlusJSONResponse(*resp.ApplicationproblemJSON503)}, nil
	case resp.ApplicationproblemJSON500 != nil:
		return api.GetGame500ApplicationProblemPlusJSONResponse{InternalErrorApplicationProblemPlusJSONResponse: api.InternalErrorApplicationProblemPlusJSONResponse(*resp.ApplicationproblemJSON500)}, nil
	}
	return nil, fmt.Errorf("game answered %s", resp.Status())
}

// PressEquals forwards to game.
func (gate *Gateway) PressEquals(ctx context.Context, req api.PressEqualsRequestObject) (api.PressEqualsResponseObject, error) {
	resp, err := gate.game.PressEqualsWithResponse(ctx, *req.Body)
	if err != nil {
		problem, err := gate.unavailable(ctx, "game", err)
		return api.PressEquals503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: problem}, err
	}
	switch {
	case resp.JSON200 != nil:
		return api.PressEquals200JSONResponse(*resp.JSON200), nil
	case resp.ApplicationproblemJSON401 != nil:
		return api.PressEquals401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauthorized(resp.HTTPResponse, *resp.ApplicationproblemJSON401)}, nil
	case resp.ApplicationproblemJSON400 != nil:
		return api.PressEquals400ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse: api.ValidationErrorApplicationProblemPlusJSONResponse(*resp.ApplicationproblemJSON400)}, nil
	case resp.ApplicationproblemJSON415 != nil:
		return api.PressEquals415ApplicationProblemPlusJSONResponse{UnsupportedMediaTypeApplicationProblemPlusJSONResponse: api.UnsupportedMediaTypeApplicationProblemPlusJSONResponse(*resp.ApplicationproblemJSON415)}, nil
	case resp.ApplicationproblemJSON503 != nil:
		return api.PressEquals503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: api.UnavailableApplicationProblemPlusJSONResponse(*resp.ApplicationproblemJSON503)}, nil
	case resp.ApplicationproblemJSON500 != nil:
		return api.PressEquals500ApplicationProblemPlusJSONResponse{InternalErrorApplicationProblemPlusJSONResponse: api.InternalErrorApplicationProblemPlusJSONResponse(*resp.ApplicationproblemJSON500)}, nil
	}
	return nil, fmt.Errorf("game answered %s", resp.Status())
}

// BuyItem forwards to game.
func (gate *Gateway) BuyItem(ctx context.Context, req api.BuyItemRequestObject) (api.BuyItemResponseObject, error) {
	resp, err := gate.game.BuyItemWithResponse(ctx, *req.Body)
	if err != nil {
		problem, err := gate.unavailable(ctx, "game", err)
		return api.BuyItem503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: problem}, err
	}
	switch {
	case resp.JSON200 != nil:
		return api.BuyItem200JSONResponse(*resp.JSON200), nil
	case resp.ApplicationproblemJSON401 != nil:
		return api.BuyItem401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauthorized(resp.HTTPResponse, *resp.ApplicationproblemJSON401)}, nil
	case resp.ApplicationproblemJSON400 != nil:
		return api.BuyItem400ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse: api.ValidationErrorApplicationProblemPlusJSONResponse(*resp.ApplicationproblemJSON400)}, nil
	case resp.ApplicationproblemJSON409 != nil:
		return api.BuyItem409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: api.ConflictApplicationProblemPlusJSONResponse(*resp.ApplicationproblemJSON409)}, nil
	case resp.ApplicationproblemJSON415 != nil:
		return api.BuyItem415ApplicationProblemPlusJSONResponse{UnsupportedMediaTypeApplicationProblemPlusJSONResponse: api.UnsupportedMediaTypeApplicationProblemPlusJSONResponse(*resp.ApplicationproblemJSON415)}, nil
	case resp.ApplicationproblemJSON503 != nil:
		return api.BuyItem503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: api.UnavailableApplicationProblemPlusJSONResponse(*resp.ApplicationproblemJSON503)}, nil
	case resp.ApplicationproblemJSON500 != nil:
		return api.BuyItem500ApplicationProblemPlusJSONResponse{InternalErrorApplicationProblemPlusJSONResponse: api.InternalErrorApplicationProblemPlusJSONResponse(*resp.ApplicationproblemJSON500)}, nil
	}
	return nil, fmt.Errorf("game answered %s", resp.Status())
}

// RefactorGame forwards to game.
func (gate *Gateway) RefactorGame(ctx context.Context, _ api.RefactorGameRequestObject) (api.RefactorGameResponseObject, error) {
	resp, err := gate.game.RefactorGameWithResponse(ctx)
	if err != nil {
		problem, err := gate.unavailable(ctx, "game", err)
		return api.RefactorGame503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: problem}, err
	}
	switch {
	case resp.JSON200 != nil:
		return api.RefactorGame200JSONResponse(*resp.JSON200), nil
	case resp.ApplicationproblemJSON401 != nil:
		return api.RefactorGame401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauthorized(resp.HTTPResponse, *resp.ApplicationproblemJSON401)}, nil
	case resp.ApplicationproblemJSON409 != nil:
		return api.RefactorGame409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: api.ConflictApplicationProblemPlusJSONResponse(*resp.ApplicationproblemJSON409)}, nil
	case resp.ApplicationproblemJSON503 != nil:
		return api.RefactorGame503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: api.UnavailableApplicationProblemPlusJSONResponse(*resp.ApplicationproblemJSON503)}, nil
	case resp.ApplicationproblemJSON500 != nil:
		return api.RefactorGame500ApplicationProblemPlusJSONResponse{InternalErrorApplicationProblemPlusJSONResponse: api.InternalErrorApplicationProblemPlusJSONResponse(*resp.ApplicationproblemJSON500)}, nil
	}
	return nil, fmt.Errorf("game answered %s", resp.Status())
}

// GetLeaderboard forwards to game.
func (gate *Gateway) GetLeaderboard(ctx context.Context, req api.GetLeaderboardRequestObject) (api.GetLeaderboardResponseObject, error) {
	resp, err := gate.game.GetLeaderboardWithResponse(ctx, &gameapi.GetLeaderboardParams{Limit: req.Params.Limit})
	if err != nil {
		problem, err := gate.unavailable(ctx, "game", err)
		return api.GetLeaderboard503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: problem}, err
	}
	switch {
	case resp.JSON200 != nil:
		return api.GetLeaderboard200JSONResponse(*resp.JSON200), nil
	case resp.ApplicationproblemJSON401 != nil:
		return api.GetLeaderboard401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauthorized(resp.HTTPResponse, *resp.ApplicationproblemJSON401)}, nil
	case resp.ApplicationproblemJSON400 != nil:
		return api.GetLeaderboard400ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse: api.ValidationErrorApplicationProblemPlusJSONResponse(*resp.ApplicationproblemJSON400)}, nil
	case resp.ApplicationproblemJSON503 != nil:
		return api.GetLeaderboard503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: api.UnavailableApplicationProblemPlusJSONResponse(*resp.ApplicationproblemJSON503)}, nil
	case resp.ApplicationproblemJSON500 != nil:
		return api.GetLeaderboard500ApplicationProblemPlusJSONResponse{InternalErrorApplicationProblemPlusJSONResponse: api.InternalErrorApplicationProblemPlusJSONResponse(*resp.ApplicationproblemJSON500)}, nil
	}
	return nil, fmt.Errorf("game answered %s", resp.Status())
}
