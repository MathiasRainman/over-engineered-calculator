// Package calculate evaluates expressions and relays each calculation as an event through its outbox.
package calculate

import (
	"context"
	"fmt"
	"time"
	"uuid"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/api/events"
	"github.com/MathiasRainman/over-engineered-calculator/internal/expr"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/settings"
)

const maxPrecision = 100

// fieldError is a request field outside the contract.
type fieldError struct {
	field, detail string
}

func (e *fieldError) Error() string { return e.field + " " + e.detail }

// evaluate returns req as a calculation with a new id, or a *fieldError or
// an *expr.Error; base holds the limits, the request sets the rest.
func evaluate(ctx context.Context, req api.CalculationRequest, base expr.Options) (events.CalculationPerformed, error) {
	opts, err := options(req, base)
	if err != nil {
		return events.CalculationPerformed{}, err
	}
	e, err := expr.Parse(req.Expression, opts)
	if err != nil {
		return events.CalculationPerformed{}, err
	}
	res, err := e.EvaluateContext(ctx, opts)
	if err != nil {
		return events.CalculationPerformed{}, err
	}
	unit := api.Radians
	if opts.Angle == expr.Degrees {
		unit = api.Degrees
	}
	var steps []events.Step
	for _, s := range res.Steps {
		steps = append(steps, events.Step{Text: s.Text, Value: s.Value, Exact: s.Exact})
	}
	return events.CalculationPerformed{
		ID:         uuid.NewV7(),
		Expression: req.Expression,
		Canonical:  e.String(),
		Result:     res.String(),
		Exact:      res.Exact,
		AngleUnit:  string(unit),
		Precision:  int32(opts.Precision), //nolint:gosec // at most maxPrecision
		// Postgres keeps microseconds, so history returns exactly this time.
		CreatedAt: time.Now().UTC().Truncate(time.Microsecond),
		Steps:     steps,
	}, nil
}

// limits returns expr's defaults with the limits of the runtime settings.
func limits(s *settings.Snapshot) expr.Options {
	opts := expr.DefaultOptions()
	opts.MaxLength = s.Int(settings.CalculateMaxLength)
	opts.MaxDepth = s.Int(settings.CalculateMaxDepth)
	opts.MaxExponent = s.Int(settings.CalculateMaxExponent)
	opts.MaxFactorial = s.Int(settings.CalculateMaxFactorial)
	return opts
}

func options(req api.CalculationRequest, opts expr.Options) (expr.Options, error) {
	if req.AngleUnit != nil {
		switch *req.AngleUnit {
		case api.Radians:
		case api.Degrees:
			opts.Angle = expr.Degrees
		default:
			return opts, &fieldError{"angle_unit", "must be radians or degrees"}
		}
	}
	if p := req.Precision; p != nil {
		if *p < 1 || *p > maxPrecision {
			return opts, &fieldError{"precision", fmt.Sprintf("must be between 1 and %d", maxPrecision)}
		}
		opts.Precision = uint32(*p)
	}
	return opts, nil
}
