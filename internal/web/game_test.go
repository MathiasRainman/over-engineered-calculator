package web

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/MathiasRainman/over-engineered-calculator/api/gameapi"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
)

func gameServer(user *auth.User, backend Game) http.Handler {
	return gameServerLogging(user, backend, io.Discard)
}

func gameServerLogging(user *auth.User, backend Game, logs io.Writer) http.Handler {
	mux := http.NewServeMux()
	handler := &Handler{game: backend, logger: logging.New(logs, logging.Options{Level: slog.LevelInfo})}
	handler.session = func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
			if user != nil {
				req = req.WithContext(auth.WithUser(req.Context(), *user))
			}
			next.ServeHTTP(res, req)
		})
	}
	handler.Register(mux)
	return mux
}

func sendJSON(handler http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestGameRelay(test *testing.T) {
	var gotBody, gotType string
	var gotLimit *int32
	mock := &GameMock{
		GetGameWithResponseFunc: func(context.Context, ...gameapi.RequestEditorFn) (*gameapi.GetGameResponse, error) {
			return &gameapi.GetGameResponse{Body: []byte(`{"presses":3}`), HTTPResponse: new(status(200))}, nil
		},
		PressEqualsWithBodyWithResponseFunc: func(_ context.Context, ct string, body io.Reader, _ ...gameapi.RequestEditorFn) (*gameapi.PressEqualsResponse, error) {
			buf, _ := io.ReadAll(body)
			gotBody, gotType = string(buf), ct
			return &gameapi.PressEqualsResponse{Body: []byte(`{"accepted":2}`), HTTPResponse: new(status(200))}, nil
		},
		BuyItemWithBodyWithResponseFunc: func(context.Context, string, io.Reader, ...gameapi.RequestEditorFn) (*gameapi.BuyItemResponse, error) {
			return &gameapi.BuyItemResponse{Body: []byte(`{"status":409,"detail":"short"}`), HTTPResponse: new(status(409))}, nil
		},
		RefactorGameWithResponseFunc: func(context.Context, ...gameapi.RequestEditorFn) (*gameapi.RefactorGameResponse, error) {
			return nil, &url.Error{Op: "Post", URL: "http://game", Err: errors.New("refused")}
		},
		GetLeaderboardWithResponseFunc: func(_ context.Context, params *gameapi.GetLeaderboardParams, _ ...gameapi.RequestEditorFn) (*gameapi.GetLeaderboardResponse, error) {
			gotLimit = params.Limit
			return &gameapi.GetLeaderboardResponse{Body: []byte(`{"entries":[]}`), HTTPResponse: new(status(200))}, nil
		},
	}
	handler := gameServer(&auth.User{ID: "user-1", Name: "demo", Token: "t"}, mock)

	rec := sendJSON(handler, "GET", "/web/game", "")
	expect(test, rec, 200, `{"presses":3}`)
	if rec.Header().Get("Content-Type") != "application/json" || rec.Header().Get("Cache-Control") != "no-store" {
		test.Errorf("headers %v", rec.Header())
	}
	expect(test, sendJSON(handler, "POST", "/web/game/presses", `{"count":2}`), 200, `{"accepted":2}`)
	if gotBody != `{"count":2}` || gotType != "application/json" {
		test.Errorf("press forwarded %q %q", gotBody, gotType)
	}
	rec = sendJSON(handler, "POST", "/web/game/purchases", `{"kind":"operator","id":"add"}`)
	expect(test, rec, 409, `"detail":"short"`)
	if rec.Header().Get("Content-Type") != "application/problem+json" {
		test.Errorf("409 content type %q", rec.Header().Get("Content-Type"))
	}
	expect(test, sendJSON(handler, "POST", "/web/game/refactor", ""), 503)
	expect(test, sendJSON(handler, "GET", "/web/game/leaderboard?limit=5", ""), 200)
	if gotLimit == nil || *gotLimit != 5 {
		test.Errorf("limit %v", gotLimit)
	}
	expect(test, sendJSON(handler, "GET", "/web/game/leaderboard?limit=x", ""), 400)
}

// The relay passes the state through untouched, so rate_now and presence
// reach the page as the game service sent them.
func TestGameRelayCarriesPresence(test *testing.T) {
	body := `{"rate_now":{"mantissa":2.5,"exponent":-1,"display":"0.250"},"presence":"idle"}`
	handler := gameServer(&auth.User{ID: "user-1", Name: "demo", Token: "t"}, &GameMock{
		GetGameWithResponseFunc: func(context.Context, ...gameapi.RequestEditorFn) (*gameapi.GetGameResponse, error) {
			return &gameapi.GetGameResponse{Body: []byte(body), HTTPResponse: new(status(200))}, nil
		},
	})
	expect(test, sendJSON(handler, "GET", "/web/game", ""), 200, body)
}

func TestGameRelayAnonymous(test *testing.T) {
	handler := gameServer(nil, &GameMock{})
	for _, path := range []string{"/web/game", "/web/game/leaderboard"} {
		expect(test, sendJSON(handler, "GET", path, ""), 401)
	}
	expect(test, sendJSON(handler, "POST", "/web/game/presses", `{"count":1}`), 401)
}

func TestGameRelayCrossSite(test *testing.T) {
	handler := gameServer(&auth.User{ID: "user-1"}, &GameMock{})
	req := httptest.NewRequest("POST", "/web/game/presses", strings.NewReader(`{"count":1}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		test.Errorf("cross-site press: %d", rec.Code)
	}
}

// A body over the gateway's limit fails inside the forwarded request; it is
// a 413, not a failure of the game service.
func TestGameRelayBodyTooLarge(test *testing.T) {
	game := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, incoming *http.Request) {
		_, _ = io.Copy(io.Discard, incoming.Body)
		res.Header().Set("Content-Type", "application/json")
		_, _ = res.Write([]byte(`{}`))
	}))
	test.Cleanup(game.Close)
	client, err := gameapi.NewClientWithResponses(game.URL)
	if err != nil {
		test.Fatal(err)
	}
	var logs bytes.Buffer
	handler := gameServerLogging(&auth.User{ID: "user-1", Token: "t"}, client, &logs)
	req := httptest.NewRequest("POST", "/web/game/presses", strings.NewReader(`{"count":1}`+strings.Repeat(" ", 4096)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	req.Body = http.MaxBytesReader(rec, req.Body, 64) // what the platform's LimitBody does
	handler.ServeHTTP(rec, req)
	expect(test, rec, http.StatusRequestEntityTooLarge)
	if logs.Len() != 0 {
		test.Errorf("logged: %s", logs.String())
	}
}
