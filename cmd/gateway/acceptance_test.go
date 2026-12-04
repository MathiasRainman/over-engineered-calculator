package main

// Acceptance tests: the gateway as main wires it, over HTTP, with calculate
// and history replaced by in-memory fakes behind their generated servers.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/api/calculateapi"
	"github.com/MathiasRainman/over-engineered-calculator/api/gameapi"
	"github.com/MathiasRainman/over-engineered-calculator/api/historyapi"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth/authtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/httpserver"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pgtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pubsub/pubsubtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/settings/settingstest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/web"
)

// fakes is calculate and history in memory: a calculation is in the history at once.
type fakes struct {
	mu         sync.Mutex
	items      []api.Calculation // newest first
	fail       int               // when set, every operation answers this status
	notReady   bool
	requestIDs []string
	bearers    []string // the Authorization headers the services got
}

func (f *fakes) seen(ctx context.Context) (fail int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requestIDs = append(f.requestIDs, logging.RequestID(ctx))
	return f.fail
}

type fakeCalculate struct{ *fakes }

func (f fakeCalculate) CreateCalculation(ctx context.Context, req calculateapi.CreateCalculationRequestObject) (calculateapi.CreateCalculationResponseObject, error) {
	p := api.NewProblem(ctx, f.seen(ctx), "forced")
	switch p.Status {
	case 413:
		return calculateapi.CreateCalculation413ApplicationProblemPlusJSONResponse{TooLargeApplicationProblemPlusJSONResponse: calculateapi.TooLargeApplicationProblemPlusJSONResponse(p)}, nil
	case 415:
		return calculateapi.CreateCalculation415ApplicationProblemPlusJSONResponse{UnsupportedMediaTypeApplicationProblemPlusJSONResponse: calculateapi.UnsupportedMediaTypeApplicationProblemPlusJSONResponse(p)}, nil
	case 500:
		return calculateapi.CreateCalculation500ApplicationProblemPlusJSONResponse{InternalErrorApplicationProblemPlusJSONResponse: calculateapi.InternalErrorApplicationProblemPlusJSONResponse(p)}, nil
	case 503:
		return calculateapi.CreateCalculation503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: calculateapi.UnavailableApplicationProblemPlusJSONResponse(p)}, nil
	}
	b := req.Body
	if b.Precision != nil && (*b.Precision < 1 || *b.Precision > 100) {
		vp := api.NewValidationProblem(ctx, api.FieldError{Field: "precision", Detail: "must be between 1 and 100"})
		return calculateapi.CreateCalculation400ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse: calculateapi.ValidationErrorApplicationProblemPlusJSONResponse(vp)}, nil
	}
	if i := strings.IndexRune(b.Expression, 'ü'); i >= 0 {
		var pos int32
		for range b.Expression[:i] {
			pos++
		}
		return calculateapi.CreateCalculation422ApplicationProblemPlusJSONResponse(api.NewExpressionProblem(ctx, "unknown_name", pos, 1, "unknown name")), nil
	}
	c := api.Calculation{
		Id: strconv.Itoa(len(f.items) + 1), Expression: b.Expression, Canonical: b.Expression, Result: "42",
		Exact: true, AngleUnit: api.Radians, Precision: 34, CreatedAt: time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC),
		Steps: []api.CalculationStep{{Text: b.Expression, Value: "42", Exact: true}},
	}
	f.mu.Lock()
	f.items = append([]api.Calculation{c}, f.items...)
	f.mu.Unlock()
	return calculateapi.CreateCalculation201JSONResponse(c), nil
}

func (f fakeCalculate) GetHealthz(context.Context, calculateapi.GetHealthzRequestObject) (calculateapi.GetHealthzResponseObject, error) {
	return calculateapi.GetHealthz200JSONResponse{Status: "ok"}, nil
}

func (f fakeCalculate) GetReadyz(ctx context.Context, _ calculateapi.GetReadyzRequestObject) (calculateapi.GetReadyzResponseObject, error) {
	if f.notReady {
		return calculateapi.GetReadyz503ApplicationProblemPlusJSONResponse(api.NewProblem(ctx, 503, "")), nil
	}
	return calculateapi.GetReadyz200JSONResponse{Status: "ok"}, nil
}

type fakeHistory struct{ *fakes }

func (f fakeHistory) ListCalculations(ctx context.Context, req historyapi.ListCalculationsRequestObject) (historyapi.ListCalculationsResponseObject, error) {
	if _, ok := auth.UserFrom(ctx); !ok {
		return historyapi.ListCalculations401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauthorized(ctx)}, nil
	}
	switch p := api.NewProblem(ctx, f.seen(ctx), "forced"); p.Status {
	case 500:
		return historyapi.ListCalculations500ApplicationProblemPlusJSONResponse{InternalErrorApplicationProblemPlusJSONResponse: historyapi.InternalErrorApplicationProblemPlusJSONResponse(p)}, nil
	case 503:
		return historyapi.ListCalculations503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: historyapi.UnavailableApplicationProblemPlusJSONResponse(p)}, nil
	}
	limit, start := 20, 0
	if l := req.Params.Limit; l != nil {
		limit = int(*l)
	}
	if c := req.Params.Cursor; c != nil {
		start, _ = strconv.Atoi(*c)
	}
	if limit < 1 || limit > 100 {
		vp := api.NewValidationProblem(ctx, api.FieldError{Field: "limit", Detail: "must be between 1 and 100"})
		return historyapi.ListCalculations400ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse: historyapi.ValidationErrorApplicationProblemPlusJSONResponse(vp)}, nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	end := min(start+limit, len(f.items))
	page := api.CalculationPage{Items: append([]api.Calculation{}, f.items[start:end]...)}
	if end < len(f.items) {
		page.NextCursor = new(strconv.Itoa(end))
	}
	return historyapi.ListCalculations200JSONResponse(page), nil
}

func (f fakeHistory) GetCalculation(ctx context.Context, req historyapi.GetCalculationRequestObject) (historyapi.GetCalculationResponseObject, error) {
	if _, ok := auth.UserFrom(ctx); !ok {
		return historyapi.GetCalculation401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauthorized(ctx)}, nil
	}
	if p := api.NewProblem(ctx, f.seen(ctx), "forced"); p.Status == 500 {
		return historyapi.GetCalculation500ApplicationProblemPlusJSONResponse{InternalErrorApplicationProblemPlusJSONResponse: historyapi.InternalErrorApplicationProblemPlusJSONResponse(p)}, nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.items {
		if c.Id == req.Id {
			return historyapi.GetCalculation200JSONResponse(c), nil
		}
	}
	return historyapi.GetCalculation404ApplicationProblemPlusJSONResponse(api.NewProblem(ctx, 404, "no calculation with this id")), nil
}

func (f fakeHistory) ClearCalculations(ctx context.Context, _ historyapi.ClearCalculationsRequestObject) (historyapi.ClearCalculationsResponseObject, error) {
	if _, ok := auth.UserFrom(ctx); !ok {
		return historyapi.ClearCalculations401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauthorized(ctx)}, nil
	}
	if p := api.NewProblem(ctx, f.seen(ctx), "forced"); p.Status == 500 {
		return historyapi.ClearCalculations500ApplicationProblemPlusJSONResponse{InternalErrorApplicationProblemPlusJSONResponse: historyapi.InternalErrorApplicationProblemPlusJSONResponse(p)}, nil
	}
	f.mu.Lock()
	f.items = nil
	f.mu.Unlock()
	return historyapi.ClearCalculations204Response{}, nil
}

func (f fakeHistory) GetHealthz(context.Context, historyapi.GetHealthzRequestObject) (historyapi.GetHealthzResponseObject, error) {
	return historyapi.GetHealthz200JSONResponse{Status: "ok"}, nil
}

func (f fakeHistory) GetReadyz(context.Context, historyapi.GetReadyzRequestObject) (historyapi.GetReadyzResponseObject, error) {
	return historyapi.GetReadyz200JSONResponse{Status: "ok"}, nil
}

func unauthorized(ctx context.Context) historyapi.UnauthorizedApplicationProblemPlusJSONResponse {
	return historyapi.UnauthorizedApplicationProblemPlusJSONResponse{Body: api.NewProblem(ctx, 401, "log in"), Headers: historyapi.UnauthorizedResponseHeaders{WWWAuthenticate: new("Bearer")}}
}

