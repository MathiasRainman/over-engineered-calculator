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
func unreachable(test *testing.T) *Service {
	test.Helper()
	pool, err := pgxpool.New(context.Background(), "postgres://u:p@127.0.0.1:1/db?connect_timeout=1")
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(pool.Close)
	return New(pool, bigArith{}, defaults{}, slog.New(slog.DiscardHandler))
}

func TestReadyzWithoutConsumerOrDatabase(test *testing.T) {
	svc := unreachable(test)
	for _, subscribed := range []bool{false, true} {
		svc.subscribed.Store(subscribed)
		resp, err := svc.GetReadyz(context.Background(), gameapi.GetReadyzRequestObject{})
		if got, ok := resp.(gameapi.GetReadyz503ApplicationProblemPlusJSONResponse); !ok || got.Status != 503 || err != nil {
			test.Errorf("subscribed=%v: got %+v, %v; want 503", subscribed, resp, err)
		}
	}
}

func TestHandlersNeedAUser(test *testing.T) {
	svc := unreachable(test)
	ctx := context.Background()
	get, _ := svc.GetGame(ctx, gameapi.GetGameRequestObject{})
	press, _ := svc.PressEquals(ctx, gameapi.PressEqualsRequestObject{Body: &api.PressRequest{Count: 1}})
	buy, _ := svc.BuyItem(ctx, gameapi.BuyItemRequestObject{Body: &api.PurchaseRequest{Kind: api.Operator, Id: "add"}})
	ref, _ := svc.RefactorGame(ctx, gameapi.RefactorGameRequestObject{})
	board, _ := svc.GetLeaderboard(ctx, gameapi.GetLeaderboardRequestObject{})
	removed, _ := svc.RemoveGame(ctx, gameapi.RemoveGameRequestObject{})
	_, ok1 := get.(gameapi.GetGame401ApplicationProblemPlusJSONResponse)
	_, ok2 := press.(gameapi.PressEquals401ApplicationProblemPlusJSONResponse)
	_, ok3 := buy.(gameapi.BuyItem401ApplicationProblemPlusJSONResponse)
	_, ok4 := ref.(gameapi.RefactorGame401ApplicationProblemPlusJSONResponse)
	_, ok5 := board.(gameapi.GetLeaderboard401ApplicationProblemPlusJSONResponse)
	_, ok6 := removed.(gameapi.RemoveGame401ApplicationProblemPlusJSONResponse)
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 {
		test.Errorf("got %T %T %T %T %T %T; want 401s", get, press, buy, ref, board, removed)
	}
}

func TestValidation(test *testing.T) {
	svc := unreachable(test)
	ctx := auth.WithUser(context.Background(), auth.User{ID: "u1"})
	for _, count := range []int32{0, -1, 1001} {
		if res, _ := svc.PressEquals(ctx, gameapi.PressEqualsRequestObject{Body: &api.PressRequest{Count: count}}); !is400(res) {
			test.Errorf("count %d: %T", count, res)
		}
	}
	for _, purchase := range []api.PurchaseRequest{{Kind: api.Operator, Id: "carry"}, {Kind: api.Upgrade, Id: "add"}, {Kind: "gift", Id: "add"}} {
		if res, _ := svc.BuyItem(ctx, gameapi.BuyItemRequestObject{Body: &purchase}); !is400(res) {
			test.Errorf("%+v: %T", purchase, res)
		}
	}
	for _, count := range []int32{0, 101} {
		if res, _ := svc.GetLeaderboard(ctx, gameapi.GetLeaderboardRequestObject{Params: gameapi.GetLeaderboardParams{Limit: &count}}); !is400(res) {
			test.Errorf("limit %d: %T", count, res)
		}
	}
}

func is400(res any) bool {
	switch res.(type) {
	case gameapi.PressEquals400ApplicationProblemPlusJSONResponse, gameapi.BuyItem400ApplicationProblemPlusJSONResponse,
		gameapi.GetLeaderboard400ApplicationProblemPlusJSONResponse:
		return true
	}
	return false
}

// clock is a settable time for a Service.
type clock struct{ current time.Time }

func (clk *clock) now() time.Time { return clk.current }

func newService(test *testing.T) (*Service, *clock) {
	test.Helper()
	svc := New(migratedPool(test), bigArith{}, defaults{}, slog.New(slog.DiscardHandler))
	clk := &clock{t0}
	svc.SetClock(clk.now)
	return svc, clk
}

func user(id, name string) context.Context {
	return auth.WithUser(context.Background(), auth.User{ID: id, Name: name})
}

