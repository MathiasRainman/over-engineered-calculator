// Package deadletter is the deadletter service (ADR 0011): it stores the
// messages Pub/Sub forwards to the dead-letter topics in the Postgres schema
// deadletter, lists them without their payload to a deadletter operator, and
// replays one by putting it in its outbox, from which its relay publishes it
// to the topic it came from. It deletes old rows on a timer.
package deadletter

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
	"github.com/MathiasRainman/over-engineered-calculator/api/deadletterapi"
	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/deadletter/deadletterdb"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
)

// OperatorRole is the realm role a user needs to list and replay dead letters.
const OperatorRole = "deadletter-operator"

// Page sizes of ListDeadLetters.
const (
	defaultLimit = 20
	maxLimit     = 100
)

// Service serves the deadletter contract and consumes the dead-letter subscriptions.
type Service struct {
	pool       *pgxpool.Pool
	q          *deadletterdb.Queries
	logger     *slog.Logger
	subscribed atomic.Bool
}

var _ deadletterapi.StrictServerInterface = (*Service)(nil)

// New returns a Service on pool, whose migrations have been applied.
func New(pool *pgxpool.Pool, logger *slog.Logger) *Service {
	return &Service{pool: pool, q: deadletterdb.New(pool), logger: logger}
}

// ListDeadLetters returns one page of dead letters, metadata only.
func (s *Service) ListDeadLetters(ctx context.Context, req deadletterapi.ListDeadLettersRequestObject) (deadletterapi.ListDeadLettersResponseObject, error) {
	if _, refused := operator(ctx); refused != nil {
		if refused.status == http.StatusUnauthorized {
			return deadletterapi.ListDeadLetters401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: refused.unauthorized()}, nil
		}
		return deadletterapi.ListDeadLetters403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: refused.forbidden()}, nil
	}
	limit := int32(defaultLimit)
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	if limit < 1 || limit > maxLimit {
		return invalidParam(ctx, "limit", fmt.Sprintf("must be between 1 and %d", maxLimit)), nil
	}
	// One extra row tells whether another page exists.
	params := deadletterdb.ListMessagesParams{RowLimit: limit + 1}
	if req.Params.Cursor != nil {
		c, ok := decodeCursor(*req.Params.Cursor)
		if !ok {
			return invalidParam(ctx, "cursor", "is not a next_cursor returned by this API"), nil
		}
		params.AfterReceivedAt, params.AfterID = &c.T, &c.ID
	}
	rows, err := s.q.ListMessages(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("list dead letters: %w", err)
	}
	page := deadletterapi.ListDeadLetters200JSONResponse{Items: []deadletterapi.DeadLetter{}}
	if len(rows) > int(limit) {
		rows = rows[:limit]
		next := encodeCursor(rows[limit-1])
		page.NextCursor = &next
	}
	for _, r := range rows {
		page.Items = append(page.Items, toAPI(r))
	}
	return page, nil
}

// Errors that end a replay's transaction without a change.
var (
	errNotFound = errors.New("no dead letter has this id")
	errReplayed = errors.New("the dead letter was replayed before")
)

// ReplayDeadLetter marks a dead letter replayed and puts its event in the
// outbox, in one transaction.
func (s *Service) ReplayDeadLetter(ctx context.Context, req deadletterapi.ReplayDeadLetterRequestObject) (deadletterapi.ReplayDeadLetterResponseObject, error) {
	u, refused := operator(ctx)
	if refused != nil {
		if refused.status == http.StatusUnauthorized {
			return deadletterapi.ReplayDeadLetter401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: refused.unauthorized()}, nil
		}
		return deadletterapi.ReplayDeadLetter403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: refused.forbidden()}, nil
	}
	notFound := deadletterapi.ReplayDeadLetter404ApplicationProblemPlusJSONResponse(
		api.NewProblem(ctx, http.StatusNotFound, errNotFound.Error()))
	id, err := uuid.Parse(req.Id)
	if err != nil {
		return notFound, nil
	}
	row, err := s.replay(ctx, id, u.ID)
	switch {
	case errors.Is(err, errNotFound):
		return notFound, nil
	case errors.Is(err, errReplayed):
		return deadletterapi.ReplayDeadLetter409ApplicationProblemPlusJSONResponse(
			api.NewProblem(ctx, http.StatusConflict, errReplayed.Error()+"; a message that failed again is a new dead letter")), nil
	case err != nil:
		return nil, err
	}
	// Metadata only: no payload and no user id, as for a metric.
	s.logger.InfoContext(ctx, "dead letter replayed",
		"dead_letter_id", row.ID.String(),
		events.AttrEventID, deref(row.EventID),
		events.AttrType, deref(row.Type),
		"source_subscription", row.SourceSubscription,
		"source_topic", row.SourceTopic)
	return deadletterapi.ReplayDeadLetter202JSONResponse(toAPI(row)), nil
}

