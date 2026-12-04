package api

import (
	"context"
	"net/http"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/problem"
)

type pathKey struct{}

// RequestPath puts the request path in the context, where NewProblem finds it.
func RequestPath(next http.Handler) http.Handler {
	return http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
		next.ServeHTTP(res, req.WithContext(context.WithValue(req.Context(), pathKey{}, req.URL.Path)))
	})
}

// NewProblem returns an about:blank problem for status, with the instance and
// request id taken from ctx.
func NewProblem(ctx context.Context, status int, detail string) Problem {
	path, _ := ctx.Value(pathKey{}).(string)
	return Problem{
		Type:      problem.Blank,
		Title:     http.StatusText(status),
		Status:    status,
		Detail:    detail,
		Instance:  path,
		RequestID: logging.RequestID(ctx),
	}
}

// NewValidationProblem returns a 400 problem listing the fields that do not
// match the contract.
func NewValidationProblem(ctx context.Context, errs ...FieldError) ValidationProblem {
	issue := NewProblem(ctx, http.StatusBadRequest, "the request does not match the API contract")
	issue.Type = problem.Validation
	issue.Title = "Invalid request"
	return ValidationProblem{Problem: issue, Errors: errs}
}

// NewExpressionProblem returns a 422 problem that points at the fault in the
// expression. pos and length count Unicode code points.
func NewExpressionProblem(ctx context.Context, kind ExpressionProblemKind, pos, length int32, detail string) ExpressionProblem {
	issue := NewProblem(ctx, http.StatusUnprocessableEntity, detail)
	issue.Type = problem.Expression
	issue.Title = "The expression cannot be evaluated"
	return ExpressionProblem{Problem: issue, Kind: string(kind), Position: pos, Length: length}
}
