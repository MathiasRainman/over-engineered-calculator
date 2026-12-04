package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/MathiasRainman/over-engineered-calculator/api/gameapi"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/problem"
)

// Game is the part of the game client the page uses. A logged-in player's
// game lives on the game service (ADR 0008); the page's script reads and
// changes it through the /web/game routes, which carry the session's token.
type Game interface {
	GetGameWithResponse(ctx context.Context, reqEditors ...gameapi.RequestEditorFn) (*gameapi.GetGameResponse, error)
	PressEqualsWithBodyWithResponse(ctx context.Context, contentType string, body io.Reader, reqEditors ...gameapi.RequestEditorFn) (*gameapi.PressEqualsResponse, error)
	BuyItemWithBodyWithResponse(ctx context.Context, contentType string, body io.Reader, reqEditors ...gameapi.RequestEditorFn) (*gameapi.BuyItemResponse, error)
	RefactorGameWithResponse(ctx context.Context, reqEditors ...gameapi.RequestEditorFn) (*gameapi.RefactorGameResponse, error)
	GetLeaderboardWithResponse(ctx context.Context, params *gameapi.GetLeaderboardParams, reqEditors ...gameapi.RequestEditorFn) (*gameapi.GetLeaderboardResponse, error)
}

// answer is what every generated response has: the status and the raw body.
type answer interface {
	StatusCode() int
}

// gameCall is one call to the game service for the request.
type gameCall func(req *http.Request) (answer, []byte, error)

func (handler *Handler) registerGame(route func(string, http.Handler)) {
	call := func(fn gameCall) http.Handler { return handler.session(handler.relayGame(fn)) }
	route("GET /web/game", call(func(req *http.Request) (answer, []byte, error) {
		resp, err := handler.game.GetGameWithResponse(req.Context())
		if err != nil {
			return nil, nil, err
		}
		return resp, resp.Body, nil
	}))
	route("POST /web/game/presses", call(func(req *http.Request) (answer, []byte, error) {
		resp, err := handler.game.PressEqualsWithBodyWithResponse(req.Context(), req.Header.Get("Content-Type"), req.Body)
		if err != nil {
			return nil, nil, err
		}
		return resp, resp.Body, nil
	}))
	route("POST /web/game/purchases", call(func(req *http.Request) (answer, []byte, error) {
		resp, err := handler.game.BuyItemWithBodyWithResponse(req.Context(), req.Header.Get("Content-Type"), req.Body)
		if err != nil {
			return nil, nil, err
		}
		return resp, resp.Body, nil
	}))
	route("POST /web/game/refactor", call(func(req *http.Request) (answer, []byte, error) {
		resp, err := handler.game.RefactorGameWithResponse(req.Context())
		if err != nil {
			return nil, nil, err
		}
		return resp, resp.Body, nil
	}))
	route("GET /web/game/leaderboard", call(func(req *http.Request) (answer, []byte, error) {
		var params gameapi.GetLeaderboardParams
		if str := req.URL.Query().Get("limit"); str != "" {
			count, err := strconv.ParseInt(str, 10, 32)
			if err != nil {
				return nil, nil, errBadLimit
			}
			params.Limit = new(int32(count))
		}
		resp, err := handler.game.GetLeaderboardWithResponse(req.Context(), &params)
		if err != nil {
			return nil, nil, err
		}
		return resp, resp.Body, nil
	}))
}

var errBadLimit = errors.New("limit is not a whole number")

// relayGame answers with the game service's status and body, which are
// JSON or problem+json. Anonymous visitors get 401: their game stays in
// their browser. A body over the gateway's limit is a 413. A service that
// does not answer is a 503, any other failure a 500, logged once here.
func (handler *Handler) relayGame(fn gameCall) http.Handler {
	return http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
		if _, ok := auth.UserFrom(req.Context()); !ok {
			problem.Write(res, req, http.StatusUnauthorized, "log in to keep your game on the server")
			return
		}
		resp, body, err := fn(req)
		switch {
		case errors.Is(err, errBadLimit):
			problem.Write(res, req, http.StatusBadRequest, err.Error())
			return
		case isTooLarge(err):
			// The body passed the limit while it was being forwarded.
			problem.Write(res, req, http.StatusRequestEntityTooLarge, "the request body is too large")
			return
		case err != nil:
			handler.logError(req, err)
			code := http.StatusInternalServerError
			if _, ok := errors.AsType[*url.Error](err); ok {
				code = http.StatusServiceUnavailable
			}
			problem.Write(res, req, code, "the game service did not answer")
			return
		}
		code := resp.StatusCode()
		if code >= http.StatusInternalServerError {
			handler.logError(req, fmt.Errorf("game answered %d", code))
		}
		ct := "application/json"
		if code >= http.StatusBadRequest {
			ct = "application/problem+json"
		}
		res.Header().Set("Content-Type", ct)
		res.Header().Set("Cache-Control", "no-store")
		res.WriteHeader(code)
		_, _ = res.Write(body)
	})
}

func isTooLarge(err error) bool {
	_, ok := errors.AsType[*http.MaxBytesError](err)
	return ok
}
