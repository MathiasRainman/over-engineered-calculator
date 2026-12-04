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
func (result Result) String() string {
	if result.Value == nil {
		return "0"
	}
	return formatDecimal(result.Value)
}

// Evaluate parses and evaluates input.
func Evaluate(input string, opts Options) (Result, error) {
	expr, err := Parse(input, opts)
	if err != nil {
		return Result{}, err
	}
	return expr.Evaluate(opts)
}

// Evaluate computes the expression deterministically with the precision, angle unit and limits of opts.
func (expr *Expr) Evaluate(opts Options) (Result, error) {
	return expr.EvaluateContext(context.Background(), opts)
}

// EvaluateContext is Evaluate that returns ctx.Err() once ctx is done, checked between operations.
func (expr *Expr) EvaluateContext(ctx context.Context, opts Options) (Result, error) {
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
	val, err := ev.eval(expr.root)
	if err != nil {
		return Result{}, err
	}
	cond, err := ev.ctx.WithPrecision(opts.Precision).Round(val.dec, val.dec)
	if err != nil {
		return Result{}, ev.arithError(expr.root.nodeSpan(), cond)
	}
	if val.dec.IsZero() {
		val.dec.Negative = false
	}
	if ev.tooMany {
		ev.steps = nil
	}
	return Result{Value: val.dec, Exact: val.exact && !cond.Inexact(), Steps: ev.steps}, nil
}

// guardDigits are carried by every intermediate value, and again inside
// multi-step functions, so that the rounding errors of pi, e and inexact
// steps vanish in the final rounding: cos(pi/3) is 0.5, not 0.49...97.
const guardDigits = 10

type value struct {
	dec   *apd.Decimal
	exact bool
}

type evaluator struct {
	opts    Options
	done    context.Context
	ctx     *apd.Context // working precision
	steps   []Step
	tooMany bool // more than MaxSteps; steps is dropped
}

// record adds subtree's value as a step, rounded as the result is rounded.
func (ev *evaluator) record(subtree node, val value) {
	switch typed := subtree.(type) {
	case *binaryNode, *postfixNode, *callNode, *constNode:
	case *unaryNode:
		if signedLiteral(typed) {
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
	dec := new(apd.Decimal)
	cond, err := ev.ctx.WithPrecision(ev.opts.Precision).Round(dec, val.dec)
	if err != nil {
		// Rounding fewer digits of a value already in range cannot fail;
		// should it, the explanation is dropped rather than the result.
		ev.tooMany, ev.steps = true, nil
		return
	}
	var out strings.Builder
	format(&out, subtree)
	ev.steps = append(ev.steps, Step{Text: out.String(), Value: formatDecimal(dec), Exact: val.exact && !cond.Inexact()})
}

// signedLiteral reports whether unary is signs on a number literal, as in -5 or
// --5: a number, not a step. A sign on anything else is a step, so that the
// last step is always the whole expression.
func signedLiteral(unary *unaryNode) bool {
	for {
		switch inner := unary.operand.(type) {
		case *numberNode:
			return true
		case *unaryNode:
			unary = inner
		default:
			return false
		}
	}
}

func (ev *evaluator) guardCtx() *apd.Context {
	return ev.ctx.WithPrecision(ev.ctx.Precision + guardDigits)
}

// eval evaluates subtree and checks the result against Options.MaxExponent.
func (ev *evaluator) eval(subtree node) (value, error) {
	if err := ev.done.Err(); err != nil {
		return value{}, err
	}
	val, err := ev.evalNode(subtree)
	if err != nil {
		return value{}, err
	}
	sp := subtree.nodeSpan()
	switch adj, limit := adjustedExponent(val.dec), int64(ev.opts.MaxExponent); {
	case val.dec.Form != apd.Finite:
		return value{}, newError(KindOverflow, sp, "result is not a finite number")
	case val.dec.IsZero():
		// apd keeps a zero's exponent (0*1e6000); reset it, or it could grow
		// until apd refuses to align it with another operand.
		val.dec.Exponent = 0
	case adj > limit:
		return value{}, ev.rangeError(sp, true)
	case adj < -limit:
		return value{}, ev.rangeError(sp, false)
	}
	ev.record(subtree, val)
	return val, nil
}

func (ev *evaluator) evalNode(subtree node) (value, error) {
	switch typed := subtree.(type) {
	case *numberNode:
		dec := new(apd.Decimal)
		cond, err := ev.ctx.Round(dec, typed.value)
		if err != nil {
			return value{}, ev.arithError(typed.sp, cond)
		}
		return value{dec: dec, exact: !cond.Inexact()}, nil
	case *constNode:
		return value{dec: constantValue(ev.ctx, constants[typed.name])}, nil
	case *unaryNode:
		left, err := ev.eval(typed.operand)
		if err == nil && typed.op == '-' {
			left.dec.Neg(left.dec)
		}
		return left, err
	case *postfixNode:
		left, err := ev.eval(typed.operand)
		if err != nil {
			return value{}, err
		}
		if typed.op == '!' {
			return ev.factorial(typed, left)
		}
		return ev.arith(typed.sp, ev.ctx.Quo, left, value{dec: apd.New(100, 0), exact: true})
	case *binaryNode:
		left, err := ev.eval(typed.left)
		if err != nil {
			return value{}, err
		}
		right, err := ev.eval(typed.right)
		if err != nil {
			return value{}, err
		}
		switch typed.op {
		case '+':
			return ev.arith(typed.sp, ev.ctx.Add, left, right)
		case '-':
			return ev.arith(typed.sp, ev.ctx.Sub, left, right)
		case '*':
			return ev.arith(typed.sp, ev.ctx.Mul, left, right)
		case '/':
			if right.dec.IsZero() {
				return value{}, newError(KindDivisionByZero, typed.right.nodeSpan(), "division by zero")
			}
			return ev.arith(typed.sp, ev.ctx.Quo, left, right)
		}
		return ev.power(typed.sp, left, right)
	case *callNode:
		args := make([]value, len(typed.args))
		for idx, arg := range typed.args {
			val, err := ev.eval(arg)
			if err != nil {
				return value{}, err
			}
			args[idx] = val
		}
		return ev.call(typed, args)
	}
	panic("expr: unknown node type")
}

// arith applies one correctly rounded apd operation.
func (ev *evaluator) arith(sp span, op func(dec, left, right *apd.Decimal) (apd.Condition, error), left, right value) (value, error) {
	dec := new(apd.Decimal)
	cond, err := op(dec, left.dec, right.dec)
	if err != nil {
		return value{}, ev.arithError(sp, cond)
	}
	return value{dec: dec, exact: left.exact && right.exact && !cond.Inexact()}, nil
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

// adjustedExponent is the exponent of dec in scientific notation: 1 for 12.3.
func adjustedExponent(dec *apd.Decimal) int64 {
	return int64(dec.Exponent) + dec.NumDigits() - 1
}
