// Package history keeps the calculations it receives as events and serves
// them to the user they belong to: list newest first with a cursor, get one,
// clear all. It owns the Postgres schema history.
package history

//go:generate go tool -modfile=../../tools/go.mod sqlc generate

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/api/historyapi"
	"github.com/MathiasRainman/over-engineered-calculator/internal/history/historydb"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
)

// Page sizes of ListCalculations.
const (
	defaultLimit = 20
	maxLimit     = 100
)

// Service serves the history contract and consumes the calculation events.
type Service struct {
	pool       *pgxpool.Pool
	q          *historydb.Queries
	logger     *slog.Logger
	subscribed atomic.Bool
}

var _ historyapi.StrictServerInterface = (*Service)(nil)

// New returns a Service on pool, whose migrations have been applied.
func New(pool *pgxpool.Pool, logger *slog.Logger) *Service {
	return &Service{pool: pool, q: historydb.New(pool), logger: logger}
}

// ListCalculations returns one page of the history.
func (s *Service) ListCalculations(ctx context.Context, req historyapi.ListCalculationsRequestObject) (historyapi.ListCalculationsResponseObject, error) {
	user, ok := auth.UserFrom(ctx)
	if !ok {
		return historyapi.ListCalculations401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauthorized(ctx)}, nil
	}
	limit := int32(defaultLimit)
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	if limit < 1 || limit > maxLimit {
		return invalidParam(ctx, "limit", fmt.Sprintf("must be between 1 and %d", maxLimit)), nil
	}
	var (
		rows []historydb.HistoryEntry
		err  error
	)
	// One extra row tells whether another page exists.
	if req.Params.Cursor == nil {
		rows, err = s.q.ListEntries(ctx, historydb.ListEntriesParams{UserID: user.ID, RowLimit: limit + 1})
	} else {
		after, ok := decodeCursor(*req.Params.Cursor)
		if !ok {
			return invalidParam(ctx, "cursor", "is not a next_cursor returned by this API"), nil
		}
		after.UserID, after.RowLimit = user.ID, limit+1
		rows, err = s.q.ListEntriesBefore(ctx, after)
	}
	if err != nil {
		return nil, fmt.Errorf("list history: %w", err)
	}
	page := historyapi.ListCalculations200JSONResponse{Items: []api.Calculation{}}
	if len(rows) > int(limit) {
		rows = rows[:limit]
		next := encodeCursor(rows[limit-1])
		page.NextCursor = &next
	}
	for _, r := range rows {
		c, err := toAPI(r)
		if err != nil {
			return nil, err
		}
		page.Items = append(page.Items, c)
	}
	return page, nil
}

// GetCalculation returns one of the caller's calculations; another user's, or
// an id that is not a UUID, is a 404 too.
func (s *Service) GetCalculation(ctx context.Context, req historyapi.GetCalculationRequestObject) (historyapi.GetCalculationResponseObject, error) {
	user, ok := auth.UserFrom(ctx)
	if !ok {
		return historyapi.GetCalculation401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauthorized(ctx)}, nil
	}
	notFound := historyapi.GetCalculation404ApplicationProblemPlusJSONResponse(
		api.NewProblem(ctx, http.StatusNotFound, "no calculation has this id; it may not be recorded yet"))
	id, err := uuid.Parse(req.Id)
	if err != nil {
		return notFound, nil
	}
	row, err := s.q.GetEntry(ctx, historydb.GetEntryParams{UserID: user.ID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return notFound, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get history entry: %w", err)
	}
	c, err := toAPI(row)
	if err != nil {
		return nil, err
	}
	return historyapi.GetCalculation200JSONResponse(c), nil
}

