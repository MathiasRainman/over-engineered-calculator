package game

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/api/gameapi"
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
	return New(pool, bigArith{}, defaults{}, slog.New(slog.DiscardHandler))
}

func TestReadyzWithoutConsumerOrDatabase(t *testing.T) {
	s := unreachable(t)
	for _, subscribed := range []bool{false, true} {
		s.subscribed.Store(subscribed)
		resp, err := s.GetReadyz(context.Background(), gameapi.GetReadyzRequestObject{})
		if got, ok := resp.(gameapi.GetReadyz503ApplicationProblemPlusJSONResponse); !ok || got.Status != 503 || err != nil {
			t.Errorf("subscribed=%v: got %+v, %v; want 503", subscribed, resp, err)
		}
	}
}

func TestHandlersNeedAUser(t *testing.T) {
	s := unreachable(t)
	ctx := context.Background()
	get, _ := s.GetGame(ctx, gameapi.GetGameRequestObject{})
	press, _ := s.PressEquals(ctx, gameapi.PressEqualsRequestObject{Body: &api.PressRequest{Count: 1}})
	buy, _ := s.BuyItem(ctx, gameapi.BuyItemRequestObject{Body: &api.PurchaseRequest{Kind: api.Operator, Id: "add"}})
	ref, _ := s.RefactorGame(ctx, gameapi.RefactorGameRequestObject{})
	board, _ := s.GetLeaderboard(ctx, gameapi.GetLeaderboardRequestObject{})
	_, ok1 := get.(gameapi.GetGame401ApplicationProblemPlusJSONResponse)
	_, ok2 := press.(gameapi.PressEquals401ApplicationProblemPlusJSONResponse)
	_, ok3 := buy.(gameapi.BuyItem401ApplicationProblemPlusJSONResponse)
	_, ok4 := ref.(gameapi.RefactorGame401ApplicationProblemPlusJSONResponse)
	_, ok5 := board.(gameapi.GetLeaderboard401ApplicationProblemPlusJSONResponse)
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 {
		t.Errorf("got %T %T %T %T %T; want 401s", get, press, buy, ref, board)
	}
}

func TestValidation(t *testing.T) {
	s := unreachable(t)
	ctx := auth.WithUser(context.Background(), auth.User{ID: "u1"})
	for _, n := range []int32{0, -1, 1001} {
		if r, _ := s.PressEquals(ctx, gameapi.PressEqualsRequestObject{Body: &api.PressRequest{Count: n}}); !is400(r) {
			t.Errorf("count %d: %T", n, r)
		}
	}
	for _, b := range []api.PurchaseRequest{{Kind: api.Operator, Id: "carry"}, {Kind: api.Upgrade, Id: "add"}, {Kind: "gift", Id: "add"}} {
		if r, _ := s.BuyItem(ctx, gameapi.BuyItemRequestObject{Body: &b}); !is400(r) {
			t.Errorf("%+v: %T", b, r)
		}
	}
	for _, n := range []int32{0, 101} {
		if r, _ := s.GetLeaderboard(ctx, gameapi.GetLeaderboardRequestObject{Params: gameapi.GetLeaderboardParams{Limit: &n}}); !is400(r) {
			t.Errorf("limit %d: %T", n, r)
		}
	}
}

func is400(r any) bool {
	switch r.(type) {
	case gameapi.PressEquals400ApplicationProblemPlusJSONResponse, gameapi.BuyItem400ApplicationProblemPlusJSONResponse,
		gameapi.GetLeaderboard400ApplicationProblemPlusJSONResponse:
		return true
	}
	return false
}

// clock is a settable time for a Service.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newService(t *testing.T) (*Service, *clock) {
	t.Helper()
	s := New(migratedPool(t), bigArith{}, defaults{}, slog.New(slog.DiscardHandler))
	c := &clock{t0}
	s.SetClock(c.now)
	return s, c
}

func user(id, name string) context.Context {
	return auth.WithUser(context.Background(), auth.User{ID: id, Name: name})
}

