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

func (err *fieldError) Error() string { return err.field + " " + err.detail }

// evaluate returns req as a calculation with a new id, or a *fieldError or
// an *expr.Error; base holds the limits, the request sets the rest.
func evaluate(ctx context.Context, req api.CalculationRequest, base expr.Options) (events.CalculationPerformed, error) {
	opts, err := options(req, base)
	if err != nil {
		return events.CalculationPerformed{}, err
	}
	parsed, err := expr.Parse(req.Expression, opts)
	if err != nil {
		return events.CalculationPerformed{}, err
	}
	res, err := parsed.EvaluateContext(ctx, opts)
	if err != nil {
		return events.CalculationPerformed{}, err
	}
	unit := api.Radians
	if opts.Angle == expr.Degrees {
		unit = api.Degrees
	}
	var steps []events.Step
	for _, step := range res.Steps {
		steps = append(steps, events.Step{Text: step.Text, Value: step.Value, Exact: step.Exact})
	}
	return events.CalculationPerformed{
		ID:         uuid.NewV7(),
		Expression: req.Expression,
		Canonical:  parsed.String(),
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
func limits(snap *settings.Snapshot) expr.Options {
	opts := expr.DefaultOptions()
	opts.MaxLength = snap.Int(settings.CalculateMaxLength)
	opts.MaxDepth = snap.Int(settings.CalculateMaxDepth)
	opts.MaxExponent = snap.Int(settings.CalculateMaxExponent)
	opts.MaxFactorial = snap.Int(settings.CalculateMaxFactorial)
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
	if precision := req.Precision; precision != nil {
		if *precision < 1 || *precision > maxPrecision {
			return opts, &fieldError{"precision", fmt.Sprintf("must be between 1 and %d", maxPrecision)}
		}
		opts.Precision = uint32(*precision)
	}
	return opts, nil
}
