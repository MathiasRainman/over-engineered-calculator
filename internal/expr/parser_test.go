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
		// An implied product is a level, as its canonical parentheses are.
		{"-2pi", 0, 0, true},
		{"--2pi", 3, 2, false},
		{"((1))pi", 5, 2, false},
		{"1/2(1/2)", 0, 0, true},
		{"1/2(1/2e)", 7, 1, false},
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

// TestImplicitMultiplication checks each rule of the ADR 0001 addition: the
// tree, the canonical form with its explicit '*', and the value.
func TestImplicitMultiplication(test *testing.T) {
	five := DefaultOptions()
	five.Precision = 5
	for _, tc := range []struct {
		in, tree, canon, value string
	}{
		{"2pi", "(2 * pi)", "2 * pi", "6.2832"},
		{"2 pi", "(2 * pi)", "2 * pi", "6.2832"},
		{"2(3)", "(2 * 3)", "2 * 3", "6"},
		{"(1+2)(3+4)", "((1 + 2) * (3 + 4))", "(1 + 2) * (3 + 4)", "21"},
		{"2(3+4)", "(2 * (3 + 4))", "2 * (3 + 4)", "14"},
		{"2 sin(pi)", "(2 * sin(pi))", "2 * sin(pi)", "0"},
		{"2sqrt(4)(3)!", "((2 * sqrt(4)) * (3!))", "2 * sqrt(4) * 3!", "24"},
		// Tighter than '*' and '/', looser than '^' and the postfix operators.
		{"1/2pi", "(1 / (2 * pi))", "1 / (2 * pi)", "0.15915"},
		{"1/2pi*4", "((1 / (2 * pi)) * 4)", "1 / (2 * pi) * 4", "0.63662"},
		{"2pi/2pi", "((2 * pi) / (2 * pi))", "2 * pi / (2 * pi)", "1"},
		{"3*2pi", "(3 * (2 * pi))", "3 * (2 * pi)", "18.85"},
		{"6/2(1+2)", "(6 / (2 * (1 + 2)))", "6 / (2 * (1 + 2))", "1"},
		{"1/2(4)", "(1 / (2 * 4))", "1 / (2 * 4)", "0.125"},
		{"1+2pi", "(1 + (2 * pi))", "1 + 2 * pi", "7.2832"},
		{"2^3pi", "((2 ^ 3) * pi)", "2^3 * pi", "25.133"},
		{"2^3(2)", "((2 ^ 3) * 2)", "2^3 * 2", "16"},
		{"2^-3pi", "((2 ^ (-3)) * pi)", "2^-3 * pi", "0.3927"},
		{"2pi^2", "(2 * (pi ^ 2))", "2 * pi^2", "19.739"},
		{"2(3)^2", "(2 * (3 ^ 2))", "2 * 3^2", "18"},
		{"-2pi", "(-(2 * pi))", "-(2 * pi)", "-6.2832"},
		{"-(2)(3)", "(-(2 * 3))", "-(2 * 3)", "-6"},
		{"2(3)!", "(2 * (3!))", "2 * 3!", "12"},
		{"3!pi", "((3!) * pi)", "3! * pi", "18.85"},
		{"3!(2)", "((3!) * 2)", "3! * 2", "12"},
		{"2 -3", "(2 - 3)", "2 - 3", "-1"},
		{"2(-3)", "(2 * (-3))", "2 * -3", "-6"},
		{"2pi pi", "((2 * pi) * pi)", "2 * pi * pi", "19.739"},
		// A constant before '(' multiplies; a function is called.
		{"pi(2)", "(pi * 2)", "pi * 2", "6.2832"},
		{"E(2)", "(e * 2)", "e * 2", "5.4366"},
		{"sin(0)", "sin(0)", "sin(0)", "0"},
		{"2 sqrt(9)", "(2 * sqrt(9))", "2 * sqrt(9)", "6"},
		// e as a constant next to exponent notation.
		{"2e3", "2000", "2000", "2000"},
		{"2E-3", "0.002", "0.002", "0.002"},
		{"2e", "(2 * e)", "2 * e", "5.4366"},
		{"2e(3)", "((2 * e) * 3)", "2 * e * 3", "16.31"},
		{"2e+pi", "((2 * e) + pi)", "2 * e + pi", "8.5782"},
		{"pi e", "(pi * e)", "pi * e", "8.5397"},
	} {
		expr, err := Parse(tc.in, five)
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
		again, err := Parse(expr.String(), five)
		if err != nil || tree(again.root) != tree(expr.root) {
			test.Errorf("%q: canonical %q does not parse back: %v", tc.in, expr.String(), err)
		}
		result, err := expr.Evaluate(five)
		if err != nil {
			test.Errorf("%q: %v", tc.in, err)
			continue
		}
		if got := result.String(); got != tc.value {
			test.Errorf("%q = %s, want %s", tc.in, got, tc.value)
		}
	}

	// pi! is not a factorial of an integer, so the tree is the test.
	expr, err := Parse("2pi!", five)
	if err != nil || tree(expr.root) != "(2 * (pi!))" || expr.String() != "2 * pi!" {
		test.Errorf("2pi!: %v", err)
	}
}

// TestImpliedNesting checks that an implied product counts as the level of
// nesting its canonical parentheses are: the canonical form of whatever
// parses must parse too.
func TestImpliedNesting(test *testing.T) {
	opts := DefaultOptions()
	for _, unit := range []string{"1/2(", "-2(", "2(", "(1)(", "3*2sin(", "2^-2("} {
		accepted := 0
		for count := 1; count <= opts.MaxDepth+1; count++ {
			in := strings.Repeat(unit, count) + "1" + strings.Repeat(")", count)
			expr, err := Parse(in, opts)
			if err != nil {
				if !errors.Is(err, KindLimit) {
					test.Errorf("%d times %q: %v", count, unit, err)
				}
				continue
			}
			accepted++
			if _, err := Parse(expr.String(), opts); err != nil {
				test.Errorf("%d times %q: canonical form does not parse: %v", count, unit, err)
			}
		}
		if accepted == 0 || accepted > opts.MaxDepth {
			test.Errorf("%q: %d depths parsed, want some but not all", unit, accepted)
		}
	}
}
