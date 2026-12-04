package web

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	htmltemplate "html/template"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/api/configapi"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/problem"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/settings"
)

var (
	settingsWriter = &auth.User{ID: "user-1", Name: "demo", Token: "t", Roles: []string{settings.WriterRole}}
	settingsReader = &auth.User{ID: "user-2", Name: "other", Token: "t", Roles: []string{"default-roles-calculator"}}
)

// settingsServer is serverAs with the settings page on source.
func settingsServer(user *auth.User, source Settings) (http.Handler, *bytes.Buffer) {
	var logs bytes.Buffer
	mux := http.NewServeMux()
	handler := (&Handler{calc: &CalculatorMock{}, history: history(nil), logger: logging.New(&logs, logging.Options{Level: slog.LevelInfo})}).WithSettings(source)
	handler.session = func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
			if user != nil {
				req = req.WithContext(auth.WithUser(req.Context(), *user))
			}
			next.ServeHTTP(res, req)
		})
	}
	handler.Register(mux)
	return mux, &logs
}

// snapshot3 is version 3 with calculate.max_length stored as 8.
func snapshot3() configapi.Snapshot {
	vals := settings.Defaults().Values()
	vals["calculate.max_length"] = "8"
	return configapi.Snapshot{Version: 3, Settings: vals, Stored: []string{"calculate.max_length"}}
}

// configService answers reads with snap and records each change; update,
// when not nil, answers the change.
func configService(snap configapi.Snapshot, update func(configapi.SettingsChange) *configapi.UpdateSettingsResponse) *SettingsMock {
	return &SettingsMock{
		GetSettingsWithResponseFunc: func(context.Context, ...configapi.RequestEditorFn) (*configapi.GetSettingsResponse, error) {
			return &configapi.GetSettingsResponse{HTTPResponse: new(status(200)), JSON200: &snap}, nil
		},
		UpdateSettingsWithResponseFunc: func(_ context.Context, body configapi.UpdateSettingsJSONRequestBody, _ ...configapi.RequestEditorFn) (*configapi.UpdateSettingsResponse, error) {
			return update(body), nil
		},
	}
}

// htmxPost posts form to /web/settings as htmx does.
func htmxPost(handler http.Handler, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/web/settings", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestSettingsPage(test *testing.T) {
	handler, _ := settingsServer(settingsWriter, configService(snapshot3(), nil))
	rec := send(handler, http.MethodGet, "/settings", nil)
	want := []string{`<title>Settings · Over-engineered calculator</title>`, `href="/settings" aria-current="page"`,
		`Version <strong data-settings="version">3</strong>`, `hx-post="/web/settings"`, `hx-target="#settings"`}
	for _, setting := range settings.Catalogue() {
		want = append(want, `data-key="`+string(setting.Key)+`"`, `name="key" value="`+string(setting.Key)+`"`, escaped(setting.Doc))
	}
	expect(test, rec, http.StatusOK, want...)
	body := rec.Body.String()
	if inline.MatchString(body) {
		test.Errorf("the page has inline script or style: %s", inline.FindString(body))
	}
	// The stored key shows its value and can be reset; a default one cannot.
	stored := settingItem(test, body, "calculate.max_length")
	for _, str := range []string{`setting-stored`, `value="8"`, `Current <code>8</code>; default <code>1024</code>`, `Read by <span>calculate</span>.`} {
		if !strings.Contains(stored, str) {
			test.Errorf("calculate.max_length lacks %q:\n%s", str, stored)
		}
	}
	if strings.Contains(stored, "disabled") {
		test.Errorf("a stored key cannot be reset:\n%s", stored)
	}
	level := settingItem(test, body, "log_level")
	for _, str := range []string{`setting-default`, `value="info"`, `<span>gateway</span>, <span>calculate</span>`, `value="reset" class="secondary outline" disabled`} {
		if !strings.Contains(level, str) {
			test.Errorf("log_level lacks %q:\n%s", str, level)
		}
	}
}

// escaped is str as html/template writes it in text.
func escaped(str string) string {
	var out strings.Builder
	_ = htmltemplate.Must(htmltemplate.New("").Parse("{{.}}")).Execute(&out, str)
	return out.String()
}

// settingItem is the list item of key in a rendered settings list.
func settingItem(test *testing.T, body, key string) string {
	test.Helper()
	idx := strings.Index(body, `data-key="`+key+`"`)
	if idx < 0 {
		test.Fatalf("no row for %s", key)
	}
	end := strings.Index(body[idx:], "</li>")
	return body[idx : idx+end]
}

