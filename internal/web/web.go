// Package web serves the calculator, game, settings, dead-letters and remove-my-data pages and the fragments htmx swaps into them.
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
	Calculation api.Calculation
	State       string
}

func newRow(calc api.Calculation, state string) row { return row{Calculation: calc, State: state} }

// lostAt is the index of the step marked as where exactness was lost: the
// first inexact step of an inexact calculation, or -1.
func lostAt(calc api.Calculation) int {
	if calc.Exact {
		return -1
	}
	for idx, step := range calc.Steps {
		if !step.Exact {
			return idx
		}
	}
	return -1
}

// Handler serves the page and its fragments.
type Handler struct {
	calc        Calculator
	history     History
	game        Game
	settings    Settings    // nil until WithSettings
	deadLetters DeadLetters // nil until WithDeadLetters
	remover     Remover     // nil until WithRemover
	runtime     Runtime     // nil until WithRuntime: the catalogue's defaults
	sessions    *Sessions
	session     func(http.Handler) http.Handler // puts the session's user in the context
	logger      *slog.Logger
}

// NewHandler returns a Handler that calculates with calc, shows the history
// from hist, keeps a logged-in player's game on backend and logs in through sess.
func NewHandler(calc Calculator, hist History, backend Game, sess *Sessions, logger *slog.Logger) *Handler {
	return &Handler{calc: calc, history: hist, game: backend, sessions: sess, session: sess.Middleware, logger: logger}
}

// Register adds the routes to mux; a POST from another site is refused with 403.
func (handler *Handler) Register(mux *http.ServeMux) {
	sameOrigin := http.NewCrossOriginProtection()
	route := func(pattern string, next http.Handler) {
		mux.Handle(pattern, secure(sameOrigin.Handler(next)))
	}
	route("GET /web/static/{file}", http.HandlerFunc(serveStatic))
	route("GET /auth/login", http.HandlerFunc(handler.sessions.login))
	route("GET /auth/callback", http.HandlerFunc(handler.sessions.callback))
	route("POST /auth/logout", http.HandlerFunc(handler.sessions.logout))
	route("GET /{$}", handler.session(handler.page("home.html")))
	route("GET /game", handler.session(handler.page("game.html")))
	route("POST /web/calculate", handler.session(http.HandlerFunc(handler.calculate)))
	route("GET /web/history", handler.session(http.HandlerFunc(handler.listHistory)))
	route("GET /web/history/{id}", handler.session(http.HandlerFunc(handler.pollHistory)))
	route("POST /web/history/clear", handler.session(http.HandlerFunc(handler.clearHistory)))
	handler.registerGame(route)
	handler.registerSettings(route)
	handler.registerDeadLetters(route)
	handler.registerRemoval(route)
}

func secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
		res.Header().Set("Content-Security-Policy", contentSecurityPolicy)
		res.Header().Set("X-Content-Type-Options", "nosniff")
		res.Header().Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(res, req)
	})
}

// page renders name with the newest history; a failed read shows in the history only.
func (handler *Handler) page(name string) http.HandlerFunc {
	return func(res http.ResponseWriter, req *http.Request) {
		data := view{Page: strings.TrimSuffix(name, ".html")}
		if _, ok := auth.UserFrom(req.Context()); ok && name == "home.html" {
			resp, err := handler.history.ListCalculationsWithResponse(req.Context(), &historyapi.ListCalculationsParams{Limit: new(int32(historyLimit))})
			switch {
			case err != nil:
				handler.logError(req, err)
				data.Problem = historyFailed
			case resp.JSON200 == nil:
				handler.logError(req, fmt.Errorf("history answered %s", resp.Status()))
				data.Problem = historyFailed
			default:
				data.Items = resp.JSON200.Items
			}
		}
		handler.render(res, req, http.StatusOK, name, data)
	}
}

