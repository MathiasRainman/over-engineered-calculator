package expr

import (
	"errors"
	"strings"
	"testing"
)

// tree writes subtree fully parenthesized, so a test can see the shape the parser
// built without depending on the canonical printer.
func tree(subtree node) string {
	switch typed := subtree.(type) {
	case *numberNode:
		return formatDecimal(typed.value)
	case *constNode:
		return typed.name
	case *unaryNode:
		return "(" + string(typed.op) + tree(typed.operand) + ")"
	case *binaryNode:
		return "(" + tree(typed.left) + " " + string(typed.op) + " " + tree(typed.right) + ")"
	case *postfixNode:
		return "(" + tree(typed.operand) + string(typed.op) + ")"
	case *callNode:
		args := make([]string, len(typed.args))
		for idx, arg := range typed.args {
			args[idx] = tree(arg)
		}
		return typed.fn + "(" + strings.Join(args, ", ") + ")"
	}
	return "?"
}

func TestParsePrecedence(test *testing.T) {
	for _, tc := range []struct {
		in, tree, canon string
	}{
		{"1+2*3", "(1 + (2 * 3))", "1 + 2 * 3"},
		{"(1+2)*3", "((1 + 2) * 3)", "(1 + 2) * 3"},
		{"1-2-3", "((1 - 2) - 3)", "1 - 2 - 3"},
		{"1-(2-3)", "(1 - (2 - 3))", "1 - (2 - 3)"},
		{"8/4/2", "((8 / 4) / 2)", "8 / 4 / 2"},
		{"8/(4*2)", "(8 / (4 * 2))", "8 / (4 * 2)"},
		{"-2^2", "(-(2 ^ 2))", "-2^2"},
		{"(-2)^2", "((-2) ^ 2)", "(-2)^2"},
		{"2^3^2", "(2 ^ (3 ^ 2))", "2^3^2"},
		{"(2^3)^2", "((2 ^ 3) ^ 2)", "(2^3)^2"},
		{"2^-1", "(2 ^ (-1))", "2^-1"},
		{"2^--1", "(2 ^ (-(-1)))", "2^--1"},
		{"50%", "(50%)", "50%"},
		{"3!", "(3!)", "3!"},
		{"-3!", "(-(3!))", "-3!"},
		{"3!!", "((3!)!)", "3!!"},
		{"2^3!", "(2 ^ (3!))", "2^3!"},
		{"(2^3)!", "((2 ^ 3)!)", "(2^3)!"},
		{"200*5%", "(200 * (5%))", "200 * 5%"},
		{"+5", "(+5)", "+5"},
		{"- - 5", "(-(-5))", "--5"},
		{"-(-5)", "(-(-5))", "--5"},
		{"-(2*3)", "(-(2 * 3))", "-(2 * 3)"},
		{"2*-3", "(2 * (-3))", "2 * -3"},
		{"1+-2", "(1 + (-2))", "1 + -2"},
		{"2^(1/2)", "(2 ^ (1 / 2))", "2^(1 / 2)"},
		{"sin(pi/2)^2", "(sin((pi / 2)) ^ 2)", "sin(pi / 2)^2"},
		{"POW( 2 , 10 )", "pow(2, 10)", "pow(2, 10)"},
		{"Log(100)", "log10(100)", "log10(100)"},
		{"E", "e", "e"},
		{"1.50e+3", "1500", "1500"},
		{".5", "0.5", "0.5"},
		{"(((1)))", "1", "1"},
		{"root(8, 3) - -abs(-1)", "(root(8, 3) - (-abs((-1))))", "root(8, 3) - -abs(-1)"},
	} {
		expr, err := Parse(tc.in, DefaultOptions())
		if err != nil {
			test.Errorf("%q: %v", tc.in, err)
			continue
		}
		if got := tree(expr.root); got != tc.tree {
			test.Errorf("%q: tree %s, want %s", tc.in, got, tc.tree)
		}
		if got := expr.String(); got != tc.canon {
			test.Errorf("%q: String() = %q, want %q", tc.in, got, tc.canon)
		}
		// The canonical form must parse to the same tree.
		again, err := Parse(expr.String(), DefaultOptions())
		if err != nil {
			test.Errorf("%q: canonical %q does not parse: %v", tc.in, expr.String(), err)
			continue
		}
		if tree(again.root) != tree(expr.root) {
			test.Errorf("%q: canonical %q parses to %s", tc.in, expr.String(), tree(again.root))
		}
	}
}

func TestParseSpans(test *testing.T) {
	expr, err := Parse(" 12 + sin( 3 ) ", DefaultOptions())
	if err != nil {
		test.Fatal(err)
	}
	bin, ok := expr.root.(*binaryNode)
	if !ok {
		test.Fatalf("root is %T", expr.root)
	}
	for _, tc := range []struct {
		name     string
		sp, want span
	}{
		{"whole", bin.sp, span{1, 14}},
		{"left", bin.left.nodeSpan(), span{1, 3}},
		{"call", bin.right.nodeSpan(), span{6, 14}},
	} {
		if tc.sp != tc.want {
			test.Errorf("%s span %v, want %v", tc.name, tc.sp, tc.want)
		}
	}
}

func TestParseLimits(test *testing.T) {
	opts := DefaultOptions()
	opts.MaxLength = 10
	opts.MaxDepth = 3

	for _, tc := range []struct {
		in       string
		pos, len int
		ok       bool
	}{
		{"1234567890", 0, 0, true},
		{"12345678901", 10, 1, false},
		{"((1))", 0, 0, true},
		{"(((1)))", 3, 1, false},
		{"--1", 0, 0, true},
		{"---1", 3, 1, false},
		{"2^2^2", 0, 0, true},
		{"2^2^2^2", 6, 1, false},
		{"abs(abs(1))", 0, 0, false}, // too long; depth checked below
	} {
		_, err := Parse(tc.in, opts)
		if tc.ok {
			if err != nil {
				test.Errorf("%q: %v", tc.in, err)
			}
			continue
		}
		var exprErr *Error
		if !errors.As(err, &exprErr) || exprErr.Kind != KindLimit {
			test.Errorf("%q: got %v, want a limit error", tc.in, err)
			continue
		}
		if tc.len != 0 && (exprErr.Pos != tc.pos || exprErr.Len != tc.len) {
			test.Errorf("%q: error at %d+%d, want %d+%d", tc.in, exprErr.Pos, exprErr.Len, tc.pos, tc.len)
		}
	}

	opts.MaxLength = 100
	if _, err := Parse("abs(abs(abs(1)))", opts); !errors.Is(err, KindLimit) {
		test.Errorf("nested calls: got %v, want a limit error", err)
	}

	// The default depth stops deep nesting long before the stack matters.
	deep := strings.Repeat("(", 5000) + "1" + strings.Repeat(")", 5000)
	opts = DefaultOptions()
	opts.MaxLength = len(deep)
	if _, err := Parse(deep, opts); !errors.Is(err, KindLimit) {
		test.Errorf("deep nesting: got %v, want a limit error", err)
	}
}
