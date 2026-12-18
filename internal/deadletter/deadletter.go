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
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry"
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
	queries    *deadletterdb.Queries
	logger     *slog.Logger
	dead       *telemetry.DeadLetters
	subscribed atomic.Bool
}

var _ deadletterapi.StrictServerInterface = (*Service)(nil)

// New returns a Service on pool, whose migrations have been applied.
func New(pool *pgxpool.Pool, logger *slog.Logger) *Service {
	return &Service{pool: pool, queries: deadletterdb.New(pool), logger: logger, dead: telemetry.NewDeadLetters()}
}

// ListDeadLetters returns one page of dead letters, metadata only.
func (svc *Service) ListDeadLetters(ctx context.Context, req listReq) (listRes, error) {
	if _, refused := operator(ctx); refused != nil {
		return refused.list(), nil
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
		cur, ok := decodeCursor(*req.Params.Cursor)
		if !ok {
			return invalidParam(ctx, "cursor", "is not a next_cursor returned by this API"), nil
		}
		params.AfterReceivedAt, params.AfterID = &cur.Received, &cur.ID
	}
	rows, err := svc.queries.ListMessages(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("list dead letters: %w", err)
	}
	page := deadletterapi.ListDeadLetters200JSONResponse{Items: []deadletterapi.DeadLetter{}}
	if len(rows) > int(limit) {
		rows = rows[:limit]
		next := encodeCursor(rows[limit-1])
		page.NextCursor = &next
	}
	for _, row := range rows {
		page.Items = append(page.Items, toAPI(row))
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
func (svc *Service) ReplayDeadLetter(ctx context.Context, req replayReq) (replayRes, error) {
	user, refused := operator(ctx)
	if refused != nil {
		return refused.replay(), nil
	}
	id, err := uuid.Parse(req.Id)
	if err != nil {
		return replayNotFound(ctx), nil
	}
	row, err := svc.replay(ctx, id, user.ID)
	switch {
	case errors.Is(err, errNotFound):
		return replayNotFound(ctx), nil
	case errors.Is(err, errReplayed):
		return replayConflict(ctx), nil
	case err != nil:
		return nil, err
	}
	svc.logReplayed(ctx, row)
	return deadletterapi.ReplayDeadLetter202JSONResponse(toAPI(row)), nil
}

// logReplayed logs metadata only: no payload and no user id, as for a metric.
func (svc *Service) logReplayed(ctx context.Context, row deadletterdb.ListMessagesRow) {
	svc.logger.InfoContext(ctx, "dead letter replayed",
		"dead_letter_id", row.ID.String(),
		events.AttrEventID, deref(row.EventID),
		events.AttrType, deref(row.Type),
		"source_subscription", row.SourceSubscription,
		"source_topic", row.SourceTopic)
}

// ReplayDeadLetters replays each id as ReplayDeadLetter does, each in its own
// transaction, and answers what happened to each. One transaction per
// message keeps a replay what it is alone: a row and its outbox row commit
// together, and one that fails or was replayed meanwhile rolls back only
// itself.
func (svc *Service) ReplayDeadLetters(ctx context.Context, req bulkReq) (bulkRes, error) {
	user, refused := operator(ctx)
	if refused != nil {
		return refused.bulk(), nil
	}
	if req.Body == nil || len(req.Body.Ids) == 0 || len(req.Body.Ids) > maxLimit {
		return invalidBulk(ctx, fmt.Sprintf("must hold 1 to %d ids", maxLimit)), nil
	}
	seen := make(map[string]bool, len(req.Body.Ids))
	for _, id := range req.Body.Ids {
		if seen[id] {
			return invalidBulk(ctx, "must not hold an id twice"), nil
		}
		seen[id] = true
	}
	results := make([]deadletterapi.ReplayResult, 0, len(req.Body.Ids))
	var failed int
	var lastErr error
	for _, raw := range req.Body.Ids {
		result := deadletterapi.ReplayResult{Id: raw, Outcome: deadletterapi.ReplayResultOutcomeNotFound}
		id, err := uuid.Parse(raw)
		if err == nil {
			// Once the request is cancelled or out of time, the rest are not tried.
			if err = ctx.Err(); err == nil {
				var row deadletterdb.ListMessagesRow
				row, err = svc.replay(ctx, id, user.ID)
				if err == nil {
					svc.logReplayed(ctx, row)
					result.Outcome, result.DeadLetter = deadletterapi.ReplayResultOutcomeReplayed, new(toAPI(row))
				}
			}
			switch {
			case err == nil, errors.Is(err, errNotFound):
			case errors.Is(err, errReplayed):
				result.Outcome = deadletterapi.ReplayResultOutcomeAlreadyReplayed
			default:
				result.Outcome = deadletterapi.ReplayResultOutcomeFailed
				failed, lastErr = failed+1, err
			}
		}
		results = append(results, result)
	}
	if failed > 0 {
		// Handled here, by the result of each: logged once for the request.
		svc.logger.ErrorContext(ctx, "bulk replay: some dead letters failed", "failed", failed, "requested", len(results), logging.KeyError, lastErr.Error())
	}
	return deadletterapi.ReplayDeadLetters200JSONResponse{Results: results}, nil
}

// replay marks the row replayed by userID and copies its source topic, event
// id, type and payload to the outbox, in one transaction.
func (svc *Service) replay(ctx context.Context, id uuid.UUID, userID string) (deadletterdb.ListMessagesRow, error) {
	var row deadletterdb.MarkReplayedRow
	err := pgx.BeginFunc(ctx, svc.pool, func(tx pgx.Tx) error {
		queries := svc.queries.WithTx(tx)
		var err error
		row, err = queries.MarkReplayed(ctx, deadletterdb.MarkReplayedParams{ID: id, ReplayedBy: userID})
		if errors.Is(err, pgx.ErrNoRows) {
			exists, err := queries.MessageExists(ctx, id)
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
		if err := queries.InsertReplay(ctx, deadletterdb.InsertReplayParams{OutboxID: uuid.NewV7(), DeadLetterID: id}); err != nil {
			return fmt.Errorf("store replay: %w", err)
		}
		return nil
	})
	if err != nil {
		return deadletterdb.ListMessagesRow{}, err
	}
	return deadletterdb.ListMessagesRow(row), nil
}

// RemoveMyDeadLetters deletes the dead letters whose payload carries the
// caller's user id, and their waiting replays, in one transaction. It needs
// a signed-in user, not the operator role, and logs counts only.
func (svc *Service) RemoveMyDeadLetters(ctx context.Context, _ deadletterapi.RemoveMyDeadLettersRequestObject) (deadletterapi.RemoveMyDeadLettersResponseObject, error) {
	user, ok := auth.UserFrom(ctx)
	if !ok {
		return removeUnauthorized(ctx), nil
	}
	var messages, replays int64
	err := pgx.BeginFunc(ctx, svc.pool, func(tx pgx.Tx) error {
		queries := svc.queries.WithTx(tx)
		var err error
		if messages, err = queries.DeleteUserMessages(ctx, user.ID); err != nil {
			return fmt.Errorf("delete dead letters: %w", err)
		}
		if replays, err = queries.DeleteUserReplays(ctx, user.ID); err != nil {
			return fmt.Errorf("delete replays: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	svc.logger.InfoContext(ctx, "user's dead letters removed", "dead_letters", messages, "replays", replays)
	return deadletterapi.RemoveMyDeadLetters204Response{}, nil
}

// GetHealthz answers as long as the process serves HTTP.
func (svc *Service) GetHealthz(context.Context, deadletterapi.GetHealthzRequestObject) (deadletterapi.GetHealthzResponseObject, error) {
	return deadletterapi.GetHealthz200JSONResponse{Status: "ok"}, nil
}

// GetReadyz answers 200 while the consumers run and Postgres answers.
func (svc *Service) GetReadyz(ctx context.Context, _ deadletterapi.GetReadyzRequestObject) (deadletterapi.GetReadyzResponseObject, error) {
	if !svc.subscribed.Load() {
		return notReady(ctx, "the consumers are not running"), nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := svc.pool.Ping(ctx); err != nil {
		// A warning, not an error: it is expected while the database starts.
		svc.logger.WarnContext(ctx, "not ready: database does not answer", logging.KeyError, err.Error())
		return notReady(ctx, "the database does not answer"), nil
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
	user, ok := auth.UserFrom(ctx)
	if !ok {
		return auth.User{}, &refusal{http.StatusUnauthorized, api.NewProblem(ctx, http.StatusUnauthorized, "log in to see the dead letters")}
	}
	if !user.HasRole(OperatorRole) {
		return auth.User{}, &refusal{http.StatusForbidden, api.NewProblem(ctx, http.StatusForbidden, "the dead letters need the role "+OperatorRole)}
	}
	return user, nil
}

// toAPI maps a row, which holds no payload.
func toAPI(row deadletterdb.ListMessagesRow) deadletterapi.DeadLetter {
	letter := deadletterapi.DeadLetter{
		Id:                 row.ID.String(),
		MessageId:          row.MessageID,
		SourceSubscription: row.SourceSubscription,
		SourceTopic:        row.SourceTopic,
		EventId:            row.EventID,
		Type:               row.Type,
		DeliveryAttempts:   row.DeliveryAttempts,
		PublishedAt:        row.PublishedAt.UTC(),
		ReceivedAt:         row.ReceivedAt.UTC(),
		Status:             deadletterapi.DeadLetterStatus(row.Status),
		ReplayedBy:         row.ReplayedBy,
	}
	if row.ReplayedAt != nil {
		letter.ReplayedAt = new(row.ReplayedAt.UTC())
	}
	return letter
}

// deref returns the string p points to, or "" for nil.
func deref(str *string) string {
	if str == nil {
		return ""
	}
	return *str
}

type cursor struct {
	Received time.Time `json:"t"`
	ID       uuid.UUID `json:"id"`
}

func encodeCursor(row deadletterdb.ListMessagesRow) string {
	data, _ := json.Marshal(cursor{Received: row.ReceivedAt.UTC(), ID: row.ID}) // time.Time and uuid.UUID always marshal
	return base64.RawURLEncoding.EncodeToString(data)
}

func decodeCursor(encoded string) (cursor, bool) {
	var cur cursor
	data, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || json.Unmarshal(data, &cur) != nil || cur.Received.IsZero() || cur.ID == uuid.Nil() {
		return cursor{}, false
	}
	return cur, true
}
