package gateway

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/api/calculateapi"
	"github.com/MathiasRainman/over-engineered-calculator/api/gameapi"
	"github.com/MathiasRainman/over-engineered-calculator/api/historyapi"
)

type fakeDB struct{ err error }

func (f fakeDB) Ping(context.Context) error { return f.err }

func TestReadyzChecksDatabase(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	t.Cleanup(srv.Close)
	calc, _ := calculateapi.NewClientWithResponses(srv.URL)
	hist, _ := historyapi.NewClientWithResponses(srv.URL)
	game, _ := gameapi.NewClientWithResponses(srv.URL)
	for _, tt := range []struct {
		name  string
		err   error
		ready bool
	}{
		{"database answers", nil, true},
		{"database down", errors.New("refused"), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			g := New(calc, hist, game, fakeDB{tt.err}, slog.New(slog.DiscardHandler))
			got, err := g.GetReadyz(context.Background(), api.GetReadyzRequestObject{})
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := got.(api.GetReadyz200JSONResponse); ok != tt.ready {
				t.Errorf("got %T, ready %v", got, tt.ready)
			}
		})
	}
}