// syncBuffer is a log destination the test can read while servers write to it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type env struct {
	t          *testing.T
	base       string
	f          *fakes
	calc, hist *httptest.Server
	game       *httptest.Server
	logs       *syncBuffer
	iss        *authtest.Issuer
	cfg        *settingstest.Server
	level      *slog.LevelVar
	token      string       // sent as the bearer token when not empty
	client     *http.Client // keeps cookies
}

// launch runs the gateway as main does, on a free port, in front of fresh fakes.
func launch(t *testing.T) *env {
	t.Helper()
	f := &fakes{}
	iss := authtest.Start(t)
	verifier := iss.Verifier(t)
	serve := func(register func(*http.ServeMux)) *httptest.Server {
		mux := http.NewServeMux()
		register(mux)
		record := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			f.mu.Lock()
			f.bearers = append(f.bearers, r.Header.Get("Authorization"))
			f.mu.Unlock()
			verifier.Middleware(mux).ServeHTTP(w, r)
		})
		srv := httptest.NewServer(httpserver.RequestID()(record))
		t.Cleanup(srv.Close)
		return srv
	}
	discard := slog.New(slog.DiscardHandler)
	calc := serve(func(m *http.ServeMux) { calculateapi.Register(m, fakeCalculate{f}, discard) })
	hist := serve(func(m *http.ServeMux) { historyapi.Register(m, fakeHistory{f}, discard) })
	game := serve(func(m *http.ServeMux) { gameapi.Register(m, fakeGame{}, discard) })

	logs := &syncBuffer{}
	pubsubtest.Start(t)
	cfgSrv := settingstest.Start(t)
	level := new(slog.LevelVar)
	ctx, cancel := context.WithCancel(context.Background())
	addrc := make(chan net.Addr, 1)
	done := make(chan error, 1)
	// The issuer sends the browser back to PUBLIC_URL, so the port is chosen first.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	cfg := config{
		Addr: addr, CalculateURL: calc.URL, HistoryURL: hist.URL, GameURL: game.URL, DatabaseURL: pgtest.NewDatabase(t), Auth: iss.Config(),
		Session:   web.SessionConfig{ClientID: "calculator-web", ClientSecret: "secret", Key: make([]byte, 32), PublicURL: "http://" + addr},
		ConfigURL: cfgSrv.URL, PubSubProjectID: pubsubtest.ProjectID, level: level,
	}
	logger := logging.New(logs, logging.Options{Level: level, Service: "gateway"})
	go func() { done <- run(ctx, cfg, logger, func(a net.Addr) { addrc <- a }) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("gateway: %v", err)
		}
	})
	select {
	case a := <-addrc:
		jar, _ := cookiejar.New(nil)
		return &env{t: t, base: "http://" + a.String(), f: f, calc: calc, hist: hist, game: game, logs: logs, cfg: cfgSrv, level: level,
			iss: iss, token: iss.Token(t, "user-1", "demo"), client: &http.Client{Jar: jar}}
	case err := <-done:
		t.Fatalf("gateway did not start: %v", err)
	}
	return nil
}

// send does one request; contentType is set when not empty.
func (e *env) send(method, path, contentType, body string, header map[string]string) (int, http.Header, string) {
	e.t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, e.base+path, strings.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if e.token != "" {
		req.Header.Set("Authorization", "Bearer "+e.token)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, string(raw)
}

// do is send for the JSON API, with the body decoded.
func (e *env) do(method, path, body string) (int, http.Header, map[string]any) {
	e.t.Helper()
	ct := ""
	if body != "" {
		ct = "application/json"
	}
	status, hdr, raw := e.send(method, path, ct, body, nil)
	var out map[string]any
	if strings.TrimSpace(raw) != "" {
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&out); err != nil {
			e.t.Fatalf("%s %s: body %q is not a JSON object: %v", method, path, raw, err)
		}
	}
	return status, hdr, out
}

