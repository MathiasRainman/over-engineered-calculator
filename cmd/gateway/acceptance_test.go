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
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/api/calculateapi"
	"github.com/MathiasRainman/over-engineered-calculator/api/deadletterapi"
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
	bearers    []string   // the Authorization headers the services got
	replays    [][]string // the ids of each bulk replay deadletter got
	deadletter int        // the calls deadletter got
	removals   []string   // "service user" for each removal game and deadletter got
}

func (fake *fakes) seen(ctx context.Context) (fail int) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	fake.requestIDs = append(fake.requestIDs, logging.RequestID(ctx))
	return fake.fail
}

type fakeCalculate struct{ *fakes }

func (fake fakeCalculate) CreateCalculation(ctx context.Context, req calculateapi.CreateCalculationRequestObject) (calculateapi.CreateCalculationResponseObject, error) {
	problem := api.NewProblem(ctx, fake.seen(ctx), "forced")
	switch problem.Status {
	case 413:
		return calculateapi.CreateCalculation413ApplicationProblemPlusJSONResponse{TooLargeApplicationProblemPlusJSONResponse: calculateapi.TooLargeApplicationProblemPlusJSONResponse(problem)}, nil
	case 415:
		return calculateapi.CreateCalculation415ApplicationProblemPlusJSONResponse{UnsupportedMediaTypeApplicationProblemPlusJSONResponse: calculateapi.UnsupportedMediaTypeApplicationProblemPlusJSONResponse(problem)}, nil
	case 500:
		return calculateapi.CreateCalculation500ApplicationProblemPlusJSONResponse{InternalErrorApplicationProblemPlusJSONResponse: calculateapi.InternalErrorApplicationProblemPlusJSONResponse(problem)}, nil
	case 503:
		return calculateapi.CreateCalculation503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: calculateapi.UnavailableApplicationProblemPlusJSONResponse(problem)}, nil
	}
	body := req.Body
	if body.Precision != nil && (*body.Precision < 1 || *body.Precision > 100) {
		vp := api.NewValidationProblem(ctx, api.FieldError{Field: "precision", Detail: "must be between 1 and 100"})
		return calculateapi.CreateCalculation400ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse: calculateapi.ValidationErrorApplicationProblemPlusJSONResponse(vp)}, nil
	}
	if idx := strings.IndexRune(body.Expression, 'ü'); idx >= 0 {
		var pos int32
		for range body.Expression[:idx] {
			pos++
		}
		return calculateapi.CreateCalculation422ApplicationProblemPlusJSONResponse(api.NewExpressionProblem(ctx, "unknown_name", pos, 1, "unknown name")), nil
	}
	calc := api.Calculation{
		Id: strconv.Itoa(len(fake.items) + 1), Expression: body.Expression, Canonical: body.Expression, Result: "42",
		Exact: true, AngleUnit: api.Radians, Precision: 34, CreatedAt: time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC),
		Steps: []api.CalculationStep{{Text: body.Expression, Value: "42", Exact: true}},
	}
	fake.mu.Lock()
	fake.items = append([]api.Calculation{calc}, fake.items...)
	fake.mu.Unlock()
	return calculateapi.CreateCalculation201JSONResponse(calc), nil
}

func (fake fakeCalculate) GetHealthz(context.Context, calculateapi.GetHealthzRequestObject) (calculateapi.GetHealthzResponseObject, error) {
	return calculateapi.GetHealthz200JSONResponse{Status: "ok"}, nil
}

func (fake fakeCalculate) GetReadyz(ctx context.Context, _ calculateapi.GetReadyzRequestObject) (calculateapi.GetReadyzResponseObject, error) {
	if fake.notReady {
		return calculateapi.GetReadyz503ApplicationProblemPlusJSONResponse(api.NewProblem(ctx, 503, "")), nil
	}
	return calculateapi.GetReadyz200JSONResponse{Status: "ok"}, nil
}

type fakeHistory struct{ *fakes }

