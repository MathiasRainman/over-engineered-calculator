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

func (s stub) CreateCalculation(context.Context, CreateCalculationRequestObject) (CreateCalculationResponseObject, error) {
	if s.err != nil {
		return nil, s.err
	}
	return CreateCalculation201JSONResponse{Body: Calculation{Result: "1"}}, nil
}

func (s stub) ListCalculations(context.Context, ListCalculationsRequestObject) (ListCalculationsResponseObject, error) {
	return ListCalculations200JSONResponse{Items: []Calculation{}}, nil
}

func (s stub) GetCalculation(ctx context.Context, _ GetCalculationRequestObject) (GetCalculationResponseObject, error) {
	return GetCalculation404ApplicationProblemPlusJSONResponse{
		NotFoundApplicationProblemPlusJSONResponse: NotFoundApplicationProblemPlusJSONResponse(NewProblem(ctx, http.StatusNotFound, "gone")),
	}, nil
}

func (s stub) ClearCalculations(context.Context, ClearCalculationsRequestObject) (ClearCalculationsResponseObject, error) {
	return ClearCalculations204Response{}, nil
}

func (s stub) GetHealthz(context.Context, GetHealthzRequestObject) (GetHealthzResponseObject, error) {
	return GetHealthz200JSONResponse{Status: "ok"}, nil
}

func (s stub) GetReadyz(context.Context, GetReadyzRequestObject) (GetReadyzResponseObject, error) {
	return GetReadyz200JSONResponse{Status: "ok"}, nil
}

func (s stub) GetGame(context.Context, GetGameRequestObject) (GetGameResponseObject, error) {
	return GetGame200JSONResponse{}, nil
}

func (s stub) PressEquals(context.Context, PressEqualsRequestObject) (PressEqualsResponseObject, error) {
	return PressEquals200JSONResponse{}, nil
}

func (s stub) BuyItem(context.Context, BuyItemRequestObject) (BuyItemResponseObject, error) {
	return BuyItem200JSONResponse{}, nil
}

func (s stub) RefactorGame(context.Context, RefactorGameRequestObject) (RefactorGameResponseObject, error) {
	return RefactorGame200JSONResponse{}, nil
}

func (s stub) GetLeaderboard(context.Context, GetLeaderboardRequestObject) (GetLeaderboardResponseObject, error) {
	return GetLeaderboard200JSONResponse{}, nil
}

func newServer(t *testing.T, si StrictServerInterface) (http.Handler, *bytes.Buffer) {
	t.Helper()
	var logs bytes.Buffer
	mux := http.NewServeMux()
	Register(mux, si, slog.New(slog.NewJSONHandler(&logs, nil)))
	return http.MaxBytesHandler(mux, 1024), &logs
}

