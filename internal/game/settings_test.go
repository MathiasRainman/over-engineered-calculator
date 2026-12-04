package game

import (
	"log/slog"
	"testing"
	"time"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/api/gameapi"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/settings"
)

// defaults is a settings source at the catalogue's defaults.
type defaults struct{}

func (defaults) Snapshot() *settings.Snapshot { return settings.Defaults() }

// source is a settings source a test changes, as a config change would.
type source struct{ snap *settings.Snapshot }

func (s *source) Snapshot() *settings.Snapshot { return s.snap }

func (s *source) set(t *testing.T, values map[string]string) {
	t.Helper()
	snap, err := settings.NewSnapshot(s.snap.Version()+1, values)
	if err != nil {
		t.Fatal(err)
	}
	s.snap = snap
}

// The catalogue's defaults are the rules of ADR 0008.
func TestRulesDefaults(t *testing.T) {
	want := rules{places: displayPlaces, fullRateFor: fullRateFor, awayCap: awayCap, bonusEvery: bonusEvery, bonusBurst: bonusBurst}
	if got := rulesFrom(settings.Defaults()); got != want {
		t.Errorf("defaults %+v, want %+v", got, want)
	}
}

func TestRulesFromSettings(t *testing.T) {
	s, err := settings.NewSnapshot(1, map[string]string{
		"game.mantissa_places": "5", "game.full_rate_seconds": "10", "game.away_cap_hours": "2",
		"game.bonus_every_seconds": "20", "game.bonus_burst": "3",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := rules{places: 5, fullRateFor: 10 * time.Second, awayCap: 2 * time.Hour, bonusEvery: 20 * time.Second, bonusBurst: 3}
	if got := rulesFrom(s); got != want {
		t.Errorf("rules %+v, want %+v", got, want)
	}
}

// A shorter full-rate window pays the rest of the time at half rate, and a
// smaller bonus allowance saves up less.
func TestChangedRules(t *testing.T) {
	c, p := newCalc(), newPlayer()
	c.rules.fullRateFor = 10 * time.Second
	p.Owned["add"] = 1 // 0.5 a second
	c.settle(p, t0.Add(30*time.Second))
	is(t, "10 s full, 20 s half", p.Balance, 10, 0)
	if got := c.presence(p, p.SettledAt); got != presenceIdle {
		t.Errorf("presence %s, want idle", got)
	}

	c.rules.bonusEvery, c.rules.bonusBurst = 20*time.Second, 3
	paid := 0
	for range 10 {
		if c.bonusAllowed(p, t0.Add(time.Hour)) {
			paid++
		}
	}
	if paid != 3 {
		t.Errorf("a burst paid %d, want 3", paid)
	}
	if c.bonusAllowed(p, t0.Add(time.Hour+19*time.Second)) || !c.bonusAllowed(p, t0.Add(time.Hour+20*time.Second)) {
		t.Error("want the next bonus 20 s later")
	}
}

// A change reaches the running service on its next request: the places of
// every display text, in the state and the leaderboard, and the full-rate
// window of a saved game.
func TestSettingsApplyWithoutRestart(t *testing.T) {
	src := &source{snap: settings.Defaults()}
	s := New(migratedPool(t), bigArith{}, src, slog.New(slog.DiscardHandler))
	clk := &clock{t0}
	s.SetClock(clk.now)
	ctx := user("u1", "ada")
	read := func() api.GameState {
		r, err := s.GetGame(ctx, gameapi.GetGameRequestObject{})
		if err != nil {
			t.Fatal(err)
		}
		return api.GameState(r.(gameapi.GetGame200JSONResponse))
	}
	board := func() string {
		r, err := s.GetLeaderboard(ctx, gameapi.GetLeaderboardRequestObject{})
		if err != nil {
			t.Fatal(err)
		}
		return r.(gameapi.GetLeaderboard200JSONResponse).Entries[0].TotalProduced.Display
	}

	read() // the new player is active from t0
	clk.t = t0.Add(30 * time.Second)
	st := read()
	if st.Multiplier.Display != "1.000e0" || st.Operators[0].Price.Display != "1.000e1" || st.Presence != api.Active || board() != "0.000e0" {
		t.Fatalf("defaults: %s, %s, %s, %s", st.Multiplier.Display, st.Operators[0].Price.Display, st.Presence, board())
	}

	src.set(t, map[string]string{"game.mantissa_places": "5", "game.full_rate_seconds": "10"})
	st = read()
	if st.Multiplier.Display != "1.00000e0" || st.Operators[0].Price.Display != "1.00000e1" || board() != "0.00000e0" {
		t.Errorf("5 places: %s, %s, %s", st.Multiplier.Display, st.Operators[0].Price.Display, board())
	}
	if st.Presence != api.Idle {
		t.Errorf("30 s after acting with a 10 s window: %s, want idle", st.Presence)
	}
}

// The catalogue refuses values out of the game's ranges, so a snapshot that
// holds one never reaches the service: its client keeps the last good one.
func TestSettingsOutOfRange(t *testing.T) {
	for _, kv := range [][2]string{
		{"game.mantissa_places", "21"}, {"game.mantissa_places", "-1"},
		{"game.full_rate_seconds", "9"}, {"game.full_rate_seconds", "601"},
		{"game.away_cap_hours", "0"}, {"game.away_cap_hours", "25"},
		{"game.bonus_every_seconds", "0"}, {"game.bonus_burst", "0"}, {"game.bonus_burst", "61"},
	} {
		if _, err := settings.NewSnapshot(1, map[string]string{kv[0]: kv[1]}); err == nil {
			t.Errorf("%s=%s accepted", kv[0], kv[1])
		}
	}
}