func (fake fakeHistory) ListCalculations(ctx context.Context, req historyapi.ListCalculationsRequestObject) (historyapi.ListCalculationsResponseObject, error) {
	if _, ok := auth.UserFrom(ctx); !ok {
		return historyapi.ListCalculations401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauthorized(ctx)}, nil
	}
	switch problem := api.NewProblem(ctx, fake.seen(ctx), "forced"); problem.Status {
	case 500:
		return historyapi.ListCalculations500ApplicationProblemPlusJSONResponse{InternalErrorApplicationProblemPlusJSONResponse: historyapi.InternalErrorApplicationProblemPlusJSONResponse(problem)}, nil
	case 503:
		return historyapi.ListCalculations503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: historyapi.UnavailableApplicationProblemPlusJSONResponse(problem)}, nil
	}
	limit, start := 20, 0
	if pageSize := req.Params.Limit; pageSize != nil {
		limit = int(*pageSize)
	}
	if cursor := req.Params.Cursor; cursor != nil {
		start, _ = strconv.Atoi(*cursor)
	}
	if limit < 1 || limit > 100 {
		vp := api.NewValidationProblem(ctx, api.FieldError{Field: "limit", Detail: "must be between 1 and 100"})
		return historyapi.ListCalculations400ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse: historyapi.ValidationErrorApplicationProblemPlusJSONResponse(vp)}, nil
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	end := min(start+limit, len(fake.items))
	page := api.CalculationPage{Items: append([]api.Calculation{}, fake.items[start:end]...)}
	if end < len(fake.items) {
		page.NextCursor = new(strconv.Itoa(end))
	}
	return historyapi.ListCalculations200JSONResponse(page), nil
}

func (fake fakeHistory) GetCalculation(ctx context.Context, req historyapi.GetCalculationRequestObject) (historyapi.GetCalculationResponseObject, error) {
	if _, ok := auth.UserFrom(ctx); !ok {
		return historyapi.GetCalculation401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauthorized(ctx)}, nil
	}
	if problem := api.NewProblem(ctx, fake.seen(ctx), "forced"); problem.Status == 500 {
		return historyapi.GetCalculation500ApplicationProblemPlusJSONResponse{InternalErrorApplicationProblemPlusJSONResponse: historyapi.InternalErrorApplicationProblemPlusJSONResponse(problem)}, nil
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	for _, calc := range fake.items {
		if calc.Id == req.Id {
			return historyapi.GetCalculation200JSONResponse(calc), nil
		}
	}
	return historyapi.GetCalculation404ApplicationProblemPlusJSONResponse(api.NewProblem(ctx, 404, "no calculation with this id")), nil
}

func (fake fakeHistory) ClearCalculations(ctx context.Context, _ historyapi.ClearCalculationsRequestObject) (historyapi.ClearCalculationsResponseObject, error) {
	if _, ok := auth.UserFrom(ctx); !ok {
		return historyapi.ClearCalculations401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauthorized(ctx)}, nil
	}
	if problem := api.NewProblem(ctx, fake.seen(ctx), "forced"); problem.Status == 500 {
		return historyapi.ClearCalculations500ApplicationProblemPlusJSONResponse{InternalErrorApplicationProblemPlusJSONResponse: historyapi.InternalErrorApplicationProblemPlusJSONResponse(problem)}, nil
	}
	fake.mu.Lock()
	fake.items = nil
	fake.mu.Unlock()
	return historyapi.ClearCalculations204Response{}, nil
}

func (fake fakeHistory) GetHealthz(context.Context, historyapi.GetHealthzRequestObject) (historyapi.GetHealthzResponseObject, error) {
	return historyapi.GetHealthz200JSONResponse{Status: "ok"}, nil
}

