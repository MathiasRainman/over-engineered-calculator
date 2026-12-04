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

func (fake fakeDB) Ping(context.Context) error { return fake.err }

func TestReadyzChecksDatabase(test *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, _ *http.Request) {
		_, _ = res.Write([]byte(`{"status":"ok"}`))
	}))
	test.Cleanup(srv.Close)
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
		test.Run(tt.name, func(test *testing.T) {
			gate := New(calc, hist, game, fakeDB{tt.err}, slog.New(slog.DiscardHandler))
			got, err := gate.GetReadyz(context.Background(), api.GetReadyzRequestObject{})
			if err != nil {
				test.Fatal(err)
			}
			if _, ok := got.(api.GetReadyz200JSONResponse); ok != tt.ready {
				test.Errorf("got %T, ready %v", got, tt.ready)
			}
		})
	}
}
