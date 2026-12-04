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
func TestGameForwarding(test *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/v1/game/purchases":
			res.Header().Set("Content-Type", "application/problem+json")
			res.WriteHeader(409)
			_, _ = res.Write([]byte(`{"type":"about:blank","title":"Conflict","status":409,"detail":"not possible now"}`))
		case "/v1/game/refactor":
			res.Header().Set("Content-Type", "application/problem+json")
			res.Header().Set("WWW-Authenticate", "Bearer")
			res.WriteHeader(401)
			_, _ = res.Write([]byte(`{"type":"about:blank","title":"Unauthorized","status":401}`))
		case "/v1/game/leaderboard":
			if req.URL.Query().Get("limit") != "3" {
				test.Errorf("limit not forwarded: %s", req.URL)
			}
			res.Header().Set("Content-Type", "application/json")
			_, _ = res.Write([]byte(`{"entries":[]}`))
		}
	}))
	test.Cleanup(srv.Close)
	game, _ := gameapi.NewClientWithResponses(srv.URL)
	gate := New(nil, nil, game, fakeDB{}, slog.New(slog.DiscardHandler))
	ctx := context.Background()

	buy, err := gate.BuyItem(ctx, api.BuyItemRequestObject{Body: &api.PurchaseRequest{Kind: api.Operator, Id: "add"}})
	if conflict, ok := buy.(api.BuyItem409ApplicationProblemPlusJSONResponse); err != nil || !ok || conflict.Detail != "not possible now" {
		test.Errorf("buy: %T %+v %v", buy, buy, err)
	}
	ref, err := gate.RefactorGame(ctx, api.RefactorGameRequestObject{})
	if rejected, ok := ref.(api.RefactorGame401ApplicationProblemPlusJSONResponse); err != nil || !ok || *rejected.Headers.WWWAuthenticate != "Bearer" {
		test.Errorf("refactor: %T %v", ref, err)
	}
	limit := int32(3)
	board, err := gate.GetLeaderboard(ctx, api.GetLeaderboardRequestObject{Params: api.GetLeaderboardParams{Limit: &limit}})
	if _, ok := board.(api.GetLeaderboard200JSONResponse); err != nil || !ok {
		test.Errorf("leaderboard: %T %v", board, err)
	}

	down, _ := gameapi.NewClientWithResponses("http://127.0.0.1:1")
	gate = New(nil, nil, down, fakeDB{}, slog.New(slog.DiscardHandler))
	got, err := gate.GetGame(ctx, api.GetGameRequestObject{})
	if _, ok := got.(api.GetGame503ApplicationProblemPlusJSONResponse); err != nil || !ok {
		test.Errorf("game down: %T %v", got, err)
	}
}