func (fake fakeHistory) GetReadyz(context.Context, historyapi.GetReadyzRequestObject) (historyapi.GetReadyzResponseObject, error) {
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

func (buf *syncBuffer) Write(data []byte) (int, error) {
	buf.mu.Lock()
	defer buf.mu.Unlock()
	return buf.buf.Write(data)
}

func (buf *syncBuffer) String() string {
	buf.mu.Lock()
	defer buf.mu.Unlock()
	return buf.buf.String()
}

type env struct {
	test       *testing.T
	base       string
	fake       *fakes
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
func launch(test *testing.T) *env {
	test.Helper()
	fake := &fakes{}
	iss := authtest.Start(test)
	verifier := iss.Verifier(test)
	serve := func(register func(*http.ServeMux)) *httptest.Server {
		mux := http.NewServeMux()
		register(mux)
		record := http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
			fake.mu.Lock()
			fake.bearers = append(fake.bearers, req.Header.Get("Authorization"))
			fake.mu.Unlock()
			verifier.Middleware(mux).ServeHTTP(res, req)
		})
		srv := httptest.NewServer(httpserver.RequestID()(record))
		test.Cleanup(srv.Close)
		return srv
	}
	discard := slog.New(slog.DiscardHandler)
	calc := serve(func(routes *http.ServeMux) { calculateapi.Register(routes, fakeCalculate{fake}, discard) })
	hist := serve(func(routes *http.ServeMux) { historyapi.Register(routes, fakeHistory{fake}, discard) })
	game := serve(func(routes *http.ServeMux) { gameapi.Register(routes, fakeGame{fake}, discard) })
	deadletter := serve(func(routes *http.ServeMux) { deadletterapi.Register(routes, fakeDeadletter{fake}, discard) })

	logs := &syncBuffer{}
	pubsubtest.Start(test)
	cfgSrv := settingstest.Start(test)
	level := new(slog.LevelVar)
	ctx, cancel := context.WithCancel(context.Background())
	addrc := make(chan net.Addr, 1)
	done := make(chan error, 1)
	// The issuer sends the browser back to PUBLIC_URL, so the port is chosen
	// first; the gateway serves on this listener, so no one else can take it.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { _ = listener.Close() }) // for a start that fails before serving
	addr := listener.Addr().String()
	cfg := config{
		Addr: addr, listener: listener, CalculateURL: calc.URL, HistoryURL: hist.URL, GameURL: game.URL, DatabaseURL: pgtest.NewDatabase(test), Auth: iss.Config(),
		Session:   web.SessionConfig{ClientID: "calculator-web", ClientSecret: "secret", Key: make([]byte, 32), PublicURL: "http://" + addr},
		ConfigURL: cfgSrv.URL, PubSubProjectID: pubsubtest.ProjectID, DeadletterURL: deadletter.URL, level: level,
	}
	logger := logging.New(logs, logging.Options{Level: level, Service: "gateway"})
	go func() { done <- run(ctx, cfg, logger, func(bound net.Addr) { addrc <- bound }) }()
	test.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			test.Errorf("gateway: %v", err)
		}
	})
	select {
	case bound := <-addrc:
		jar, _ := cookiejar.New(nil)
		return &env{test: test, base: "http://" + bound.String(), fake: fake, calc: calc, hist: hist, game: game, logs: logs, cfg: cfgSrv, level: level,
			iss: iss, token: iss.Token(test, "user-1", "demo"), client: &http.Client{Jar: jar}}
	case err := <-done:
		// The cleanup reads done once more; without this it would wait for ever.
		done <- nil
		test.Fatalf("gateway did not start: %v", err)
	}
	return nil
}

// send does one request; contentType is set when not empty.
func (stack *env) send(method, path, contentType, body string, header map[string]string) (int, http.Header, string) {
	stack.test.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, stack.base+path, strings.NewReader(body))
	if err != nil {
		stack.test.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if stack.token != "" {
		req.Header.Set("Authorization", "Bearer "+stack.token)
	}
	for key, val := range header {
		req.Header.Set(key, val)
	}
	resp, err := stack.client.Do(req)
	if err != nil {
		stack.test.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		stack.test.Fatal(err)
	}
	return resp.StatusCode, resp.Header, string(raw)
}

// do is send for the JSON API, with the body decoded.
func (stack *env) do(method, path, body string) (int, http.Header, map[string]any) {
	stack.test.Helper()
	ct := ""
	if body != "" {
		ct = "application/json"
	}
	status, hdr, raw := stack.send(method, path, ct, body, nil)
	var out map[string]any
	if strings.TrimSpace(raw) != "" {
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&out); err != nil {
			stack.test.Fatalf("%s %s: body %q is not a JSON object: %v", method, path, raw, err)
		}
	}
	return status, hdr, out
}