func TestPlay(test *testing.T) {
	svc, clk := newService(test)
	ctx := user("u1", "ada")

	reply, err := svc.GetGame(ctx, gameapi.GetGameRequestObject{})
	if err != nil {
		test.Fatal(err)
	}
	st := api.GameState(reply.(gameapi.GetGame200JSONResponse))
	if st.Balance.Display == "" || st.Multiplier.Mantissa != 1 || len(st.Operators) != len(Operators) || len(st.Upgrades) != len(Upgrades) {
		test.Fatalf("new game %+v", st)
	}

	clk.current = t0.Add(time.Second)
	pr, err := svc.PressEquals(ctx, gameapi.PressEqualsRequestObject{Body: &api.PressRequest{Count: 25}})
	if err != nil {
		test.Fatal(err)
	}
	res := pr.(gameapi.PressEquals200JSONResponse)
	if res.Accepted != 20 || res.Game.Balance.Mantissa != 2 || res.Game.Balance.Exponent != 1 {
		test.Fatalf("press: accepted %d, balance %+v", res.Accepted, res.Game.Balance)
	}

	bought, err := svc.BuyItem(ctx, gameapi.BuyItemRequestObject{Body: &api.PurchaseRequest{Kind: api.Operator, Id: "add"}})
	if err != nil {
		test.Fatal(err)
	}
	st = api.GameState(bought.(gameapi.BuyItem200JSONResponse))
	if st.Operators[0].Owned != 1 || st.Balance.Mantissa != 1 || st.Balance.Exponent != 1 {
		test.Fatalf("after buying an adder: %+v %+v", st.Operators[0], st.Balance)
	}

	// Ten seconds away pay 5 digits at full rate.
	clk.current = clk.current.Add(10 * time.Second)
	reply, _ = svc.GetGame(ctx, gameapi.GetGameRequestObject{})
	if st := api.GameState(reply.(gameapi.GetGame200JSONResponse)); st.Balance.Mantissa != 1.5 || st.Balance.Exponent != 1 {
		test.Errorf("after 10 s: %+v", st.Balance)
	}

	bought, _ = svc.BuyItem(ctx, gameapi.BuyItemRequestObject{Body: &api.PurchaseRequest{Kind: api.Operator, Id: "adr"}})
	if _, ok := bought.(gameapi.BuyItem409ApplicationProblemPlusJSONResponse); !ok {
		test.Errorf("buying an undiscovered operator: %T", bought)
	}
	ref, _ := svc.RefactorGame(ctx, gameapi.RefactorGameRequestObject{})
	if _, ok := ref.(gameapi.RefactorGame409ApplicationProblemPlusJSONResponse); !ok {
		test.Errorf("early refactor: %T", ref)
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

func TestCreditIsIdempotent(test *testing.T) {
	svc, _ := newService(test)
	ctx := context.Background()
	attrs, data := event("u2", "42")
	for idx, want := range []string{outcomeCredited, outcomeDuplicate, outcomeDuplicate} {
		if got, err := svc.credit(ctx, attrs, data); got != want || err != nil {
			test.Fatalf("delivery %d: %s %v, want %s", idx+1, got, err, want)
		}
	}
	res, err := svc.GetGame(user("u2", "bo"), gameapi.GetGameRequestObject{})
	if err != nil {
		test.Fatal(err)
	}
	st := api.GameState(res.(gameapi.GetGame200JSONResponse))
	// max(0 + 10×2, 25) × 2 for exact = 50, once.
	if st.Calculations != 1 || st.Balance.Mantissa != 5 || st.Balance.Exponent != 1 {
		test.Errorf("after a duplicated event: calculations %d, balance %+v", st.Calculations, st.Balance)
	}
	if len(st.Achievements) != 2 || st.Achievements[0].Title == "" {
		test.Errorf("achievements %+v", st.Achievements)
	}

	if got, err := svc.credit(ctx, map[string]string{"event_id": uuid.NewV7().String(), "type": "Other"}, data); got != outcomeRejected || !errors.Is(err, events.ErrUnknownType) {
		test.Errorf("unknown type: %s %v", got, err)
	}
}

func TestLeaderboard(test *testing.T) {
	svc, _ := newService(test)
	ctx := context.Background()
	// u3 has played only through events: no username, so not listed.
	for _, userID := range []string{"u1", "u2", "u3"} {
		attrs, data := event(userID, "1")
		if _, err := svc.credit(ctx, attrs, data); err != nil {
			test.Fatal(err)
		}
	}
	attrs, data := event("u2", "12345678901234567890")
	if _, err := svc.credit(ctx, attrs, data); err != nil {
		test.Fatal(err)
	}
	for id, name := range map[string]string{"u1": "ada", "u2": "bo"} {
		if _, err := svc.GetGame(user(id, name), gameapi.GetGameRequestObject{}); err != nil {
			test.Fatal(err)
		}
	}
	res, err := svc.GetLeaderboard(user("u1", "ada"), gameapi.GetLeaderboardRequestObject{})
	if err != nil {
		test.Fatal(err)
	}
	entry := res.(gameapi.GetLeaderboard200JSONResponse).Entries
	if len(entry) != 2 || entry[0].Username != "bo" || entry[0].Rank != 1 || entry[1].Username != "ada" || entry[1].TotalProduced.Display == "" {
		test.Errorf("leaderboard %+v", entry)
	}
}

// failingArith is bigArith whose Mul fails with err.
type failingArith struct {
	bigArith
	err error
}

func (arith failingArith) Mul(Amount, Amount) (Amount, error) { return Amount{}, arith.err }

// A permanent magnitude error drops the event; any other is retried.
func TestCreditArithmeticErrors(test *testing.T) {
	pool := migratedPool(test)
	for _, tt := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("%w: out of range", ErrArithmetic), outcomeRejected},
		{errors.New("magnitude wasm trapped"), outcomeFailed},
	} {
		svc := New(pool, failingArith{err: tt.err}, defaults{}, slog.New(slog.DiscardHandler))
		svc.SetClock(func() time.Time { return t0 })
		attrs, data := event("u9", "42") // exact: the bonus is doubled with Mul
		if got, err := svc.credit(context.Background(), attrs, data); got != tt.want || !errors.Is(err, tt.err) {
			test.Errorf("%v: %s %v, want %s", tt.err, got, err, tt.want)
		}
	}
}

