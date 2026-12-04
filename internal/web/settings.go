package web

//go:generate go tool -modfile=../../tools/go.mod moq -out settings_mock_test.go . Settings

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/MathiasRainman/over-engineered-calculator/api/configapi"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/settings"
)

// Settings is the part of the config client the settings page uses. The
// gateway reaches the config service over its contract with the user's
// token (ADR 0010); the config service checks the role again on a change.
type Settings interface {
	GetSettingsWithResponse(ctx context.Context, reqEditors ...configapi.RequestEditorFn) (*configapi.GetSettingsResponse, error)
	UpdateSettingsWithResponse(ctx context.Context, body configapi.UpdateSettingsJSONRequestBody, reqEditors ...configapi.RequestEditorFn) (*configapi.UpdateSettingsResponse, error)
}

const (
	settingsFailed    = "The settings could not be loaded from the config service."
	settingsForbidden = "Changing the runtime settings needs the role " + settings.WriterRole + "."
)

// WithSettings lets config writers read and change the runtime settings
// through source on /settings.
func (handler *Handler) WithSettings(source Settings) *Handler {
	handler.settings = source
	return handler
}

// Runtime is the gateway's own source of the current runtime settings, read
// once per page. The page passes game.mantissa_places to the browser game.
type Runtime interface {
	Snapshot() *settings.Snapshot
}

// WithRuntime makes the pages read their runtime settings from rt.
func (handler *Handler) WithRuntime(rt Runtime) *Handler {
	handler.runtime = rt
	return handler
}

// settingsView is the settings page's list: every setting of the catalogue
// with its current value, and the snapshot's version.
type settingsView struct {
	Version int64
	Rows    []settingRow
	Notice  string // what the last change did
}

// settingRow is one setting. Input is what the field shows: the current
// value, or the value just refused, whose reason is in Error.
type settingRow struct {
	Key, Doc, Default, Value, Input, Error string
	Services                               []string
	Stored                                 bool
}

func (handler *Handler) registerSettings(route func(string, http.Handler)) {
	route("GET /settings", handler.session(http.HandlerFunc(handler.settingsPage)))
	route("POST /web/settings", handler.session(http.HandlerFunc(handler.changeSetting)))
}

// realmRoles reads realm_access.roles from a session's access token without
// checking its signature: the token came straight from the issuer's token
// endpoint and is sealed in the session row, and the services check it again
// on every call (ADR 0007). The page uses the roles only to decide what to
// show; an unreadable token has none.
func realmRoles(access string) []string {
	parts := strings.Split(access, ".")
	if len(parts) != 3 {
		return nil
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil
	}
	var claims struct {
		RealmAccess struct {
			Roles []string `json:"roles"`
		} `json:"realm_access"`
	}
	if json.Unmarshal(payload, &claims) != nil {
		return nil
	}
	return claims.RealmAccess.Roles
}

// writer reports whether the request's user may change settings.
func writer(req *http.Request) bool {
	user, ok := auth.UserFrom(req.Context())
	return ok && user.HasRole(settings.WriterRole)
}

func (handler *Handler) settingsPage(res http.ResponseWriter, req *http.Request) {
	page := view{Page: "settings"}
	if !writer(req) {
		page.Problem = settingsForbidden
		handler.render(res, req, http.StatusForbidden, "settings.html", page)
		return
	}
	resp, err := handler.settings.GetSettingsWithResponse(req.Context())
	switch {
	case err != nil:
		handler.failSettings(res, req, err, 0, "settings.html", settingsFailed)
	case resp.JSON200 == nil:
		handler.failSettings(res, req, fmt.Errorf("config answered %s", resp.Status()), resp.StatusCode(), "settings.html", settingsFailed)
	default:
		page.Settings = newSettingsView(*resp.JSON200, "", refusal{})
		handler.render(res, req, http.StatusOK, "settings.html", page)
	}
}

