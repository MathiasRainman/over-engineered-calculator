package httpserver

import (
	"net/http"
	"strings"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/problem"
)

// Fallback answers requests no other pattern of mux matches, as problem
// responses: 405 with an Allow header when the path exists for another
// method, 404 otherwise. Register it on mux under the pattern "/".
//
// It exists because ServeMux writes plain-text 404 and 405 responses, and a
// "/" pattern alone would also swallow the 405s.
func Fallback(mux *http.ServeMux) http.Handler {
	methods := []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var allowed []string
		for _, m := range methods {
			if m == r.Method {
				continue
			}
			probe := r.Clone(r.Context())
			probe.Method = m
			if _, pattern := mux.Handler(probe); pattern != "" && pattern != "/" {
				allowed = append(allowed, m)
			}
		}
		if len(allowed) == 0 {
			problem.Write(w, r, http.StatusNotFound, "")
			return
		}
		w.Header().Set("Allow", strings.Join(allowed, ", "))
		problem.Write(w, r, http.StatusMethodNotAllowed, "")
	})
}
