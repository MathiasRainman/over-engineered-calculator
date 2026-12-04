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

func change(test *testing.T, svc *Service, user *auth.User, values map[string]string) configapi.UpdateSettingsResponseObject {
	test.Helper()
	return changeRaw(test, svc, user, set(values))
}

// set is a change that sets every key of values.
func set(values map[string]string) map[string]*string {
	out := make(map[string]*string, len(values))
	for key, val := range values {
		out[key] = &val
	}
	return out
}

// changeRaw is change where a nil value unsets its key.
func changeRaw(test *testing.T, svc *Service, user *auth.User, body map[string]*string) configapi.UpdateSettingsResponseObject {
	test.Helper()
	ctx := test.Context()
	if user != nil {
		ctx = auth.WithUser(ctx, *user)
	}
	resp, err := svc.UpdateSettings(ctx, configapi.UpdateSettingsRequestObject{Body: &configapi.SettingsChange{Settings: body}})
	if err != nil {
		test.Fatal(err)
	}
	return resp
}

func snapshot(test *testing.T, svc *Service) configapi.GetSettings200JSONResponse {
	test.Helper()
	resp, err := svc.GetSettings(test.Context(), configapi.GetSettingsRequestObject{})
	if err != nil {
		test.Fatal(err)
	}
	return resp.(configapi.GetSettings200JSONResponse)
}

func TestSnapshotStartsAtDefaults(test *testing.T) {
	svc := New(migratedPool(test), slog.New(slog.NewTextHandler(io.Discard, nil)))
	got := snapshot(test, svc)
	if got.Version != 0 || got.Settings["log_level"] != "info" || got.Settings["calculate.max_length"] != "1024" {
		test.Fatalf("got %+v", got)
	}
}

// A change is the next version, in the log with who made it, and its event
// with the whole snapshot is in the outbox.
func TestChangeIsVersionedLoggedAndInTheOutbox(test *testing.T) {
	pool := migratedPool(test)
	svc := New(pool, slog.New(slog.NewTextHandler(io.Discard, nil)))
	r1 := change(test, svc, &writer, map[string]string{"calculate.max_length": "8", "log_level": "debug"})
	r2 := change(test, svc, &writer, map[string]string{"calculate.max_length": "9"})
	got1, ok1 := r1.(configapi.UpdateSettings200JSONResponse)
	got2, ok2 := r2.(configapi.UpdateSettings200JSONResponse)
	if !ok1 || !ok2 || got1.Version != 1 || got2.Version != 2 || got2.Settings["calculate.max_length"] != "9" || got2.Settings["log_level"] != "debug" {
		test.Fatalf("got %#v %#v", r1, r2)
	}
	if snap := snapshot(test, svc); snap.Version != 2 || len(snap.Settings) != len(got2.Settings) || snap.Settings["calculate.max_depth"] != "64" {
		test.Fatalf("snapshot %+v", snap)
	}

	var by, changed string
	if err := pool.QueryRow(test.Context(), `SELECT changed_by, settings::text FROM config.changes WHERE version = 2`).Scan(&by, &changed); err != nil {
		test.Fatal(err)
	}
	if by != "u-1" || changed != `{"calculate.max_length": "9"}` {
		test.Fatalf("log: %q %q", by, changed)
	}

	rows, err := configdb.New(pool).LockOutboxBatch(test.Context(), 10)
	if err != nil || len(rows) != 2 {
		test.Fatalf("outbox %v %v", rows, err)
	}
	_, ev, err := events.Decode(events.Attributes(rows[1].ID, rows[1].Type), rows[1].Payload)
	cc, ok := ev.(events.ConfigChanged)
	if err != nil || !ok || cc.Version != 2 || cc.Settings["log_level"] != "debug" || cc.Settings["calculate.max_length"] != "9" {
		test.Fatalf("event %#v %v", ev, err)
	}
}

