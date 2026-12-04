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

func TestHealthz(t *testing.T) {
	h := NewHandler(&PingerMock{}, slog.New(slog.DiscardHandler))
	resp, err := h.GetHealthz(context.Background(), api.GetHealthzRequestObject{})
	if got, ok := resp.(api.GetHealthz200JSONResponse); !ok || got.Status != "ok" || err != nil {
		t.Fatalf("got %+v, %v", resp, err)
	}
}

func TestReadyz(t *testing.T) {
	var logs bytes.Buffer
	db := &PingerMock{PingFunc: func(ctx context.Context) error {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("ping without a deadline")
		}
		return nil
	}}
	h := NewHandler(db, slog.New(slog.NewJSONHandler(&logs, nil)))

	resp, err := h.GetReadyz(context.Background(), api.GetReadyzRequestObject{})
	if _, ok := resp.(api.GetReadyz200JSONResponse); !ok || err != nil {
		t.Fatalf("ready: got %+v, %v", resp, err)
	}

	db.PingFunc = func(context.Context) error { return errors.New("dial tcp: connection refused") }
	resp, err = h.GetReadyz(context.Background(), api.GetReadyzRequestObject{})
	got, ok := resp.(api.GetReadyz503ApplicationProblemPlusJSONResponse)
	if !ok || got.Status != 503 || err != nil {
		t.Fatalf("not ready: got %+v, %v", resp, err)
	}
	if !strings.Contains(logs.String(), `"level":"WARN"`) || !strings.Contains(logs.String(), "connection refused") {
		t.Errorf("log %q, want one warning with the cause", logs.String())
	}
}
