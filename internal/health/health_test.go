package health

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/MathiasRainman/over-engineered-calculator/api"
)

func TestHealthz(test *testing.T) {
	handler := NewHandler(&PingerMock{}, slog.New(slog.DiscardHandler))
	resp, err := handler.GetHealthz(context.Background(), api.GetHealthzRequestObject{})
	if got, ok := resp.(api.GetHealthz200JSONResponse); !ok || got.Status != "ok" || err != nil {
		test.Fatalf("got %+v, %v", resp, err)
	}
}

func TestReadyz(test *testing.T) {
	var logs bytes.Buffer
	db := &PingerMock{PingFunc: func(ctx context.Context) error {
		if _, ok := ctx.Deadline(); !ok {
			test.Error("ping without a deadline")
		}
		return nil
	}}
	handler := NewHandler(db, slog.New(slog.NewJSONHandler(&logs, nil)))

	resp, err := handler.GetReadyz(context.Background(), api.GetReadyzRequestObject{})
	if _, ok := resp.(api.GetReadyz200JSONResponse); !ok || err != nil {
		test.Fatalf("ready: got %+v, %v", resp, err)
	}

	db.PingFunc = func(context.Context) error { return errors.New("dial tcp: connection refused") }
	resp, err = handler.GetReadyz(context.Background(), api.GetReadyzRequestObject{})
	got, ok := resp.(api.GetReadyz503ApplicationProblemPlusJSONResponse)
	if !ok || got.Status != 503 || err != nil {
		test.Fatalf("not ready: got %+v, %v", resp, err)
	}
	if !strings.Contains(logs.String(), `"level":"WARN"`) || !strings.Contains(logs.String(), "connection refused") {
		test.Errorf("log %q, want one warning with the cause", logs.String())
	}
}
