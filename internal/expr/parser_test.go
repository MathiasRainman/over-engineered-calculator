package expr

import (
	"errors"
	"strings"
	"testing"
)

// tree writes n fully parenthesized, so a test can see the shape the parser
// built without depending on the canonical printer.
func tree(n node) string {
	switch n := n.(type) {
	case *numberNode:
		return formatDecimal(n.value)
	case *constNode:
		return n.name
	case *unaryNode:
		return "(" + string(n.op) + tree(n.x) + ")"
	case *binaryNode:
		return "(" + tree(n.x) + " " + string(n.op) + " " + tree(n.y) + ")"
	case *postfixNode:
		return "(" + tree(n.x) + string(n.op) + ")"
	case *callNode:
		args := make([]string, len(n.args))
		for i, a := range n.args {
			args[i] = tree(a)
		}
		return n.fn + "(" + strings.Join(args, ", ") + ")"
	}
	return "?"
}

func TestParsePrecedence(t *testing.T) {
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
		e, err := Parse(tc.in, DefaultOptions())
		if err != nil {
			t.Errorf("%q: %v", tc.in, err)
			continue
		}
		if got := tree(e.root); got != tc.tree {
			t.Errorf("%q: tree %s, want %s", tc.in, got, tc.tree)
		}
		if got := e.String(); got != tc.canon {
			t.Errorf("%q: String() = %q, want %q", tc.in, got, tc.canon)
		}
		// The canonical form must parse to the same tree.
		again, err := Parse(e.String(), DefaultOptions())
		if err != nil {
			t.Errorf("%q: canonical %q does not parse: %v", tc.in, e.String(), err)
			continue
		}
		if tree(again.root) != tree(e.root) {
			t.Errorf("%q: canonical %q parses to %s", tc.in, e.String(), tree(again.root))
		}
	}
}

func TestParseSpans(t *testing.T) {
	e, err := Parse(" 12 + sin( 3 ) ", DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	b, ok := e.root.(*binaryNode)
	if !ok {
		t.Fatalf("root is %T", e.root)
	}
	for _, tc := range []struct {
		name     string
		sp, want span
	}{
		{"whole", b.sp, span{1, 14}},
		{"left", b.x.nodeSpan(), span{1, 3}},
		{"call", b.y.nodeSpan(), span{6, 14}},
	} {
		if tc.sp != tc.want {
			t.Errorf("%s span %v, want %v", tc.name, tc.sp, tc.want)
		}
	}
}

func TestParseLimits(t *testing.T) {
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
				t.Errorf("%q: %v", tc.in, err)
			}
			continue
		}
		var e *Error
		if !errors.As(err, &e) || e.Kind != KindLimit {
			t.Errorf("%q: got %v, want a limit error", tc.in, err)
			continue
		}
		if tc.len != 0 && (e.Pos != tc.pos || e.Len != tc.len) {
			t.Errorf("%q: error at %d+%d, want %d+%d", tc.in, e.Pos, e.Len, tc.pos, tc.len)
		}
	}

	opts.MaxLength = 100
	if _, err := Parse("abs(abs(abs(1)))", opts); !errors.Is(err, KindLimit) {
		t.Errorf("nested calls: got %v, want a limit error", err)
	}

	// The default depth stops deep nesting long before the stack matters.
	deep := strings.Repeat("(", 5000) + "1" + strings.Repeat(")", 5000)
	opts = DefaultOptions()
	opts.MaxLength = len(deep)
	if _, err := Parse(deep, opts); !errors.Is(err, KindLimit) {
		t.Errorf("deep nesting: got %v, want a limit error", err)
	}
}