// changeSetting sets one key to the form's value, or unsets it when the
// action is reset, and answers with the list, the whole page when the
// request does not come from htmx. A refused value stays in its field with
// the config service's reason next to it.
func (handler *Handler) changeSetting(res http.ResponseWriter, req *http.Request) {
	name := "settings-list"
	if req.Header.Get("HX-Request") != "true" {
		name = "settings.html"
	}
	if !writer(req) {
		handler.render(res, req, http.StatusForbidden, name, view{Page: "settings", Problem: settingsForbidden})
		return
	}
	if err := req.ParseForm(); err != nil {
		handler.render(res, req, http.StatusBadRequest, name, view{Page: "settings", Problem: "The form could not be read."})
		return
	}
	key, value := req.PostForm.Get("key"), req.PostForm.Get("value")
	if settings.Known(key) != nil {
		handler.render(res, req, http.StatusBadRequest, name, view{Page: "settings", Problem: "There is no such setting."})
		return
	}
	var change *string
	switch req.PostForm.Get("action") {
	case "reset":
	case "set", "":
		change = &value
	default:
		handler.render(res, req, http.StatusBadRequest, name, view{Page: "settings", Problem: "The action must be set or reset."})
		return
	}

	resp, err := handler.settings.UpdateSettingsWithResponse(req.Context(), configapi.SettingsChange{Settings: map[string]*string{key: change}})
	switch {
	case err != nil:
		handler.failSettings(res, req, err, 0, name, "The setting could not be changed: the config service did not answer.")
	case resp.JSON200 != nil:
		notice := fmt.Sprintf("%s is now %s, as version %d.", key, resp.JSON200.Settings[key], resp.JSON200.Version)
		if change == nil {
			notice = fmt.Sprintf("%s is back to its default %s, as version %d.", key, resp.JSON200.Settings[key], resp.JSON200.Version)
		}
		handler.render(res, req, http.StatusOK, name, view{Page: "settings", Settings: newSettingsView(*resp.JSON200, notice, refusal{})})
	case resp.ApplicationproblemJSON400 != nil:
		reason := resp.ApplicationproblemJSON400.Detail
		for _, fe := range resp.ApplicationproblemJSON400.Errors {
			if fe.Field == "settings."+key {
				reason = fe.Detail
			}
		}
		// The rest of the list is read again, so it shows the current state.
		cur, err := handler.settings.GetSettingsWithResponse(req.Context())
		switch {
		case err != nil:
			handler.failSettings(res, req, err, 0, name, settingsFailed)
		case cur.JSON200 == nil:
			handler.failSettings(res, req, fmt.Errorf("config answered %s", cur.Status()), cur.StatusCode(), name, settingsFailed)
		default:
			handler.render(res, req, http.StatusBadRequest, name, view{Page: "settings", Settings: newSettingsView(*cur.JSON200, "", refusal{key, value, reason})})
		}
	case resp.ApplicationproblemJSON401 != nil, resp.ApplicationproblemJSON403 != nil:
		// The session's token lost the role, or expired, since the page was shown.
		handler.render(res, req, http.StatusForbidden, name, view{Page: "settings", Problem: settingsForbidden})
	default:
		handler.failSettings(res, req, fmt.Errorf("config answered %s", resp.Status()), resp.StatusCode(), name, "The setting could not be changed.")
	}
}

// failSettings is fail for the settings page, which keeps its page name.
func (handler *Handler) failSettings(res http.ResponseWriter, req *http.Request, err error, status int, name, msg string) {
	handler.logError(req, err)
	code := http.StatusInternalServerError
	if _, ok := errors.AsType[*url.Error](err); ok || status == http.StatusServiceUnavailable {
		code = http.StatusServiceUnavailable
	}
	handler.render(res, req, code, name, view{Page: "settings", Problem: msg})
}

// refusal is a value the config service refused for key, and why.
type refusal struct{ key, value, reason string }

// newSettingsView lists the catalogue with the values of snap; the field of
// a refused key shows the refused value and the reason.
func newSettingsView(snap configapi.Snapshot, notice string, refused refusal) *settingsView {
	page := &settingsView{Version: snap.Version, Notice: notice}
	for _, setting := range settings.Catalogue() {
		key := string(setting.Key)
		value, ok := snap.Settings[key]
		if !ok {
			// The config service does not know the key yet: it holds no value.
			value = setting.Default
		}
		row := settingRow{Key: key, Doc: setting.Doc, Default: setting.Default, Value: value, Input: value,
			Services: setting.Services, Stored: slices.Contains(snap.Stored, key)}
		if key == refused.key {
			row.Input, row.Error = refused.value, refused.reason
		}
		page.Rows = append(page.Rows, row)
	}
	return page
}