// replay marks the row replayed by userID and copies its source topic, event
// id, type and payload to the outbox, in one transaction.
func (s *Service) replay(ctx context.Context, id uuid.UUID, userID string) (deadletterdb.ListMessagesRow, error) {
	var row deadletterdb.MarkReplayedRow
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		var err error
		row, err = q.MarkReplayed(ctx, deadletterdb.MarkReplayedParams{ID: id, ReplayedBy: userID})
		if errors.Is(err, pgx.ErrNoRows) {
			exists, err := q.MessageExists(ctx, id)
			if err != nil {
				return fmt.Errorf("find dead letter: %w", err)
			}
			if exists {
				return errReplayed
			}
			return errNotFound
		}
		if err != nil {
			return fmt.Errorf("mark replayed: %w", err)
		}
		if err := q.InsertReplay(ctx, deadletterdb.InsertReplayParams{OutboxID: uuid.NewV7(), DeadLetterID: id}); err != nil {
			return fmt.Errorf("store replay: %w", err)
		}
		return nil
	})
	if err != nil {
		return deadletterdb.ListMessagesRow{}, err
	}
	return deadletterdb.ListMessagesRow(row), nil
}

// GetHealthz answers as long as the process serves HTTP.
func (s *Service) GetHealthz(context.Context, deadletterapi.GetHealthzRequestObject) (deadletterapi.GetHealthzResponseObject, error) {
	return deadletterapi.GetHealthz200JSONResponse{Status: "ok"}, nil
}

// GetReadyz answers 200 while the consumers run and Postgres answers.
func (s *Service) GetReadyz(ctx context.Context, _ deadletterapi.GetReadyzRequestObject) (deadletterapi.GetReadyzResponseObject, error) {
	if !s.subscribed.Load() {
		return deadletterapi.GetReadyz503ApplicationProblemPlusJSONResponse(
			api.NewProblem(ctx, http.StatusServiceUnavailable, "the consumers are not running")), nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := s.pool.Ping(ctx); err != nil {
		// A warning, not an error: it is expected while the database starts.
		s.logger.WarnContext(ctx, "not ready: database does not answer", logging.KeyError, err.Error())
		return deadletterapi.GetReadyz503ApplicationProblemPlusJSONResponse(
			api.NewProblem(ctx, http.StatusServiceUnavailable, "the database does not answer")), nil
	}
	return deadletterapi.GetReadyz200JSONResponse{Status: "ok"}, nil
}

// refusal is a 401 or a 403 for a caller who is not a deadletter operator.
type refusal struct {
	status int
	body   api.Problem
}

// operator returns the user when the caller is a deadletter operator, otherwise the refusal.
func operator(ctx context.Context) (auth.User, *refusal) {
	u, ok := auth.UserFrom(ctx)
	if !ok {
		return auth.User{}, &refusal{http.StatusUnauthorized, api.NewProblem(ctx, http.StatusUnauthorized, "log in to see the dead letters")}
	}
	if !u.HasRole(OperatorRole) {
		return auth.User{}, &refusal{http.StatusForbidden, api.NewProblem(ctx, http.StatusForbidden, "the dead letters need the role "+OperatorRole)}
	}
	return u, nil
}

func (r *refusal) unauthorized() deadletterapi.UnauthorizedApplicationProblemPlusJSONResponse {
	return deadletterapi.UnauthorizedApplicationProblemPlusJSONResponse{
		Body:    r.body,
		Headers: deadletterapi.UnauthorizedResponseHeaders{WWWAuthenticate: new("Bearer")},
	}
}

func (r *refusal) forbidden() deadletterapi.ForbiddenApplicationProblemPlusJSONResponse {
	return deadletterapi.ForbiddenApplicationProblemPlusJSONResponse(r.body)
}

func invalidParam(ctx context.Context, field, detail string) deadletterapi.ListDeadLetters400ApplicationProblemPlusJSONResponse {
	return deadletterapi.ListDeadLetters400ApplicationProblemPlusJSONResponse{
		ValidationErrorApplicationProblemPlusJSONResponse: deadletterapi.ValidationErrorApplicationProblemPlusJSONResponse(
			api.NewValidationProblem(ctx, api.FieldError{Field: field, Detail: detail})),
	}
}

// toAPI maps a row, which holds no payload.
func toAPI(r deadletterdb.ListMessagesRow) deadletterapi.DeadLetter {
	d := deadletterapi.DeadLetter{
		Id:                 r.ID.String(),
		MessageId:          r.MessageID,
		SourceSubscription: r.SourceSubscription,
		SourceTopic:        r.SourceTopic,
		EventId:            r.EventID,
		Type:               r.Type,
		DeliveryAttempts:   r.DeliveryAttempts,
		PublishedAt:        r.PublishedAt.UTC(),
		ReceivedAt:         r.ReceivedAt.UTC(),
		Status:             deadletterapi.DeadLetterStatus(r.Status),
		ReplayedBy:         r.ReplayedBy,
	}
	if r.ReplayedAt != nil {
		d.ReplayedAt = new(r.ReplayedAt.UTC())
	}
	return d
}

// deref returns the string p points to, or "" for nil.
func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

type cursor struct {
	T  time.Time `json:"t"`
	ID uuid.UUID `json:"id"`
}

func encodeCursor(r deadletterdb.ListMessagesRow) string {
	b, _ := json.Marshal(cursor{T: r.ReceivedAt.UTC(), ID: r.ID}) // time.Time and uuid.UUID always marshal
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCursor(s string) (cursor, bool) {
	var c cursor
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || json.Unmarshal(b, &c) != nil || c.T.IsZero() || c.ID == uuid.Nil() {
		return cursor{}, false
	}
	return c, true
}
