package calculate

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"
	"unicode/utf8"
	"uuid"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/api/calculateapi"
	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/calculate/calculatedb"
	"github.com/MathiasRainman/over-engineered-calculator/internal/expr"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/settings"
)

// Settings is the source of the current runtime settings, read once per request.
type Settings interface {
	Snapshot() *settings.Snapshot
}

// Handler serves the calculate contract.
type Handler struct {
	pool     *pgxpool.Pool
	settings Settings
	logger   *slog.Logger
}

var _ calculateapi.StrictServerInterface = (*Handler)(nil)

// NewHandler returns a Handler that stores events in pool's outbox and takes
// its limits from s.
func NewHandler(pool *pgxpool.Pool, s Settings, logger *slog.Logger) *Handler {
	return &Handler{pool: pool, settings: s, logger: logger}
}

// CreateCalculation evaluates one expression and, for a logged-in caller, stores its event in the outbox.
func (h *Handler) CreateCalculation(ctx context.Context, req calculateapi.CreateCalculationRequestObject) (calculateapi.CreateCalculationResponseObject, error) {
	c, err := evaluate(ctx, *req.Body, limits(h.settings.Snapshot()))
	var fieldErr *fieldError
	var exprErr *expr.Error
	switch {
	case errors.As(err, &fieldErr):
		return calculateapi.CreateCalculation400ApplicationProblemPlusJSONResponse{
			ValidationErrorApplicationProblemPlusJSONResponse: calculateapi.ValidationErrorApplicationProblemPlusJSONResponse(
				api.NewValidationProblem(ctx, api.FieldError{Field: fieldErr.field, Detail: fieldErr.detail})),
		}, nil
	case errors.As(err, &exprErr):
		kind, ok := kindName(exprErr.Kind)
		if !ok {
			return nil, err
		}
		pos, length := codePoints(req.Body.Expression, exprErr.Pos, exprErr.Len)
		return calculateapi.CreateCalculation422ApplicationProblemPlusJSONResponse(
			api.NewExpressionProblem(ctx, kind, pos, length, exprErr.Msg)), nil
	case err != nil:
		return nil, err
	}

	if u, ok := auth.UserFrom(ctx); ok {
		c.UserID = u.ID
		payload, err := events.Encode(c)
		if err != nil {
			return nil, err
		}
		if err := calculatedb.New(h.pool).InsertOutbox(ctx, calculatedb.InsertOutboxParams{
			ID: uuid.NewV7(), Type: c.EventType(), Payload: payload,
		}); err != nil {
			return nil, fmt.Errorf("store event: %w", err)
		}
	}
	var steps []api.CalculationStep
	for _, s := range c.Steps {
		steps = append(steps, api.CalculationStep{Text: s.Text, Value: s.Value, Exact: s.Exact})
	}
	return calculateapi.CreateCalculation201JSONResponse{
		Id:         c.ID.String(),
		Expression: c.Expression,
		Canonical:  c.Canonical,
		Result:     c.Result,
		Exact:      c.Exact,
		AngleUnit:  api.AngleUnit(c.AngleUnit),
		Precision:  c.Precision,
		CreatedAt:  c.CreatedAt,
		Steps:      steps,
	}, nil
}

// GetHealthz answers as long as the process serves HTTP.
func (h *Handler) GetHealthz(context.Context, calculateapi.GetHealthzRequestObject) (calculateapi.GetHealthzResponseObject, error) {
	return calculateapi.GetHealthz200JSONResponse{Status: "ok"}, nil
}

// GetReadyz answers 200 when the database answers within two seconds, otherwise 503.
func (h *Handler) GetReadyz(ctx context.Context, _ calculateapi.GetReadyzRequestObject) (calculateapi.GetReadyzResponseObject, error) {
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := h.pool.Ping(pctx); err != nil {
		h.logger.WarnContext(ctx, "not ready: database does not answer", logging.KeyError, err.Error())
		return calculateapi.GetReadyz503ApplicationProblemPlusJSONResponse(
			api.NewProblem(ctx, http.StatusServiceUnavailable, "the database does not answer")), nil
	}
	return calculateapi.GetReadyz200JSONResponse{Status: "ok"}, nil
}

// kindName maps expr's error kinds to the contract's enum; ok is false for the server's own faults.
func kindName(k expr.Kind) (kind api.ExpressionProblemKind, ok bool) {
	switch k {
	case expr.KindSyntax:
		return api.Syntax, true
	case expr.KindUnknownName:
		return api.UnknownName, true
	case expr.KindArgCount:
		return api.ArgumentCount, true
	case expr.KindDivisionByZero:
		return api.DivisionByZero, true
	case expr.KindDomain:
		return api.Domain, true
	case expr.KindLimit:
		return api.Limit, true
	case expr.KindOverflow:
		return api.Overflow, true
	case expr.KindInvalidOptions:
	}
	return "", false
}

// codePoints converts expr's byte range to whole code points of s, clamped to s.
func codePoints(s string, pos, length int) (int32, int32) {
	pos = min(max(pos, 0), len(s))
	end := min(max(pos+length, pos), len(s))
	for pos > 0 && pos < len(s) && !utf8.RuneStart(s[pos]) {
		pos--
	}
	for end < len(s) && !utf8.RuneStart(s[end]) {
		end++
	}
	p := utf8.RuneCountInString(s[:pos])
	n := utf8.RuneCountInString(s[pos:end])
	return int32(p), int32(n) //nolint:gosec // bounded by the 64 KiB body limit
}
