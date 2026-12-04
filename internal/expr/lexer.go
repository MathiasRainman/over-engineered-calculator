package expr

import (
	"strings"
	"unicode/utf8"
)

// Token kinds; every other kind is the punctuation byte itself, such as '+'.
const (
	tokEOF    = 0
	tokNumber = 'n'
	tokIdent  = 'a'
)

// span is the half-open byte range [pos, end) of the input.
type span struct {
	pos, end int
}

type token struct {
	kind byte
	text string
	span span
}

// describe names a token for an error message without echoing long input.
func (tok token) describe() string {
	switch tok.kind {
	case tokEOF:
		return "end of input"
	case tokNumber:
		return "number"
	case tokIdent:
		return "name " + quote(tok.text)
	}
	return quote(tok.text)
}

// quote shortens str so that error messages stay small whatever the input.
func quote(str string) string {
	if len(str) > 20 {
		str = str[:20] + "..."
	}
	return "'" + str + "'"
}

// lexer works on bytes: every valid token is ASCII.
type lexer struct {
	src string
	pos int
}

func (lex *lexer) next() (token, error) {
	for lex.pos < len(lex.src) && strings.IndexByte(" \t\n\r", lex.src[lex.pos]) >= 0 {
		lex.pos++
	}
	start := lex.pos
	if start == len(lex.src) {
		return token{kind: tokEOF, span: span{start, start}}, nil
	}

	char := lex.src[start]
	switch {
	case isDigit(char) || char == '.':
		return lex.number()
	case isLetter(char):
		for lex.pos < len(lex.src) && (isLetter(lex.src[lex.pos]) || isDigit(lex.src[lex.pos]) || lex.src[lex.pos] == '_') {
			lex.pos++
		}
		return lex.emit(tokIdent, start), nil
	case strings.IndexByte("+-*/^!%(),", char) >= 0:
		lex.pos++
		return lex.emit(char, start), nil
	}
	point, size := utf8.DecodeRuneInString(lex.src[start:])
	sp := span{start, start + size}
	if point == utf8.RuneError {
		return token{}, newError(KindSyntax, sp, "invalid character")
	}
	return token{}, newError(KindSyntax, sp, "unexpected character %q", point)
}

func (lex *lexer) number() (token, error) {
	start := lex.pos
	lex.digits()
	if lex.peek(0) == '.' {
		lex.pos++
		if lex.digits() == 0 {
			return token{}, newError(KindSyntax, span{start, lex.pos}, "a decimal point must be followed by a digit")
		}
	}
	// The exponent marker needs a digit after it, so "2e" is 2 followed by the name e.
	if char := lex.peek(0); char == 'e' || char == 'E' {
		skip := 1
		if sign := lex.peek(1); sign == '+' || sign == '-' {
			skip = 2
		}
		if isDigit(lex.peek(skip)) {
			lex.pos += skip
			lex.digits()
		}
	}
	if lex.peek(0) == '.' {
		return token{}, newError(KindSyntax, span{start, lex.pos + 1}, "malformed number")
	}
	return lex.emit(tokNumber, start), nil
}

func (lex *lexer) digits() int {
	start := lex.pos
	for lex.pos < len(lex.src) && isDigit(lex.src[lex.pos]) {
		lex.pos++
	}
	return lex.pos - start
}

// peek returns the byte ahead of the current position, or 0 past the end.
func (lex *lexer) peek(ahead int) byte {
	if idx := lex.pos + ahead; idx < len(lex.src) {
		return lex.src[idx]
	}
	return 0
}

func (lex *lexer) emit(kind byte, start int) token {
	return token{kind: kind, text: lex.src[start:lex.pos], span: span{start, lex.pos}}
}

func isDigit(char byte) bool  { return '0' <= char && char <= '9' }
func isLetter(char byte) bool { return 'a' <= char && char <= 'z' || 'A' <= char && char <= 'Z' }