// Unsetting a key removes its stored value in the same transaction and
// version as the rest of the change: it reads back as its default, is no
// longer stored, the log keeps it as null and the event holds the default.
func TestUnsetFollowsTheDefaultAgain(test *testing.T) {
	pool := migratedPool(test)
	svc := New(pool, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if got := snapshot(test, svc); len(got.Stored) != 0 {
		test.Fatalf("stored before any change: %v", got.Stored)
	}
	change(test, svc, &writer, map[string]string{"calculate.max_length": "8", "log_level": "debug"})
	if got := snapshot(test, svc); !slices.Equal(got.Stored, []string{"calculate.max_length", "log_level"}) {
		test.Fatalf("stored %v", got.Stored)
	}

	resp := changeRaw(test, svc, &writer, map[string]*string{"calculate.max_length": nil, "calculate.max_depth": new("10")})
	got, ok := resp.(configapi.UpdateSettings200JSONResponse)
	if !ok || got.Version != 2 || got.Settings["calculate.max_length"] != "1024" || got.Settings["calculate.max_depth"] != "10" ||
		!slices.Equal(got.Stored, []string{"calculate.max_depth", "log_level"}) {
		test.Fatalf("got %#v", resp)
	}
	if snap := snapshot(test, svc); snap.Version != 2 || snap.Settings["calculate.max_length"] != "1024" || !slices.Equal(snap.Stored, got.Stored) {
		test.Fatalf("snapshot %+v", snap)
	}
	var changed string
	if err := pool.QueryRow(test.Context(), `SELECT settings::text FROM config.changes WHERE version = 2`).Scan(&changed); err != nil {
		test.Fatal(err)
	}
	if changed != `{"calculate.max_depth": "10", "calculate.max_length": null}` {
		test.Fatalf("log: %q", changed)
	}
	rows, err := configdb.New(pool).LockOutboxBatch(test.Context(), 10)
	if err != nil || len(rows) != 2 {
		test.Fatalf("outbox %v %v", rows, err)
	}
	_, ev, err := events.Decode(events.Attributes(rows[1].ID, rows[1].Type), rows[1].Payload)
	if cc, ok := ev.(events.ConfigChanged); err != nil || !ok || cc.Version != 2 || cc.Settings["calculate.max_length"] != "1024" {
		test.Fatalf("event %#v %v", ev, err)
	}

	// A key with nothing stored may be unset too; it is still a version.
	if got, ok := changeRaw(test, svc, &writer, map[string]*string{"calculate.max_length": nil}).(configapi.UpdateSettings200JSONResponse); !ok || got.Version != 3 {
		test.Fatalf("unset of an unset key: %#v", got)
	}
	// Unsetting an unknown key is refused like setting one.
	resp = changeRaw(test, svc, &writer, map[string]*string{"nope": nil})
	if _, ok := resp.(configapi.UpdateSettings400ApplicationProblemPlusJSONResponse); !ok {
		test.Fatalf("unknown key: %#v", resp)
	}
}

// Concurrent changes get distinct versions without gaps.
func TestConcurrentChanges(test *testing.T) {
	svc := New(migratedPool(test), slog.New(slog.NewTextHandler(io.Discard, nil)))
	var wg sync.WaitGroup
	for range 8 {
		// test.Fatal must not be called from another goroutine.
		wg.Go(func() {
			resp, err := svc.UpdateSettings(auth.WithUser(test.Context(), writer), configapi.UpdateSettingsRequestObject{
				Body: &configapi.SettingsChange{Settings: set(map[string]string{"calculate.max_depth": "10"})},
			})
			if _, ok := resp.(configapi.UpdateSettings200JSONResponse); err != nil || !ok {
				test.Errorf("change: %#v %v", resp, err)
			}
		})
	}
	wg.Wait()
	if version := snapshot(test, svc).Version; version != 8 {
		test.Fatalf("version %d, want 8", version)
	}
}

func TestChangeIsRefused(test *testing.T) {
	pool := migratedPool(test)
	svc := New(pool, slog.New(slog.NewTextHandler(io.Discard, nil)))
	reader := auth.User{ID: "u-2", Name: "bob", Roles: []string{"default-roles-calculator"}}

	if _, ok := change(test, svc, nil, map[string]string{"log_level": "debug"}).(configapi.UpdateSettings401ApplicationProblemPlusJSONResponse); !ok {
		test.Error("anonymous: not a 401")
	}
	if _, ok := change(test, svc, &reader, map[string]string{"log_level": "debug"}).(configapi.UpdateSettings403ApplicationProblemPlusJSONResponse); !ok {
		test.Error("no role: not a 403")
	}
	resp := change(test, svc, &writer, map[string]string{"log_level": "loud", "calculate.max_length": "8", "nope": "1"})
	bad, ok := resp.(configapi.UpdateSettings400ApplicationProblemPlusJSONResponse)
	if !ok {
		test.Fatalf("bad values: %#v", resp)
	}
	buf, _ := json.Marshal(api.ValidationProblem(bad.ValidationErrorApplicationProblemPlusJSONResponse))
	var problem struct {
		Status int `json:"status"`
		Errors []struct {
			Field string `json:"field"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(buf, &problem); err != nil || problem.Status != http.StatusBadRequest || len(problem.Errors) != 2 || problem.Errors[0].Field != "settings.log_level" || problem.Errors[1].Field != "settings.nope" {
		test.Fatalf("problem %s", buf)
	}
	if version := snapshot(test, svc).Version; version != 0 {
		test.Fatalf("a refused change was stored: version %d", version)
	}
}

func TestReadyz(test *testing.T) {
	pool := migratedPool(test)
	svc := New(pool, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if resp, _ := svc.GetReadyz(test.Context(), configapi.GetReadyzRequestObject{}); resp != (configapi.GetReadyz200JSONResponse{Status: "ok"}) {
		test.Fatalf("ready %#v", resp)
	}
	pool.Close()
	ctx, cancel := context.WithCancel(test.Context())
	defer cancel()
	if _, ok := mustReadyz(ctx, test, svc).(configapi.GetReadyz503ApplicationProblemPlusJSONResponse); !ok {
		test.Fatal("not 503 with the pool closed")
	}
}

func mustReadyz(ctx context.Context, test *testing.T, svc *Service) configapi.GetReadyzResponseObject {
	test.Helper()
	resp, err := svc.GetReadyz(ctx, configapi.GetReadyzRequestObject{})
	if err != nil {
		test.Fatal(err)
	}
	return resp
}