// Two purchases at once for one player: the row lock lets only one spend
// the balance.
func TestConcurrentPurchases(test *testing.T) {
	svc, clk := newService(test)
	ctx := user("u1", "ada")
	if _, err := svc.GetGame(ctx, gameapi.GetGameRequestObject{}); err != nil {
		test.Fatal(err)
	}
	clk.current = t0.Add(time.Second)
	if _, err := svc.PressEquals(ctx, gameapi.PressEqualsRequestObject{Body: &api.PressRequest{Count: 10}}); err != nil {
		test.Fatal(err)
	}
	// 10 digits: exactly one adder.
	var (
		wg    sync.WaitGroup
		start = make(chan struct{})
		got   [2]gameapi.BuyItemResponseObject
		errs  [2]error
	)
	for idx := range got {
		wg.Go(func() {
			<-start
			got[idx], errs[idx] = svc.BuyItem(ctx, gameapi.BuyItemRequestObject{Body: &api.PurchaseRequest{Kind: api.Operator, Id: "add"}})
		})
	}
	close(start)
	wg.Wait()
	bought, refused := 0, 0
	for idx, res := range got {
		if errs[idx] != nil {
			test.Fatal(errs[idx])
		}
		switch res.(type) {
		case gameapi.BuyItem200JSONResponse:
			bought++
		case gameapi.BuyItem409ApplicationProblemPlusJSONResponse:
			refused++
		}
	}
	res, err := svc.GetGame(ctx, gameapi.GetGameRequestObject{})
	if err != nil {
		test.Fatal(err)
	}
	st := api.GameState(res.(gameapi.GetGame200JSONResponse))
	if bought != 1 || refused != 1 || st.Operators[0].Owned != 1 || st.Balance.Mantissa != 0 {
		test.Errorf("bought %d, refused %d, owned %d, balance %+v", bought, refused, st.Operators[0].Owned, st.Balance)
	}
}

// Zero totals rank last even below a total under one; equal exponents rank
// by mantissa.
func TestLeaderboardOrder(test *testing.T) {
	svc, _ := newService(test)
	for _, player := range []struct {
		name     string
		mantissa float64
		exponent int32
	}{{"zero", 0, 0}, {"tiny", 5, -3}, {"two", 2, 3}, {"nine", 9, 3}, {"ten", 1, 4}} {
		if _, err := svc.GetGame(user("id-"+player.name, player.name), gameapi.GetGameRequestObject{}); err != nil {
			test.Fatal(err)
		}
		if _, err := svc.pool.Exec(context.Background(),
			"UPDATE game.players SET total_mantissa = $1, total_exponent = $2 WHERE user_id = $3", player.mantissa, player.exponent, "id-"+player.name); err != nil {
			test.Fatal(err)
		}
	}
	res, err := svc.GetLeaderboard(user("id-zero", "zero"), gameapi.GetLeaderboardRequestObject{})
	if err != nil {
		test.Fatal(err)
	}
	var names []string
	for _, entry := range res.(gameapi.GetLeaderboard200JSONResponse).Entries {
		names = append(names, entry.Username)
	}
	if want := []string{"ten", "nine", "two", "tiny", "zero"}; !slices.Equal(names, want) {
		test.Errorf("order %v, want %v", names, want)
	}
}