func TestAPI(t *testing.T) {
	e := launch(t)

	status, hdr, created := e.do("POST", "/v1/calculations", `{"expression":"6*7","precision":34}`)
	if status != 201 || created["result"] != "42" || created["canonical"] != "6*7" || created["precision"] != json.Number("34") ||
		fmt.Sprint(created["steps"]) != "[map[exact:true text:6*7 value:42]]" {
		t.Fatalf("POST: %d %v", status, created)
	}
	if loc := hdr.Get("Location"); loc != "/v1/calculations/"+created["id"].(string) {
		t.Errorf("Location %q for %v", loc, created["id"])
	}

	status, _, got := e.do("GET", "/v1/calculations/"+created["id"].(string), "")
	if status != 200 {
		t.Fatalf("GET one: %d %v", status, got)
	}
	for k, v := range created {
		if !reflect.DeepEqual(got[k], v) {
			t.Errorf("GET %s = %v, POST returned %v", k, got[k], v)
		}
	}

	for _, x := range []string{"2", "3", "4", "5"} {
		e.do("POST", "/v1/calculations", `{"expression":"`+x+`"}`)
	}
	var seen []string
	path := "/v1/calculations?limit=2"
	for range 10 {
		status, _, page := e.do("GET", path, "")
		if status != 200 {
			t.Fatalf("list: %d %v", status, page)
		}
		for _, it := range page["items"].([]any) {
			seen = append(seen, it.(map[string]any)["expression"].(string))
		}
		next, ok := page["next_cursor"].(string)
		if !ok {
			break
		}
		path = "/v1/calculations?limit=2&cursor=" + url.QueryEscape(next)
	}
	if strings.Join(seen, ",") != "5,4,3,2,6*7" {
		t.Errorf("pages gave %v", seen)
	}

	if status, _, _ := e.do("DELETE", "/v1/calculations", ""); status != 204 {
		t.Fatalf("DELETE: %d", status)
	}
	if _, _, page := e.do("GET", "/v1/calculations", ""); len(page["items"].([]any)) != 0 || page["next_cursor"] != nil {
		t.Errorf("after clear: %v", page)
	}
}

