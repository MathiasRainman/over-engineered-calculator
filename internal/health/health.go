// Package health serves the liveness and readiness probes.
package health

//go:generate go tool -modfile=../../tools/go.mod moq -out pinger_mock_test.go . Pinger

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
)

// Pinger reports whether a dependency answers.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Handler serves getHealthz and getReadyz.
type Handler struct {
	db      Pinger
	logger  *slog.Logger
	timeout time.Duration
}

// NewHandler returns a Handler whose readiness depends on db answering
// within two seconds.
func NewHandler(db Pinger, logger *slog.Logger) *Handler {
	return &Handler{db: db, logger: logger, timeout: 2 * time.Second}
}

// GetHealthz answers as long as the process serves HTTP.
func (handler *Handler) GetHealthz(context.Context, api.GetHealthzRequestObject) (api.GetHealthzResponseObject, error) {
	return api.GetHealthz200JSONResponse{Status: "ok"}, nil
}

// GetReadyz answers 200 when the database answers, otherwise 503. The
// failure is logged as a warning: it is expected while the database starts.
func (handler *Handler) GetReadyz(ctx context.Context, _ api.GetReadyzRequestObject) (api.GetReadyzResponseObject, error) {
	pctx, cancel := context.WithTimeout(ctx, handler.timeout)
	defer cancel()
	if err := handler.db.Ping(pctx); err != nil {
		handler.logger.WarnContext(ctx, "not ready: database does not answer", logging.KeyError, err.Error())
		return api.GetReadyz503ApplicationProblemPlusJSONResponse(
			api.NewProblem(ctx, http.StatusServiceUnavailable, "the database does not answer")), nil
	}
	return api.GetReadyz200JSONResponse{Status: "ok"}, nil
}
