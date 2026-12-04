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
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry"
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
func (svc *Service) GetSettings(ctx context.Context, _ configapi.GetSettingsRequestObject) (configapi.GetSettingsResponseObject, error) {
	var st state
	err := pgx.BeginTxFunc(ctx, svc.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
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
func current(ctx context.Context, queries *configdb.Queries) (state, error) {
	version, err := queries.CurrentVersion(ctx)
	if err != nil {
		return state{}, fmt.Errorf("read version: %w", err)
	}
	rows, err := queries.ListSettings(ctx)
	if err != nil {
		return state{}, fmt.Errorf("read settings: %w", err)
	}
	stored := make(map[string]string, len(rows))
	keys := make([]string, 0, len(rows))
	for _, row := range rows {
		stored[row.Key] = row.Value
		keys = append(keys, row.Key) // ListSettings orders by key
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
func (svc *Service) UpdateSettings(ctx context.Context, req configapi.UpdateSettingsRequestObject) (configapi.UpdateSettingsResponseObject, error) {
	user, ok := auth.UserFrom(ctx)
	if !ok {
		return configapi.UpdateSettings401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: configapi.UnauthorizedApplicationProblemPlusJSONResponse{
				Body:    api.NewProblem(ctx, http.StatusUnauthorized, "log in to change a setting"),
				Headers: configapi.UnauthorizedResponseHeaders{WWWAuthenticate: new("Bearer")},
			},
		}, nil
	}
	if !user.HasRole(WriterRole) {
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

	st, err := svc.store(ctx, user.ID, change)
	if err != nil {
		return nil, err
	}
	keys := slices.Sorted(maps.Keys(change))
	// Keys and the user id only: no values, no names.
	svc.logger.InfoContext(ctx, "settings changed", "settings_version", st.snap.Version(), "keys", keys, "user_id", user.ID)
	return configapi.UpdateSettings200JSONResponse(st.body()), nil
}

// check returns one field error per bad key, in key order. A nil value
// unsets the key and needs only a key of the catalogue.
func check(change map[string]*string) []api.FieldError {
	if len(change) == 0 {
		return []api.FieldError{{Field: "settings", Detail: "must name at least one setting"}}
	}
	var fe []api.FieldError
	for key, val := range change {
		var err error
		if val == nil {
			err = settings.Known(key)
		} else {
			err = settings.Check(key, *val)
		}
		if err != nil {
			fe = append(fe, api.FieldError{Field: "settings." + key, Detail: err.Error()})
		}
	}
	slices.SortFunc(fe, func(left, right api.FieldError) int { return strings.Compare(left.Field, right.Field) })
	return fe
}

// store writes the change, the new current values and the ConfigChanged
// event in one transaction, one change at a time. The change log keeps an
// unset key as null.
func (svc *Service) store(ctx context.Context, userID string, change map[string]*string) (state, error) {
	var st state
	err := pgx.BeginFunc(ctx, svc.pool, func(tx pgx.Tx) error {
		queries := configdb.New(tx)
		if err := queries.LockChanges(ctx); err != nil {
			return fmt.Errorf("lock changes: %w", err)
		}
		version, err := queries.CurrentVersion(ctx)
		if err != nil {
			return fmt.Errorf("read version: %w", err)
		}
		version++
		changed, err := json.Marshal(change)
		if err != nil {
			return err
		}
		if err := queries.InsertChange(ctx, configdb.InsertChangeParams{Version: version, ChangedBy: userID, Settings: changed}); err != nil {
			return fmt.Errorf("insert change: %w", err)
		}
		for key, val := range change {
			if val == nil {
				if err := queries.DeleteSetting(ctx, key); err != nil {
					return fmt.Errorf("unset setting: %w", err)
				}
				continue
			}
			if err := queries.UpsertSetting(ctx, configdb.UpsertSettingParams{Key: key, Value: *val, Version: version}); err != nil {
				return fmt.Errorf("store setting: %w", err)
			}
		}
		if st, err = current(ctx, queries); err != nil {
			return err
		}
		ev := events.ConfigChanged{Version: st.snap.Version(), Settings: st.snap.Values()}
		payload, err := events.Encode(ev)
		if err != nil {
			return err
		}
		if err := queries.InsertOutbox(ctx, configdb.InsertOutboxParams{
			ID: uuid.NewV7(), Type: ev.EventType(), Payload: payload, Traceparent: telemetry.Traceparent(ctx),
		}); err != nil {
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
func (svc *Service) GetHealthz(context.Context, configapi.GetHealthzRequestObject) (configapi.GetHealthzResponseObject, error) {
	return configapi.GetHealthz200JSONResponse{Status: "ok"}, nil
}

// GetReadyz answers 200 when the database answers within two seconds, otherwise 503.
func (svc *Service) GetReadyz(ctx context.Context, _ configapi.GetReadyzRequestObject) (configapi.GetReadyzResponseObject, error) {
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := svc.pool.Ping(pctx); err != nil {
		svc.logger.WarnContext(ctx, "not ready: database does not answer", logging.KeyError, err.Error())
		return configapi.GetReadyz503ApplicationProblemPlusJSONResponse(
			api.NewProblem(ctx, http.StatusServiceUnavailable, "the database does not answer")), nil
	}
	return configapi.GetReadyz200JSONResponse{Status: "ok"}, nil
}
