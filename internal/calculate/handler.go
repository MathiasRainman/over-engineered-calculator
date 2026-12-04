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
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry"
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
// its limits from settings.
func NewHandler(pool *pgxpool.Pool, settings Settings, logger *slog.Logger) *Handler {
	return &Handler{pool: pool, settings: settings, logger: logger}
}

// CreateCalculation evaluates one expression and, for a logged-in caller, stores its event in the outbox.
func (handler *Handler) CreateCalculation(ctx context.Context, req calculateapi.CreateCalculationRequestObject) (calculateapi.CreateCalculationResponseObject, error) {
	performed, err := evaluate(ctx, *req.Body, limits(handler.settings.Snapshot()))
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

	if user, ok := auth.UserFrom(ctx); ok {
		performed.UserID = user.ID
		payload, err := events.Encode(performed)
		if err != nil {
			return nil, err
		}
		if err := calculatedb.New(handler.pool).InsertOutbox(ctx, calculatedb.InsertOutboxParams{
			ID: uuid.NewV7(), Type: performed.EventType(), Payload: payload, Traceparent: telemetry.Traceparent(ctx),
		}); err != nil {
			return nil, fmt.Errorf("store event: %w", err)
		}
	}
	var steps []api.CalculationStep
	for _, step := range performed.Steps {
		steps = append(steps, api.CalculationStep{Text: step.Text, Value: step.Value, Exact: step.Exact})
	}
	return calculateapi.CreateCalculation201JSONResponse{
		Id:         performed.ID.String(),
		Expression: performed.Expression,
		Canonical:  performed.Canonical,
		Result:     performed.Result,
		Exact:      performed.Exact,
		AngleUnit:  api.AngleUnit(performed.AngleUnit),
		Precision:  performed.Precision,
		CreatedAt:  performed.CreatedAt,
		Steps:      steps,
	}, nil
}

// GetHealthz answers as long as the process serves HTTP.
func (handler *Handler) GetHealthz(context.Context, calculateapi.GetHealthzRequestObject) (calculateapi.GetHealthzResponseObject, error) {
	return calculateapi.GetHealthz200JSONResponse{Status: "ok"}, nil
}

// GetReadyz answers 200 when the database answers within two seconds, otherwise 503.
func (handler *Handler) GetReadyz(ctx context.Context, _ calculateapi.GetReadyzRequestObject) (calculateapi.GetReadyzResponseObject, error) {
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := handler.pool.Ping(pctx); err != nil {
		handler.logger.WarnContext(ctx, "not ready: database does not answer", logging.KeyError, err.Error())
		return calculateapi.GetReadyz503ApplicationProblemPlusJSONResponse(
			api.NewProblem(ctx, http.StatusServiceUnavailable, "the database does not answer")), nil
	}
	return calculateapi.GetReadyz200JSONResponse{Status: "ok"}, nil
}

// kindName maps expr's error kinds to the contract's enum; ok is false for the server's own faults.
func kindName(exprKind expr.Kind) (kind api.ExpressionProblemKind, ok bool) {
	switch exprKind {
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

// codePoints converts expr's byte range to whole code points of str, clamped to str.
func codePoints(str string, pos, length int) (int32, int32) {
	pos = min(max(pos, 0), len(str))
	end := min(max(pos+length, pos), len(str))
	for pos > 0 && pos < len(str) && !utf8.RuneStart(str[pos]) {
		pos--
	}
	for end < len(str) && !utf8.RuneStart(str[end]) {
		end++
	}
	points := utf8.RuneCountInString(str[:pos])
	count := utf8.RuneCountInString(str[pos:end])
	return int32(points), int32(count) //nolint:gosec // bounded by the 64 KiB body limit
}
