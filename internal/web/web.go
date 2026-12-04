// Package web serves the calculator, game and settings pages and the fragments htmx swaps into them.
package web

//go:generate go tool -modfile=../../tools/go.mod sqlc generate
//go:generate go tool -modfile=../../tools/go.mod moq -out mocks_test.go . Calculator History Game

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/api/calculateapi"
	"github.com/MathiasRainman/over-engineered-calculator/api/historyapi"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/problem"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/settings"
)

// Calculator is the part of the calculate client the page uses.
type Calculator interface {
	CreateCalculationWithResponse(ctx context.Context, body calculateapi.CreateCalculationJSONRequestBody, reqEditors ...calculateapi.RequestEditorFn) (*calculateapi.CreateCalculationResponse, error)
}

// History is the part of the history client the page uses.
type History interface {
	ListCalculationsWithResponse(ctx context.Context, params *historyapi.ListCalculationsParams, reqEditors ...historyapi.RequestEditorFn) (*historyapi.ListCalculationsResponse, error)
	ClearCalculationsWithResponse(ctx context.Context, reqEditors ...historyapi.RequestEditorFn) (*historyapi.ClearCalculationsResponse, error)
	GetCalculationWithResponse(ctx context.Context, id string, reqEditors ...historyapi.RequestEditorFn) (*historyapi.GetCalculationResponse, error)
}

const (
	historyLimit = 20
	// contentSecurityPolicy allows scripts, styles and requests from this origin only.
	contentSecurityPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; " +
		"connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'"
	calculateFailed = "The calculation could not be stored, so it was not done. Try again."
	historyFailed   = "The history could not be loaded."
	// pollFor is how long an in-flight row asks for its stored copy.
	pollFor = 30 * time.Second
	// stopPolling is the status htmx 2 reads as "stop polling".
	stopPolling = 286
)

var (
	//go:embed templates/*.html
	templateFS embed.FS
	//go:embed static/*.js static/*.css
	staticFS embed.FS

	templates = template.Must(template.New("").Funcs(template.FuncMap{"row": newRow, "lost": lostAt}).ParseFS(templateFS, "templates/*.html"))
)

// row is one history line; State is "", "in-flight" or "stored".
type row struct {
	C     api.Calculation
	State string
}

func newRow(c api.Calculation, state string) row { return row{C: c, State: state} }

// lostAt is the index of the step marked as where exactness was lost: the
// first inexact step of an inexact calculation, or -1.
func lostAt(c api.Calculation) int {
	if c.Exact {
		return -1
	}
	for i, s := range c.Steps {
		if !s.Exact {
			return i
		}
	}
	return -1
}

// Handler serves the page and its fragments.
type Handler struct {
	calc     Calculator
	history  History
	game     Game
	settings Settings // nil until WithSettings
	runtime  Runtime  // nil until WithRuntime: the catalogue's defaults
	sessions *Sessions
	session  func(http.Handler) http.Handler // puts the session's user in the context
	logger   *slog.Logger
}

// NewHandler returns a Handler that calculates with c, shows the history
// from h, keeps a logged-in player's game on g and logs in through s.
func NewHandler(c Calculator, h History, g Game, s *Sessions, logger *slog.Logger) *Handler {
	return &Handler{calc: c, history: h, game: g, sessions: s, session: s.Middleware, logger: logger}
}

// Register adds the routes to mux; a POST from another site is refused with 403.
func (h *Handler) Register(mux *http.ServeMux) {
	sameOrigin := http.NewCrossOriginProtection()
	route := func(pattern string, f http.Handler) {
		mux.Handle(pattern, secure(sameOrigin.Handler(f)))
	}
	route("GET /web/static/{file}", http.HandlerFunc(serveStatic))
	route("GET /auth/login", http.HandlerFunc(h.sessions.login))
	route("GET /auth/callback", http.HandlerFunc(h.sessions.callback))
	route("POST /auth/logout", http.HandlerFunc(h.sessions.logout))
	route("GET /{$}", h.session(h.page("home.html")))
	route("GET /game", h.session(h.page("game.html")))
	route("POST /web/calculate", h.session(http.HandlerFunc(h.calculate)))
	route("GET /web/history", h.session(http.HandlerFunc(h.listHistory)))
	route("GET /web/history/{id}", h.session(http.HandlerFunc(h.pollHistory)))
	route("POST /web/history/clear", h.session(http.HandlerFunc(h.clearHistory)))
	h.registerGame(route)
	h.registerSettings(route)
}

func secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

// page renders name with the newest history; a failed read shows in the history only.
func (h *Handler) page(name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v := view{Page: strings.TrimSuffix(name, ".html")}
		if _, ok := auth.UserFrom(r.Context()); ok && name == "home.html" {
			resp, err := h.history.ListCalculationsWithResponse(r.Context(), &historyapi.ListCalculationsParams{Limit: new(int32(historyLimit))})
			switch {
			case err != nil:
				h.logError(r, err)
				v.Problem = historyFailed
			case resp.JSON200 == nil:
				h.logError(r, fmt.Errorf("history answered %s", resp.Status()))
				v.Problem = historyFailed
			default:
				v.Items = resp.JSON200.Items
			}
		}
		h.render(w, r, http.StatusOK, name, v)
	}
}

func serveStatic(w http.ResponseWriter, r *http.Request) {
	name := "static/" + r.PathValue("file")
	if _, err := fs.Stat(staticFS, name); err != nil {
		problem.Write(w, r, http.StatusNotFound, "")
		return
	}
	http.ServeFileFS(w, r, staticFS, name)
}

// view is the data of every page and fragment.
type view struct {
	Page        string
	Calculation *api.Calculation
	Items       []api.Calculation
	Problem     string
	Mark        *marked
	User        *auth.User // nil when anonymous; set by render
	Writer      bool       // the user may change settings; set by render
	Places      int        // game.mantissa_places, for the browser game; set by render
	Settings    *settingsView
}

func (h *Handler) calculate(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			h.render(w, r, http.StatusRequestEntityTooLarge, "result.html", view{Problem: "The input is too long."})
			return
		}
		h.render(w, r, http.StatusBadRequest, "result.html", view{Problem: "The form could not be read."})
		return
	}
	req := calculateapi.CreateCalculationJSONRequestBody{Expression: r.PostForm.Get("expression")}
	switch unit := api.AngleUnit(strings.TrimSpace(r.PostForm.Get("angle_unit"))); {
	case unit == "":
	case unit.Valid():
		req.AngleUnit = &unit
	default:
		h.render(w, r, http.StatusBadRequest, "result.html", view{Problem: "Angle unit must be radians or degrees."})
		return
	}
	if s := strings.TrimSpace(r.PostForm.Get("precision")); s != "" {
		p, err := strconv.ParseInt(s, 10, 32)
		if err != nil {
			h.render(w, r, http.StatusBadRequest, "result.html", view{Problem: "Precision must be a whole number."})
			return
		}
		req.Precision = new(int32(p))
	}

	resp, err := h.calc.CreateCalculationWithResponse(r.Context(), req)
	switch {
	case err != nil:
		h.fail(w, r, err, 0, "result.html", calculateFailed)
	case resp.JSON201 != nil:
		h.render(w, r, http.StatusOK, "result.html", view{Calculation: resp.JSON201})
	case resp.ApplicationproblemJSON422 != nil:
		p := resp.ApplicationproblemJSON422
		m := markError(req.Expression, int(p.Position), int(p.Length))
		h.render(w, r, http.StatusUnprocessableEntity, "result.html", view{Problem: p.Detail, Mark: &m})
	case resp.ApplicationproblemJSON400 != nil:
		msg := resp.ApplicationproblemJSON400.Detail
		if errs := resp.ApplicationproblemJSON400.Errors; len(errs) > 0 {
			msg = errs[0].Field + " " + errs[0].Detail
		}
		h.render(w, r, http.StatusBadRequest, "result.html", view{Problem: msg})
	default:
		h.fail(w, r, fmt.Errorf("calculate answered %s", resp.Status()), resp.StatusCode(), "result.html", calculateFailed)
	}
}