func TestAPI(test *testing.T) {
	stack := launch(test)

	status, hdr, created := stack.do("POST", "/v1/calculations", `{"expression":"6*7","precision":34}`)
	if status != 201 || created["result"] != "42" || created["canonical"] != "6*7" || created["precision"] != json.Number("34") ||
		fmt.Sprint(created["steps"]) != "[map[exact:true text:6*7 value:42]]" {
		test.Fatalf("POST: %d %v", status, created)
	}
	if loc := hdr.Get("Location"); loc != "/v1/calculations/"+created["id"].(string) {
		test.Errorf("Location %q for %v", loc, created["id"])
	}

	status, _, got := stack.do("GET", "/v1/calculations/"+created["id"].(string), "")
	if status != 200 {
		test.Fatalf("GET one: %d %v", status, got)
	}
	for key, val := range created {
		if !reflect.DeepEqual(got[key], val) {
			test.Errorf("GET %s = %v, POST returned %v", key, got[key], val)
		}
	}

	for _, input := range []string{"2", "3", "4", "5"} {
		stack.do("POST", "/v1/calculations", `{"expression":"`+input+`"}`)
	}
	var seen []string
	path := "/v1/calculations?limit=2"
	for range 10 {
		status, _, page := stack.do("GET", path, "")
		if status != 200 {
			test.Fatalf("list: %d %v", status, page)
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
		test.Errorf("pages gave %v", seen)
	}

	if status, _, _ := stack.do("DELETE", "/v1/calculations", ""); status != 204 {
		test.Fatalf("DELETE: %d", status)
	}
	if _, _, page := stack.do("GET", "/v1/calculations", ""); len(page["items"].([]any)) != 0 || page["next_cursor"] != nil {
		test.Errorf("after clear: %v", page)
	}
}

func TestProblems(test *testing.T) {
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
		test.Run(tt.name, func(test *testing.T) {
			stack := launch(test)
			stack.fake.fail = tt.fail
			if tt.down {
				stack.calc.Close()
				stack.hist.Close()
			}
			status, hdr, raw := stack.send(tt.method, tt.path, tt.contentType, tt.body, nil)
			var body map[string]any
			dec := json.NewDecoder(strings.NewReader(raw))
			dec.UseNumber()
			if err := dec.Decode(&body); err != nil {
				test.Fatalf("body %q: %v", raw, err)
			}
			if status != tt.status || body["status"] != json.Number(strconv.Itoa(tt.status)) {
				test.Fatalf("status %d, want %d: %v", status, tt.status, body)
			}
			if ct := hdr.Get("Content-Type"); ct != "application/problem+json" {
				test.Errorf("Content-Type %q", ct)
			}
			if body["request_id"] != hdr.Get("X-Request-Id") {
				test.Errorf("request_id %v, header %q", body["request_id"], hdr.Get("X-Request-Id"))
			}
			for key, val := range tt.check {
				if body[key] != val {
					test.Errorf("%s = %v, want %v (body %v)", key, body[key], val, body)
				}
			}
			if reached := len(stack.fake.requestIDs) > 0; reached != tt.reached {
				test.Errorf("reached a service: %v, want %v", reached, tt.reached)
			}
			// A service's own 500 or 503 was logged by that service, not again here.
			errors := strings.Count(stack.logs.String(), `"severity":"ERROR"`)
			if want := map[bool]int{true: 1}[tt.status >= 500 && tt.fail == 0]; errors != want {
				test.Errorf("%d error lines, want %d: %s", errors, want, stack.logs)
			}
		})
	}
}

func TestAuth(test *testing.T) {
	stack := launch(test)
	token := stack.token
	if status, hdr, body := stack.do("POST", "/v1/calculations", `{"expression":"1"}`); status != 201 || hdr.Get("Location") == "" {
		test.Errorf("logged in: %d %v %v, want 201 with Location", status, hdr, body)
	}
	stack.token = ""
	if status, hdr, body := stack.do("POST", "/v1/calculations", `{"expression":"1"}`); status != 201 || hdr.Get("Location") != "" {
		test.Errorf("anonymous: %d %v %v, want 201 without Location", status, hdr, body)
	}
	for _, route := range [][2]string{{"GET", "/v1/calculations"}, {"GET", "/v1/calculations/1"}, {"DELETE", "/v1/calculations"}} {
		if status, hdr, body := stack.do(route[0], route[1], ""); status != 401 || hdr.Get("WWW-Authenticate") != "Bearer" || body["status"] != json.Number("401") {
			test.Errorf("anonymous %s %s: %d %v %v, want history's 401", route[0], route[1], status, hdr, body)
		}
	}
	if got := strings.Join(stack.fake.bearers, ","); got != "Bearer "+token+",,,," {
		test.Errorf("services got %q; want the token unchanged, then none", got)
	}
	stack.token = "x.y.z"
	if status, hdr, _ := stack.do("GET", "/v1/calculations", ""); status != 401 || !strings.Contains(hdr.Get("WWW-Authenticate"), "invalid_token") || len(stack.fake.bearers) != 5 {
		test.Errorf("bad token: %d %v, reached %d", status, hdr, len(stack.fake.bearers))
	}
}

func TestRequestIDReachesServices(test *testing.T) {
	stack := launch(test)
	hdr := map[string]string{"X-Request-Id": "trace-42"}
	stack.send("POST", "/v1/calculations", "application/json", `{"expression":"1"}`, hdr)
	stack.send("GET", "/v1/calculations", "", "", hdr)
	if got := strings.Join(stack.fake.requestIDs, ","); got != "trace-42,trace-42" {
		test.Errorf("services saw request ids %q", got)
	}
}