func balance(ctx context.Context, test *testing.T, svc *Service) api.Amount {
	test.Helper()
	res, err := svc.GetGame(ctx, gameapi.GetGameRequestObject{})
	if err != nil {
		test.Fatal(err)
	}
	return api.GameState(res.(gameapi.GetGame200JSONResponse)).Balance
}

// Reads settle but are not presence; a press is.
func TestPresence(test *testing.T) {
	svc, clk := newService(test)
	ctx := user("u1", "ada")
	balance(ctx, test, svc) // a new game, with no presses saved up yet
	clk.current = t0.Add(time.Second)
	if _, err := svc.PressEquals(ctx, gameapi.PressEqualsRequestObject{Body: &api.PressRequest{Count: 10}}); err != nil {
		test.Fatal(err)
	}
	if _, err := svc.BuyItem(ctx, gameapi.BuyItemRequestObject{Body: &api.PurchaseRequest{Kind: api.Operator, Id: "add"}}); err != nil {
		test.Fatal(err)
	}
	// Ten minutes of an open tab polling every 2 s: 60 s full, 540 s half.
	for range 300 {
		clk.current = clk.current.Add(2 * time.Second)
		balance(ctx, test, svc)
	}
	if bal := balance(ctx, test, svc); bal.Mantissa != 1.65 || bal.Exponent != 2 {
		test.Errorf("after 10 min of polling: %+v, want 165", bal)
	}
	// A press restarts the full-rate window: 1.025 for the press (1 + 5% of
	// 0.5 a second), 30 for the minute.
	if _, err := svc.PressEquals(ctx, gameapi.PressEqualsRequestObject{Body: &api.PressRequest{Count: 1}}); err != nil {
		test.Fatal(err)
	}
	clk.current = clk.current.Add(time.Minute)
	if bal := balance(ctx, test, svc); bal.Mantissa != 1.96025 || bal.Exponent != 2 {
		test.Errorf("a minute after a press: %+v, want 196.025", bal)
	}
}

// The state names the rate that applies now: full, half, then nothing.
func TestStateRateNow(test *testing.T) {
	svc, clk := newService(test)
	ctx := user("u1", "ada")
	read := func() api.GameState {
		res, err := svc.GetGame(ctx, gameapi.GetGameRequestObject{})
		if err != nil {
			test.Fatal(err)
		}
		return api.GameState(res.(gameapi.GetGame200JSONResponse))
	}
	read()
	clk.current = t0.Add(time.Second)
	if _, err := svc.PressEquals(ctx, gameapi.PressEqualsRequestObject{Body: &api.PressRequest{Count: 20}}); err != nil {
		test.Fatal(err)
	}
	if _, err := svc.BuyItem(ctx, gameapi.BuyItemRequestObject{Body: &api.PurchaseRequest{Kind: api.Operator, Id: "add"}}); err != nil {
		test.Fatal(err)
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
		clk.current = t0.Add(time.Second + tt.after)
		st := read()
		if st.Presence != tt.presence || st.Rate.Display != "5.000e-1" || st.RateNow.Display != tt.rate {
			test.Errorf("after %v: presence %s, rate %s, rate_now %s; want %s and %s", tt.after, st.Presence, st.Rate.Display, st.RateNow.Display, tt.presence, tt.rate)
		}
	}
	if _, err := svc.PressEquals(ctx, gameapi.PressEqualsRequestObject{Body: &api.PressRequest{Count: 1}}); err != nil {
		test.Fatal(err)
	}
	if st := read(); st.Presence != api.Active || st.RateNow.Display != "5.000e-1" {
		test.Errorf("after a press: %s, %s", st.Presence, st.RateNow.Display)
	}
}

