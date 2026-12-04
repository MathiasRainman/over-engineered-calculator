package problem_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/problem"
)

func TestWrite(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/v1/x?q=1", nil)
	r = r.WithContext(logging.WithRequestID(r.Context(), "abc"))
	w := httptest.NewRecorder()

	problem.Write(w, r, http.StatusNotFound, "no such thing")

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != problem.ContentType {
		t.Fatalf("content type = %q", ct)
	}
	var got problem.Problem
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := problem.Problem{
		Type: "about:blank", Title: "Not Found", Status: 404, Detail: "no such thing",
		Instance: "/v1/x", RequestID: "abc",
	}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}