func TestPlay(t *testing.T) {
	s, clk := newService(t)
	ctx := user("u1", "ada")

	r, err := s.GetGame(ctx, gameapi.GetGameRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	st := api.GameState(r.(gameapi.GetGame200JSONResponse))
	if st.Balance.Display == "" || st.Multiplier.Mantissa != 1 || len(st.Operators) != len(Operators) || len(st.Upgrades) != len(Upgrades) {
		t.Fatalf("new game %+v", st)
	}

	clk.t = t0.Add(time.Second)
	pr, err := s.PressEquals(ctx, gameapi.PressEqualsRequestObject{Body: &api.PressRequest{Count: 25}})
	if err != nil {
		t.Fatal(err)
	}
	res := pr.(gameapi.PressEquals200JSONResponse)
	if res.Accepted != 20 || res.Game.Balance.Mantissa != 2 || res.Game.Balance.Exponent != 1 {
		t.Fatalf("press: accepted %d, balance %+v", res.Accepted, res.Game.Balance)
	}

	b, err := s.BuyItem(ctx, gameapi.BuyItemRequestObject{Body: &api.PurchaseRequest{Kind: api.Operator, Id: "add"}})
	if err != nil {
		t.Fatal(err)
	}
	st = api.GameState(b.(gameapi.BuyItem200JSONResponse))
	if st.Operators[0].Owned != 1 || st.Balance.Mantissa != 1 || st.Balance.Exponent != 1 {
		t.Fatalf("after buying an adder: %+v %+v", st.Operators[0], st.Balance)
	}

	// Ten seconds away pay 5 digits at full rate.
	clk.t = clk.t.Add(10 * time.Second)
	r, _ = s.GetGame(ctx, gameapi.GetGameRequestObject{})
	if st := api.GameState(r.(gameapi.GetGame200JSONResponse)); st.Balance.Mantissa != 1.5 || st.Balance.Exponent != 1 {
		t.Errorf("after 10 s: %+v", st.Balance)
	}

	b, _ = s.BuyItem(ctx, gameapi.BuyItemRequestObject{Body: &api.PurchaseRequest{Kind: api.Operator, Id: "adr"}})
	if _, ok := b.(gameapi.BuyItem409ApplicationProblemPlusJSONResponse); !ok {
		t.Errorf("buying an undiscovered operator: %T", b)
	}
	ref, _ := s.RefactorGame(ctx, gameapi.RefactorGameRequestObject{})
	if _, ok := ref.(gameapi.RefactorGame409ApplicationProblemPlusJSONResponse); !ok {
		t.Errorf("early refactor: %T", ref)
	}
}

func event(userID, result string) (map[string]string, []byte) {
	ev := events.CalculationPerformed{
		ID: uuid.NewV7(), UserID: userID, Expression: result, Canonical: result, Result: result,
		Exact: true, AngleUnit: "radians", Precision: 20, CreatedAt: t0,
	}
	data, err := events.Encode(ev)
	if err != nil {
		panic(err)
	}
	return events.Attributes(uuid.NewV7(), events.TypeCalculationPerformed), data
}

func TestCreditIsIdempotent(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	attrs, data := event("u2", "42")
	for i, want := range []string{outcomeCredited, outcomeDuplicate, outcomeDuplicate} {
		if got, err := s.credit(ctx, attrs, data); got != want || err != nil {
			t.Fatalf("delivery %d: %s %v, want %s", i+1, got, err, want)
		}
	}
	r, err := s.GetGame(user("u2", "bo"), gameapi.GetGameRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	st := api.GameState(r.(gameapi.GetGame200JSONResponse))
	// max(0 + 10×2, 25) × 2 for exact = 50, once.
	if st.Calculations != 1 || st.Balance.Mantissa != 5 || st.Balance.Exponent != 1 {
		t.Errorf("after a duplicated event: calculations %d, balance %+v", st.Calculations, st.Balance)
	}
	if len(st.Achievements) != 2 || st.Achievements[0].Title == "" {
		t.Errorf("achievements %+v", st.Achievements)
	}

	if got, err := s.credit(ctx, map[string]string{"event_id": uuid.NewV7().String(), "type": "Other"}, data); got != outcomeRejected || !errors.Is(err, events.ErrUnknownType) {
		t.Errorf("unknown type: %s %v", got, err)
	}
}

func TestLeaderboard(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	// u3 has played only through events: no username, so not listed.
	for _, u := range []string{"u1", "u2", "u3"} {
		attrs, data := event(u, "1")
		if _, err := s.credit(ctx, attrs, data); err != nil {
			t.Fatal(err)
		}
	}
	attrs, data := event("u2", "12345678901234567890")
	if _, err := s.credit(ctx, attrs, data); err != nil {
		t.Fatal(err)
	}
	for id, name := range map[string]string{"u1": "ada", "u2": "bo"} {
		if _, err := s.GetGame(user(id, name), gameapi.GetGameRequestObject{}); err != nil {
			t.Fatal(err)
		}
	}
	r, err := s.GetLeaderboard(user("u1", "ada"), gameapi.GetLeaderboardRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	e := r.(gameapi.GetLeaderboard200JSONResponse).Entries
	if len(e) != 2 || e[0].Username != "bo" || e[0].Rank != 1 || e[1].Username != "ada" || e[1].TotalProduced.Display == "" {
		t.Errorf("leaderboard %+v", e)
	}
}

// failingArith is bigArith whose Mul fails with err.
type failingArith struct {
	bigArith
	err error
}

func (f failingArith) Mul(Amount, Amount) (Amount, error) { return Amount{}, f.err }

// A permanent magnitude error drops the event; any other is retried.
func TestCreditArithmeticErrors(t *testing.T) {
	pool := migratedPool(t)
	for _, tt := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("%w: out of range", ErrArithmetic), outcomeRejected},
		{errors.New("magnitude wasm trapped"), outcomeFailed},
	} {
		s := New(pool, failingArith{err: tt.err}, defaults{}, slog.New(slog.DiscardHandler))
		s.SetClock(func() time.Time { return t0 })
		attrs, data := event("u9", "42") // exact: the bonus is doubled with Mul
		if got, err := s.credit(context.Background(), attrs, data); got != tt.want || !errors.Is(err, tt.err) {
			t.Errorf("%v: %s %v, want %s", tt.err, got, err, tt.want)
		}
	}
}

// Two purchases at once for one player: the row lock lets only one spend
// the balance.
func TestConcurrentPurchases(t *testing.T) {
	s, clk := newService(t)
	ctx := user("u1", "ada")
	if _, err := s.GetGame(ctx, gameapi.GetGameRequestObject{}); err != nil {
		t.Fatal(err)
	}
	clk.t = t0.Add(time.Second)
	if _, err := s.PressEquals(ctx, gameapi.PressEqualsRequestObject{Body: &api.PressRequest{Count: 10}}); err != nil {
		t.Fatal(err)
	}
	// 10 digits: exactly one adder.
	var (
		wg    sync.WaitGroup
		start = make(chan struct{})
		got   [2]gameapi.BuyItemResponseObject
		errs  [2]error
	)
	for i := range got {
		wg.Go(func() {
			<-start
			got[i], errs[i] = s.BuyItem(ctx, gameapi.BuyItemRequestObject{Body: &api.PurchaseRequest{Kind: api.Operator, Id: "add"}})
		})
	}
	close(start)
	wg.Wait()
	bought, refused := 0, 0
	for i, r := range got {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		switch r.(type) {
		case gameapi.BuyItem200JSONResponse:
			bought++
		case gameapi.BuyItem409ApplicationProblemPlusJSONResponse:
			refused++
		}
	}
	r, err := s.GetGame(ctx, gameapi.GetGameRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	st := api.GameState(r.(gameapi.GetGame200JSONResponse))
	if bought != 1 || refused != 1 || st.Operators[0].Owned != 1 || st.Balance.Mantissa != 0 {
		t.Errorf("bought %d, refused %d, owned %d, balance %+v", bought, refused, st.Operators[0].Owned, st.Balance)
	}
}

// Zero totals rank last even below a total under one; equal exponents rank
// by mantissa.
func TestLeaderboardOrder(t *testing.T) {
	s, _ := newService(t)
	for _, p := range []struct {
		name string
		m    float64
		e    int32
	}{{"zero", 0, 0}, {"tiny", 5, -3}, {"two", 2, 3}, {"nine", 9, 3}, {"ten", 1, 4}} {
		if _, err := s.GetGame(user("id-"+p.name, p.name), gameapi.GetGameRequestObject{}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.pool.Exec(context.Background(),
			"UPDATE game.players SET total_mantissa = $1, total_exponent = $2 WHERE user_id = $3", p.m, p.e, "id-"+p.name); err != nil {
			t.Fatal(err)
		}
	}
	r, err := s.GetLeaderboard(user("id-zero", "zero"), gameapi.GetLeaderboardRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range r.(gameapi.GetLeaderboard200JSONResponse).Entries {
		names = append(names, e.Username)
	}
	if want := []string{"ten", "nine", "two", "tiny", "zero"}; !slices.Equal(names, want) {
		t.Errorf("order %v, want %v", names, want)
	}
}

func balance(ctx context.Context, t *testing.T, s *Service) api.Amount {
	t.Helper()
	r, err := s.GetGame(ctx, gameapi.GetGameRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	return api.GameState(r.(gameapi.GetGame200JSONResponse)).Balance
}

// Reads settle but are not presence; a press is.
func TestPresence(t *testing.T) {
	s, clk := newService(t)
	ctx := user("u1", "ada")
	balance(ctx, t, s) // a new game, with no presses saved up yet
	clk.t = t0.Add(time.Second)
	if _, err := s.PressEquals(ctx, gameapi.PressEqualsRequestObject{Body: &api.PressRequest{Count: 10}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BuyItem(ctx, gameapi.BuyItemRequestObject{Body: &api.PurchaseRequest{Kind: api.Operator, Id: "add"}}); err != nil {
		t.Fatal(err)
	}
	// Ten minutes of an open tab polling every 2 s: 60 s full, 540 s half.
	for range 300 {
		clk.t = clk.t.Add(2 * time.Second)
		balance(ctx, t, s)
	}
	if b := balance(ctx, t, s); b.Mantissa != 1.65 || b.Exponent != 2 {
		t.Errorf("after 10 min of polling: %+v, want 165", b)
	}
	// A press restarts the full-rate window: 1.025 for the press (1 + 5% of
	// 0.5 a second), 30 for the minute.
	if _, err := s.PressEquals(ctx, gameapi.PressEqualsRequestObject{Body: &api.PressRequest{Count: 1}}); err != nil {
		t.Fatal(err)
	}
	clk.t = clk.t.Add(time.Minute)
	if b := balance(ctx, t, s); b.Mantissa != 1.96025 || b.Exponent != 2 {
		t.Errorf("a minute after a press: %+v, want 196.025", b)
	}
}

// The state names the rate that applies now: full, half, then nothing.
func TestStateRateNow(t *testing.T) {
	s, clk := newService(t)
	ctx := user("u1", "ada")
	read := func() api.GameState {
		r, err := s.GetGame(ctx, gameapi.GetGameRequestObject{})
		if err != nil {
			t.Fatal(err)
		}
		return api.GameState(r.(gameapi.GetGame200JSONResponse))
	}
	read()
	clk.t = t0.Add(time.Second)
	if _, err := s.PressEquals(ctx, gameapi.PressEqualsRequestObject{Body: &api.PressRequest{Count: 20}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BuyItem(ctx, gameapi.BuyItemRequestObject{Body: &api.PurchaseRequest{Kind: api.Operator, Id: "add"}}); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		after    time.Duration
		presence api.GameStatePresence
		rate     string
	}{
		{30 * time.Second, api.Active, "5.000e-1"},
		{90 * time.Second, api.Idle, "2.500e-1"},
		{9 * time.Hour, api.Away, "0.000e0"},
	} {
		clk.t = t0.Add(time.Second + tt.after)
		st := read()
		if st.Presence != tt.presence || st.Rate.Display != "5.000e-1" || st.RateNow.Display != tt.rate {
			t.Errorf("after %v: presence %s, rate %s, rate_now %s; want %s and %s", tt.after, st.Presence, st.Rate.Display, st.RateNow.Display, tt.presence, tt.rate)
		}
	}
	if _, err := s.PressEquals(ctx, gameapi.PressEqualsRequestObject{Body: &api.PressRequest{Count: 1}}); err != nil {
		t.Fatal(err)
	}
	if st := read(); st.Presence != api.Active || st.RateNow.Display != "5.000e-1" {
		t.Errorf("after a press: %s, %s", st.Presence, st.RateNow.Display)
	}
}

// Beyond the allowance a calculation counts and earns achievements but pays
// nothing; a redelivered event is still a duplicate.
func TestCreditAllowance(t *testing.T) {
	s, clk := newService(t)
	ctx := context.Background()
	var last [2]any
	for range bonusBurst + 3 {
		attrs, data := event("u3", "42") // 50 each when paid
		if got, err := s.credit(ctx, attrs, data); got != outcomeCredited || err != nil {
			t.Fatalf("%s %v", got, err)
		}
		last = [2]any{attrs, data}
	}
	if got, _ := s.credit(ctx, last[0].(map[string]string), last[1].([]byte)); got != outcomeDuplicate {
		t.Errorf("redelivered: %s", got)
	}
	r, err := s.GetGame(user("u3", "cy"), gameapi.GetGameRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	st := api.GameState(r.(gameapi.GetGame200JSONResponse))
	if st.Calculations != bonusBurst+3 || st.Balance.Mantissa != 6 || st.Balance.Exponent != 2 {
		t.Errorf("calculations %d, balance %+v; want %d and 600", st.Calculations, st.Balance, bonusBurst+3)
	}
	if len(st.Achievements) < 3 { // first, exact, ten calculations
		t.Errorf("achievements %+v", st.Achievements)
	}
	// 5 s later one more is paid.
	clk.t = t0.Add(bonusEvery)
	attrs, data := event("u3", "42")
	if _, err := s.credit(ctx, attrs, data); err != nil {
		t.Fatal(err)
	}
	if b := balance(user("u3", "cy"), t, s); b.Mantissa != 6.5 || b.Exponent != 2 {
		t.Errorf("5 s later: %+v, want 650", b)
	}
}
