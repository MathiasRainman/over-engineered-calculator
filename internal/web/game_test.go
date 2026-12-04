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

func gameServer(user *auth.User, g Game) http.Handler { return gameServerLogging(user, g, io.Discard) }

func gameServerLogging(user *auth.User, g Game, logs io.Writer) http.Handler {
	mux := http.NewServeMux()
	h := &Handler{game: g, logger: logging.New(logs, logging.Options{Level: slog.LevelInfo})}
	h.session = func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if user != nil {
				r = r.WithContext(auth.WithUser(r.Context(), *user))
			}
			next.ServeHTTP(w, r)
		})
	}
	h.Register(mux)
	return mux
}

func sendJSON(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestGameRelay(t *testing.T) {
	var gotBody, gotType string
	var gotLimit *int32
	g := &GameMock{
		GetGameWithResponseFunc: func(context.Context, ...gameapi.RequestEditorFn) (*gameapi.GetGameResponse, error) {
			return &gameapi.GetGameResponse{Body: []byte(`{"presses":3}`), HTTPResponse: new(status(200))}, nil
		},
		PressEqualsWithBodyWithResponseFunc: func(_ context.Context, ct string, body io.Reader, _ ...gameapi.RequestEditorFn) (*gameapi.PressEqualsResponse, error) {
			b, _ := io.ReadAll(body)
			gotBody, gotType = string(b), ct
			return &gameapi.PressEqualsResponse{Body: []byte(`{"accepted":2}`), HTTPResponse: new(status(200))}, nil
		},
		BuyItemWithBodyWithResponseFunc: func(context.Context, string, io.Reader, ...gameapi.RequestEditorFn) (*gameapi.BuyItemResponse, error) {
			return &gameapi.BuyItemResponse{Body: []byte(`{"status":409,"detail":"short"}`), HTTPResponse: new(status(409))}, nil
		},
		RefactorGameWithResponseFunc: func(context.Context, ...gameapi.RequestEditorFn) (*gameapi.RefactorGameResponse, error) {
			return nil, &url.Error{Op: "Post", URL: "http://game", Err: errors.New("refused")}
		},
		GetLeaderboardWithResponseFunc: func(_ context.Context, p *gameapi.GetLeaderboardParams, _ ...gameapi.RequestEditorFn) (*gameapi.GetLeaderboardResponse, error) {
			gotLimit = p.Limit
			return &gameapi.GetLeaderboardResponse{Body: []byte(`{"entries":[]}`), HTTPResponse: new(status(200))}, nil
		},
	}
	h := gameServer(&auth.User{ID: "user-1", Name: "demo", Token: "t"}, g)

	rec := sendJSON(h, "GET", "/web/game", "")
	expect(t, rec, 200, `{"presses":3}`)
	if rec.Header().Get("Content-Type") != "application/json" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("headers %v", rec.Header())
	}
	expect(t, sendJSON(h, "POST", "/web/game/presses", `{"count":2}`), 200, `{"accepted":2}`)
	if gotBody != `{"count":2}` || gotType != "application/json" {
		t.Errorf("press forwarded %q %q", gotBody, gotType)
	}
	rec = sendJSON(h, "POST", "/web/game/purchases", `{"kind":"operator","id":"add"}`)
	expect(t, rec, 409, `"detail":"short"`)
	if rec.Header().Get("Content-Type") != "application/problem+json" {
		t.Errorf("409 content type %q", rec.Header().Get("Content-Type"))
	}
	expect(t, sendJSON(h, "POST", "/web/game/refactor", ""), 503)
	expect(t, sendJSON(h, "GET", "/web/game/leaderboard?limit=5", ""), 200)
	if gotLimit == nil || *gotLimit != 5 {
		t.Errorf("limit %v", gotLimit)
	}
	expect(t, sendJSON(h, "GET", "/web/game/leaderboard?limit=x", ""), 400)
}

// The relay passes the state through untouched, so rate_now and presence
// reach the page as the game service sent them.
func TestGameRelayCarriesPresence(t *testing.T) {
	body := `{"rate_now":{"mantissa":2.5,"exponent":-1,"display":"0.250"},"presence":"idle"}`
	h := gameServer(&auth.User{ID: "user-1", Name: "demo", Token: "t"}, &GameMock{
		GetGameWithResponseFunc: func(context.Context, ...gameapi.RequestEditorFn) (*gameapi.GetGameResponse, error) {
			return &gameapi.GetGameResponse{Body: []byte(body), HTTPResponse: new(status(200))}, nil
		},
	})
	expect(t, sendJSON(h, "GET", "/web/game", ""), 200, body)
}

func TestGameRelayAnonymous(t *testing.T) {
	h := gameServer(nil, &GameMock{})
	for _, p := range []string{"/web/game", "/web/game/leaderboard"} {
		expect(t, sendJSON(h, "GET", p, ""), 401)
	}
	expect(t, sendJSON(h, "POST", "/web/game/presses", `{"count":1}`), 401)
}

func TestGameRelayCrossSite(t *testing.T) {
	h := gameServer(&auth.User{ID: "user-1"}, &GameMock{})
	req := httptest.NewRequest("POST", "/web/game/presses", strings.NewReader(`{"count":1}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("cross-site press: %d", rec.Code)
	}
}

// A body over the gateway's limit fails inside the forwarded request; it is
// a 413, not a failure of the game service.
func TestGameRelayBodyTooLarge(t *testing.T) {
	game := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(game.Close)
	client, err := gameapi.NewClientWithResponses(game.URL)
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	h := gameServerLogging(&auth.User{ID: "user-1", Token: "t"}, client, &logs)
	req := httptest.NewRequest("POST", "/web/game/presses", strings.NewReader(`{"count":1}`+strings.Repeat(" ", 4096)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	req.Body = http.MaxBytesReader(rec, req.Body, 64) // what the platform's LimitBody does
	h.ServeHTTP(rec, req)
	expect(t, rec, http.StatusRequestEntityTooLarge)
	if logs.Len() != 0 {
		t.Errorf("logged: %s", logs.String())
	}
}
