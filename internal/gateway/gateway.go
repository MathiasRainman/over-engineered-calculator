// Package gateway serves the public API by calling the calculate, history and game services.
package gateway

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/api/calculateapi"
	"github.com/MathiasRainman/over-engineered-calculator/api/gameapi"
	"github.com/MathiasRainman/over-engineered-calculator/api/historyapi"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
)

// Gateway implements the public contract with the services' clients.
type Gateway struct {
	calc   *calculateapi.ClientWithResponses
	hist   *historyapi.ClientWithResponses
	game   *gameapi.ClientWithResponses
	db     pinger
	logger *slog.Logger
}

// pinger is the gateway's own database, which holds the web sessions.
type pinger interface{ Ping(context.Context) error }

var _ api.StrictServerInterface = (*Gateway)(nil)

// New returns a Gateway that calls calc, hist and game and keeps its sessions in db.
func New(calc *calculateapi.ClientWithResponses, hist *historyapi.ClientWithResponses, game *gameapi.ClientWithResponses, db pinger, logger *slog.Logger) *Gateway {
	return &Gateway{calc: calc, hist: hist, game: game, db: db, logger: logger}
}

// CreateCalculation forwards to calculate and, for a logged-in caller, adds the Location of the new calculation.
func (g *Gateway) CreateCalculation(ctx context.Context, req api.CreateCalculationRequestObject) (api.CreateCalculationResponseObject, error) {
	resp, err := g.calc.CreateCalculationWithResponse(ctx, *req.Body)
	if err != nil {
		p, err := g.unavailable(ctx, "calculate", err)
		return api.CreateCalculation503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: p}, err
	}
	switch {
	case resp.JSON201 != nil:
		out := api.CreateCalculation201JSONResponse{Body: *resp.JSON201}
		if _, ok := auth.UserFrom(ctx); ok {
			out.Headers.Location = new("/v1/calculations/" + resp.JSON201.Id)
		}
		return out, nil
	case resp.ApplicationproblemJSON401 != nil:
		return api.CreateCalculation401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauthorized(resp.HTTPResponse, api.Problem(*resp.ApplicationproblemJSON401))}, nil
	case resp.ApplicationproblemJSON400 != nil:
		return api.CreateCalculation400ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse: api.ValidationErrorApplicationProblemPlusJSONResponse(*resp.ApplicationproblemJSON400)}, nil
	case resp.ApplicationproblemJSON413 != nil:
		return api.CreateCalculation413ApplicationProblemPlusJSONResponse{TooLargeApplicationProblemPlusJSONResponse: api.TooLargeApplicationProblemPlusJSONResponse(*resp.ApplicationproblemJSON413)}, nil
	case resp.ApplicationproblemJSON415 != nil:
		return api.CreateCalculation415ApplicationProblemPlusJSONResponse{UnsupportedMediaTypeApplicationProblemPlusJSONResponse: api.UnsupportedMediaTypeApplicationProblemPlusJSONResponse(*resp.ApplicationproblemJSON415)}, nil
	case resp.ApplicationproblemJSON422 != nil:
		return api.CreateCalculation422ApplicationProblemPlusJSONResponse(*resp.ApplicationproblemJSON422), nil
	case resp.ApplicationproblemJSON503 != nil:
		return api.CreateCalculation503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: api.UnavailableApplicationProblemPlusJSONResponse(*resp.ApplicationproblemJSON503)}, nil
	}
	return nil, fmt.Errorf("calculate answered %s", resp.Status())
}

// ListCalculations forwards to history.
func (g *Gateway) ListCalculations(ctx context.Context, req api.ListCalculationsRequestObject) (api.ListCalculationsResponseObject, error) {
	resp, err := g.hist.ListCalculationsWithResponse(ctx, &historyapi.ListCalculationsParams{Limit: req.Params.Limit, Cursor: req.Params.Cursor})
	if err != nil {
		p, err := g.unavailable(ctx, "history", err)
		return api.ListCalculations503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: p}, err
	}
	switch {
	case resp.JSON200 != nil:
		return api.ListCalculations200JSONResponse(*resp.JSON200), nil
	case resp.ApplicationproblemJSON401 != nil:
		return api.ListCalculations401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauthorized(resp.HTTPResponse, api.Problem(*resp.ApplicationproblemJSON401))}, nil
	case resp.ApplicationproblemJSON400 != nil:
		return api.ListCalculations400ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse: api.ValidationErrorApplicationProblemPlusJSONResponse(*resp.ApplicationproblemJSON400)}, nil
	case resp.ApplicationproblemJSON503 != nil:
		return api.ListCalculations503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: api.UnavailableApplicationProblemPlusJSONResponse(*resp.ApplicationproblemJSON503)}, nil
	}
	return nil, fmt.Errorf("history answered %s", resp.Status())
}