func serveStatic(res http.ResponseWriter, req *http.Request) {
	name := "static/" + req.PathValue("file")
	if _, err := fs.Stat(staticFS, name); err != nil {
		problem.Write(res, req, http.StatusNotFound, "")
		return
	}
	http.ServeFileFS(res, req, staticFS, name)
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
	Operator    bool       // the user may see dead letters; set by render
	Places      int        // game.mantissa_places, for the browser game; set by render
	Settings    *settingsView
	DeadLetters *deadLettersView
}

func (handler *Handler) calculate(res http.ResponseWriter, incoming *http.Request) {
	if err := incoming.ParseForm(); err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			handler.render(res, incoming, http.StatusRequestEntityTooLarge, "result.html", view{Problem: "The input is too long."})
			return
		}
		handler.render(res, incoming, http.StatusBadRequest, "result.html", view{Problem: "The form could not be read."})
		return
	}
	req := calculateapi.CreateCalculationJSONRequestBody{Expression: incoming.PostForm.Get("expression")}
	switch unit := api.AngleUnit(strings.TrimSpace(incoming.PostForm.Get("angle_unit"))); {
	case unit == "":
	case unit.Valid():
		req.AngleUnit = &unit
	default:
		handler.render(res, incoming, http.StatusBadRequest, "result.html", view{Problem: "Angle unit must be radians or degrees."})
		return
	}
	if text := strings.TrimSpace(incoming.PostForm.Get("precision")); text != "" {
		prec, err := strconv.ParseInt(text, 10, 32)
		if err != nil {
			handler.render(res, incoming, http.StatusBadRequest, "result.html", view{Problem: "Precision must be a whole number."})
			return
		}
		req.Precision = new(int32(prec))
	}

	resp, err := handler.calc.CreateCalculationWithResponse(incoming.Context(), req)
	switch {
	case err != nil:
		handler.fail(res, incoming, err, 0, "result.html", calculateFailed)
	case resp.JSON201 != nil:
		handler.render(res, incoming, http.StatusOK, "result.html", view{Calculation: resp.JSON201})
	case resp.ApplicationproblemJSON422 != nil:
		problem := resp.ApplicationproblemJSON422
		mark := markError(req.Expression, int(problem.Position), int(problem.Length))
		handler.render(res, incoming, http.StatusUnprocessableEntity, "result.html", view{Problem: problem.Detail, Mark: &mark})
	case resp.ApplicationproblemJSON400 != nil:
		msg := resp.ApplicationproblemJSON400.Detail
		if errs := resp.ApplicationproblemJSON400.Errors; len(errs) > 0 {
			msg = errs[0].Field + " " + errs[0].Detail
		}
		handler.render(res, incoming, http.StatusBadRequest, "result.html", view{Problem: msg})
	default:
		handler.fail(res, incoming, fmt.Errorf("calculate answered %s", resp.Status()), resp.StatusCode(), "result.html", calculateFailed)
	}
}

func (handler *Handler) listHistory(res http.ResponseWriter, req *http.Request) {
	if _, ok := auth.UserFrom(req.Context()); !ok {
		handler.render(res, req, http.StatusOK, "history.html", view{})
		return
	}
	resp, err := handler.history.ListCalculationsWithResponse(req.Context(), &historyapi.ListCalculationsParams{Limit: new(int32(historyLimit))})
	switch {
	case err != nil:
		handler.fail(res, req, err, 0, "history.html", historyFailed)
	case resp.JSON200 == nil:
		handler.fail(res, req, fmt.Errorf("history answered %s", resp.Status()), resp.StatusCode(), "history.html", historyFailed)
	default:
		handler.render(res, req, http.StatusOK, "history.html", view{Items: resp.JSON200.Items})
	}
}

