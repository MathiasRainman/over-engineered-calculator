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
	return http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
		var allowed []string
		for _, method := range methods {
			if method == req.Method {
				continue
			}
			probe := req.Clone(req.Context())
			probe.Method = method
			if _, pattern := mux.Handler(probe); pattern != "" && pattern != "/" {
				allowed = append(allowed, method)
			}
		}
		if len(allowed) == 0 {
			problem.Write(res, req, http.StatusNotFound, "")
			return
		}
		res.Header().Set("Allow", strings.Join(allowed, ", "))
		problem.Write(res, req, http.StatusMethodNotAllowed, "")
	})
}
