package expr

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cockroachdb/apd/v3"
)

var allKinds = []Kind{
	KindSyntax, KindUnknownName, KindArgCount, KindDivisionByZero,
	KindDomain, KindLimit, KindOverflow, KindInvalidOptions,
}

// TestErrors checks kind, position and message of every error the lexer,
// parser and evaluator report, and that errors.Is matches only that kind.
func TestErrors(test *testing.T) {
	deg := DefaultOptions()
	deg.Angle = Degrees
	small := DefaultOptions()
	small.MaxExponent = 2000
	zero := Options{}
	long := strings.Repeat("a", 30)
	for _, tc := range []struct {
		in       string
		opts     *Options
		kind     Kind
		pos, len int
		msg      string
	}{
		// Lexer.
		{"1 # 2", nil, KindSyntax, 2, 1, "unexpected character '#'"},
		{"_x", nil, KindSyntax, 0, 1, "unexpected character '_'"},
		{"1.", nil, KindSyntax, 0, 2, "a decimal point must be followed by a digit"},
		{".", nil, KindSyntax, 0, 1, "a decimal point must be followed by a digit"},
		{"1.2.3", nil, KindSyntax, 0, 4, "malformed number"},
		{"1e5.3", nil, KindSyntax, 0, 4, "malformed number"},
		{"2 × 3", nil, KindSyntax, 2, 2, "unexpected character '×'"},
		{"1\xff", nil, KindSyntax, 1, 1, "invalid character"},

		// Parser.
		{"", nil, KindSyntax, 0, 0, "empty expression"},
		{"   ", nil, KindSyntax, 3, 0, "empty expression"},
		{"1+", nil, KindSyntax, 2, 0, "unexpected end of input"},
		{"1 + * 2", nil, KindSyntax, 4, 1, "unexpected '*'"},
		{"1 2", nil, KindSyntax, 2, 1, "missing operator before number; insert '*' to multiply"},
		{"(1+2)3", nil, KindSyntax, 5, 1, "missing operator before number; insert '*' to multiply"},
		{"pi 2", nil, KindSyntax, 3, 1, "missing operator before number; insert '*' to multiply"},
		{"3!2", nil, KindSyntax, 2, 1, "missing operator before number; insert '*' to multiply"},
		{"2^3 4", nil, KindSyntax, 4, 1, "missing operator before number; insert '*' to multiply"},
		{"2pi 3", nil, KindSyntax, 4, 1, "missing operator before number; insert '*' to multiply"},
		{"7 % 2", nil, KindSyntax, 4, 1, "'%' is a postfix percent (50% is 0.5) and there is no modulo; insert '*' before number to multiply"},
		{"7%(2)", nil, KindSyntax, 2, 1, "'%' is a postfix percent (50% is 0.5) and there is no modulo; insert '*' before '(' to multiply"},
		{"50%pi", nil, KindSyntax, 3, 2, "'%' is a postfix percent (50% is 0.5) and there is no modulo; insert '*' before name 'pi' to multiply"},
		{"5%!x", nil, KindUnknownName, 3, 1, "unknown name 'x'"},
		{"0x10", nil, KindUnknownName, 1, 3, "unknown name 'x10'"},
		{"2pie", nil, KindUnknownName, 1, 3, "unknown name 'pie'"},
		{"2 e3", nil, KindUnknownName, 2, 2, "unknown name 'e3'"},
		{"2 sin 30", nil, KindSyntax, 2, 3, "sin is a function; call it as sin(x)"},
		{"1 " + long, nil, KindUnknownName, 2, 30, "unknown name '" + long[:20] + "...'"},
		{"(1+2", nil, KindSyntax, 0, 1, "missing ')' for this '('"},
		{"sin(1", nil, KindSyntax, 3, 1, "missing ')' for this '('"},
		{"(1 2)", nil, KindSyntax, 3, 1, "missing operator before number; insert '*' to multiply"},
		{"pow(1;2)", nil, KindSyntax, 5, 1, "unexpected character ';'"},
		{"pow(1,)", nil, KindSyntax, 6, 1, "unexpected ')'"},
		{"(1,2)", nil, KindSyntax, 2, 1, "unexpected ','"},
		{"1)", nil, KindSyntax, 1, 1, "unmatched ')'"},
		{"1,2", nil, KindSyntax, 1, 1, "unexpected ','"},
		{"2^", nil, KindSyntax, 2, 0, "unexpected end of input"},
		{"!", nil, KindSyntax, 0, 1, "unexpected '!'"},
		{"()", nil, KindSyntax, 1, 1, "unexpected ')'"},
		{"sin", nil, KindSyntax, 0, 3, "sin is a function; call it as sin(x)"},
		{"2*LN", nil, KindSyntax, 2, 2, "ln is a function; call it as ln(x)"},
		{"pi(2", nil, KindSyntax, 2, 1, "missing ')' for this '('"},
		{"2(", nil, KindSyntax, 2, 0, "unexpected end of input"},
		{"x", nil, KindUnknownName, 0, 1, "unknown name 'x'"},
		{"2^-x", nil, KindUnknownName, 3, 1, "unknown name 'x'"},
		{"2 * foo", nil, KindUnknownName, 4, 3, "unknown name 'foo'"},
		{"foo(1)", nil, KindUnknownName, 0, 3, "unknown function 'foo'"},
		{"2foo(1)", nil, KindUnknownName, 1, 3, "unknown function 'foo'"},
		{"sin()", nil, KindArgCount, 0, 5, "sin takes 1 argument, got 0"},
		{"1 + sin(1, 2)", nil, KindArgCount, 4, 9, "sin takes 1 argument, got 2"},
		{"pow(2)", nil, KindArgCount, 0, 6, "pow takes 2 arguments, got 1"},
		{"root(1,2,3)", nil, KindArgCount, 0, 11, "root takes 2 arguments, got 3"},
		{"1e999999999999", nil, KindOverflow, 0, 14, "number is out of range"},
		{"1", &zero, KindInvalidOptions, 0, 0, "precision must be between 1 and 100"},

		// Evaluator.
		{"1/0", nil, KindDivisionByZero, 2, 1, "division by zero"},
		{"1 / (2 - 2)", nil, KindDivisionByZero, 5, 5, "division by zero"},
		{"0^-1", nil, KindDivisionByZero, 0, 4, "zero to a negative power"},
		{"root(0, -2)", nil, KindDivisionByZero, 0, 11, "negative root of zero"},
		{"1 + sqrt(-4)", nil, KindDomain, 4, 8, "sqrt is undefined for negative numbers"},
		{"ln(0)", nil, KindDomain, 0, 5, "ln is defined only for positive numbers"},
		{"log(-1)", nil, KindDomain, 0, 7, "log10 is defined only for positive numbers"},
		{"asin(1.5)", nil, KindDomain, 0, 9, "asin is defined only from -1 to 1"},
		{"acos(-2)", nil, KindDomain, 0, 8, "acos is defined only from -1 to 1"},
		{"(-8)^(1/3)", nil, KindDomain, 0, 10, "a negative number to a non-integer power is not a real number"},
		{"root(-16, 4)", nil, KindDomain, 0, 12, "even root of a negative number"},
		{"root(8, 1.5)", nil, KindDomain, 8, 3, "root degree must be a nonzero integer"},
		{"root(8, 0)", nil, KindDomain, 8, 1, "root degree must be a nonzero integer"},
		{"(-1)!", nil, KindDomain, 0, 5, "factorial is defined only for non-negative integers"},
		{"2pi!", nil, KindDomain, 1, 3, "factorial is defined only for non-negative integers"},
		{"2.5!", nil, KindDomain, 0, 4, "factorial is defined only for non-negative integers"},
		{"tan(pi/2)", nil, KindDomain, 0, 9, "tan is undefined at this angle"},
		{"tan(90)", &deg, KindDomain, 0, 7, "tan is undefined at this angle"},
		{"tan(-270)", &deg, KindDomain, 0, 9, "tan is undefined at this angle"},
		{"1 + 1001!", nil, KindLimit, 4, 5, "factorial argument is larger than 1000"},
		{"sin(1e50/3)", nil, KindLimit, 0, 11, "argument of sin is too large for its 34 digits to give a result"},
		{"sin(1e600)", nil, KindLimit, 0, 10, "argument of sin is too large in magnitude"},
		{"cos(1e50/3)", &deg, KindLimit, 0, 11, "argument of cos is too large for its 34 digits to give a result"},
		{"1e6145", nil, KindOverflow, 0, 6, "result is too large; the limit is 1e6145"},
		{"1e-6145", nil, KindOverflow, 0, 7, "result is too close to zero; the limit is 1e-6144"},
		{"1 + 10^7000", nil, KindOverflow, 4, 7, "result is too large; the limit is 1e6145"},
		{"1 + 1e5000 * 1e5000", nil, KindOverflow, 4, 15, "result is too large; the limit is 1e6145"},
		{"9^9^9", nil, KindOverflow, 0, 5, "result is too large; the limit is 1e6145"},
		{"2^-30000", nil, KindOverflow, 0, 8, "result is too close to zero; the limit is 1e-6144"},
		{"exp(20000)", nil, KindOverflow, 0, 10, "result is too large; the limit is 1e6145"},
		{"exp(-20000)", nil, KindOverflow, 0, 11, "result is too close to zero; the limit is 1e-6144"},
		{"exp(14200)", nil, KindOverflow, 0, 10, "result is too large; the limit is 1e6145"},
		{"999!", &small, KindOverflow, 0, 4, "result is too large; the limit is 1e2001"},
	} {
		opts := DefaultOptions()
		if tc.opts != nil {
			opts = *tc.opts
		}
		_, err := Evaluate(tc.in, opts)
		var exprErr *Error
		if !errors.As(err, &exprErr) {
			test.Errorf("%q: got %v, want an *Error", tc.in, err)
			continue
		}
		if exprErr.Kind != tc.kind || exprErr.Pos != tc.pos || exprErr.Len != tc.len || exprErr.Msg != tc.msg {
			test.Errorf("%q:\n got  %v %d+%d %q\n want %v %d+%d %q",
				tc.in, exprErr.Kind, exprErr.Pos, exprErr.Len, exprErr.Msg, tc.kind, tc.pos, tc.len, tc.msg)
		}
		wrapped := fmt.Errorf("calculating: %w", err)
		for _, kind := range allKinds {
			if errors.Is(wrapped, kind) != (kind == tc.kind) {
				test.Errorf("%q: errors.Is(err, %v) is %t", tc.in, kind, kind != tc.kind)
			}
		}
	}
}