func do(t *testing.T, h http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestSpecAndDocs(t *testing.T) {
	h, _ := newServer(t, stub{})

	rec := do(t, h, http.MethodGet, SpecPath, "")
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/yaml" || !bytes.Equal(rec.Body.Bytes(), spec) {
		t.Errorf("spec: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if !strings.HasPrefix(string(spec), "openapi: 3.") {
		t.Error("embedded spec is not the contract")
	}

	rec = do(t, h, http.MethodGet, DocsPath, "")
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "swagger") || !strings.Contains(body, SpecPath) {
		t.Errorf("docs: %d %.200q", rec.Code, body)
	}
	for _, cdn := range []string{"unpkg.com", "cdn.jsdelivr", "cdnjs"} {
		if strings.Contains(body, cdn) {
			t.Errorf("docs page loads assets from %s", cdn)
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

func decodeProblem(t *testing.T, rec *httptest.ResponseRecorder) problemBody {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Errorf("Content-Type %q", ct)
	}
	var p problemBody
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	if p.Status != rec.Code {
		t.Errorf("problem status %d, response %d", p.Status, rec.Code)
	}
	return p
}

func TestRequestErrors(t *testing.T) {
	h, logs := newServer(t, stub{})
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
		t.Run(tt.name, func(t *testing.T) {
			rec := do(t, h, http.MethodPost, "/v1/calculations", tt.body)
			if rec.Code != tt.status {
				t.Fatalf("status %d, want %d: %s", rec.Code, tt.status, rec.Body)
			}
			p := decodeProblem(t, rec)
			if p.Instance != "/v1/calculations" {
				t.Errorf("instance %q", p.Instance)
			}
			if tt.field != "" && (len(p.Errors) != 1 || p.Errors[0].Field != tt.field || p.Type != "urn:problem:calculator:validation") {
				t.Errorf("problem %+v, want validation error on %s", p, tt.field)
			}
		})
	}
	if logs.Len() != 0 {
		t.Errorf("client errors were logged: %s", logs)
	}
}

func TestParamErrors(t *testing.T) {
	h, _ := newServer(t, stub{})
	rec := do(t, h, http.MethodGet, "/v1/calculations?limit=ten", "")
	p := decodeProblem(t, rec)
	if rec.Code != 400 || len(p.Errors) != 1 || p.Errors[0].Field != "limit" {
		t.Errorf("got %d %+v", rec.Code, p)
	}
}

func TestStrictPathInContext(t *testing.T) {
	h, _ := newServer(t, stub{})
	rec := do(t, h, http.MethodGet, "/v1/calculations/abc", "")
	if p := decodeProblem(t, rec); rec.Code != 404 || p.Instance != "/v1/calculations/abc" || p.Detail != "gone" {
		t.Errorf("got %d %+v", rec.Code, p)
	}
}

func TestResponseError(t *testing.T) {
	h, logs := newServer(t, stub{err: errors.New("insert history entry: connection reset")})
	rec := do(t, h, http.MethodPost, "/v1/calculations", `{"expression":"1"}`)
	p := decodeProblem(t, rec)
	if rec.Code != 500 || strings.Contains(rec.Body.String(), "connection reset") || p.Type != "about:blank" {
		t.Errorf("got %d %s", rec.Code, rec.Body)
	}
	lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], `"level":"ERROR"`) || !strings.Contains(lines[0], "connection reset") {
		t.Errorf("want one error log with the cause, got %q", logs.String())
	}
}

func TestEmptyExpressionReachesTheOperation(t *testing.T) {
	h, _ := newServer(t, stub{})
	for _, body := range []string{`{"expression":""}`, `{"expression":"1"}` + "\n"} {
		if rec := do(t, h, http.MethodPost, "/v1/calculations", body); rec.Code != 201 {
			t.Errorf("%s: status %d: %s", body, rec.Code, rec.Body)
		}
	}
}

func TestMediaType(t *testing.T) {
	h, _ := newServer(t, stub{})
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
		h.ServeHTTP(rec, req)
		if rec.Code != tt.status {
			t.Errorf("%q: status %d, want %d: %s", tt.contentType, rec.Code, tt.status, rec.Body)
			continue
		}
		if tt.status == 415 {
			decodeProblem(t, rec)
		}
	}
}

func TestTimeoutIsUnavailable(t *testing.T) {
	h, logs := newServer(t, stub{err: fmt.Errorf("insert history entry: %w", context.DeadlineExceeded)})
	rec := do(t, h, http.MethodPost, "/v1/calculations", `{"expression":"1"}`)
	if p := decodeProblem(t, rec); rec.Code != 503 || p.Type != "about:blank" {
		t.Errorf("got %d %+v", rec.Code, p)
	}
	if !strings.Contains(logs.String(), "deadline exceeded") {
		t.Errorf("the cause was not logged: %q", logs)
	}
}

func TestProblemMemberOrder(t *testing.T) {
	h, _ := newServer(t, stub{})
	rec := do(t, h, http.MethodPost, "/v1/calculations", "{}")
	if !strings.HasPrefix(rec.Body.String(), `{"type":"urn:problem:calculator:validation","title":`) {
		t.Errorf("body %s", rec.Body)
	}
}

func TestGameBodies(t *testing.T) {
	h, _ := newServer(t, stub{})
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
		t.Run(tt.name, func(t *testing.T) {
			rec := do(t, h, http.MethodPost, tt.path, tt.body)
			if rec.Code != tt.status {
				t.Fatalf("status %d, want %d: %s", rec.Code, tt.status, rec.Body)
			}
			if tt.field == "" {
				return
			}
			if p := decodeProblem(t, rec); len(p.Errors) != 1 || p.Errors[0].Field != tt.field {
				t.Errorf("problem %+v, want validation error on %s", p, tt.field)
			}
		})
	}
}
