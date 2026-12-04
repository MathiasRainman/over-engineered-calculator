package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/problem"
)

// Register adds every operation of the contract to mux, together with the
// contract itself at SpecPath and Swagger UI at DocsPath.
//
// Requests that do not decode become 400, 413 or 415 problems. An error
// returned by an operation is logged once here, at error level, and becomes
// a problem that does not reveal it: 503 when the request ran out of time,
// otherwise 500.
func Register(mux *http.ServeMux, si StrictServerInterface, logger *slog.Logger) {
	strict := NewStrictHandlerWithOptions(si, nil, StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  RequestError,
		ResponseErrorHandlerFunc: ResponseError(logger),
	})
	HandlerWithOptions(strict, StdHTTPServerOptions{
		BaseRouter:       mux,
		Middlewares:      []MiddlewareFunc{StrictBody, RequestPath},
		ErrorHandlerFunc: paramError,
	})

	mux.HandleFunc("GET "+SpecPath, serveSpec)
	mux.Handle("GET "+DocsPath, docsHandler())
}

// RequestError handles a body that cannot be decoded.
func RequestError(res http.ResponseWriter, req *http.Request, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		problem.Write(res, req, http.StatusRequestEntityTooLarge,
			fmt.Sprintf("the request body is larger than %d bytes", tooLarge.Limit))
		return
	}
	fe := FieldError{Field: "body", Detail: "must be a JSON object as described in the API contract"}
	var typeErr *json.UnmarshalTypeError
	var missing *missingMemberError
	switch {
	case errors.Is(err, io.EOF):
		fe.Detail = "is required"
	case errors.Is(err, errMissingExpression):
		fe = FieldError{Field: "expression", Detail: "is required"}
	case errors.As(err, &missing):
		fe = FieldError{Field: missing.name, Detail: "is required"}
	case errors.Is(err, errTrailingData):
		fe.Detail = "must be a single JSON object with nothing after it"
	case strings.HasPrefix(err.Error(), "json: unknown field "):
		// encoding/json has no error type for this case.
		fe.Detail = "has a member the API contract does not define: " + strings.TrimPrefix(err.Error(), "json: unknown field ")
	case errors.As(err, &typeErr) && typeErr.Field != "":
		fe = FieldError{Field: typeErr.Field, Detail: "has the wrong type: got a JSON " + typeErr.Value}
	}
	writeValidation(res, req, fe)
}

// paramError handles a path or query parameter that cannot be parsed.
func paramError(res http.ResponseWriter, req *http.Request, err error) {
	var invalid *InvalidParamFormatError
	if errors.As(err, &invalid) {
		WriteParamError(res, req, invalid.ParamName)
		return
	}
	WriteParamError(res, req, "")
}

// WriteParamError writes the 400 problem for a parameter that cannot be parsed; name may be "".
func WriteParamError(res http.ResponseWriter, req *http.Request, name string) {
	fe := FieldError{Field: "parameters", Detail: "are not valid"}
	if name != "" {
		fe = FieldError{Field: name, Detail: "has an invalid format"}
	}
	writeValidation(res, req, fe)
}

func writeValidation(res http.ResponseWriter, req *http.Request, fe FieldError) {
	ctx := req.Context()
	issue := NewValidationProblem(ctx, fe)
	issue.Instance = req.URL.Path
	problem.WriteJSON(res, http.StatusBadRequest, issue)
}

// ResponseError logs an operation's error once and answers 503 on timeout, else 500.
func ResponseError(logger *slog.Logger) func(http.ResponseWriter, *http.Request, error) {
	return func(res http.ResponseWriter, req *http.Request, err error) {
		logger.ErrorContext(req.Context(), "request failed",
			logging.KeyError, err.Error(), "route", req.Pattern)
		if errors.Is(err, context.DeadlineExceeded) {
			problem.Write(res, req, http.StatusServiceUnavailable, "the request did not finish in time")
			return
		}
		problem.Write(res, req, http.StatusInternalServerError, "")
	}
}