// ClearCalculations deletes the caller's entries; the processed event ids stay.
func (s *Service) ClearCalculations(ctx context.Context, _ historyapi.ClearCalculationsRequestObject) (historyapi.ClearCalculationsResponseObject, error) {
	user, ok := auth.UserFrom(ctx)
	if !ok {
		return historyapi.ClearCalculations401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauthorized(ctx)}, nil
	}
	if _, err := s.q.DeleteUserEntries(ctx, user.ID); err != nil {
		return nil, fmt.Errorf("clear history: %w", err)
	}
	return historyapi.ClearCalculations204Response{}, nil
}

// GetHealthz answers as long as the process serves HTTP.
func (s *Service) GetHealthz(context.Context, historyapi.GetHealthzRequestObject) (historyapi.GetHealthzResponseObject, error) {
	return historyapi.GetHealthz200JSONResponse{Status: "ok"}, nil
}

// GetReadyz answers 200 while the consumer runs and Postgres answers.
func (s *Service) GetReadyz(ctx context.Context, _ historyapi.GetReadyzRequestObject) (historyapi.GetReadyzResponseObject, error) {
	if !s.subscribed.Load() {
		return historyapi.GetReadyz503ApplicationProblemPlusJSONResponse(
			api.NewProblem(ctx, http.StatusServiceUnavailable, "the consumer is not running")), nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := s.pool.Ping(ctx); err != nil {
		// A warning, not an error: it is expected while the database starts.
		s.logger.WarnContext(ctx, "not ready: database does not answer", logging.KeyError, err.Error())
		return historyapi.GetReadyz503ApplicationProblemPlusJSONResponse(
			api.NewProblem(ctx, http.StatusServiceUnavailable, "the database does not answer")), nil
	}
	return historyapi.GetReadyz200JSONResponse{Status: "ok"}, nil
}

func unauthorized(ctx context.Context) historyapi.UnauthorizedApplicationProblemPlusJSONResponse {
	return historyapi.UnauthorizedApplicationProblemPlusJSONResponse{
		Body:    api.NewProblem(ctx, http.StatusUnauthorized, "log in to see a history"),
		Headers: historyapi.UnauthorizedResponseHeaders{WWWAuthenticate: new("Bearer")},
	}
}

func invalidParam(ctx context.Context, field, detail string) historyapi.ListCalculations400ApplicationProblemPlusJSONResponse {
	return historyapi.ListCalculations400ApplicationProblemPlusJSONResponse{
		ValidationErrorApplicationProblemPlusJSONResponse: historyapi.ValidationErrorApplicationProblemPlusJSONResponse(
			api.NewValidationProblem(ctx, api.FieldError{Field: field, Detail: detail})),
	}
}

// toAPI maps a row; one without steps, as from before they were recorded, has none.
func toAPI(r historydb.HistoryEntry) (api.Calculation, error) {
	var steps []api.CalculationStep
	if r.Steps != nil {
		if err := json.Unmarshal(r.Steps, &steps); err != nil {
			return api.Calculation{}, fmt.Errorf("decode steps of entry %s: %w", r.ID, err)
		}
	}
	return api.Calculation{
		Id:         r.ID.String(),
		Expression: r.Expression,
		Canonical:  r.Canonical,
		Result:     r.Result,
		Exact:      r.Exact,
		AngleUnit:  api.AngleUnit(r.AngleUnit),
		Precision:  r.Precision,
		CreatedAt:  r.CreatedAt.UTC(),
		Steps:      steps,
	}, nil
}

type cursor struct {
	T  time.Time `json:"t"`
	ID uuid.UUID `json:"id"`
}

func encodeCursor(r historydb.HistoryEntry) string {
	b, _ := json.Marshal(cursor{T: r.CreatedAt.UTC(), ID: r.ID}) // time.Time and uuid.UUID always marshal
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCursor(s string) (historydb.ListEntriesBeforeParams, bool) {
	var c cursor
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || json.Unmarshal(b, &c) != nil || c.T.IsZero() || c.ID == uuid.Nil() {
		return historydb.ListEntriesBeforeParams{}, false
	}
	return historydb.ListEntriesBeforeParams{CreatedAt: c.T, ID: c.ID}, true
}
