package problem_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/problem"
)

func TestWrite(test *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/v1/x?q=1", nil)
	req = req.WithContext(logging.WithRequestID(req.Context(), "abc"))
	rec := httptest.NewRecorder()

	problem.Write(rec, req, http.StatusNotFound, "no such thing")

	if rec.Code != http.StatusNotFound {
		test.Fatalf("status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != problem.ContentType {
		test.Fatalf("content type = %q", ct)
	}
	var got problem.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		test.Fatal(err)
	}
	want := problem.Problem{
		Type: "about:blank", Title: "Not Found", Status: 404, Detail: "no such thing",
		Instance: "/v1/x", RequestID: "abc",
	}
	if got != want {
		test.Fatalf("got %+v, want %+v", got, want)
	}
}