func TestHealth(test *testing.T) {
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
		test.Run(tt.name, func(test *testing.T) {
			stack := launch(test)
			stack.fake.notReady = tt.notReady
			if tt.histDown {
				stack.hist.Close()
			}
			if tt.gameDown {
				stack.game.Close()
			}
			if status, _, body := stack.do("GET", "/healthz", ""); status != 200 || body["status"] != "ok" {
				test.Errorf("healthz: %d %v", status, body)
			}
			if status, _, body := stack.do("GET", "/readyz", ""); status != tt.ready {
				test.Errorf("readyz: %d %v, want %d", status, body, tt.ready)
			}
		})
	}
}

func TestWeb(test *testing.T) {
	stack := launch(test)
	stack.token = "" // the page logs in with a session cookie
	const form = "application/x-www-form-urlencoded"
	htmx := map[string]string{"HX-Request": "true", "Sec-Fetch-Site": "same-origin"}

	if _, _, body := stack.send("GET", "/", "", "", nil); !strings.Contains(body, `href="/auth/login"`) || !strings.Contains(body, "to keep a history") {
		test.Fatalf("anonymous page: %s", body)
	}
	// The client follows the issuer back to the callback and on to the page.
	if status, _, body := stack.send("GET", "/auth/login", "", "", nil); status != 200 || !strings.Contains(body, `demo</span>`) {
		test.Fatalf("after login: %d %s", status, body)
	}

	// The settings page needs the role config-writer, which this login lacks.
	if status, _, body := stack.send("GET", "/settings", "", "", nil); status != 403 || !strings.Contains(body, "needs the role config-writer") {
		test.Fatalf("GET /settings without the role: %d %s", status, body)
	}
	if status, _, _ := stack.send("POST", "/web/settings", form, "key=log_level&value=debug", htmx); status != 403 {
		test.Fatalf("POST /web/settings without the role: %d", status)
	}

	for _, path := range []string{"/", "/game"} {
		if status, _, body := stack.send("GET", path, "", "", nil); status != 200 || !strings.Contains(body, `hx-post="/web/calculate"`) && !strings.Contains(body, `data-game="root"`) {
			test.Fatalf("GET %s: %d %s", path, status, body)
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
		status, _, body := stack.send(tt.method, tt.path, form, tt.body, htmx)
		if status != tt.status || !strings.Contains(body, tt.contains) {
			test.Errorf("%s: %d %s; want %d with %q", tt.name, status, body, tt.status, tt.contains)
		}
	}
	if len(stack.fake.items) != 0 {
		test.Errorf("history after clear: %v", stack.fake.items)
	}

	status, hdr, _ := stack.send("POST", "/auth/logout", "", "", htmx)
	if status != 204 || !strings.HasPrefix(hdr.Get("HX-Redirect"), stack.iss.URL+"/logout?") {
		test.Errorf("logout: %d %v", status, hdr)
	}
	if _, _, body := stack.send("GET", "/", "", "", nil); !strings.Contains(body, `href="/auth/login"`) {
		test.Errorf("still logged in after logout")
	}
}

func TestLoadConfig(test *testing.T) {
	env := func(values map[string]string) func(string) (string, bool) {
		return func(key string) (string, bool) { val, ok := values[key]; return val, ok }
	}
	urls := map[string]string{
		"CALCULATE_URL": "http://calculate:8080", "HISTORY_URL": "http://history:8080", "GAME_URL": "http://game:8080", "DATABASE_URL": "postgres://db/calc",
		"OIDC_ISSUER_URL": "http://localhost:8180/realms/calculator", "OIDC_AUDIENCE": "calculator-api", "OIDC_CLIENT_SECRET": "s",
		"SESSION_KEY": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", "PUBLIC_URL": "http://localhost:8080/",
		"CONFIG_URL": "http://config:8080", "PUBSUB_PROJECT_ID": "p", "DEADLETTER_URL": "http://deadletter:8080",
	}

	cfg, err := loadConfig(env(urls))
	if err != nil || cfg.Addr != ":8080" || cfg.LogLevel != slog.LevelInfo || cfg.Environment != "local" || cfg.CalculateURL != urls["CALCULATE_URL"] ||
		cfg.Session.ClientID != "calculator-web" || cfg.Session.PublicURL != "http://localhost:8080" || len(cfg.Session.Key) != 32 ||
		cfg.ConfigURL != "http://config:8080" || cfg.PubSubProjectID != "p" || cfg.DeadletterURL != "http://deadletter:8080" {
		test.Errorf("defaults: %+v, %v", cfg, err)
	}
	_, err = loadConfig(env(map[string]string{"LOG_LEVEL": "loud", "HISTORY_URL": "history:8080", "GAME_URL": "game", "SESSION_KEY": "c2hvcnQ=", "PUBLIC_URL": "localhost", "CONFIG_URL": "config", "DEADLETTER_URL": "deadletter"}))
	for _, want := range []string{"CALCULATE_URL is required", "HISTORY_URL: must be", "GAME_URL: must be", "LOG_LEVEL", "SESSION_KEY: must be", "PUBLIC_URL: must be", "OIDC_ISSUER_URL is required", "OIDC_CLIENT_SECRET is required", "DATABASE_URL is required", "CONFIG_URL: must be", "PUBSUB_PROJECT_ID is required", "DEADLETTER_URL: must be"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			test.Errorf("want %q reported, got %v", want, err)
		}
	}
}