// pollHistory answers an in-flight row: its stored copy once history has it,
// otherwise 204 to poll again, or 286 to stop once created is pollFor old.
func (handler *Handler) pollHistory(res http.ResponseWriter, req *http.Request) {
	if _, ok := auth.UserFrom(req.Context()); !ok {
		res.Header().Set("HX-Reswap", "none")
		res.WriteHeader(stopPolling)
		return
	}
	resp, err := handler.history.GetCalculationWithResponse(req.Context(), req.PathValue("id"))
	switch {
	case err != nil:
		handler.logError(req, err)
	case resp.JSON200 != nil:
		handler.render(res, req, http.StatusOK, "row", newRow(*resp.JSON200, "stored"))
		return
	case resp.StatusCode() != http.StatusNotFound:
		handler.logError(req, fmt.Errorf("history answered %s", resp.Status()))
	}
	created, err := time.Parse(time.RFC3339Nano, req.URL.Query().Get("created"))
	if err != nil || time.Since(created) > pollFor {
		res.Header().Set("HX-Reswap", "none")
		res.WriteHeader(stopPolling)
		return
	}
	res.WriteHeader(http.StatusNoContent)
}

func (handler *Handler) clearHistory(res http.ResponseWriter, req *http.Request) {
	if _, ok := auth.UserFrom(req.Context()); !ok {
		handler.render(res, req, http.StatusOK, "history.html", view{})
		return
	}
	resp, err := handler.history.ClearCalculationsWithResponse(req.Context())
	switch {
	case err != nil:
		handler.fail(res, req, err, 0, "history.html", "The history could not be cleared.")
	case resp.StatusCode() != http.StatusNoContent:
		handler.fail(res, req, fmt.Errorf("history answered %s", resp.Status()), resp.StatusCode(), "history.html", "The history could not be cleared.")
	default:
		handler.render(res, req, http.StatusOK, "history.html", view{})
	}
}

// fail logs err once and answers 503 when the service gave no answer or said
// it is unavailable (status), otherwise 500, without revealing err.
func (handler *Handler) fail(res http.ResponseWriter, req *http.Request, err error, status int, name, msg string) {
	handler.logError(req, err)
	code := http.StatusInternalServerError
	if _, ok := errors.AsType[*url.Error](err); ok || status == http.StatusServiceUnavailable {
		code = http.StatusServiceUnavailable
	}
	handler.render(res, req, code, name, view{Problem: msg})
}

func (handler *Handler) logError(req *http.Request, err error) {
	handler.logger.ErrorContext(req.Context(), "request failed", logging.KeyError, err.Error(), "route", req.Pattern)
}

// render executes into a buffer first, so a template error never sends half a page.
func (handler *Handler) render(res http.ResponseWriter, req *http.Request, status int, name string, data any) {
	if page, ok := data.(view); ok {
		if user, ok := auth.UserFrom(req.Context()); ok {
			page.User = &user
			page.Writer = user.HasRole(settings.WriterRole)
			page.Operator = user.HasRole(OperatorRole)
		}
		snap := settings.Defaults()
		if handler.runtime != nil {
			snap = handler.runtime.Snapshot()
		}
		page.Places = snap.Int(settings.GameMantissaPlaces)
		data = page
	}
	var buf bytes.Buffer
	if err := templates.ExecuteTemplate(&buf, name, data); err != nil {
		handler.logger.ErrorContext(req.Context(), "render template", logging.KeyError, err.Error(), "route", req.Pattern)
		http.Error(res, "internal error", http.StatusInternalServerError)
		return
	}
	res.Header().Set("Content-Type", "text/html; charset=utf-8")
	res.WriteHeader(status)
	_, _ = res.Write(buf.Bytes())
}

// marked is an expression split around the part an error is about; Position counts code points from 1.
type marked struct {
	Before, Marked, After string
	Position              int
}

// markError splits str around the code points [pos, pos+length), clamped to str.
func markError(str string, pos, length int) marked {
	char := []rune(str)
	pos = min(max(pos, 0), len(char))
	end := min(max(pos+length, pos), len(char))
	return marked{Before: string(char[:pos]), Marked: string(char[pos:end]), After: string(char[end:]), Position: pos + 1}
}