func TestProblems(t *testing.T) {
	tests := []struct {
		name, method, path, contentType, body string
		fail                                  int  // forced status of the fakes
		down                                  bool // both services unreachable
		status                                int
		check                                 map[string]any
		reached                               bool // the request reached a service
	}{
		{"expression, in code points", "POST", "/v1/calculations", "application/json", `{"expression":"√2 + ü"}`, 0, false, 422,
			map[string]any{"kind": "unknown_name", "position": json.Number("5"), "length": json.Number("1"), "type": "urn:problem:calculator:expression"}, true},
		{"service validation", "POST", "/v1/calculations", "application/json", `{"expression":"1","precision":0}`, 0, false, 400,
			map[string]any{"type": "urn:problem:calculator:validation"}, true},
		{"bad limit", "GET", "/v1/calculations?limit=0", "", "", 0, false, 400, map[string]any{"type": "urn:problem:calculator:validation"}, true},
		{"unknown id", "GET", "/v1/calculations/nope", "", "", 0, false, 404, map[string]any{"instance": "/v1/calculations/nope", "detail": "no calculation with this id; a new calculation may not be recorded yet"}, true},
		{"service 413", "POST", "/v1/calculations", "application/json", `{"expression":"1"}`, 413, false, 413, map[string]any{"detail": "forced"}, true},
		{"service 415", "POST", "/v1/calculations", "application/json", `{"expression":"1"}`, 415, false, 415, map[string]any{"detail": "forced"}, true},
		{"service 503", "POST", "/v1/calculations", "application/json", `{"expression":"1"}`, 503, false, 503, map[string]any{"detail": "forced"}, true},
		{"calculate 500", "POST", "/v1/calculations", "application/json", `{"expression":"1"}`, 500, false, 500, map[string]any{"type": "about:blank"}, true},
		{"history 500 on list", "GET", "/v1/calculations", "", "", 500, false, 500, map[string]any{"type": "about:blank"}, true},
		{"history 500 on get", "GET", "/v1/calculations/1", "", "", 500, false, 500, map[string]any{"type": "about:blank"}, true},
		{"history 500 on clear", "DELETE", "/v1/calculations", "", "", 500, false, 500, map[string]any{"type": "about:blank"}, true},
		{"calculate down", "POST", "/v1/calculations", "application/json", `{"expression":"1"}`, 0, true, 503, map[string]any{"detail": "calculate did not answer in time"}, false},
		{"history down", "GET", "/v1/calculations", "", "", 0, true, 503, map[string]any{"detail": "history did not answer in time"}, false},
		{"too large", "POST", "/v1/calculations", "application/json", `{"expression":"` + strings.Repeat("1", 70000) + `"}`, 0, false, 413, nil, false},
		{"unknown route", "GET", "/v2/calculations", "", "", 0, false, 404, map[string]any{"type": "about:blank"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := launch(t)
			e.f.fail = tt.fail
			if tt.down {
				e.calc.Close()
				e.hist.Close()
			}
			status, hdr, raw := e.send(tt.method, tt.path, tt.contentType, tt.body, nil)
			var body map[string]any
			dec := json.NewDecoder(strings.NewReader(raw))
			dec.UseNumber()
			if err := dec.Decode(&body); err != nil {
				t.Fatalf("body %q: %v", raw, err)
			}
			if status != tt.status || body["status"] != json.Number(strconv.Itoa(tt.status)) {
				t.Fatalf("status %d, want %d: %v", status, tt.status, body)
			}
			if ct := hdr.Get("Content-Type"); ct != "application/problem+json" {
				t.Errorf("Content-Type %q", ct)
			}
			if body["request_id"] != hdr.Get("X-Request-Id") {
				t.Errorf("request_id %v, header %q", body["request_id"], hdr.Get("X-Request-Id"))
			}
			for k, v := range tt.check {
				if body[k] != v {
					t.Errorf("%s = %v, want %v (body %v)", k, body[k], v, body)
				}
			}
			if reached := len(e.f.requestIDs) > 0; reached != tt.reached {
				t.Errorf("reached a service: %v, want %v", reached, tt.reached)
			}
			// A service's own 503 was logged by that service, not again here.
			errors := strings.Count(e.logs.String(), `"severity":"ERROR"`)
			if want := map[bool]int{true: 1}[tt.status >= 500 && tt.fail != 503]; errors != want {
				t.Errorf("%d error lines, want %d: %s", errors, want, e.logs)
			}
		})
	}
}

func TestAuth(t *testing.T) {
	e := launch(t)
	token := e.token
	if status, hdr, body := e.do("POST", "/v1/calculations", `{"expression":"1"}`); status != 201 || hdr.Get("Location") == "" {
		t.Errorf("logged in: %d %v %v, want 201 with Location", status, hdr, body)
	}
	e.token = ""
	if status, hdr, body := e.do("POST", "/v1/calculations", `{"expression":"1"}`); status != 201 || hdr.Get("Location") != "" {
		t.Errorf("anonymous: %d %v %v, want 201 without Location", status, hdr, body)
	}
	for _, r := range [][2]string{{"GET", "/v1/calculations"}, {"GET", "/v1/calculations/1"}, {"DELETE", "/v1/calculations"}} {
		if status, hdr, body := e.do(r[0], r[1], ""); status != 401 || hdr.Get("WWW-Authenticate") != "Bearer" || body["status"] != json.Number("401") {
			t.Errorf("anonymous %s %s: %d %v %v, want history's 401", r[0], r[1], status, hdr, body)
		}
	}
	if got := strings.Join(e.f.bearers, ","); got != "Bearer "+token+",,,," {
		t.Errorf("services got %q; want the token unchanged, then none", got)
	}
	e.token = "x.y.z"
	if status, hdr, _ := e.do("GET", "/v1/calculations", ""); status != 401 || !strings.Contains(hdr.Get("WWW-Authenticate"), "invalid_token") || len(e.f.bearers) != 5 {
		t.Errorf("bad token: %d %v, reached %d", status, hdr, len(e.f.bearers))
	}
}

