package config

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"testing"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/api/configapi"
	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/config/configdb"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
)

var writer = auth.User{ID: "u-1", Name: "alice", Roles: []string{WriterRole}}

func change(t *testing.T, s *Service, u *auth.User, values map[string]string) configapi.UpdateSettingsResponseObject {
	t.Helper()
	return changeRaw(t, s, u, set(values))
}

// set is a change that sets every key of values.
func set(values map[string]string) map[string]*string {
	out := make(map[string]*string, len(values))
	for k, v := range values {
		out[k] = &v
	}
	return out
}

// changeRaw is change where a nil value unsets its key.
func changeRaw(t *testing.T, s *Service, u *auth.User, body map[string]*string) configapi.UpdateSettingsResponseObject {
	t.Helper()
	ctx := t.Context()
	if u != nil {
		ctx = auth.WithUser(ctx, *u)
	}
	resp, err := s.UpdateSettings(ctx, configapi.UpdateSettingsRequestObject{Body: &configapi.SettingsChange{Settings: body}})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func snapshot(t *testing.T, s *Service) configapi.GetSettings200JSONResponse {
	t.Helper()
	resp, err := s.GetSettings(t.Context(), configapi.GetSettingsRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	return resp.(configapi.GetSettings200JSONResponse)
}

func TestSnapshotStartsAtDefaults(t *testing.T) {
	s := New(migratedPool(t), slog.New(slog.NewTextHandler(io.Discard, nil)))
	got := snapshot(t, s)
	if got.Version != 0 || got.Settings["log_level"] != "info" || got.Settings["calculate.max_length"] != "1024" {
		t.Fatalf("got %+v", got)
	}
}

// A change is the next version, in the log with who made it, and its event
// with the whole snapshot is in the outbox.
func TestChangeIsVersionedLoggedAndInTheOutbox(t *testing.T) {
	pool := migratedPool(t)
	s := New(pool, slog.New(slog.NewTextHandler(io.Discard, nil)))
	r1 := change(t, s, &writer, map[string]string{"calculate.max_length": "8", "log_level": "debug"})
	r2 := change(t, s, &writer, map[string]string{"calculate.max_length": "9"})
	got1, ok1 := r1.(configapi.UpdateSettings200JSONResponse)
	got2, ok2 := r2.(configapi.UpdateSettings200JSONResponse)
	if !ok1 || !ok2 || got1.Version != 1 || got2.Version != 2 || got2.Settings["calculate.max_length"] != "9" || got2.Settings["log_level"] != "debug" {
		t.Fatalf("got %#v %#v", r1, r2)
	}
	if snap := snapshot(t, s); snap.Version != 2 || len(snap.Settings) != len(got2.Settings) || snap.Settings["calculate.max_depth"] != "64" {
		t.Fatalf("snapshot %+v", snap)
	}

	var by, changed string
	if err := pool.QueryRow(t.Context(), `SELECT changed_by, settings::text FROM config.changes WHERE version = 2`).Scan(&by, &changed); err != nil {
		t.Fatal(err)
	}
	if by != "u-1" || changed != `{"calculate.max_length": "9"}` {
		t.Fatalf("log: %q %q", by, changed)
	}

	rows, err := configdb.New(pool).LockOutboxBatch(t.Context(), 10)
	if err != nil || len(rows) != 2 {
		t.Fatalf("outbox %v %v", rows, err)
	}
	_, ev, err := events.Decode(events.Attributes(rows[1].ID, rows[1].Type), rows[1].Payload)
	cc, ok := ev.(events.ConfigChanged)
	if err != nil || !ok || cc.Version != 2 || cc.Settings["log_level"] != "debug" || cc.Settings["calculate.max_length"] != "9" {
		t.Fatalf("event %#v %v", ev, err)
	}
}

// Unsetting a key removes its stored value in the same transaction and
// version as the rest of the change: it reads back as its default, is no
// longer stored, the log keeps it as null and the event holds the default.
func TestUnsetFollowsTheDefaultAgain(t *testing.T) {
	pool := migratedPool(t)
	s := New(pool, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if got := snapshot(t, s); len(got.Stored) != 0 {
		t.Fatalf("stored before any change: %v", got.Stored)
	}
	change(t, s, &writer, map[string]string{"calculate.max_length": "8", "log_level": "debug"})
	if got := snapshot(t, s); !slices.Equal(got.Stored, []string{"calculate.max_length", "log_level"}) {
		t.Fatalf("stored %v", got.Stored)
	}

	resp := changeRaw(t, s, &writer, map[string]*string{"calculate.max_length": nil, "calculate.max_depth": new("10")})
	got, ok := resp.(configapi.UpdateSettings200JSONResponse)
	if !ok || got.Version != 2 || got.Settings["calculate.max_length"] != "1024" || got.Settings["calculate.max_depth"] != "10" ||
		!slices.Equal(got.Stored, []string{"calculate.max_depth", "log_level"}) {
		t.Fatalf("got %#v", resp)
	}
	if snap := snapshot(t, s); snap.Version != 2 || snap.Settings["calculate.max_length"] != "1024" || !slices.Equal(snap.Stored, got.Stored) {
		t.Fatalf("snapshot %+v", snap)
	}
	var changed string
	if err := pool.QueryRow(t.Context(), `SELECT settings::text FROM config.changes WHERE version = 2`).Scan(&changed); err != nil {
		t.Fatal(err)
	}
	if changed != `{"calculate.max_depth": "10", "calculate.max_length": null}` {
		t.Fatalf("log: %q", changed)
	}
	rows, err := configdb.New(pool).LockOutboxBatch(t.Context(), 10)
	if err != nil || len(rows) != 2 {
		t.Fatalf("outbox %v %v", rows, err)
	}
	_, ev, err := events.Decode(events.Attributes(rows[1].ID, rows[1].Type), rows[1].Payload)
	if cc, ok := ev.(events.ConfigChanged); err != nil || !ok || cc.Version != 2 || cc.Settings["calculate.max_length"] != "1024" {
		t.Fatalf("event %#v %v", ev, err)
	}

	// A key with nothing stored may be unset too; it is still a version.
	if got, ok := changeRaw(t, s, &writer, map[string]*string{"calculate.max_length": nil}).(configapi.UpdateSettings200JSONResponse); !ok || got.Version != 3 {
		t.Fatalf("unset of an unset key: %#v", got)
	}
	// Unsetting an unknown key is refused like setting one.
	resp = changeRaw(t, s, &writer, map[string]*string{"nope": nil})
	if _, ok := resp.(configapi.UpdateSettings400ApplicationProblemPlusJSONResponse); !ok {
		t.Fatalf("unknown key: %#v", resp)
	}
}

// Concurrent changes get distinct versions without gaps.
func TestConcurrentChanges(t *testing.T) {
	s := New(migratedPool(t), slog.New(slog.NewTextHandler(io.Discard, nil)))
	var wg sync.WaitGroup
	for range 8 {
		// t.Fatal must not be called from another goroutine.
		wg.Go(func() {
			resp, err := s.UpdateSettings(auth.WithUser(t.Context(), writer), configapi.UpdateSettingsRequestObject{
				Body: &configapi.SettingsChange{Settings: set(map[string]string{"calculate.max_depth": "10"})},
			})
			if _, ok := resp.(configapi.UpdateSettings200JSONResponse); err != nil || !ok {
				t.Errorf("change: %#v %v", resp, err)
			}
		})
	}
	wg.Wait()
	if v := snapshot(t, s).Version; v != 8 {
		t.Fatalf("version %d, want 8", v)
	}
}

func TestChangeIsRefused(t *testing.T) {
	pool := migratedPool(t)
	s := New(pool, slog.New(slog.NewTextHandler(io.Discard, nil)))
	reader := auth.User{ID: "u-2", Name: "bob", Roles: []string{"default-roles-calculator"}}

	if _, ok := change(t, s, nil, map[string]string{"log_level": "debug"}).(configapi.UpdateSettings401ApplicationProblemPlusJSONResponse); !ok {
		t.Error("anonymous: not a 401")
	}
	if _, ok := change(t, s, &reader, map[string]string{"log_level": "debug"}).(configapi.UpdateSettings403ApplicationProblemPlusJSONResponse); !ok {
		t.Error("no role: not a 403")
	}
	resp := change(t, s, &writer, map[string]string{"log_level": "loud", "calculate.max_length": "8", "nope": "1"})
	bad, ok := resp.(configapi.UpdateSettings400ApplicationProblemPlusJSONResponse)
	if !ok {
		t.Fatalf("bad values: %#v", resp)
	}
	b, _ := json.Marshal(api.ValidationProblem(bad.ValidationErrorApplicationProblemPlusJSONResponse))
	var p struct {
		Status int `json:"status"`
		Errors []struct {
			Field string `json:"field"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(b, &p); err != nil || p.Status != http.StatusBadRequest || len(p.Errors) != 2 || p.Errors[0].Field != "settings.log_level" || p.Errors[1].Field != "settings.nope" {
		t.Fatalf("problem %s", b)
	}
	if v := snapshot(t, s).Version; v != 0 {
		t.Fatalf("a refused change was stored: version %d", v)
	}
}

func TestReadyz(t *testing.T) {
	pool := migratedPool(t)
	s := New(pool, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if r, _ := s.GetReadyz(t.Context(), configapi.GetReadyzRequestObject{}); r != (configapi.GetReadyz200JSONResponse{Status: "ok"}) {
		t.Fatalf("ready %#v", r)
	}
	pool.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if _, ok := mustReadyz(ctx, t, s).(configapi.GetReadyz503ApplicationProblemPlusJSONResponse); !ok {
		t.Fatal("not 503 with the pool closed")
	}
}

func mustReadyz(ctx context.Context, t *testing.T, s *Service) configapi.GetReadyzResponseObject {
	t.Helper()
	r, err := s.GetReadyz(ctx, configapi.GetReadyzRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	return r
}
