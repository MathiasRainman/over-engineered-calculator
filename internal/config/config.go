// Package config is the config service (ADR 0010): it owns the runtime
// settings of every service in the Postgres schema config, serves the
// current snapshot, and stores a change as the next version together with a
// ConfigChanged event in its outbox. A change may also unset a key, which
// then follows the catalogue's default again.
package config

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/api/configapi"
	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/config/configdb"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/settings"
)

// WriterRole is the realm role a user needs to change a setting.
const WriterRole = settings.WriterRole

// Service serves the config contract.
type Service struct {
	pool   *pgxpool.Pool
	logger *slog.Logger
}

var _ configapi.StrictServerInterface = (*Service)(nil)

// New returns a Service on pool, whose migrations have been applied.
func New(pool *pgxpool.Pool, logger *slog.Logger) *Service {
	return &Service{pool: pool, logger: logger}
}

// GetSettings returns the current snapshot.
func (s *Service) GetSettings(ctx context.Context, _ configapi.GetSettingsRequestObject) (configapi.GetSettingsResponseObject, error) {
	var st state
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		st, err = current(ctx, configdb.New(tx))
		return err
	})
	if err != nil {
		return nil, err
	}
	return configapi.GetSettings200JSONResponse(st.body()), nil
}

// state is the current snapshot and the keys that hold a stored value.
type state struct {
	snap   *settings.Snapshot
	stored []string // in key order
}

func (st state) body() configapi.Snapshot {
	return configapi.Snapshot{Version: st.snap.Version(), Settings: st.snap.Values(), Stored: st.stored}
}

// current reads the stored version and values as a snapshot.
func current(ctx context.Context, q *configdb.Queries) (state, error) {
	version, err := q.CurrentVersion(ctx)
	if err != nil {
		return state{}, fmt.Errorf("read version: %w", err)
	}
	rows, err := q.ListSettings(ctx)
	if err != nil {
		return state{}, fmt.Errorf("read settings: %w", err)
	}
	stored := make(map[string]string, len(rows))
	keys := make([]string, 0, len(rows))
	for _, r := range rows {
		stored[r.Key] = r.Value
		keys = append(keys, r.Key) // ListSettings orders by key
	}
	// A stored value the catalogue now refuses is a fault of a catalogue
	// change, not of the caller.
	snap, err := settings.NewSnapshot(version, stored)
	if err != nil {
		return state{}, err
	}
	return state{snap: snap, stored: keys}, nil
}

// UpdateSettings stores a valid change from a config writer as the next version.
func (s *Service) UpdateSettings(ctx context.Context, req configapi.UpdateSettingsRequestObject) (configapi.UpdateSettingsResponseObject, error) {
	u, ok := auth.UserFrom(ctx)
	if !ok {
		return configapi.UpdateSettings401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: configapi.UnauthorizedApplicationProblemPlusJSONResponse{
				Body:    api.NewProblem(ctx, http.StatusUnauthorized, "log in to change a setting"),
				Headers: configapi.UnauthorizedResponseHeaders{WWWAuthenticate: new("Bearer")},
			},
		}, nil
	}
	if !u.HasRole(WriterRole) {
		return configapi.UpdateSettings403ApplicationProblemPlusJSONResponse(
			api.NewProblem(ctx, http.StatusForbidden, "changing a setting needs the role "+WriterRole)), nil
	}
	change := req.Body.Settings
	if fe := check(change); len(fe) > 0 {
		return configapi.UpdateSettings400ApplicationProblemPlusJSONResponse{
			ValidationErrorApplicationProblemPlusJSONResponse: configapi.ValidationErrorApplicationProblemPlusJSONResponse(
				api.NewValidationProblem(ctx, fe...)),
		}, nil
	}

	st, err := s.store(ctx, u.ID, change)
	if err != nil {
		return nil, err
	}
	keys := slices.Sorted(maps.Keys(change))
	// Keys and the user id only: no values, no names.
	s.logger.InfoContext(ctx, "settings changed", "settings_version", st.snap.Version(), "keys", keys, "user_id", u.ID)
	return configapi.UpdateSettings200JSONResponse(st.body()), nil
}

// check returns one field error per bad key, in key order. A nil value
// unsets the key and needs only a key of the catalogue.
func check(change map[string]*string) []api.FieldError {
	if len(change) == 0 {
		return []api.FieldError{{Field: "settings", Detail: "must name at least one setting"}}
	}
	var fe []api.FieldError
	for k, v := range change {
		var err error
		if v == nil {
			err = settings.Known(k)
		} else {
			err = settings.Check(k, *v)
		}
		if err != nil {
			fe = append(fe, api.FieldError{Field: "settings." + k, Detail: err.Error()})
		}
	}
	slices.SortFunc(fe, func(a, b api.FieldError) int { return strings.Compare(a.Field, b.Field) })
	return fe
}

// store writes the change, the new current values and the ConfigChanged
// event in one transaction, one change at a time. The change log keeps an
// unset key as null.
func (s *Service) store(ctx context.Context, userID string, change map[string]*string) (state, error) {
	var st state
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := configdb.New(tx)
		if err := q.LockChanges(ctx); err != nil {
			return fmt.Errorf("lock changes: %w", err)
		}
		version, err := q.CurrentVersion(ctx)
		if err != nil {
			return fmt.Errorf("read version: %w", err)
		}
		version++
		changed, err := json.Marshal(change)
		if err != nil {
			return err
		}
		if err := q.InsertChange(ctx, configdb.InsertChangeParams{Version: version, ChangedBy: userID, Settings: changed}); err != nil {
			return fmt.Errorf("insert change: %w", err)
		}
		for k, v := range change {
			if v == nil {
				if err := q.DeleteSetting(ctx, k); err != nil {
					return fmt.Errorf("unset setting: %w", err)
				}
				continue
			}
			if err := q.UpsertSetting(ctx, configdb.UpsertSettingParams{Key: k, Value: *v, Version: version}); err != nil {
				return fmt.Errorf("store setting: %w", err)
			}
		}
		if st, err = current(ctx, q); err != nil {
			return err
		}
		ev := events.ConfigChanged{Version: st.snap.Version(), Settings: st.snap.Values()}
		payload, err := events.Encode(ev)
		if err != nil {
			return err
		}
		if err := q.InsertOutbox(ctx, configdb.InsertOutboxParams{ID: uuid.NewV7(), Type: ev.EventType(), Payload: payload}); err != nil {
			return fmt.Errorf("store event: %w", err)
		}
		return nil
	})
	if err != nil {
		return state{}, fmt.Errorf("store change: %w", err)
	}
	return st, nil
}

// GetHealthz answers as long as the process serves HTTP.
func (s *Service) GetHealthz(context.Context, configapi.GetHealthzRequestObject) (configapi.GetHealthzResponseObject, error) {
	return configapi.GetHealthz200JSONResponse{Status: "ok"}, nil
}

// GetReadyz answers 200 when the database answers within two seconds, otherwise 503.
func (s *Service) GetReadyz(ctx context.Context, _ configapi.GetReadyzRequestObject) (configapi.GetReadyzResponseObject, error) {
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := s.pool.Ping(pctx); err != nil {
		s.logger.WarnContext(ctx, "not ready: database does not answer", logging.KeyError, err.Error())
		return configapi.GetReadyz503ApplicationProblemPlusJSONResponse(
			api.NewProblem(ctx, http.StatusServiceUnavailable, "the database does not answer")), nil
	}
	return configapi.GetReadyz200JSONResponse{Status: "ok"}, nil
}