func TestErrorText(test *testing.T) {
	err := &Error{Kind: KindDomain, Pos: 3, Len: 2, Msg: "sqrt is undefined for negative numbers"}
	if got, want := err.Error(), "sqrt is undefined for negative numbers at position 3"; got != want {
		test.Errorf("Error() = %q, want %q", got, want)
	}
	if err.Is(errors.New("domain error")) {
		test.Error("Is matched a plain error")
	}
	seen := map[string]bool{}
	for _, kind := range allKinds {
		str := kind.String()
		if seen[str] || kind.Error() != str {
			test.Errorf("kind %d: name %q is duplicated or Error differs", kind, str)
		}
		seen[str] = true
	}
	if got := Kind(99).String(); got != "Kind(99)" {
		test.Errorf("unknown kind = %q", got)
	}
}

func TestArithError(test *testing.T) {
	ev := &evaluator{opts: DefaultOptions()}
	sp := span{2, 5}
	for _, tc := range []struct {
		cond apd.Condition
		kind Kind
	}{
		{apd.DivisionByZero, KindDivisionByZero},
		{apd.DivisionUndefined, KindDivisionByZero},
		{apd.Overflow, KindOverflow},
		{apd.SystemOverflow, KindOverflow},
		{apd.Underflow, KindOverflow},
		{apd.Subnormal, KindOverflow},
		{apd.SystemUnderflow, KindOverflow},
		{apd.InvalidOperation, KindDomain},
		{0, KindLimit},
		{apd.Rounded | apd.Inexact, KindLimit},
	} {
		var exprErr *Error
		if err := ev.arithError(sp, tc.cond); !errors.As(err, &exprErr) || exprErr.Kind != tc.kind || exprErr.Pos != 2 || exprErr.Len != 3 || exprErr.Msg == "" {
			test.Errorf("%v: got %#v, want %v at 2+3", tc.cond, err, tc.kind)
		}
	}
	over := ev.arithError(sp, apd.Overflow).Error()
	under := ev.arithError(sp, apd.Underflow).Error()
	if !strings.Contains(over, "too large") || !strings.Contains(under, "too close to zero") {
		test.Errorf("overflow %q, underflow %q", over, under)
	}
}

func TestEvaluateContext(test *testing.T) {
	expr, err := Parse("1 + 2", DefaultOptions())
	if err != nil {
		test.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := expr.EvaluateContext(ctx, DefaultOptions()); !errors.Is(err, context.Canceled) {
		test.Errorf("cancelled: got %v", err)
	}
	ctx, cancel = context.WithTimeout(context.Background(), -time.Second)
	defer cancel()
	if _, err := expr.EvaluateContext(ctx, DefaultOptions()); !errors.Is(err, context.DeadlineExceeded) {
		test.Errorf("past deadline: got %v", err)
	}
	if result, err := expr.EvaluateContext(context.Background(), DefaultOptions()); err != nil || result.String() != "3" {
		test.Errorf("live context: got %v, %v", result, err)
	}
}
