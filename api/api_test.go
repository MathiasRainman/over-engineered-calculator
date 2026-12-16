package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// stub answers every operation with a fixed response or error.
type stub struct {
	err error
}

func (fake stub) CreateCalculation(context.Context, CreateCalculationRequestObject) (CreateCalculationResponseObject, error) {
	if fake.err != nil {
		return nil, fake.err
	}
	return CreateCalculation201JSONResponse{Body: Calculation{Result: "1"}}, nil
}

func (fake stub) ListCalculations(context.Context, ListCalculationsRequestObject) (ListCalculationsResponseObject, error) {
	return ListCalculations200JSONResponse{Items: []Calculation{}}, nil
}

func (fake stub) GetCalculation(ctx context.Context, _ GetCalculationRequestObject) (GetCalculationResponseObject, error) {
	return GetCalculation404ApplicationProblemPlusJSONResponse{
		NotFoundApplicationProblemPlusJSONResponse: NotFoundApplicationProblemPlusJSONResponse(NewProblem(ctx, http.StatusNotFound, "gone")),
	}, nil
}

func (fake stub) ClearCalculations(context.Context, ClearCalculationsRequestObject) (ClearCalculationsResponseObject, error) {
	return ClearCalculations204Response{}, nil
}

func (fake stub) GetHealthz(context.Context, GetHealthzRequestObject) (GetHealthzResponseObject, error) {
	return GetHealthz200JSONResponse{Status: "ok"}, nil
}

func (fake stub) GetReadyz(context.Context, GetReadyzRequestObject) (GetReadyzResponseObject, error) {
	return GetReadyz200JSONResponse{Status: "ok"}, nil
}

func (fake stub) GetGame(context.Context, GetGameRequestObject) (GetGameResponseObject, error) {
	return GetGame200JSONResponse{}, nil
}

func (fake stub) PressEquals(context.Context, PressEqualsRequestObject) (PressEqualsResponseObject, error) {
	return PressEquals200JSONResponse{}, nil
}

func (fake stub) BuyItem(context.Context, BuyItemRequestObject) (BuyItemResponseObject, error) {
	return BuyItem200JSONResponse{}, nil
}

func (fake stub) RefactorGame(context.Context, RefactorGameRequestObject) (RefactorGameResponseObject, error) {
	return RefactorGame200JSONResponse{}, nil
}

func (fake stub) GetLeaderboard(context.Context, GetLeaderboardRequestObject) (GetLeaderboardResponseObject, error) {
	return GetLeaderboard200JSONResponse{}, nil
}

func (fake stub) RemoveMyData(context.Context, RemoveMyDataRequestObject) (RemoveMyDataResponseObject, error) {
	return RemoveMyData204Response{}, nil
}

func newServer(test *testing.T, si StrictServerInterface) (http.Handler, *bytes.Buffer) {
	test.Helper()
	var logs bytes.Buffer
	mux := http.NewServeMux()
	Register(mux, si, slog.New(slog.NewJSONHandler(&logs, nil)))
	return http.MaxBytesHandler(mux, 1024), &logs
}

func do(test *testing.T, handler http.Handler, method, target, body string) *httptest.ResponseRecorder {
	test.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestSpecAndDocs(test *testing.T) {
	handler, _ := newServer(test, stub{})

	rec := do(test, handler, http.MethodGet, SpecPath, "")
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/yaml" || !bytes.Equal(rec.Body.Bytes(), spec) {
		test.Errorf("spec: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if !strings.HasPrefix(string(spec), "openapi: 3.") {
		test.Error("embedded spec is not the contract")
	}

	rec = do(test, handler, http.MethodGet, DocsPath, "")
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "swagger") || !strings.Contains(body, SpecPath) {
		test.Errorf("docs: %d %.200q", rec.Code, body)
	}
	for _, cdn := range []string{"unpkg.com", "cdn.jsdelivr", "cdnjs"} {
		if strings.Contains(body, cdn) {
			test.Errorf("docs page loads assets from %s", cdn)
		}
	}
}