func TestRequestIDReachesServices(t *testing.T) {
	e := launch(t)
	hdr := map[string]string{"X-Request-Id": "trace-42"}
	e.send("POST", "/v1/calculations", "application/json", `{"expression":"1"}`, hdr)
	e.send("GET", "/v1/calculations", "", "", hdr)
	if got := strings.Join(e.f.requestIDs, ","); got != "trace-42,trace-42" {
		t.Errorf("services saw request ids %q", got)
	}
}

func TestHealth(t *testing.T) {
	tests := []struct {
		name                         string
		notReady, histDown, gameDown bool
		ready                        int
	}{
		{"all ready", false, false, false, 200},
		{"calculate not ready", true, false, false, 503},
		{"history down", false, true, false, 503},
		{"game down", false, false, true, 503},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := launch(t)
			e.f.notReady = tt.notReady
			if tt.histDown {
				e.hist.Close()
			}
			if tt.gameDown {
				e.game.Close()
			}
			if status, _, body := e.do("GET", "/healthz", ""); status != 200 || body["status"] != "ok" {
				t.Errorf("healthz: %d %v", status, body)
			}
			if status, _, body := e.do("GET", "/readyz", ""); status != tt.ready {
				t.Errorf("readyz: %d %v, want %d", status, body, tt.ready)
			}
		})
	}
}

func TestWeb(t *testing.T) {
	e := launch(t)
	e.token = "" // the page logs in with a session cookie
	const form = "application/x-www-form-urlencoded"
	htmx := map[string]string{"HX-Request": "true", "Sec-Fetch-Site": "same-origin"}

	if _, _, body := e.send("GET", "/", "", "", nil); !strings.Contains(body, `href="/auth/login"`) || !strings.Contains(body, "to keep a history") {
		t.Fatalf("anonymous page: %s", body)
	}
	// The client follows the issuer back to the callback and on to the page.
	if status, _, body := e.send("GET", "/auth/login", "", "", nil); status != 200 || !strings.Contains(body, `demo</span>`) {
		t.Fatalf("after login: %d %s", status, body)
	}

	// The settings page needs the role config-writer, which this login lacks.
	if status, _, body := e.send("GET", "/settings", "", "", nil); status != 403 || !strings.Contains(body, "needs the role config-writer") {
		t.Fatalf("GET /settings without the role: %d %s", status, body)
	}
	if status, _, _ := e.send("POST", "/web/settings", form, "key=log_level&value=debug", htmx); status != 403 {
		t.Fatalf("POST /web/settings without the role: %d", status)
	}

	for _, path := range []string{"/", "/game"} {
		if status, _, body := e.send("GET", path, "", "", nil); status != 200 || !strings.Contains(body, `hx-post="/web/calculate"`) && !strings.Contains(body, `data-game="root"`) {
			t.Fatalf("GET %s: %d %s", path, status, body)
		}
	}

	row := `<code class="tape-expr">6*7</code><span class="tape-value"><span class="tape-eq" aria-hidden="true">=</span> 42</span>`
	fresh := url.QueryEscape(time.Now().UTC().Format(time.RFC3339Nano))
	tests := []struct {
		name, method, path, body string
		status                   int
		contains                 string
	}{
		{"calculate", "POST", "/web/calculate", "expression=6*7", 200,
			`id="result-value">42</output>`},
		{"in flight", "POST", "/web/calculate", "expression=6*7", 200,
			`<ol hx-swap-oob="afterbegin:#history-list"><li class="tape-row is-fresh" data-state="in-flight" data-id="2" hx-get="/web/history/2?created=2026-12-03T00:00:00.000Z"`},
		{"stored", "GET", "/web/history/1?created=" + fresh, "", 200, `data-state="stored" data-id="1">` + row},
		{"not yet", "GET", "/web/history/99?created=" + fresh, "", 204, ""},
		{"given up", "GET", "/web/history/99?created=2026-12-03T00:00:00.000Z", "", 286, ""},
		{"history", "GET", "/web/history", "", 200, `<li class="tape-row">` + row},
		{"clear", "POST", "/web/history/clear", "", 200, `<ol id="history-list" class="tape-list"></ol>`},
	}
	for _, tt := range tests {
		status, _, body := e.send(tt.method, tt.path, form, tt.body, htmx)
		if status != tt.status || !strings.Contains(body, tt.contains) {
			t.Errorf("%s: %d %s; want %d with %q", tt.name, status, body, tt.status, tt.contains)
		}
	}
	if len(e.f.items) != 0 {
		t.Errorf("history after clear: %v", e.f.items)
	}

	status, hdr, _ := e.send("POST", "/auth/logout", "", "", htmx)
	if status != 204 || !strings.HasPrefix(hdr.Get("HX-Redirect"), e.iss.URL+"/logout?") {
		t.Errorf("logout: %d %v", status, hdr)
	}
	if _, _, body := e.send("GET", "/", "", "", nil); !strings.Contains(body, `href="/auth/login"`) {
		t.Errorf("still logged in after logout")
	}
}

