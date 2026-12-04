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
func Chain(h http.Handler, mws ...Middleware) http.Handler {
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}
	return h
}

// Deadline gives every request a context that ends requestTimeout after
// the handler starts. Handlers pass the context on, so a database call that
// hangs returns context.DeadlineExceeded, which the handler answers with a
// 503 problem, before the server's write timeout drops the connection.
func Deadline() Middleware {
	return deadline(requestTimeout)
}

func deadline(d time.Duration) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), d)
			defer cancel()
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// RequestID takes the caller's X-Request-Id when it is a safe token of at
// most 64 characters, or makes a new one. It stores the id in the request
// context, where the logger finds it, and echoes it in the response.
func RequestID() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := r.Header.Get(RequestIDHeader)
			if !validRequestID(id) {
				id = uuid.NewV4().String()
			}
			w.Header().Set(RequestIDHeader, id)
			next.ServeHTTP(w, r.WithContext(logging.WithRequestID(r.Context(), id)))
		})
	}
}

func validRequestID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		ok := 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '-' || c == '_' || c == '.'
		if !ok {
			return false
		}
	}
	return true
}

// AccessLog writes one line per request after the response: the route
// pattern and an httpRequest group in the shape Cloud Logging reads. It logs
// the path without the query string and never the headers or the body.
//
// route returns the pattern that matches a request, normally from
// [http.ServeMux.Handler]. The middleware cannot read r.Pattern itself: the
// mux sets it on the request it receives, and the middlewares in between pass
// on copies made by WithContext.
func AccessLog(logger *slog.Logger, route func(*http.Request) string) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rec := &recorder{ResponseWriter: w}
			next.ServeHTTP(rec, r)
			status := rec.status
			if status == 0 {
				status = http.StatusOK
			}
			logger.LogAttrs(r.Context(), slog.LevelInfo, "request",
				slog.String("route", route(r)),
				slog.Group("httpRequest",
					slog.String("requestMethod", r.Method),
					slog.String("requestUrl", r.URL.Path),
					slog.Int("status", status),
					slog.String("responseSize", strconv.FormatInt(rec.bytes, 10)),
					slog.String("latency", seconds(time.Since(start))),
					slog.String("remoteIp", remoteIP(r.RemoteAddr)),
					slog.String("protocol", r.Proto),
				),
			)
		})
	}
}

// seconds formats d as Cloud Logging's duration, such as "0.001500000s",
// with integer arithmetic only.
func seconds(d time.Duration) string {
	return fmt.Sprintf("%d.%09ds", d/time.Second, d%time.Second)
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
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rec := &recorder{ResponseWriter: w}
			defer recoverPanic(logger, rec, r)
			next.ServeHTTP(rec, r)
		})
	}
}

// recoverPanic is deferred directly, so its recover call stops the panic.
func recoverPanic(logger *slog.Logger, rec *recorder, r *http.Request) {
	v := recover()
	if v == nil {
		return
	}
	if v == http.ErrAbortHandler { //nolint:errorlint // the sentinel is compared by identity, as net/http does
		panic(v)
	}
	logger.ErrorContext(r.Context(), "panic in handler",
		logging.KeyError, fmt.Sprint(v), "stack", string(debug.Stack()))
	if rec.status == 0 {
		problem.Write(rec, r, http.StatusInternalServerError, "")
	}
}

// LimitBody caps request bodies at n bytes. A handler reading past the cap
// gets an *http.MaxBytesError.
func LimitBody(n int64) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Body != nil {
				r.Body = http.MaxBytesReader(w, r.Body, n)
			}
			next.ServeHTTP(w, r)
		})
	}
}

// recorder remembers the status and counts the bytes written.
type recorder struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (r *recorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *recorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.bytes += int64(n)
	return n, err
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }
