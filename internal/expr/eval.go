package expr

import (
	"context"
	"strings"

	"github.com/cockroachdb/apd/v3"
)

// Result is the value of an expression.
type Result struct {
	Value *apd.Decimal // finite, at most Options.Precision digits, never negative zero
	Exact bool         // false when any step rounded
	Steps []Step       // in evaluation order; nil when there are none or more than MaxSteps
}

// Step is one evaluated sub-expression: an operation, a function call, a
// constant or a sign. Number literals, signed or not, are not steps.
type Step struct {
	Text  string // the sub-expression in canonical form
	Value string // its value rounded to Options.Precision, formatted like Result.String
	Exact bool   // false when Value differs from the sub-expression's true value
}

// MaxSteps is the most steps a Result carries; a longer calculation carries none,
// so that what is stored and sent with each calculation stays small.
const MaxSteps = 32

// String formats the value without trailing zeros.
func (r Result) String() string {
	if r.Value == nil {
		return "0"
	}
	return formatDecimal(r.Value)
}

// Evaluate parses and evaluates input.
func Evaluate(input string, opts Options) (Result, error) {
	e, err := Parse(input, opts)
	if err != nil {
		return Result{}, err
	}
	return e.Evaluate(opts)
}

// Evaluate computes the expression deterministically with the precision, angle unit and limits of opts.
func (e *Expr) Evaluate(opts Options) (Result, error) {
	return e.EvaluateContext(context.Background(), opts)
}

// EvaluateContext is Evaluate that returns ctx.Err() once ctx is done, checked between operations.
func (e *Expr) EvaluateContext(ctx context.Context, opts Options) (Result, error) {
	if err := opts.Validate(); err != nil {
		return Result{}, err
	}
	ev := &evaluator{opts: opts, done: ctx, ctx: &apd.Context{
		Precision: opts.Precision + guardDigits,
		// apd's widest range: eval checks the user's on every node, so the
		// steps inside a function never trip it.
		MaxExponent: apd.MaxExponent,
		MinExponent: apd.MinExponent,
		Traps:       apd.DefaultTraps,
		Rounding:    apd.RoundHalfEven,
	}}
	v, err := ev.eval(e.root)
	if err != nil {
		return Result{}, err
	}
	cond, err := ev.ctx.WithPrecision(opts.Precision).Round(v.d, v.d)
	if err != nil {
		return Result{}, ev.arithError(e.root.nodeSpan(), cond)
	}
	if v.d.IsZero() {
		v.d.Negative = false
	}
	if ev.tooMany {
		ev.steps = nil
	}
	return Result{Value: v.d, Exact: v.exact && !cond.Inexact(), Steps: ev.steps}, nil
}

// guardDigits are carried by every intermediate value, and again inside
// multi-step functions, so that the rounding errors of pi, e and inexact
// steps vanish in the final rounding: cos(pi/3) is 0.5, not 0.49...97.
const guardDigits = 10

type value struct {
	d     *apd.Decimal
	exact bool
}

type evaluator struct {
	opts    Options
	done    context.Context
	ctx     *apd.Context // working precision
	steps   []Step
	tooMany bool // more than MaxSteps; steps is dropped
}

// record adds n's value as a step, rounded as the result is rounded.
func (ev *evaluator) record(n node, v value) {
	switch n := n.(type) {
	case *binaryNode, *postfixNode, *callNode, *constNode:
	case *unaryNode:
		if signedLiteral(n) {
			return
		}
	default:
		return
	}
	if ev.tooMany {
		return
	}
	if len(ev.steps) == MaxSteps {
		ev.tooMany, ev.steps = true, nil
		return
	}
	d := new(apd.Decimal)
	cond, err := ev.ctx.WithPrecision(ev.opts.Precision).Round(d, v.d)
	if err != nil {
		// Rounding fewer digits of a value already in range cannot fail;
		// should it, the explanation is dropped rather than the result.
		ev.tooMany, ev.steps = true, nil
		return
	}
	var b strings.Builder
	format(&b, n)
	ev.steps = append(ev.steps, Step{Text: b.String(), Value: formatDecimal(d), Exact: v.exact && !cond.Inexact()})
}

// signedLiteral reports whether n is signs on a number literal, as in -5 or
// --5: a number, not a step. A sign on anything else is a step, so that the
// last step is always the whole expression.
func signedLiteral(n *unaryNode) bool {
	for {
		switch x := n.x.(type) {
		case *numberNode:
			return true
		case *unaryNode:
			n = x
		default:
			return false
		}
	}
}

func (ev *evaluator) guardCtx() *apd.Context {
	return ev.ctx.WithPrecision(ev.ctx.Precision + guardDigits)
}

