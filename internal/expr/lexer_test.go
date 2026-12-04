package expr

import (
	"errors"
	"strings"
	"testing"
)

// lexAll returns the input split into tokens, each written as its text, or
// "EOF". It stops at the first error.
func lexAll(input string) ([]string, error) {
	lex := lexer{src: input}
	var out []string
	for {
		tok, err := lex.next()
		if err != nil {
			return out, err
		}
		if tok.kind == tokEOF {
			return append(out, "EOF"), nil
		}
		if input[tok.span.pos:tok.span.end] != tok.text {
			return out, errors.New("span does not match text")
		}
		out = append(out, tok.text)
	}
}

func TestLexer(test *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"", "EOF"},
		{" \t\r\n", "EOF"},
		{"12", "12 EOF"},
		{"0.5 .5 1.5e10 2E-3 7e+2", "0.5 .5 1.5e10 2E-3 7e+2 EOF"},
		{"2e", "2 e EOF"},
		{"2e+", "2 e + EOF"},
		{"2ex", "2 ex EOF"},
		{"1e5e5", "1e5 e5 EOF"},
		{"+-*/^!%(),", "+ - * / ^ ! % ( ) , EOF"},
		{"sin(x)", "sin ( x ) EOF"},
		{"log10 LOG10 a_b", "log10 LOG10 a_b EOF"},
		{"2pi", "2 pi EOF"},
		{"3!!", "3 ! ! EOF"},
	} {
		got, err := lexAll(tc.in)
		if err != nil {
			test.Errorf("%q: %v", tc.in, err)
			continue
		}
		if str := strings.Join(got, " "); str != tc.want {
			test.Errorf("%q: got %q, want %q", tc.in, str, tc.want)
		}
	}
}
