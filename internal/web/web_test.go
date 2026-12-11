package web

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/api/calculateapi"
	"github.com/MathiasRainman/over-engineered-calculator/api/historyapi"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
)

// server registers a Handler with calc and hist on a fresh mux, every
// request logged in as demo, and returns it with the buffer its logger writes to.
func server(calc Calculator, hist History) (http.Handler, *bytes.Buffer) {
	return serverAs(&auth.User{ID: "user-1", Name: "demo", Token: "t"}, calc, hist)
}

// serverAs is server with user, or anonymous when user is nil.
func serverAs(user *auth.User, calc Calculator, hist History) (http.Handler, *bytes.Buffer) {
	var logs bytes.Buffer
	mux := http.NewServeMux()
	handler := &Handler{calc: calc, history: hist, logger: logging.New(&logs, logging.Options{Level: slog.LevelInfo})}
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

// send serves one request as a browser on the page does; form, when not nil, is the urlencoded body.
func send(handler http.Handler, method, path string, form url.Values) *httptest.ResponseRecorder {
	var req *http.Request
	if form != nil {
		req = httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func expect(test *testing.T, rec *httptest.ResponseRecorder, status int, contains ...string) {
	test.Helper()
	if rec.Code != status {
		test.Fatalf("status %d, want %d; body %s", rec.Code, status, rec.Body)
	}
	for _, str := range contains {
		if !strings.Contains(rec.Body.String(), str) {
			test.Errorf("body does not contain %q:\n%s", str, rec.Body)
		}
	}
}

func status(code int) http.Response {
	return http.Response{StatusCode: code, Status: http.StatusText(code)}
}

func calculator(resp *calculateapi.CreateCalculationResponse, err error) *CalculatorMock {
	return &CalculatorMock{CreateCalculationWithResponseFunc: func(context.Context, calculateapi.CreateCalculationJSONRequestBody, ...calculateapi.RequestEditorFn) (*calculateapi.CreateCalculationResponse, error) {
		return resp, err
	}}
}

func okCalculator() *CalculatorMock {
	return &CalculatorMock{CreateCalculationWithResponseFunc: func(_ context.Context, body calculateapi.CreateCalculationJSONRequestBody, _ ...calculateapi.RequestEditorFn) (*calculateapi.CreateCalculationResponse, error) {
		return &calculateapi.CreateCalculationResponse{HTTPResponse: new(status(201)), JSON201: &api.Calculation{Id: "0193", Expression: body.Expression, Result: "0.3333",
			CreatedAt: time.Date(2026, 12, 3, 11, 0, 0, 250e6, time.FixedZone("", 3600))}}, nil
	}}
}

func history(items []api.Calculation) *HistoryMock {
	return &HistoryMock{
		ListCalculationsWithResponseFunc: func(context.Context, *historyapi.ListCalculationsParams, ...historyapi.RequestEditorFn) (*historyapi.ListCalculationsResponse, error) {
			return &historyapi.ListCalculationsResponse{HTTPResponse: new(status(200)), JSON200: &api.CalculationPage{Items: items}}, nil
		},
		ClearCalculationsWithResponseFunc: func(context.Context, ...historyapi.RequestEditorFn) (*historyapi.ClearCalculationsResponse, error) {
			return &historyapi.ClearCalculationsResponse{HTTPResponse: new(status(204))}, nil
		},
	}
}

// inline matches what the CSP would block: a style or script in the page, or a handler attribute.
var inline = regexp.MustCompile(`(?i)<style|<script(\s[^>]*)?>[^<]|<script(?:\s(?:[^>s]|s[^r])*)?>|<[^>]*\s(style|on[a-z]+)\s*=|javascript:`)

func TestPagesAndHeaders(test *testing.T) {
	handler, _ := server(&CalculatorMock{}, history([]api.Calculation{{Expression: "6*7", Result: "42", Exact: true}}))
	tests := []struct {
		path, contentType string
		contains          []string
	}{
		{"/", "text/html; charset=utf-8", []string{`hx-post="/web/calculate"`, `<code class="tape-expr">6*7</code>`, `data-keypad`, `data-floats`, `href="/game"`,
			`<script src="/web/static/theme.js"></script>`, `data-theme-picker`, `<select name="palette">`, `<select name="mode">`}},
		{"/game", "text/html; charset=utf-8", []string{`data-game="root"`, `data-chart="operators"`, `href="/game" aria-current="page"`, `<title>Carry the One`,
			`data-game-mode="server"`, `data-game="rate-note"`, `data-game="refactor"`, `data-game="leaderboard"`}},
		{"/web/static/pico.min.css", "text/css; charset=utf-8", []string{"Pico CSS ✨ v2.1.1"}},
		{"/web/static/site.css", "text/css; charset=utf-8", []string{"prefers-color-scheme", "data-palette=blueprint"}},
		{"/web/static/theme.js", "text/javascript; charset=utf-8", []string{"data-palette", "localStorage"}},
		{"/web/static/home.css", "text/css; charset=utf-8", []string{".keypad"}},
		{"/web/static/game.css", "text/css; charset=utf-8", []string{".chart-line"}},
		{"/web/static/htmx.min.js", "text/javascript; charset=utf-8", []string{`version:"2.0.11"`}},
		{"/web/static/app.js", "text/javascript; charset=utf-8", []string{"oec:calculated"}},
		{"/web/static/keypad.js", "text/javascript; charset=utf-8", []string{"data-keypad"}},
		{"/web/static/floats.js", "text/javascript; charset=utf-8", []string{"/v1/calculations"}},
		{"/web/static/game.js", "text/javascript; charset=utf-8", []string{"oec.carry-the-one.v1"}},
		{"/web/static/charts.js", "text/javascript; charset=utf-8", []string{"oec:game"}},
		{"/web/static/game-server.js", "text/javascript; charset=utf-8", []string{"/web/game", "rate_now", "idle: half rate", "away: stopped"}},
		{"/web/static/game-kit.js", "text/javascript; charset=utf-8", []string{"window.CarryTheOne"}},
	}
	for _, tt := range tests {
		test.Run(tt.path, func(test *testing.T) {
			rec := send(handler, http.MethodGet, tt.path, nil)
			expect(test, rec, http.StatusOK, tt.contains...)
			if ct := rec.Header().Get("Content-Type"); ct != tt.contentType {
				test.Errorf("Content-Type %q, want %q", ct, tt.contentType)
			}
			want := map[string]string{
				"Content-Security-Policy": contentSecurityPolicy,
				"X-Content-Type-Options":  "nosniff",
				"Referrer-Policy":         "same-origin",
			}
			for key, val := range want {
				if got := rec.Header().Get(key); got != val {
					test.Errorf("%s = %q, want %q", key, got, val)
				}
			}
			if strings.HasPrefix(tt.contentType, "text/html") {
				if method := inline.FindString(rec.Body.String()); method != "" {
					test.Errorf("page has inline code the CSP blocks: %q", method)
				}
			}
		})
	}
	if !strings.Contains(contentSecurityPolicy, "script-src 'self';") || strings.Contains(contentSecurityPolicy, "unsafe") {
		test.Errorf("policy allows more than same-origin scripts: %s", contentSecurityPolicy)
	}
	// The README beside the vendored files is not served, nor anything else.
	for _, path := range []string{"/web/static/README.md", "/web/static/nope.js", "/web/static/%2e%2e%2fweb.go"} {
		if rec := send(handler, http.MethodGet, path, nil); rec.Code != http.StatusNotFound {
			test.Errorf("GET %s: %d, want 404", path, rec.Code)
		}
	}
}

func TestInlineScan(test *testing.T) {
	for _, bad := range []string{`<p style="x">`, `<style>`, `<script>alert(1)</script>`, `<button onclick="x">`, `<a href="javascript:x">`} {
		if !inline.MatchString(bad) {
			test.Errorf("not caught: %s", bad)
		}
	}
	if method := inline.FindString(`<script src="/web/static/app.js" defer></script><p>Press <kbd>=</kbd> on one = two</p>`); method != "" {
		test.Errorf("false alarm: %q", method)
	}
}

// The page still renders when history is down; only the tape says so.
func TestPageHistoryDown(test *testing.T) {
	handler, logs := server(&CalculatorMock{}, &HistoryMock{ListCalculationsWithResponseFunc: func(context.Context, *historyapi.ListCalculationsParams, ...historyapi.RequestEditorFn) (*historyapi.ListCalculationsResponse, error) {
		return &historyapi.ListCalculationsResponse{HTTPResponse: new(status(503))}, nil
	}})
	expect(test, send(handler, http.MethodGet, "/", nil), http.StatusOK, `hx-post="/web/calculate"`, "The history could not be loaded.")
	if !strings.Contains(logs.String(), "history answered") {
		test.Errorf("not logged: %s", logs)
	}
}

func TestCalculate(test *testing.T) {
	calc := okCalculator()
	handler, logs := server(calc, &HistoryMock{})
	rec := send(handler, http.MethodPost, "/web/calculate", url.Values{"expression": {"1/3 <b>"}, "precision": {" 4 "}, "angle_unit": {"degrees"}})
	expect(test, rec, http.StatusOK, `<p class="readout-expr">1/3 &lt;b&gt;</p>`, `id="result-value">0.3333</output>`, "rounded",
		`<ol hx-swap-oob="afterbegin:#history-list"><li class="tape-row is-fresh" data-state="in-flight" data-id="0193" hx-get="/web/history/0193?created=2026-12-03T10:00:00.250Z"`,
		`<code class="tape-expr">1/3 &lt;b&gt;</code>`, `<span class="tag tape-status">in flight</span></span></li></ol>`)
	body := calc.CreateCalculationWithResponseCalls()[0].Body
	if body.Expression != "1/3 <b>" || *body.Precision != 4 || *body.AngleUnit != api.Degrees {
		test.Errorf("request %+v", body)
	}
	if logs.Len() != 0 {
		test.Errorf("logged: %s", logs)
	}

	send(handler, http.MethodPost, "/web/calculate", url.Values{"expression": {"1"}})
	if body := calc.CreateCalculationWithResponseCalls()[1].Body; body.Precision != nil || body.AngleUnit != nil {
		test.Errorf("empty fields sent: %+v", body)
	}
}

// The steps show in a "how" block under the result and under history rows,
// but not under a row still in flight; the first inexact step of an inexact
// calculation is marked.
func TestHow(test *testing.T) {
	steps := []api.CalculationStep{{Text: "2 * 3", Value: "6", Exact: true}, {Text: "1 / 6", Value: "0.1667", Exact: false}, {Text: "<b>x</b>", Value: "1", Exact: false}}
	how := `<details class="how"><summary>How</summary><ol class="how-steps">` +
		`<li><code>2 * 3</code> = 6</li>` +
		`<li class="is-lost"><code>1 / 6</code> = 0.1667 <span class="tag tag-rounded">rounded</span> <span class="how-lost">exactness lost here</span></li>` +
		`<li><code>&lt;b&gt;x&lt;/b&gt;</code> = 1 <span class="tag tag-rounded">rounded</span></li></ol></details>`
	calc := api.Calculation{Id: "0193", Expression: "x", Result: "1", Steps: steps}
	handler, _ := server(calculator(&calculateapi.CreateCalculationResponse{HTTPResponse: new(status(201)), JSON201: &calc}, nil), history([]api.Calculation{calc, {Id: "0192", Expression: "1", Result: "1", Exact: true}}))
	rec := send(handler, http.MethodPost, "/web/calculate", url.Values{"expression": {"x"}})
	// Only in the readout: the in-flight row is replaced every second while
	// it polls, which would close a block the user just opened.
	if count := strings.Count(rec.Body.String(), how); count != 1 {
		test.Errorf("result has %d how blocks, want 1: %s", count, rec.Body)
	}
	if _, row, _ := strings.Cut(rec.Body.String(), `data-state="in-flight"`); row == "" || strings.Contains(row, `class="how"`) {
		test.Errorf("in-flight row has a how block: %s", rec.Body)
	}
	rec = send(handler, http.MethodGet, "/web/history", nil)
	expect(test, rec, http.StatusOK, `<span class="tag tag-rounded">rounded</span></span>`+how+`</li>`,
		`<code class="tape-expr">1</code><span class="tape-value"><span class="tape-eq" aria-hidden="true">=</span> 1</span></li>`)
	if count := strings.Count(rec.Body.String(), `class="how"`); count != 1 {
		test.Errorf("history has %d how blocks, want 1 (none for an entry without steps)", count)
	}

	// An exact result has no step marked, even after a step rounded only for display.
	calc.Exact = true
	handler, _ = server(&CalculatorMock{}, history([]api.Calculation{calc}))
	if body := send(handler, http.MethodGet, "/web/history", nil).Body.String(); strings.Contains(body, "is-lost") || !strings.Contains(body, `class="how"`) {
		test.Errorf("exact calculation: %s", body)
	}
}

func TestCalculateProblems(test *testing.T) {
	tests := []struct {
		name     string
		form     url.Values
		resp     *calculateapi.CreateCalculationResponse
		status   int
		contains []string
	}{
		{"expression", url.Values{"expression": {"2 * (3 +"}}, &calculateapi.CreateCalculationResponse{HTTPResponse: new(status(422)),
			ApplicationproblemJSON422: &api.ExpressionProblem{Problem: api.Problem{Detail: "unexpected end of input"}, Position: 8}}, 422,
			[]string{`data-outcome="problem"`, "unexpected end of input", `<code class="caret-line">2 * (3 &#43;<mark></mark></code>`, "at character 9"}},
		{"field", url.Values{"expression": {"1"}, "precision": {"0"}}, &calculateapi.CreateCalculationResponse{HTTPResponse: new(status(400)),
			ApplicationproblemJSON400: &api.ValidationProblem{Errors: []api.FieldError{{Field: "precision", Detail: "must be between 1 and 100"}}}}, 400,
			[]string{"precision must be between 1 and 100"}},
		{"angle unit invalid", url.Values{"expression": {"1"}, "angle_unit": {"gradians"}}, nil, 400,
			[]string{"Angle unit must be radians or degrees."}},
		{"precision not a number", url.Values{"expression": {"1"}, "precision": {"ten"}}, nil, 400,
			[]string{"Precision must be a whole number."}},
	}
	for _, tt := range tests {
		test.Run(tt.name, func(test *testing.T) {
			handler, logs := server(calculator(tt.resp, nil), &HistoryMock{})
			rec := send(handler, http.MethodPost, "/web/calculate", tt.form)
			expect(test, rec, tt.status, tt.contains...)
			if strings.Contains(rec.Body.String(), "hx-swap-oob") {
				test.Error("a failed calculation is added to the history")
			}
			if logs.Len() != 0 {
				test.Errorf("a 4xx was logged: %s", logs)
			}
		})
	}
}

func TestCalculateTooLarge(test *testing.T) {
	handler, _ := server(okCalculator(), &HistoryMock{})
	req := httptest.NewRequest(http.MethodPost, "/web/calculate", strings.NewReader("expression="+strings.Repeat("1", 100)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	req.Body = http.MaxBytesReader(rec, req.Body, 32) // what the platform's LimitBody does
	handler.ServeHTTP(rec, req)
	expect(test, rec, http.StatusRequestEntityTooLarge, "The input is too long.")
}

// A service failure is shown without its cause, which is logged once.
func TestFailures(test *testing.T) {
	down := &url.Error{Op: "Post", URL: "http://calculate", Err: errors.New("connection refused")}
	hist := func(list *historyapi.ListCalculationsResponse, clear *historyapi.ClearCalculationsResponse, err error) *HistoryMock {
		return &HistoryMock{
			ListCalculationsWithResponseFunc: func(context.Context, *historyapi.ListCalculationsParams, ...historyapi.RequestEditorFn) (*historyapi.ListCalculationsResponse, error) {
				return list, err
			},
			ClearCalculationsWithResponseFunc: func(context.Context, ...historyapi.RequestEditorFn) (*historyapi.ClearCalculationsResponse, error) {
				return clear, err
			},
		}
	}
	tests := []struct {
		name, method, path string
		calc               Calculator
		hist               History
		status             int
		contains, cause    string
	}{
		{"calculate down", "POST", "/web/calculate", calculator(nil, down), nil, 503, "could not be stored", "connection refused"},
		{"calculate 500", "POST", "/web/calculate", calculator(&calculateapi.CreateCalculationResponse{HTTPResponse: new(status(500))}, nil), nil, 500, "could not be stored", "calculate answered"},
		{"calculate 503", "POST", "/web/calculate", calculator(&calculateapi.CreateCalculationResponse{HTTPResponse: new(status(503))}, nil), nil, 503, "could not be stored", "calculate answered"},
		{"list down", "GET", "/web/history", nil, hist(nil, nil, down), 503, "could not be loaded", "connection refused"},
		{"list 500", "GET", "/web/history", nil, hist(&historyapi.ListCalculationsResponse{HTTPResponse: new(status(500))}, nil, nil), 500, "could not be loaded", "history answered"},
		{"page, history down", "GET", "/", nil, hist(nil, nil, down), 200, "could not be loaded", "connection refused"},
		{"clear 500", "POST", "/web/history/clear", nil, hist(nil, &historyapi.ClearCalculationsResponse{HTTPResponse: new(status(500))}, nil), 500, "could not be cleared", "history answered"},
	}
	for _, tt := range tests {
		test.Run(tt.name, func(test *testing.T) {
			handler, logs := server(tt.calc, tt.hist)
			var form url.Values
			if tt.method == "POST" {
				form = url.Values{"expression": {"1+1"}}
			}
			rec := send(handler, tt.method, tt.path, form)
			expect(test, rec, tt.status, tt.contains)
			if strings.Contains(rec.Body.String(), tt.cause) {
				test.Errorf("body reveals the cause: %s", rec.Body)
			}
			if count := strings.Count(logs.String(), `"severity":"ERROR"`); count != 1 || !strings.Contains(logs.String(), tt.cause) {
				test.Errorf("want the cause logged once at error level, got %d lines: %s", count, logs)
			}
		})
	}
}

func TestHistory(test *testing.T) {
	hist := history([]api.Calculation{{Expression: "1/3", Result: "0.3333"}, {Expression: "<i>2</i>", Result: "2", Exact: true}})
	handler, _ := server(&CalculatorMock{}, hist)
	expect(test, send(handler, http.MethodGet, "/web/history", nil), http.StatusOK,
		`<ol id="history-list" class="tape-list"><li class="tape-row"><code class="tape-expr">1/3</code><span class="tape-value"><span class="tape-eq" aria-hidden="true">=</span> 0.3333</span><span class="tape-tags"><span class="tag tag-rounded">rounded</span></span></li>`,
		`<code class="tape-expr">&lt;i&gt;2&lt;/i&gt;</code><span class="tape-value"><span class="tape-eq" aria-hidden="true">=</span> 2</span></li></ol>`)
	if params := hist.ListCalculationsWithResponseCalls()[0].Params; *params.Limit != historyLimit || params.Cursor != nil {
		test.Errorf("params %+v", params)
	}

	handler, _ = server(&CalculatorMock{}, history(nil))
	empty := `<ol id="history-list" class="tape-list"></ol>` + "\n" + `<p class="tape-empty">`
	expect(test, send(handler, http.MethodGet, "/web/history", nil), http.StatusOK, empty)
	expect(test, send(handler, http.MethodPost, "/web/history/clear", nil), http.StatusOK, empty)
}

// Anonymous, the page calculates but neither reads nor shows a history.
func TestAnonymous(test *testing.T) {
	handler, _ := serverAs(nil, okCalculator(), &HistoryMock{})
	login := `<a href="/auth/login">Log in</a> to keep a history.`
	expect(test, send(handler, http.MethodGet, "/", nil), http.StatusOK, `href="/auth/login">Log in<span class="nav-or"> or sign up</span></a>`, login,
		`is-guest`, `data-lock="sqrt"`, `members only (works anyway)`, `data-upsell`)
	expect(test, send(handler, http.MethodGet, "/game", nil), http.StatusOK, `Saved in this browser.`, `data-game="reset"`)
	if body := send(handler, http.MethodGet, "/game", nil).Body.String(); strings.Contains(body, "data-game-mode") {
		test.Errorf("anonymous game page is in server mode")
	}
	if body := send(handler, http.MethodGet, "/", nil).Body.String(); strings.Contains(body, "Welcome back") || strings.Contains(body, "nav-member") {
		test.Errorf("anonymous page shows member perks")
	}
	expect(test, send(handler, http.MethodGet, "/web/history", nil), http.StatusOK, login)
	expect(test, send(handler, http.MethodPost, "/web/history/clear", nil), http.StatusOK, login)
	if rec := send(handler, http.MethodGet, "/web/history/0193?created=2026-12-03T10:00:00Z", nil); rec.Code != stopPolling {
		test.Errorf("poll: %d, want %d", rec.Code, stopPolling)
	}
	rec := send(handler, http.MethodPost, "/web/calculate", url.Values{"expression": {"6*7"}})
	expect(test, rec, http.StatusOK, `id="result-value">0.3333<`)
	if strings.Contains(rec.Body.String(), "hx-swap-oob") {
		test.Errorf("anonymous result adds a history row: %s", rec.Body)
	}

	handler, _ = server(okCalculator(), history(nil))
	rec = send(handler, http.MethodGet, "/", nil)
	expect(test, rec, http.StatusOK, `demo</span>`, `>Member</span>`, `is-member`, `Welcome back, demo.`, `hx-post="/auth/logout"`, `hx-post="/web/history/clear"`)
	for _, str := range []string{"data-lock", "data-upsell", "members only", "lock-label"} {
		if strings.Contains(rec.Body.String(), str) {
			test.Errorf("member page still has %q", str)
		}
	}
}

// An in-flight row polls until history has the entry, and stops after pollFor.
func TestPollHistory(test *testing.T) {
	stored := api.Calculation{Id: "0193", Expression: "6*7", Result: "42", Exact: true, Steps: []api.CalculationStep{{Text: "6 * 7", Value: "42", Exact: true}}}
	get := func(code int, calc *api.Calculation, err error) *HistoryMock {
		return &HistoryMock{GetCalculationWithResponseFunc: func(context.Context, string, ...historyapi.RequestEditorFn) (*historyapi.GetCalculationResponse, error) {
			if err != nil {
				return nil, err
			}
			return &historyapi.GetCalculationResponse{HTTPResponse: new(status(code)), JSON200: calc}, nil
		}}
	}
	fresh := url.QueryEscape(time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano))
	old := url.QueryEscape(time.Now().Add(-pollFor - time.Second).UTC().Format(time.RFC3339Nano))
	tests := []struct {
		name, query string
		hist        *HistoryMock
		status      int
		body        string
		logged      bool
	}{
		{"stored", fresh, get(200, &stored, nil), 200, `<li class="tape-row is-fresh" data-state="stored" data-id="0193"><code class="tape-expr">6*7</code>`, false},
		{"not yet", fresh, get(404, nil, nil), 204, "", false},
		{"history down", fresh, get(0, nil, errors.New("connection refused")), 204, "", true},
		{"given up", old, get(404, nil, nil), stopPolling, "", false},
		{"no created", "", get(404, nil, nil), stopPolling, "", false},
	}
	for _, tt := range tests {
		test.Run(tt.name, func(test *testing.T) {
			handler, logs := server(&CalculatorMock{}, tt.hist)
			rec := send(handler, http.MethodGet, "/web/history/0193?created="+tt.query, nil)
			expect(test, rec, tt.status, tt.body)
			if tt.body == "" && rec.Body.Len() != 0 {
				test.Errorf("body %q, want none", rec.Body)
			}
			if got := tt.hist.GetCalculationWithResponseCalls()[0].ID; got != "0193" {
				test.Errorf("asked for %q", got)
			}
			if swap := rec.Header().Get("HX-Reswap"); (tt.status == stopPolling) != (swap == "none") {
				test.Errorf("HX-Reswap %q with status %d", swap, rec.Code)
			}
			if strings.Contains(rec.Body.String(), "hx-get") {
				test.Error("a stored row polls again")
			}
			if (tt.status == 200) != strings.Contains(rec.Body.String(), `<details class="how">`) {
				test.Errorf("a stored row, and only it, shows how: %s", rec.Body)
			}
			if tt.logged != (logs.Len() != 0) {
				test.Errorf("logged %v: %s", logs.Len() != 0, logs)
			}
		})
	}
}

// A form on another site must not be able to clear the history or add to
// it: browsers mark such a request with Sec-Fetch-Site, older ones with an
// Origin that is not this host.
func TestCrossSiteRefused(test *testing.T) {
	tests := []struct {
		name    string
		headers map[string]string
		want    int
	}{
		{"cross-site", map[string]string{"Sec-Fetch-Site": "cross-site"}, http.StatusForbidden},
		{"same-site", map[string]string{"Sec-Fetch-Site": "same-site"}, http.StatusForbidden},
		{"foreign origin", map[string]string{"Origin": "https://elsewhere.example"}, http.StatusForbidden},
		{"same origin", map[string]string{"Sec-Fetch-Site": "same-origin"}, http.StatusOK},
		{"own origin", map[string]string{"Origin": "http://calc.test"}, http.StatusOK},
		{"not a browser", nil, http.StatusOK},
	}
	for _, path := range []string{"/web/history/clear", "/web/calculate"} {
		for _, tt := range tests {
			test.Run(path+" "+tt.name, func(test *testing.T) {
				hist := history(nil)
				calc := okCalculator()
				handler, _ := server(calc, hist)
				req := httptest.NewRequest(http.MethodPost, "http://calc.test"+path, strings.NewReader("expression=1"))
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				for key, val := range tt.headers {
					req.Header.Set(key, val)
				}
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)
				if rec.Code != tt.want {
					test.Fatalf("status %d, want %d", rec.Code, tt.want)
				}
				calls := len(hist.ClearCalculationsWithResponseCalls()) + len(calc.CreateCalculationWithResponseCalls())
				if tt.want == http.StatusForbidden && calls != 0 {
					test.Error("a refused request reached the service")
				}
			})
		}
	}
}

// Reads are not refused across sites; they change nothing and carry the CSP.
func TestCrossSiteReads(test *testing.T) {
	hist := history(nil)
	hist.GetCalculationWithResponseFunc = func(context.Context, string, ...historyapi.RequestEditorFn) (*historyapi.GetCalculationResponse, error) {
		return &historyapi.GetCalculationResponse{HTTPResponse: new(status(404))}, nil
	}
	handler, _ := server(&CalculatorMock{}, hist)
	for _, path := range []string{"/", "/game", "/web/history", "/web/history/0193", "/web/static/pico.min.css"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code >= 400 || rec.Header().Get("Content-Security-Policy") != contentSecurityPolicy {
			test.Errorf("GET %s: %d, CSP %q", path, rec.Code, rec.Header().Get("Content-Security-Policy"))
		}
	}
}

func TestMarkError(test *testing.T) {
	tests := []struct {
		input       string
		pos, length int
		want        marked
	}{
		{"1+", 2, 0, marked{"1+", "", "", 3}},
		{"1/0", 2, 1, marked{"1/", "0", "", 3}},
		{"ü+x", 2, 1, marked{"ü+", "x", "", 3}},
		{"ü+x", 0, 1, marked{"", "ü", "+x", 1}},
		{"abc", -4, 99, marked{"", "abc", "", 1}},
		{"abc", 7, 2, marked{"abc", "", "", 4}},
	}
	for _, tt := range tests {
		if got := markError(tt.input, tt.pos, tt.length); got != tt.want {
			test.Errorf("markError(%q, %d, %d) = %+v, want %+v", tt.input, tt.pos, tt.length, got, tt.want)
		}
	}
}