type problemBody struct {
	Type     string       `json:"type"`
	Status   int          `json:"status"`
	Instance string       `json:"instance"`
	Detail   string       `json:"detail"`
	Errors   []FieldError `json:"errors"`
}

func decodeProblem(test *testing.T, rec *httptest.ResponseRecorder) problemBody {
	test.Helper()
	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		test.Errorf("Content-Type %q", ct)
	}
	var body problemBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		test.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	if body.Status != rec.Code {
		test.Errorf("problem status %d, response %d", body.Status, rec.Code)
	}
	return body
}

func TestRequestErrors(test *testing.T) {
	handler, logs := newServer(test, stub{})
	for _, tt := range []struct {
		name, body string
		status     int
		field      string
	}{
		{"empty body", "", 400, "body"},
		{"not JSON", "{", 400, "body"},
		{"array", "[]", 400, "body"},
		{"empty object", "{}", 400, "expression"},
		{"null", "null", 400, "expression"},
		{"null expression", `{"expression":null}`, 400, "expression"},
		{"unknown member", `{"expression":"1","precison":5}`, 400, "body"},
		{"trailing object", `{"expression":"1"}{"expression":"2"}`, 400, "body"},
		{"trailing garbage", `{"expression":"1"} x`, 400, "body"},
		{"wrong type", `{"expression":"1","precision":"high"}`, 400, "precision"},
		{"fraction", `{"expression":"1","precision":1.5}`, 400, "precision"},
		{"too large", `{"expression":"` + strings.Repeat("1", 2000) + `"}`, 413, ""},
	} {
		test.Run(tt.name, func(test *testing.T) {
			rec := do(test, handler, http.MethodPost, "/v1/calculations", tt.body)
			if rec.Code != tt.status {
				test.Fatalf("status %d, want %d: %s", rec.Code, tt.status, rec.Body)
			}
			body := decodeProblem(test, rec)
			if body.Instance != "/v1/calculations" {
				test.Errorf("instance %q", body.Instance)
			}
			if tt.field != "" && (len(body.Errors) != 1 || body.Errors[0].Field != tt.field || body.Type != "urn:problem:calculator:validation") {
				test.Errorf("problem %+v, want validation error on %s", body, tt.field)
			}
		})
	}
	if logs.Len() != 0 {
		test.Errorf("client errors were logged: %s", logs)
	}
}

func TestParamErrors(test *testing.T) {
	handler, _ := newServer(test, stub{})
	rec := do(test, handler, http.MethodGet, "/v1/calculations?limit=ten", "")
	body := decodeProblem(test, rec)
	if rec.Code != 400 || len(body.Errors) != 1 || body.Errors[0].Field != "limit" {
		test.Errorf("got %d %+v", rec.Code, body)
	}
}

func TestStrictPathInContext(test *testing.T) {
	handler, _ := newServer(test, stub{})
	rec := do(test, handler, http.MethodGet, "/v1/calculations/abc", "")
	if body := decodeProblem(test, rec); rec.Code != 404 || body.Instance != "/v1/calculations/abc" || body.Detail != "gone" {
		test.Errorf("got %d %+v", rec.Code, body)
	}
}

func TestResponseError(test *testing.T) {
	handler, logs := newServer(test, stub{err: errors.New("insert history entry: connection reset")})
	rec := do(test, handler, http.MethodPost, "/v1/calculations", `{"expression":"1"}`)
	body := decodeProblem(test, rec)
	if rec.Code != 500 || strings.Contains(rec.Body.String(), "connection reset") || body.Type != "about:blank" {
		test.Errorf("got %d %s", rec.Code, rec.Body)
	}
	lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], `"level":"ERROR"`) || !strings.Contains(lines[0], "connection reset") {
		test.Errorf("want one error log with the cause, got %q", logs.String())
	}
}