// log_level is a runtime setting: a change applies to the running gateway.
func TestRuntimeLogLevel(test *testing.T) {
	stack := launch(test)
	if stack.level.Level() != slog.LevelInfo {
		test.Fatalf("level at start %v", stack.level.Level())
	}
	stack.cfg.Set(test, map[string]string{"log_level": "debug"})
	settingstest.Eventually(test, "the level applies", func() bool { return stack.level.Level() == slog.LevelDebug })
}

// fakeGame answers the game's operations for a logged-in caller with a
// fixed state; a purchase is always short of digits.
type fakeGame struct{ fake *fakes }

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
func TestGame(test *testing.T) {
	stack := launch(test)
	if status, _, body := stack.do("GET", "/v1/game", ""); status != 200 || body["balance"].(map[string]any)["display"] != "0" {
		test.Errorf("game: %d %v", status, body)
	}
	if status, _, body := stack.do("POST", "/v1/game/presses", `{"count":4}`); status != 200 || body["accepted"] != json.Number("4") {
		test.Errorf("press: %d %v", status, body)
	}
	if status, _, body := stack.do("POST", "/v1/game/purchases", `{"kind":"operator","id":"add"}`); status != 409 || body["status"] != json.Number("409") {
		test.Errorf("purchase: %d %v", status, body)
	}
	if status, _, body := stack.do("POST", "/v1/game/purchases", `{"kind":"operator","id":"add","free":true}`); status != 400 {
		test.Errorf("purchase with an unknown member: %d %v", status, body)
	}
	if status, _, body := stack.do("GET", "/v1/game/leaderboard?limit=1", ""); status != 200 || len(body["entries"].([]any)) != 1 {
		test.Errorf("leaderboard: %d %v", status, body)
	}
	stack.token = ""
	if status, _, _ := stack.do("GET", "/v1/game", ""); status != 401 {
		test.Errorf("anonymous game: %d", status)
	}
	if status, _, _ := stack.send("GET", "/web/game", "", "", map[string]string{"Sec-Fetch-Site": "same-origin"}); status != 401 {
		test.Errorf("anonymous page game: %d", status)
	}
}

// fakeDeadletter lists one dead letter and replays any id, checking the
// role on the forwarded token as deadletter does.
type fakeDeadletter struct{ fake *fakes }

// operator is the refusal for a caller who is not a deadletter operator, if any.
func (dl fakeDeadletter) operator(ctx context.Context) (status int, problem api.Problem) {
	dl.fake.seen(ctx)
	dl.fake.mu.Lock()
	dl.fake.deadletter++
	dl.fake.mu.Unlock()
	user, ok := auth.UserFrom(ctx)
	switch {
	case !ok:
		return 401, api.NewProblem(ctx, 401, "log in")
	case !user.HasRole(web.OperatorRole):
		return 403, api.NewProblem(ctx, 403, "needs the role")
	}
	return 0, api.Problem{}
}

func (dl fakeDeadletter) ListDeadLetters(ctx context.Context, _ deadletterapi.ListDeadLettersRequestObject) (deadletterapi.ListDeadLettersResponseObject, error) {
	switch status, issue := dl.operator(ctx); status {
	case 401:
		return deadletterapi.ListDeadLetters401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: deadletterapi.UnauthorizedApplicationProblemPlusJSONResponse{Body: issue}}, nil
	case 403:
		return deadletterapi.ListDeadLetters403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: deadletterapi.ForbiddenApplicationProblemPlusJSONResponse(issue)}, nil
	}
	return deadletterapi.ListDeadLetters200JSONResponse{Items: []deadletterapi.DeadLetter{{
		Id: "0193a5e0-0000-7000-8000-000000000001", SourceSubscription: "history-calculations", SourceTopic: "calculations",
		Type: new("calculation.performed"), ReceivedAt: time.Date(2026, 12, 11, 9, 30, 0, 0, time.UTC), Status: deadletterapi.DeadLetterStatusDead,
	}}}, nil
}

