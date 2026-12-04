package gateway

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/api/gameapi"
)

// The game's answers pass through with their status; no answer is a 503.
func TestGameForwarding(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/game/purchases":
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(409)
			_, _ = w.Write([]byte(`{"type":"about:blank","title":"Conflict","status":409,"detail":"not possible now"}`))
		case "/v1/game/refactor":
			w.Header().Set("Content-Type", "application/problem+json")
			w.Header().Set("WWW-Authenticate", "Bearer")
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"type":"about:blank","title":"Unauthorized","status":401}`))
		case "/v1/game/leaderboard":
			if r.URL.Query().Get("limit") != "3" {
				t.Errorf("limit not forwarded: %s", r.URL)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"entries":[]}`))
		}
	}))
	t.Cleanup(srv.Close)
	game, _ := gameapi.NewClientWithResponses(srv.URL)
	g := New(nil, nil, game, fakeDB{}, slog.New(slog.DiscardHandler))
	ctx := context.Background()

	buy, err := g.BuyItem(ctx, api.BuyItemRequestObject{Body: &api.PurchaseRequest{Kind: api.Operator, Id: "add"}})
	if c, ok := buy.(api.BuyItem409ApplicationProblemPlusJSONResponse); err != nil || !ok || c.Detail != "not possible now" {
		t.Errorf("buy: %T %+v %v", buy, buy, err)
	}
	ref, err := g.RefactorGame(ctx, api.RefactorGameRequestObject{})
	if u, ok := ref.(api.RefactorGame401ApplicationProblemPlusJSONResponse); err != nil || !ok || *u.Headers.WWWAuthenticate != "Bearer" {
		t.Errorf("refactor: %T %v", ref, err)
	}
	limit := int32(3)
	board, err := g.GetLeaderboard(ctx, api.GetLeaderboardRequestObject{Params: api.GetLeaderboardParams{Limit: &limit}})
	if _, ok := board.(api.GetLeaderboard200JSONResponse); err != nil || !ok {
		t.Errorf("leaderboard: %T %v", board, err)
	}

	down, _ := gameapi.NewClientWithResponses("http://127.0.0.1:1")
	g = New(nil, nil, down, fakeDB{}, slog.New(slog.DiscardHandler))
	got, err := g.GetGame(ctx, api.GetGameRequestObject{})
	if _, ok := got.(api.GetGame503ApplicationProblemPlusJSONResponse); err != nil || !ok {
		t.Errorf("game down: %T %v", got, err)
	}
}