// The link shows only to a config writer; anyone else gets 403 on the
// page and on a change, and the config service is never asked.
func TestSettingsNeedTheRole(test *testing.T) {
	for _, tt := range []struct {
		name string
		user *auth.User
	}{{"anonymous", nil}, {"no role", settingsReader}} {
		test.Run(tt.name, func(test *testing.T) {
			cfg := configService(snapshot3(), nil)
			handler, _ := settingsServer(tt.user, cfg)
			expect(test, send(handler, http.MethodGet, "/settings", nil), http.StatusForbidden, settingsForbidden)
			expect(test, htmxPost(handler, url.Values{"key": {"log_level"}, "value": {"debug"}}), http.StatusForbidden, settingsForbidden)
			expect(test, send(handler, http.MethodPost, "/web/settings", url.Values{"key": {"log_level"}, "action": {"reset"}}), http.StatusForbidden, settingsForbidden)
			if count := len(cfg.GetSettingsWithResponseCalls()) + len(cfg.UpdateSettingsWithResponseCalls()); count != 0 {
				test.Errorf("config was called %d times", count)
			}
			if home := send(handler, http.MethodGet, "/", nil); strings.Contains(home.Body.String(), `href="/settings"`) {
				test.Error("the navigation links to the settings")
			}
		})
	}
	handler, _ := settingsServer(settingsWriter, configService(snapshot3(), nil))
	expect(test, send(handler, http.MethodGet, "/", nil), http.StatusOK, `<li><a href="/settings">Settings</a></li>`)
}

func TestChangeSetting(test *testing.T) {
	var got []configapi.SettingsChange
	answer := func(change configapi.SettingsChange) *configapi.UpdateSettingsResponse {
		got = append(got, change)
		snap := snapshot3()
		snap.Version = 4
		if val := change.Settings["calculate.max_length"]; val != nil {
			snap.Settings["calculate.max_length"] = *val
		} else {
			snap.Settings["calculate.max_length"], snap.Stored = "1024", []string{}
		}
		return &configapi.UpdateSettingsResponse{HTTPResponse: new(status(200)), JSON200: &snap}
	}
	handler, _ := settingsServer(settingsWriter, configService(snapshot3(), answer))

	rec := htmxPost(handler, url.Values{"key": {"calculate.max_length"}, "value": {"16"}, "action": {"set"}})
	expect(test, rec, http.StatusOK, `<div id="settings"`, `calculate.max_length is now 16, as version 4.`, `<strong data-settings="version">4</strong>`)
	if strings.Contains(rec.Body.String(), "<html") {
		test.Error("an htmx change answered the whole page")
	}
	rec = htmxPost(handler, url.Values{"key": {"calculate.max_length"}, "value": {"16"}, "action": {"reset"}})
	expect(test, rec, http.StatusOK, `calculate.max_length is back to its default 1024, as version 4.`)
	if item := settingItem(test, rec.Body.String(), "calculate.max_length"); !strings.Contains(item, "setting-default") || !strings.Contains(item, `value="1024"`) {
		test.Errorf("reset row:\n%s", item)
	}
	// Without htmx, the answer is the whole page.
	expect(test, send(handler, http.MethodPost, "/web/settings", url.Values{"key": {"calculate.max_length"}, "value": {"32"}}), http.StatusOK,
		`<html lang="en">`, `calculate.max_length is now 32`)

	if len(got) != 3 || *got[0].Settings["calculate.max_length"] != "16" || got[1].Settings["calculate.max_length"] != nil ||
		len(got[1].Settings) != 1 || *got[2].Settings["calculate.max_length"] != "32" {
		test.Fatalf("changes sent: %+v", got)
	}
}

// A value the config service refuses stays in its field with the reason
// next to it; the rest of the list is read again.
func TestChangeSettingRefused(test *testing.T) {
	cfg := configService(snapshot3(), func(configapi.SettingsChange) *configapi.UpdateSettingsResponse {
		issue := problem.ValidationProblem{Problem: problem.Problem{Status: 400, Detail: "the request is not valid"},
			Errors: []problem.FieldError{{Field: "settings.calculate.max_length", Detail: "must be an integer from 1 to 65536"}}}
		return &configapi.UpdateSettingsResponse{HTTPResponse: new(status(400)), ApplicationproblemJSON400: &issue}
	})
	handler, logs := settingsServer(settingsWriter, cfg)
	rec := htmxPost(handler, url.Values{"key": {"calculate.max_length"}, "value": {"0"}, "action": {"set"}})
	expect(test, rec, http.StatusBadRequest)
	item := settingItem(test, rec.Body.String(), "calculate.max_length")
	for _, str := range []string{`value="0"`, `aria-invalid="true"`, `aria-describedby="setting-calculate.max_length-error"`,
		`<small id="setting-calculate.max_length-error" class="setting-error problem">must be an integer from 1 to 65536</small>`,
		`Current <code>8</code>`} {
		if !strings.Contains(item, str) {
			test.Errorf("row lacks %q:\n%s", str, item)
		}
	}
	if strings.Contains(settingItem(test, rec.Body.String(), "log_level"), "aria-invalid") {
		test.Error("another row is marked invalid")
	}
	if len(cfg.GetSettingsWithResponseCalls()) != 1 {
		test.Error("the list was not read again")
	}
	if logs.Len() != 0 {
		test.Errorf("a 4xx was logged: %s", logs)
	}
}