func (dl fakeDeadletter) ReplayDeadLetters(ctx context.Context, req deadletterapi.ReplayDeadLettersRequestObject) (deadletterapi.ReplayDeadLettersResponseObject, error) {
	switch status, issue := dl.operator(ctx); status {
	case 401:
		return deadletterapi.ReplayDeadLetters401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: deadletterapi.UnauthorizedApplicationProblemPlusJSONResponse{Body: issue}}, nil
	case 403:
		return deadletterapi.ReplayDeadLetters403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: deadletterapi.ForbiddenApplicationProblemPlusJSONResponse(issue)}, nil
	}
	dl.fake.mu.Lock()
	dl.fake.replays = append(dl.fake.replays, req.Body.Ids)
	dl.fake.mu.Unlock()
	results := []deadletterapi.ReplayResult{}
	for _, id := range req.Body.Ids {
		results = append(results, deadletterapi.ReplayResult{Id: id, Outcome: deadletterapi.ReplayResultOutcomeReplayed})
	}
	return deadletterapi.ReplayDeadLetters200JSONResponse{Results: results}, nil
}

func (fakeDeadletter) ReplayDeadLetter(ctx context.Context, _ deadletterapi.ReplayDeadLetterRequestObject) (deadletterapi.ReplayDeadLetterResponseObject, error) {
	return deadletterapi.ReplayDeadLetter404ApplicationProblemPlusJSONResponse(api.NewProblem(ctx, 404, "not found")), nil
}

func (fakeDeadletter) GetHealthz(context.Context, deadletterapi.GetHealthzRequestObject) (deadletterapi.GetHealthzResponseObject, error) {
	return deadletterapi.GetHealthz200JSONResponse{Status: "ok"}, nil
}

func (fakeDeadletter) GetReadyz(context.Context, deadletterapi.GetReadyzRequestObject) (deadletterapi.GetReadyzResponseObject, error) {
	return deadletterapi.GetReadyz200JSONResponse{Status: "ok"}, nil
}

// The dead-letters page shows to a deadletter operator only, and reaches
// deadletter with the session's token; without the role it answers 403
// and deadletter is never asked.
func TestWebDeadLetters(test *testing.T) {
	stack := launch(test)
	stack.token = "" // the page logs in with a session cookie
	const form = "application/x-www-form-urlencoded"
	htmx := map[string]string{"HX-Request": "true", "Sec-Fetch-Site": "same-origin"}
	const id = "0193a5e0-0000-7000-8000-000000000001"

	if status, _, body := stack.send("GET", "/auth/login", "", "", nil); status != 200 || strings.Contains(body, `href="/dead-letters"`) {
		test.Fatalf("after login without the role: %d, or the navigation links to the dead letters", status)
	}
	if status, _, body := stack.send("GET", "/dead-letters", "", "", nil); status != 403 || !strings.Contains(body, "need the role deadletter-operator") {
		test.Fatalf("GET /dead-letters without the role: %d %s", status, body)
	}
	if status, _, _ := stack.send("POST", "/web/dead-letters/replay", form, "scope=selected&id="+id, htmx); status != 403 {
		test.Fatalf("POST /web/dead-letters/replay without the role: %d", status)
	}
	if stack.fake.deadletter != 0 {
		test.Fatalf("deadletter was called %d times without the role", stack.fake.deadletter)
	}

	// A fresh session for a user with the role.
	stack.iss.Roles = []string{web.OperatorRole}
	jar, _ := cookiejar.New(nil)
	stack.client = &http.Client{Jar: jar}
	if status, _, body := stack.send("GET", "/auth/login", "", "", nil); status != 200 || !strings.Contains(body, `<a href="/dead-letters">Dead letters</a>`) {
		test.Fatalf("after login with the role: %d, no link to the dead letters", status)
	}
	// The fake answers 401 without a token and 403 without the role, so a
	// listing proves the session's token was forwarded.
	if status, _, body := stack.send("GET", "/dead-letters", "", "", nil); status != 200 || !strings.Contains(body, `<tr data-id="`+id+`"`) || !strings.Contains(body, "history-calculations") {
		test.Fatalf("GET /dead-letters: %d %s", status, body)
	}
	if status, _, body := stack.send("POST", "/web/dead-letters/replay", form, "scope=shown&shown="+id, htmx); status != 200 || !strings.Contains(body, "Replayed 1 of 1.") {
		test.Fatalf("POST /web/dead-letters/replay: %d %s", status, body)
	}
	if len(stack.fake.replays) != 1 || !slices.Equal(stack.fake.replays[0], []string{id}) {
		test.Errorf("replays %v", stack.fake.replays)
	}
}