func TestLoadConfig(t *testing.T) {
	env := func(m map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
	}
	urls := map[string]string{
		"CALCULATE_URL": "http://calculate:8080", "HISTORY_URL": "http://history:8080", "GAME_URL": "http://game:8080", "DATABASE_URL": "postgres://db/calc",
		"OIDC_ISSUER_URL": "http://localhost:8180/realms/calculator", "OIDC_AUDIENCE": "calculator-api", "OIDC_CLIENT_SECRET": "s",
		"SESSION_KEY": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", "PUBLIC_URL": "http://localhost:8080/",
		"CONFIG_URL": "http://config:8080", "PUBSUB_PROJECT_ID": "p",
	}

	c, err := loadConfig(env(urls))
	if err != nil || c.Addr != ":8080" || c.LogLevel != slog.LevelInfo || c.Environment != "local" || c.CalculateURL != urls["CALCULATE_URL"] ||
		c.Session.ClientID != "calculator-web" || c.Session.PublicURL != "http://localhost:8080" || len(c.Session.Key) != 32 ||
		c.ConfigURL != "http://config:8080" || c.PubSubProjectID != "p" {
		t.Errorf("defaults: %+v, %v", c, err)
	}
	_, err = loadConfig(env(map[string]string{"LOG_LEVEL": "loud", "HISTORY_URL": "history:8080", "GAME_URL": "game", "SESSION_KEY": "c2hvcnQ=", "PUBLIC_URL": "localhost", "CONFIG_URL": "config"}))
	for _, want := range []string{"CALCULATE_URL is required", "HISTORY_URL: must be", "GAME_URL: must be", "LOG_LEVEL", "SESSION_KEY: must be", "PUBLIC_URL: must be", "OIDC_ISSUER_URL is required", "OIDC_CLIENT_SECRET is required", "DATABASE_URL is required", "CONFIG_URL: must be", "PUBSUB_PROJECT_ID is required"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q reported, got %v", want, err)
		}
	}
}

// log_level is a runtime setting: a change applies to the running gateway.
func TestRuntimeLogLevel(t *testing.T) {
	e := launch(t)
	if e.level.Level() != slog.LevelInfo {
		t.Fatalf("level at start %v", e.level.Level())
	}
	e.cfg.Set(t, map[string]string{"log_level": "debug"})
	settingstest.Eventually(t, "the level applies", func() bool { return e.level.Level() == slog.LevelDebug })
}

// fakeGame answers the game's operations for a logged-in caller with a
// fixed state; a purchase is always short of digits.
type fakeGame struct{}

func gameUnauthorized(ctx context.Context) gameapi.UnauthorizedApplicationProblemPlusJSONResponse {
	return gameapi.UnauthorizedApplicationProblemPlusJSONResponse{Body: api.NewProblem(ctx, 401, "log in"), Headers: gameapi.UnauthorizedResponseHeaders{WWWAuthenticate: new("Bearer")}}
}

func fakeState() api.GameState {
	zero := api.Amount{Display: "0"}
	return api.GameState{Balance: zero, Produced: zero, TotalProduced: zero, Rate: zero, PressYield: api.Amount{Mantissa: 1, Display: "1.000"},
		Multiplier: api.Amount{Mantissa: 1, Display: "1.000"}, Operators: []api.GameOperator{}, Upgrades: []api.GameUpgrade{},
		Achievements: []api.GameAchievement{}, Refactor: api.GameRefactor{Threshold: api.Amount{Mantissa: 1, Exponent: 6, Display: "1.000M"}}}
}

