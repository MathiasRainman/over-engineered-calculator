package httpserver

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"strconv"
	"time"
	"uuid"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/problem"
)

// RequestIDHeader carries the request id in requests and responses.
const RequestIDHeader = "X-Request-Id"

// Middleware wraps a handler.
type Middleware func(http.Handler) http.Handler

// Chain applies the middlewares so that the first one is the outermost.
func Chain(handler http.Handler, mws ...Middleware) http.Handler {
	for idx := len(mws) - 1; idx >= 0; idx-- {
		handler = mws[idx](handler)
	}
	return handler
}

// Deadline gives every request a context that ends requestTimeout after
// the handler starts. Handlers pass the context on, so a database call that
// hangs returns context.DeadlineExceeded, which the handler answers with a
// 503 problem, before the server's write timeout drops the connection.
func Deadline() Middleware {
	return deadline(requestTimeout)
}

func deadline(timeout time.Duration) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
			ctx, cancel := context.WithTimeout(req.Context(), timeout)
			defer cancel()
			next.ServeHTTP(res, req.WithContext(ctx))
		})
	}
}

// RequestID takes the caller's X-Request-Id when it is a safe token of at
// most 64 characters, or makes a new one. It stores the id in the request
// context, where the logger finds it, and echoes it in the response.
func RequestID() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
			id := req.Header.Get(RequestIDHeader)
			if !validRequestID(id) {
				id = uuid.NewV4().String()
			}
			res.Header().Set(RequestIDHeader, id)
			next.ServeHTTP(res, req.WithContext(logging.WithRequestID(req.Context(), id)))
		})
	}
}

func validRequestID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for idx := 0; idx < len(id); idx++ {
		char := id[idx]
		ok := 'a' <= char && char <= 'z' || 'A' <= char && char <= 'Z' || '0' <= char && char <= '9' || char == '-' || char == '_' || char == '.'
		if !ok {
			return false
		}
	}
	return true
}

// probes are the routes Kubernetes asks every few seconds.
var probes = map[string]bool{"GET /healthz": true, "GET /readyz": true}

// AccessLog writes one line per request after the response: the route
// pattern and an httpRequest group in the shape Cloud Logging reads. It logs
// the path without the query string and never the headers or the body. A
// probe that answers 200 writes no line; a failing probe does.
//
// route returns the pattern that matches a request, normally from
// [http.ServeMux.Handler]. The middleware cannot read req.Pattern itself: the
// mux sets it on the request it receives, and the middlewares in between pass
// on copies made by WithContext.
func AccessLog(logger *slog.Logger, route func(*http.Request) string) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
			start := time.Now()
			rec := &recorder{ResponseWriter: res}
			next.ServeHTTP(rec, req)
			status := rec.status
			if status == 0 {
				status = http.StatusOK
			}
			pattern := route(req)
			if status == http.StatusOK && probes[pattern] {
				return
			}
			logger.LogAttrs(req.Context(), slog.LevelInfo, "request",
				slog.String("route", pattern),
				slog.Group("httpRequest",
					slog.String("requestMethod", req.Method),
					slog.String("requestUrl", req.URL.Path),
					slog.Int("status", status),
					slog.String("responseSize", strconv.FormatInt(rec.bytes, 10)),
					slog.String("latency", seconds(time.Since(start))),
					slog.String("remoteIp", remoteIP(req.RemoteAddr)),
					slog.String("protocol", req.Proto),
				),
			)
		})
	}
}

// seconds formats timeout as Cloud Logging's duration, such as "0.001500000s",
// with integer arithmetic only.
func seconds(timeout time.Duration) string {
	return fmt.Sprintf("%d.%09ds", timeout/time.Second, timeout%time.Second)
}

func remoteIP(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	return host
}

// Recover turns a panic in a handler into a logged error and, when nothing
// has been written yet, a 500 problem response. http.ErrAbortHandler is
// passed on, as net/http expects.
func Recover(logger *slog.Logger) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
			rec := &recorder{ResponseWriter: res}
			defer recoverPanic(logger, rec, req)
			next.ServeHTTP(rec, req)
		})
	}
}

// recoverPanic is deferred directly, so its recover call stops the panic.
func recoverPanic(logger *slog.Logger, rec *recorder, req *http.Request) {
	recovered := recover()
	if recovered == nil {
		return
	}
	if recovered == http.ErrAbortHandler { //nolint:errorlint // the sentinel is compared by identity, as net/http does
		panic(recovered)
	}
	logger.ErrorContext(req.Context(), "panic in handler",
		logging.KeyError, fmt.Sprint(recovered), "stack", string(debug.Stack()))
	if rec.status == 0 {
		problem.Write(rec, req, http.StatusInternalServerError, "")
	}
}

// LimitBody caps request bodies at count bytes. A handler reading past the cap
// gets an *http.MaxBytesError.
func LimitBody(count int64) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
			if req.Body != nil {
				req.Body = http.MaxBytesReader(res, req.Body, count)
			}
			next.ServeHTTP(res, req)
		})
	}
}

// recorder remembers the status and counts the bytes written.
type recorder struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (rec *recorder) WriteHeader(code int) {
	if rec.status == 0 {
		rec.status = code
	}
	rec.ResponseWriter.WriteHeader(code)
}

func (rec *recorder) Write(buf []byte) (int, error) {
	if rec.status == 0 {
		rec.status = http.StatusOK
	}
	count, err := rec.ResponseWriter.Write(buf)
	rec.bytes += int64(count)
	return count, err
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (rec *recorder) Unwrap() http.ResponseWriter { return rec.ResponseWriter }
