package history

import (
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MathiasRainman/over-engineered-calculator/api/historyapi"
	"github.com/MathiasRainman/over-engineered-calculator/internal/history/historydb"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
)

// unreachable is a Service whose database never answers; creating its pool does not connect.
func unreachable(t *testing.T) *Service {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), "postgres://u:p@127.0.0.1:1/db?connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return New(pool, slog.New(slog.DiscardHandler))
}

func TestCursor(t *testing.T) {
	r := historydb.HistoryEntry{CreatedAt: time.Date(2026, 12, 1, 9, 0, 0, 123456000, time.FixedZone("x", 3600)), ID: uuid.NewV7()}
	got, ok := decodeCursor(encodeCursor(r))
	if !ok || !got.CreatedAt.Equal(r.CreatedAt) || got.ID != r.ID {
		t.Fatalf("round trip: got %+v, %v", got, ok)
	}
	b64 := base64.RawURLEncoding.EncodeToString
	for _, c := range []string{"!!", "e30", b64([]byte(`{"t":"2026-12-01T00:00:00Z"}`)), b64([]byte(`[]`))} {
		if _, ok := decodeCursor(c); ok {
			t.Errorf("cursor %q accepted", c)
		}
	}
}

func TestReadyzWithoutConsumerOrDatabase(t *testing.T) {
	s := unreachable(t)
	for _, subscribed := range []bool{false, true} {
		s.subscribed.Store(subscribed)
		resp, err := s.GetReadyz(context.Background(), historyapi.GetReadyzRequestObject{})
		if got, ok := resp.(historyapi.GetReadyz503ApplicationProblemPlusJSONResponse); !ok || got.Status != 503 || err != nil {
			t.Errorf("subscribed=%v: got %+v, %v; want 503", subscribed, resp, err)
		}
	}
}

// The request deadline reaches the database, so ResponseError can answer 503.
// Without a user the handlers answer 401 and never reach the database.
func TestHandlersNeedAUser(t *testing.T) {
	s := unreachable(t)
	ctx := context.Background()
	list, _ := s.ListCalculations(ctx, historyapi.ListCalculationsRequestObject{})
	get, _ := s.GetCalculation(ctx, historyapi.GetCalculationRequestObject{Id: uuid.NewV7().String()})
	clear, _ := s.ClearCalculations(ctx, historyapi.ClearCalculationsRequestObject{})
	_, ok1 := list.(historyapi.ListCalculations401ApplicationProblemPlusJSONResponse)
	_, ok2 := get.(historyapi.GetCalculation401ApplicationProblemPlusJSONResponse)
	_, ok3 := clear.(historyapi.ClearCalculations401ApplicationProblemPlusJSONResponse)
	if !ok1 || !ok2 || !ok3 {
		t.Errorf("got %T, %T, %T; want 401s", list, get, clear)
	}
}

func TestHandlersStopAtTheDeadline(t *testing.T) {
	s := unreachable(t)
	ctx, cancel := context.WithDeadline(auth.WithUser(context.Background(), auth.User{ID: "user-1"}), time.Now())
	defer cancel()
	if _, err := s.ListCalculations(ctx, historyapi.ListCalculationsRequestObject{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("list: %v", err)
	}
	if _, err := s.GetCalculation(ctx, historyapi.GetCalculationRequestObject{Id: uuid.NewV7().String()}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("get: %v", err)
	}
	if _, err := s.ClearCalculations(ctx, historyapi.ClearCalculationsRequestObject{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("clear: %v", err)
	}
}