func TestEmptyExpressionReachesTheOperation(test *testing.T) {
	handler, _ := newServer(test, stub{})
	for _, body := range []string{`{"expression":""}`, `{"expression":"1"}` + "\n"} {
		if rec := do(test, handler, http.MethodPost, "/v1/calculations", body); rec.Code != 201 {
			test.Errorf("%s: status %d: %s", body, rec.Code, rec.Body)
		}
	}
}

func TestMediaType(test *testing.T) {
	handler, _ := newServer(test, stub{})
	for _, tt := range []struct {
		contentType string
		status      int
	}{
		{"application/json", 201},
		{"application/json; charset=utf-8", 201},
		{"Application/JSON", 201},
		{"", 415},
		{"text/plain", 415},
		{"application/x-www-form-urlencoded", 415},
		{"application/json-seq", 415},
	} {
		req := httptest.NewRequest(http.MethodPost, "/v1/calculations", strings.NewReader(`{"expression":"1"}`))
		if tt.contentType != "" {
			req.Header.Set("Content-Type", tt.contentType)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tt.status {
			test.Errorf("%q: status %d, want %d: %s", tt.contentType, rec.Code, tt.status, rec.Body)
			continue
		}
		if tt.status == 415 {
			decodeProblem(test, rec)
		}
	}
}

func TestTimeoutIsUnavailable(test *testing.T) {
	handler, logs := newServer(test, stub{err: fmt.Errorf("insert history entry: %w", context.DeadlineExceeded)})
	rec := do(test, handler, http.MethodPost, "/v1/calculations", `{"expression":"1"}`)
	if body := decodeProblem(test, rec); rec.Code != 503 || body.Type != "about:blank" {
		test.Errorf("got %d %+v", rec.Code, body)
	}
	if !strings.Contains(logs.String(), "deadline exceeded") {
		test.Errorf("the cause was not logged: %q", logs)
	}
}

func TestProblemMemberOrder(test *testing.T) {
	handler, _ := newServer(test, stub{})
	rec := do(test, handler, http.MethodPost, "/v1/calculations", "{}")
	if !strings.HasPrefix(rec.Body.String(), `{"type":"urn:problem:calculator:validation","title":`) {
		test.Errorf("body %s", rec.Body)
	}
}

func TestGameBodies(test *testing.T) {
	handler, _ := newServer(test, stub{})
	for _, tt := range []struct {
		name, path, body string
		status           int
		field            string
	}{
		{"press", "/v1/game/presses", `{"count":3}`, 200, ""},
		{"press without count", "/v1/game/presses", `{}`, 400, "count"},
		{"press null count", "/v1/game/presses", `{"count":null}`, 400, "count"},
		{"press unknown member", "/v1/game/presses", `{"count":1,"digits":9}`, 400, "body"},
		{"press fraction", "/v1/game/presses", `{"count":1.5}`, 400, "count"},
		{"press trailing", "/v1/game/presses", `{"count":1} 2`, 400, "body"},
		{"purchase", "/v1/game/purchases", `{"kind":"operator","id":"add"}`, 200, ""},
		{"purchase without id", "/v1/game/purchases", `{"kind":"operator"}`, 400, "id"},
		{"purchase without kind", "/v1/game/purchases", `{"id":"add"}`, 400, "kind"},
		{"refactor without body", "/v1/game/refactor", ``, 200, ""},
	} {
		test.Run(tt.name, func(test *testing.T) {
			rec := do(test, handler, http.MethodPost, tt.path, tt.body)
			if rec.Code != tt.status {
				test.Fatalf("status %d, want %d: %s", rec.Code, tt.status, rec.Body)
			}
			if tt.field == "" {
				return
			}
			if body := decodeProblem(test, rec); len(body.Errors) != 1 || body.Errors[0].Field != tt.field {
				test.Errorf("problem %+v, want validation error on %s", body, tt.field)
			}
		})
	}
}