func (h *Handler) listHistory(w http.ResponseWriter, r *http.Request) {
	if _, ok := auth.UserFrom(r.Context()); !ok {
		h.render(w, r, http.StatusOK, "history.html", view{})
		return
	}
	resp, err := h.history.ListCalculationsWithResponse(r.Context(), &historyapi.ListCalculationsParams{Limit: new(int32(historyLimit))})
	switch {
	case err != nil:
		h.fail(w, r, err, 0, "history.html", historyFailed)
	case resp.JSON200 == nil:
		h.fail(w, r, fmt.Errorf("history answered %s", resp.Status()), resp.StatusCode(), "history.html", historyFailed)
	default:
		h.render(w, r, http.StatusOK, "history.html", view{Items: resp.JSON200.Items})
	}
}

// pollHistory answers an in-flight row: its stored copy once history has it,
// otherwise 204 to poll again, or 286 to stop once created is pollFor old.
func (h *Handler) pollHistory(w http.ResponseWriter, r *http.Request) {
	if _, ok := auth.UserFrom(r.Context()); !ok {
		w.Header().Set("HX-Reswap", "none")
		w.WriteHeader(stopPolling)
		return
	}
	resp, err := h.history.GetCalculationWithResponse(r.Context(), r.PathValue("id"))
	switch {
	case err != nil:
		h.logError(r, err)
	case resp.JSON200 != nil:
		h.render(w, r, http.StatusOK, "row", newRow(*resp.JSON200, "stored"))
		return
	case resp.StatusCode() != http.StatusNotFound:
		h.logError(r, fmt.Errorf("history answered %s", resp.Status()))
	}
	created, err := time.Parse(time.RFC3339Nano, r.URL.Query().Get("created"))
	if err != nil || time.Since(created) > pollFor {
		w.Header().Set("HX-Reswap", "none")
		w.WriteHeader(stopPolling)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) clearHistory(w http.ResponseWriter, r *http.Request) {
	if _, ok := auth.UserFrom(r.Context()); !ok {
		h.render(w, r, http.StatusOK, "history.html", view{})
		return
	}
	resp, err := h.history.ClearCalculationsWithResponse(r.Context())
	switch {
	case err != nil:
		h.fail(w, r, err, 0, "history.html", "The history could not be cleared.")
	case resp.StatusCode() != http.StatusNoContent:
		h.fail(w, r, fmt.Errorf("history answered %s", resp.Status()), resp.StatusCode(), "history.html", "The history could not be cleared.")
	default:
		h.render(w, r, http.StatusOK, "history.html", view{})
	}
}

// fail logs err once and answers 503 when the service gave no answer or said
// it is unavailable (status), otherwise 500, without revealing err.
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error, status int, name, msg string) {
	h.logError(r, err)
	code := http.StatusInternalServerError
	if _, ok := errors.AsType[*url.Error](err); ok || status == http.StatusServiceUnavailable {
		code = http.StatusServiceUnavailable
	}
	h.render(w, r, code, name, view{Problem: msg})
}

func (h *Handler) logError(r *http.Request, err error) {
	h.logger.ErrorContext(r.Context(), "request failed", logging.KeyError, err.Error(), "route", r.Pattern)
}

// render executes into a buffer first, so a template error never sends half a page.
func (h *Handler) render(w http.ResponseWriter, r *http.Request, status int, name string, data any) {
	if v, ok := data.(view); ok {
		if u, ok := auth.UserFrom(r.Context()); ok {
			v.User = &u
			v.Writer = u.HasRole(settings.WriterRole)
		}
		snap := settings.Defaults()
		if h.runtime != nil {
			snap = h.runtime.Snapshot()
		}
		v.Places = snap.Int(settings.GameMantissaPlaces)
		data = v
	}
	var buf bytes.Buffer
	if err := templates.ExecuteTemplate(&buf, name, data); err != nil {
		h.logger.ErrorContext(r.Context(), "render template", logging.KeyError, err.Error(), "route", r.Pattern)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

// marked is an expression split around the part an error is about; Position counts code points from 1.
type marked struct {
	Before, Marked, After string
	Position              int
}

// markError splits s around the code points [pos, pos+length), clamped to s.
func markError(s string, pos, length int) marked {
	r := []rune(s)
	pos = min(max(pos, 0), len(r))
	end := min(max(pos+length, pos), len(r))
	return marked{Before: string(r[:pos]), Marked: string(r[pos:end]), After: string(r[end:]), Position: pos + 1}
}