func (fakeGame) GetGame(ctx context.Context, _ gameapi.GetGameRequestObject) (gameapi.GetGameResponseObject, error) {
	if _, ok := auth.UserFrom(ctx); !ok {
		return gameapi.GetGame401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gameUnauthorized(ctx)}, nil
	}
	return gameapi.GetGame200JSONResponse(fakeState()), nil
}

func (fakeGame) PressEquals(ctx context.Context, req gameapi.PressEqualsRequestObject) (gameapi.PressEqualsResponseObject, error) {
	if _, ok := auth.UserFrom(ctx); !ok {
		return gameapi.PressEquals401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gameUnauthorized(ctx)}, nil
	}
	return gameapi.PressEquals200JSONResponse{Accepted: req.Body.Count, Game: fakeState()}, nil
}

func (fakeGame) BuyItem(ctx context.Context, _ gameapi.BuyItemRequestObject) (gameapi.BuyItemResponseObject, error) {
	return gameapi.BuyItem409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gameapi.ConflictApplicationProblemPlusJSONResponse(api.NewProblem(ctx, 409, "not possible now: the balance is short of the price"))}, nil
}

func (fakeGame) RefactorGame(ctx context.Context, _ gameapi.RefactorGameRequestObject) (gameapi.RefactorGameResponseObject, error) {
	return gameapi.RefactorGame409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gameapi.ConflictApplicationProblemPlusJSONResponse(api.NewProblem(ctx, 409, "not possible now"))}, nil
}

func (fakeGame) GetLeaderboard(context.Context, gameapi.GetLeaderboardRequestObject) (gameapi.GetLeaderboardResponseObject, error) {
	return gameapi.GetLeaderboard200JSONResponse{Entries: []api.LeaderboardEntry{{Rank: 1, Username: "demo", TotalProduced: api.Amount{Display: "0"}}}}, nil
}

func (fakeGame) GetHealthz(context.Context, gameapi.GetHealthzRequestObject) (gameapi.GetHealthzResponseObject, error) {
	return gameapi.GetHealthz200JSONResponse{Status: "ok"}, nil
}

func (fakeGame) GetReadyz(context.Context, gameapi.GetReadyzRequestObject) (gameapi.GetReadyzResponseObject, error) {
	return gameapi.GetReadyz200JSONResponse{Status: "ok"}, nil
}

// The public API forwards the game's operations with the caller's token;
// the page's /web/game routes need a session.
func TestGame(t *testing.T) {
	e := launch(t)
	if status, _, body := e.do("GET", "/v1/game", ""); status != 200 || body["balance"].(map[string]any)["display"] != "0" {
		t.Errorf("game: %d %v", status, body)
	}
	if status, _, body := e.do("POST", "/v1/game/presses", `{"count":4}`); status != 200 || body["accepted"] != json.Number("4") {
		t.Errorf("press: %d %v", status, body)
	}
	if status, _, body := e.do("POST", "/v1/game/purchases", `{"kind":"operator","id":"add"}`); status != 409 || body["status"] != json.Number("409") {
		t.Errorf("purchase: %d %v", status, body)
	}
	if status, _, body := e.do("POST", "/v1/game/purchases", `{"kind":"operator","id":"add","free":true}`); status != 400 {
		t.Errorf("purchase with an unknown member: %d %v", status, body)
	}
	if status, _, body := e.do("GET", "/v1/game/leaderboard?limit=1", ""); status != 200 || len(body["entries"].([]any)) != 1 {
		t.Errorf("leaderboard: %d %v", status, body)
	}
	e.token = ""
	if status, _, _ := e.do("GET", "/v1/game", ""); status != 401 {
		t.Errorf("anonymous game: %d", status)
	}
	if status, _, _ := e.send("GET", "/web/game", "", "", map[string]string{"Sec-Fetch-Site": "same-origin"}); status != 401 {
		t.Errorf("anonymous page game: %d", status)
	}
}