// Beyond the allowance a calculation counts and earns achievements but pays
// nothing; a redelivered event is still a duplicate.
func TestCreditAllowance(test *testing.T) {
	svc, clk := newService(test)
	ctx := context.Background()
	var last [2]any
	for range bonusBurst + 3 {
		attrs, data := event("u3", "42") // 50 each when paid
		if got, err := svc.credit(ctx, attrs, data); got != outcomeCredited || err != nil {
			test.Fatalf("%s %v", got, err)
		}
		last = [2]any{attrs, data}
	}
	if got, _ := svc.credit(ctx, last[0].(map[string]string), last[1].([]byte)); got != outcomeDuplicate {
		test.Errorf("redelivered: %s", got)
	}
	res, err := svc.GetGame(user("u3", "cy"), gameapi.GetGameRequestObject{})
	if err != nil {
		test.Fatal(err)
	}
	st := api.GameState(res.(gameapi.GetGame200JSONResponse))
	if st.Calculations != bonusBurst+3 || st.Balance.Mantissa != 6 || st.Balance.Exponent != 2 {
		test.Errorf("calculations %d, balance %+v; want %d and 600", st.Calculations, st.Balance, bonusBurst+3)
	}
	if len(st.Achievements) < 3 { // first, exact, ten calculations
		test.Errorf("achievements %+v", st.Achievements)
	}
	// 5 s later one more is paid.
	clk.current = t0.Add(bonusEvery)
	attrs, data := event("u3", "42")
	if _, err := svc.credit(ctx, attrs, data); err != nil {
		test.Fatal(err)
	}
	if bal := balance(user("u3", "cy"), test, svc); bal.Mantissa != 6.5 || bal.Exponent != 2 {
		test.Errorf("5 s later: %+v, want 650", bal)
	}
}

// eventAt is event for a calculation made at created.
func eventAt(userID, result string, created time.Time) (map[string]string, []byte) {
	attrs, _ := event(userID, result)
	data, err := events.Encode(events.CalculationPerformed{
		ID: uuid.NewV7(), UserID: userID, Expression: result, Canonical: result, Result: result,
		Exact: true, AngleUnit: "radians", Precision: 20, CreatedAt: created,
	})
	if err != nil {
		panic(err)
	}
	return attrs, data
}

// A removal deletes the player and their achievements, takes them off the
// leaderboard, and holds against a late event for an earlier calculation.
func TestRemoveGame(test *testing.T) {
	svc, _ := newService(test)
	ctx := user("u1", "ada")
	attrs, data := event("u1", "42")
	if _, err := svc.credit(context.Background(), attrs, data); err != nil {
		test.Fatal(err)
	}
	if _, err := svc.GetGame(ctx, gameapi.GetGameRequestObject{}); err != nil {
		test.Fatal(err)
	}
	// Twice: a repeat is safe.
	for range 2 {
		res, err := svc.RemoveGame(ctx, gameapi.RemoveGameRequestObject{})
		if _, ok := res.(gameapi.RemoveGame204Response); !ok || err != nil {
			test.Fatalf("remove: %T %v", res, err)
		}
	}
	var players, achievements int
	if err := svc.pool.QueryRow(context.Background(),
		`SELECT (SELECT count(*) FROM game.players WHERE user_id = 'u1'), (SELECT count(*) FROM game.achievements WHERE user_id = 'u1')`).Scan(&players, &achievements); err != nil {
		test.Fatal(err)
	}
	if players != 0 || achievements != 0 {
		test.Fatalf("after removal: %d players, %d achievements", players, achievements)
	}
	board, err := svc.GetLeaderboard(user("u2", "bo"), gameapi.GetLeaderboardRequestObject{})
	if err != nil {
		test.Fatal(err)
	}
	if entries := board.(gameapi.GetLeaderboard200JSONResponse).Entries; len(entries) != 0 {
		test.Errorf("leaderboard after removal: %+v", entries)
	}

	// An event for a calculation made before the removal, first delivered now.
	attrs, data = event("u1", "7")
	if got, err := svc.credit(context.Background(), attrs, data); got != outcomeRemoved || err != nil {
		test.Fatalf("late event: %s %v, want %s", got, err, outcomeRemoved)
	}
	if err := svc.pool.QueryRow(context.Background(), `SELECT count(*) FROM game.players WHERE user_id = 'u1'`).Scan(&players); err != nil {
		test.Fatal(err)
	}
	if players != 0 {
		test.Fatal("a late event made the player again")
	}

	// Opening the game starts from zero; a later calculation counts again.
	res, err := svc.GetGame(ctx, gameapi.GetGameRequestObject{})
	if err != nil {
		test.Fatal(err)
	}
	if st := api.GameState(res.(gameapi.GetGame200JSONResponse)); st.Calculations != 0 || st.Balance.Mantissa != 0 || len(st.Achievements) != 0 {
		test.Errorf("new game after removal: %+v", st)
	}
	attrs, data = eventAt("u1", "7", time.Now().Add(time.Minute))
	if got, err := svc.credit(context.Background(), attrs, data); got != outcomeCredited || err != nil {
		test.Errorf("event after removal: %s %v", got, err)
	}
}
