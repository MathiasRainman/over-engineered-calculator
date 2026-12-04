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
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), pathKey{}, r.URL.Path)))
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
	p := NewProblem(ctx, http.StatusBadRequest, "the request does not match the API contract")
	p.Type = problem.Validation
	p.Title = "Invalid request"
	return ValidationProblem{Problem: p, Errors: errs}
}

// NewExpressionProblem returns a 422 problem that points at the fault in the
// expression. pos and length count Unicode code points.
func NewExpressionProblem(ctx context.Context, kind ExpressionProblemKind, pos, length int32, detail string) ExpressionProblem {
	p := NewProblem(ctx, http.StatusUnprocessableEntity, detail)
	p.Type = problem.Expression
	p.Title = "The expression cannot be evaluated"
	return ExpressionProblem{Problem: p, Kind: string(kind), Position: pos, Length: length}
}
