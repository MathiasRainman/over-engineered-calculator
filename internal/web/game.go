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
type gameCall func(r *http.Request) (answer, []byte, error)

func (h *Handler) registerGame(route func(string, http.Handler)) {
	call := func(f gameCall) http.Handler { return h.session(h.relayGame(f)) }
	route("GET /web/game", call(func(r *http.Request) (answer, []byte, error) {
		resp, err := h.game.GetGameWithResponse(r.Context())
		if err != nil {
			return nil, nil, err
		}
		return resp, resp.Body, nil
	}))
	route("POST /web/game/presses", call(func(r *http.Request) (answer, []byte, error) {
		resp, err := h.game.PressEqualsWithBodyWithResponse(r.Context(), r.Header.Get("Content-Type"), r.Body)
		if err != nil {
			return nil, nil, err
		}
		return resp, resp.Body, nil
	}))
	route("POST /web/game/purchases", call(func(r *http.Request) (answer, []byte, error) {
		resp, err := h.game.BuyItemWithBodyWithResponse(r.Context(), r.Header.Get("Content-Type"), r.Body)
		if err != nil {
			return nil, nil, err
		}
		return resp, resp.Body, nil
	}))
	route("POST /web/game/refactor", call(func(r *http.Request) (answer, []byte, error) {
		resp, err := h.game.RefactorGameWithResponse(r.Context())
		if err != nil {
			return nil, nil, err
		}
		return resp, resp.Body, nil
	}))
	route("GET /web/game/leaderboard", call(func(r *http.Request) (answer, []byte, error) {
		var params gameapi.GetLeaderboardParams
		if s := r.URL.Query().Get("limit"); s != "" {
			n, err := strconv.ParseInt(s, 10, 32)
			if err != nil {
				return nil, nil, errBadLimit
			}
			params.Limit = new(int32(n))
		}
		resp, err := h.game.GetLeaderboardWithResponse(r.Context(), &params)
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
func (h *Handler) relayGame(f gameCall) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := auth.UserFrom(r.Context()); !ok {
			problem.Write(w, r, http.StatusUnauthorized, "log in to keep your game on the server")
			return
		}
		resp, body, err := f(r)
		switch {
		case errors.Is(err, errBadLimit):
			problem.Write(w, r, http.StatusBadRequest, err.Error())
			return
		case isTooLarge(err):
			// The body passed the limit while it was being forwarded.
			problem.Write(w, r, http.StatusRequestEntityTooLarge, "the request body is too large")
			return
		case err != nil:
			h.logError(r, err)
			code := http.StatusInternalServerError
			if _, ok := errors.AsType[*url.Error](err); ok {
				code = http.StatusServiceUnavailable
			}
			problem.Write(w, r, code, "the game service did not answer")
			return
		}
		code := resp.StatusCode()
		if code >= http.StatusInternalServerError {
			h.logError(r, fmt.Errorf("game answered %d", code))
		}
		ct := "application/json"
		if code >= http.StatusBadRequest {
			ct = "application/problem+json"
		}
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(code)
		_, _ = w.Write(body)
	})
}

func isTooLarge(err error) bool {
	_, ok := errors.AsType[*http.MaxBytesError](err)
	return ok
}