// GetCalculation forwards to history; its 404 says a new calculation may not be recorded yet.
func (g *Gateway) GetCalculation(ctx context.Context, req api.GetCalculationRequestObject) (api.GetCalculationResponseObject, error) {
	resp, err := g.hist.GetCalculationWithResponse(ctx, req.Id)
	if err != nil {
		p, err := g.unavailable(ctx, "history", err)
		return api.GetCalculation503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: p}, err
	}
	switch {
	case resp.JSON200 != nil:
		return api.GetCalculation200JSONResponse(*resp.JSON200), nil
	case resp.ApplicationproblemJSON401 != nil:
		return api.GetCalculation401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauthorized(resp.HTTPResponse, api.Problem(*resp.ApplicationproblemJSON401))}, nil
	case resp.ApplicationproblemJSON404 != nil:
		p := *resp.ApplicationproblemJSON404
		p.Detail = "no calculation with this id; a new calculation may not be recorded yet"
		return api.GetCalculation404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: api.NotFoundApplicationProblemPlusJSONResponse(p)}, nil
	case resp.ApplicationproblemJSON503 != nil:
		return api.GetCalculation503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: api.UnavailableApplicationProblemPlusJSONResponse(*resp.ApplicationproblemJSON503)}, nil
	}
	return nil, fmt.Errorf("history answered %s", resp.Status())
}

// ClearCalculations forwards to history.
func (g *Gateway) ClearCalculations(ctx context.Context, _ api.ClearCalculationsRequestObject) (api.ClearCalculationsResponseObject, error) {
	resp, err := g.hist.ClearCalculationsWithResponse(ctx)
	if err != nil {
		p, err := g.unavailable(ctx, "history", err)
		return api.ClearCalculations503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: p}, err
	}
	switch {
	case resp.StatusCode() == http.StatusNoContent:
		return api.ClearCalculations204Response{}, nil
	case resp.ApplicationproblemJSON401 != nil:
		return api.ClearCalculations401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauthorized(resp.HTTPResponse, api.Problem(*resp.ApplicationproblemJSON401))}, nil
	case resp.ApplicationproblemJSON503 != nil:
		return api.ClearCalculations503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: api.UnavailableApplicationProblemPlusJSONResponse(*resp.ApplicationproblemJSON503)}, nil
	}
	return nil, fmt.Errorf("history answered %s", resp.Status())
}

// GetHealthz answers as long as the process serves HTTP.
func (g *Gateway) GetHealthz(context.Context, api.GetHealthzRequestObject) (api.GetHealthzResponseObject, error) {
	return api.GetHealthz200JSONResponse{Status: "ok"}, nil
}

// GetReadyz answers 200 when calculate, history, game and the gateway's database are ready, otherwise 503.
func (g *Gateway) GetReadyz(ctx context.Context, _ api.GetReadyzRequestObject) (api.GetReadyzResponseObject, error) {
	c, err := g.calc.GetReadyzWithResponse(ctx)
	if err == nil && c.StatusCode() != http.StatusOK {
		err = errors.New(c.Status())
	}
	if err != nil {
		return g.notReady(ctx, "calculate", err), nil
	}
	h, err := g.hist.GetReadyzWithResponse(ctx)
	if err == nil && h.StatusCode() != http.StatusOK {
		err = errors.New(h.Status())
	}
	if err != nil {
		return g.notReady(ctx, "history", err), nil
	}
	gm, err := g.game.GetReadyzWithResponse(ctx)
	if err == nil && gm.StatusCode() != http.StatusOK {
		err = errors.New(gm.Status())
	}
	if err != nil {
		return g.notReady(ctx, "game", err), nil
	}
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := g.db.Ping(pctx); err != nil {
		return g.notReady(ctx, "the database", err), nil
	}
	return api.GetReadyz200JSONResponse{Status: "ok"}, nil
}

// unauthorized passes a service's 401 on with its WWW-Authenticate challenge.
func unauthorized(resp *http.Response, p api.Problem) api.UnauthorizedApplicationProblemPlusJSONResponse {
	return api.UnauthorizedApplicationProblemPlusJSONResponse{Body: p, Headers: api.UnauthorizedResponseHeaders{WWWAuthenticate: new(resp.Header.Get("WWW-Authenticate"))}}
}

// notReady is logged as a warning: it is expected while a service starts.
func (g *Gateway) notReady(ctx context.Context, service string, err error) api.GetReadyzResponseObject {
	g.logger.WarnContext(ctx, "not ready: "+service, logging.KeyError, err.Error())
	return api.GetReadyz503ApplicationProblemPlusJSONResponse(api.NewProblem(ctx, http.StatusServiceUnavailable, service+" is not ready"))
}

// unavailable logs a call to service that got no answer and returns its 503
// problem; any other error, such as an unreadable answer, is returned for a 500.
func (g *Gateway) unavailable(ctx context.Context, service string, err error) (api.UnavailableApplicationProblemPlusJSONResponse, error) {
	if _, ok := errors.AsType[*url.Error](err); !ok {
		return api.UnavailableApplicationProblemPlusJSONResponse{}, fmt.Errorf("%s: %w", service, err)
	}
	g.logger.ErrorContext(ctx, "service unavailable", logging.KeyError, service+": "+err.Error())
	return api.UnavailableApplicationProblemPlusJSONResponse(api.NewProblem(ctx, http.StatusServiceUnavailable, service+" did not answer in time")), nil
}