// removal records a removal by service for the token's user; without one it is false.
func (fake *fakes) removal(ctx context.Context, service string) bool {
	user, ok := auth.UserFrom(ctx)
	if !ok {
		return false
	}
	fake.mu.Lock()
	fake.removals = append(fake.removals, service+" "+user.ID)
	fake.mu.Unlock()
	return true
}

func (game fakeGame) RemoveGame(ctx context.Context, _ gameapi.RemoveGameRequestObject) (gameapi.RemoveGameResponseObject, error) {
	if !game.fake.removal(ctx, "game") {
		return gameapi.RemoveGame401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gameUnauthorized(ctx)}, nil
	}
	return gameapi.RemoveGame204Response{}, nil
}

// RemoveMyDeadLetters needs a user but not the role, as deadletter does.
func (dl fakeDeadletter) RemoveMyDeadLetters(ctx context.Context, _ deadletterapi.RemoveMyDeadLettersRequestObject) (deadletterapi.RemoveMyDeadLettersResponseObject, error) {
	if !dl.fake.removal(ctx, "deadletter") {
		return deadletterapi.RemoveMyDeadLetters401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: deadletterapi.UnauthorizedApplicationProblemPlusJSONResponse{Body: api.NewProblem(ctx, 401, "log in")}}, nil
	}
	return deadletterapi.RemoveMyDeadLetters204Response{}, nil
}

// DELETE /v1/me/data removes in history, game and deadletter with the
// caller's token, and answers 503 when one of them fails.
func TestRemoveMyData(test *testing.T) {
	stack := launch(test)
	if status, _, _ := stack.do("POST", "/v1/calculations", `{"expression":"6*7"}`); status != 201 {
		test.Fatalf("calculate: %d", status)
	}
	if status, _, body := stack.do("DELETE", "/v1/me/data", ""); status != 204 {
		test.Fatalf("remove: %d %v", status, body)
	}
	slices.Sort(stack.fake.removals)
	if len(stack.fake.items) != 0 || !slices.Equal(stack.fake.removals, []string{"deadletter user-1", "game user-1"}) {
		test.Errorf("after removal: history %v, removals %v", stack.fake.items, stack.fake.removals)
	}

	stack.fake.fail = 500
	status, _, body := stack.do("DELETE", "/v1/me/data", "")
	if status != 503 || !strings.Contains(fmt.Sprint(body["detail"]), "sending the request again is safe") {
		test.Errorf("history fails: %d %v", status, body)
	}
	stack.fake.fail = 0

	stack.token = ""
	if status, hdr, _ := stack.do("DELETE", "/v1/me/data", ""); status != 401 || hdr.Get("WWW-Authenticate") == "" {
		test.Errorf("without a token: %d %v", status, hdr)
	}
}

// The page's removal ends every session of the user and lands on the front
// page logged out.
func TestWebRemoveMyData(test *testing.T) {
	stack := launch(test)
	stack.token = "" // the page logs in with a session cookie
	other := &http.Client{}
	other.Jar, _ = cookiejar.New(nil)
	first := stack.client
	stack.client = other
	stack.send("GET", "/auth/login", "", "", nil) // a second browser
	stack.client = first
	if status, _, body := stack.send("GET", "/auth/login", "", "", nil); status != 200 || !strings.Contains(body, `href="/remove-my-data"`) {
		test.Fatalf("after login: %d, or no link to the removal", status)
	}
	if status, _, body := stack.send("GET", "/remove-my-data", "", "", nil); status != 200 || !strings.Contains(body, `action="/web/me/data/remove"`) {
		test.Fatalf("GET /remove-my-data: %d %s", status, body)
	}
	status, _, body := stack.send("POST", "/web/me/data/remove", "", "", map[string]string{"Sec-Fetch-Site": "same-origin"})
	if status != 200 || !strings.Contains(body, `href="/auth/login"`) || strings.Contains(body, `demo</span>`) {
		test.Fatalf("after removal: %d, not on the front page logged out: %s", status, body)
	}
	if len(stack.fake.removals) != 2 {
		test.Errorf("removals %v", stack.fake.removals)
	}
	stack.client = other
	if _, _, body := stack.send("GET", "/", "", "", nil); !strings.Contains(body, `href="/auth/login"`) {
		test.Error("the other browser is still logged in")
	}
}
