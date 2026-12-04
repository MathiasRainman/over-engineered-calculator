package deadletterapi

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBadParameterIs400(test *testing.T) {
	mux := http.NewServeMux()
	Register(mux, nil, slog.New(slog.DiscardHandler))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/dead-letters?limit=x", nil))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"field":"limit"`) {
		test.Fatalf("got %d %s", rec.Code, rec.Body)
	}
}