// eval evaluates n and checks the result against Options.MaxExponent.
func (ev *evaluator) eval(n node) (value, error) {
	if err := ev.done.Err(); err != nil {
		return value{}, err
	}
	v, err := ev.evalNode(n)
	if err != nil {
		return value{}, err
	}
	sp := n.nodeSpan()
	switch adj, limit := adjustedExponent(v.d), int64(ev.opts.MaxExponent); {
	case v.d.Form != apd.Finite:
		return value{}, newError(KindOverflow, sp, "result is not a finite number")
	case v.d.IsZero():
		// apd keeps a zero's exponent (0*1e6000); reset it, or it could grow
		// until apd refuses to align it with another operand.
		v.d.Exponent = 0
	case adj > limit:
		return value{}, ev.rangeError(sp, true)
	case adj < -limit:
		return value{}, ev.rangeError(sp, false)
	}
	ev.record(n, v)
	return v, nil
}

func (ev *evaluator) evalNode(n node) (value, error) {
	switch n := n.(type) {
	case *numberNode:
		d := new(apd.Decimal)
		cond, err := ev.ctx.Round(d, n.value)
		if err != nil {
			return value{}, ev.arithError(n.sp, cond)
		}
		return value{d: d, exact: !cond.Inexact()}, nil
	case *constNode:
		return value{d: constantValue(ev.ctx, constants[n.name])}, nil
	case *unaryNode:
		x, err := ev.eval(n.x)
		if err == nil && n.op == '-' {
			x.d.Neg(x.d)
		}
		return x, err
	case *postfixNode:
		x, err := ev.eval(n.x)
		if err != nil {
			return value{}, err
		}
		if n.op == '!' {
			return ev.factorial(n, x)
		}
		return ev.arith(n.sp, ev.ctx.Quo, x, value{d: apd.New(100, 0), exact: true})
	case *binaryNode:
		x, err := ev.eval(n.x)
		if err != nil {
			return value{}, err
		}
		y, err := ev.eval(n.y)
		if err != nil {
			return value{}, err
		}
		switch n.op {
		case '+':
			return ev.arith(n.sp, ev.ctx.Add, x, y)
		case '-':
			return ev.arith(n.sp, ev.ctx.Sub, x, y)
		case '*':
			return ev.arith(n.sp, ev.ctx.Mul, x, y)
		case '/':
			if y.d.IsZero() {
				return value{}, newError(KindDivisionByZero, n.y.nodeSpan(), "division by zero")
			}
			return ev.arith(n.sp, ev.ctx.Quo, x, y)
		}
		return ev.power(n.sp, x, y)
	case *callNode:
		args := make([]value, len(n.args))
		for i, a := range n.args {
			v, err := ev.eval(a)
			if err != nil {
				return value{}, err
			}
			args[i] = v
		}
		return ev.call(n, args)
	}
	panic("expr: unknown node type")
}

// arith applies one correctly rounded apd operation.
func (ev *evaluator) arith(sp span, op func(d, x, y *apd.Decimal) (apd.Condition, error), x, y value) (value, error) {
	d := new(apd.Decimal)
	cond, err := op(d, x.d, y.d)
	if err != nil {
		return value{}, ev.arithError(sp, cond)
	}
	return value{d: d, exact: x.exact && y.exact && !cond.Inexact()}, nil
}

func (ev *evaluator) rangeError(sp span, tooLarge bool) error {
	if tooLarge {
		return newError(KindOverflow, sp, "result is too large; the limit is 1e%d", ev.opts.MaxExponent+1)
	}
	return newError(KindOverflow, sp, "result is too close to zero; the limit is 1e-%d", ev.opts.MaxExponent)
}

// arithError turns an apd failure into an Error. Without a known flag it is
// a limit, since apd refused work that is too large.
func (ev *evaluator) arithError(sp span, cond apd.Condition) error {
	switch {
	case cond.DivisionByZero() || cond.DivisionUndefined():
		return newError(KindDivisionByZero, sp, "division by zero")
	case cond.Overflow() || cond.SystemOverflow():
		return ev.rangeError(sp, true)
	case cond.Underflow() || cond.Subnormal() || cond.SystemUnderflow():
		return ev.rangeError(sp, false)
	case cond.InvalidOperation():
		return newError(KindDomain, sp, "the operation is undefined for these values")
	}
	return newError(KindLimit, sp, "the calculation is too large")
}

// adjustedExponent is the exponent of d in scientific notation: 1 for 12.3.
func adjustedExponent(d *apd.Decimal) int64 {
	return int64(d.Exponent) + d.NumDigits() - 1
}