func TestChangeSettingBadForm(test *testing.T) {
	cfg := configService(snapshot3(), nil)
	handler, _ := settingsServer(settingsWriter, cfg)
	expect(test, htmxPost(handler, url.Values{"key": {"nope"}, "value": {"1"}}), http.StatusBadRequest, "There is no such setting.")
	expect(test, htmxPost(handler, url.Values{"key": {"log_level"}, "action": {"drop"}}), http.StatusBadRequest, "The action must be set or reset.")
	if len(cfg.UpdateSettingsWithResponseCalls()) != 0 {
		test.Error("config was called")
	}
}

// The role was lost, or the config service fails: the writer sees why, and
// only a failure is logged.
func TestChangeSettingFailures(test *testing.T) {
	forbidden := configService(snapshot3(), func(configapi.SettingsChange) *configapi.UpdateSettingsResponse {
		return &configapi.UpdateSettingsResponse{HTTPResponse: new(status(403)), ApplicationproblemJSON403: &api.Problem{Status: 403}}
	})
	handler, logs := settingsServer(settingsWriter, forbidden)
	expect(test, htmxPost(handler, url.Values{"key": {"log_level"}, "value": {"warn"}}), http.StatusForbidden, settingsForbidden)
	if logs.Len() != 0 {
		test.Errorf("a 403 was logged: %s", logs)
	}

	down := &SettingsMock{
		GetSettingsWithResponseFunc: func(context.Context, ...configapi.RequestEditorFn) (*configapi.GetSettingsResponse, error) {
			return nil, &url.Error{Op: "Get", URL: "http://config", Err: errors.New("connection refused")}
		},
		UpdateSettingsWithResponseFunc: func(context.Context, configapi.UpdateSettingsJSONRequestBody, ...configapi.RequestEditorFn) (*configapi.UpdateSettingsResponse, error) {
			return &configapi.UpdateSettingsResponse{HTTPResponse: new(status(500))}, nil
		},
	}
	handler, logs = settingsServer(settingsWriter, down)
	expect(test, send(handler, http.MethodGet, "/settings", nil), http.StatusServiceUnavailable, settingsFailed)
	expect(test, htmxPost(handler, url.Values{"key": {"log_level"}, "value": {"warn"}}), http.StatusInternalServerError, "The setting could not be changed.")
	if count := strings.Count(logs.String(), `"message":"request failed"`); count != 2 {
		test.Errorf("%d errors logged, want 2: %s", count, logs)
	}
}

// A change from another site is refused before it reaches the handler.
func TestChangeSettingCrossSite(test *testing.T) {
	cfg := configService(snapshot3(), nil)
	handler, _ := settingsServer(settingsWriter, cfg)
	req := httptest.NewRequest(http.MethodPost, "/web/settings", strings.NewReader("key=log_level&value=debug"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || len(cfg.UpdateSettingsWithResponseCalls()) != 0 {
		test.Fatalf("status %d, %d changes", rec.Code, len(cfg.UpdateSettingsWithResponseCalls()))
	}
}

func TestRealmRoles(test *testing.T) {
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"u","realm_access":{"roles":["offline_access","config-writer"]}}`))
	if got := realmRoles("h." + payload + ".sig"); !slices.Equal(got, []string{"offline_access", "config-writer"}) {
		test.Errorf("roles %v", got)
	}
	for _, bad := range []string{"", "opaque", "h.!!.s", "h." + base64.RawURLEncoding.EncodeToString([]byte("[]")) + ".s"} {
		if got := realmRoles(bad); got != nil {
			test.Errorf("%q: roles %v", bad, got)
		}
	}
}

// runtime is the gateway's settings source at a fixed snapshot.
type runtime struct{ snap *settings.Snapshot }

func (rt runtime) Snapshot() *settings.Snapshot { return rt.snap }

// The browser game gets game.mantissa_places from the page: the default
// without a source, the current value with one.
func TestGamePlaces(test *testing.T) {
	handler, _ := server(&CalculatorMock{}, history(nil))
	expect(test, send(handler, http.MethodGet, "/game", nil), http.StatusOK, `data-game-places="3"`)

	snap, err := settings.NewSnapshot(2, map[string]string{"game.mantissa_places": "5"})
	if err != nil {
		test.Fatal(err)
	}
	mux := http.NewServeMux()
	(&Handler{logger: slog.New(slog.DiscardHandler), session: func(next http.Handler) http.Handler { return next }}).
		WithRuntime(runtime{snap}).Register(mux)
	expect(test, send(mux, http.MethodGet, "/game", nil), http.StatusOK, `data-game-places="5"`)
}
