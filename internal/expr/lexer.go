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
func (t token) describe() string {
	switch t.kind {
	case tokEOF:
		return "end of input"
	case tokNumber:
		return "number"
	case tokIdent:
		return "name " + quote(t.text)
	}
	return quote(t.text)
}

// quote shortens s so that error messages stay small whatever the input.
func quote(s string) string {
	if len(s) > 20 {
		s = s[:20] + "..."
	}
	return "'" + s + "'"
}

// lexer works on bytes: every valid token is ASCII.
type lexer struct {
	src string
	pos int
}

func (l *lexer) next() (token, error) {
	for l.pos < len(l.src) && strings.IndexByte(" \t\n\r", l.src[l.pos]) >= 0 {
		l.pos++
	}
	start := l.pos
	if start == len(l.src) {
		return token{kind: tokEOF, span: span{start, start}}, nil
	}

	c := l.src[start]
	switch {
	case isDigit(c) || c == '.':
		return l.number()
	case isLetter(c):
		for l.pos < len(l.src) && (isLetter(l.src[l.pos]) || isDigit(l.src[l.pos]) || l.src[l.pos] == '_') {
			l.pos++
		}
		return l.emit(tokIdent, start), nil
	case strings.IndexByte("+-*/^!%(),", c) >= 0:
		l.pos++
		return l.emit(c, start), nil
	}
	r, size := utf8.DecodeRuneInString(l.src[start:])
	sp := span{start, start + size}
	if r == utf8.RuneError {
		return token{}, newError(KindSyntax, sp, "invalid character")
	}
	return token{}, newError(KindSyntax, sp, "unexpected character %q", r)
}

func (l *lexer) number() (token, error) {
	start := l.pos
	l.digits()
	if l.peek(0) == '.' {
		l.pos++
		if l.digits() == 0 {
			return token{}, newError(KindSyntax, span{start, l.pos}, "a decimal point must be followed by a digit")
		}
	}
	// The exponent marker needs a digit after it, so "2e" is 2 followed by the name e.
	if c := l.peek(0); c == 'e' || c == 'E' {
		skip := 1
		if s := l.peek(1); s == '+' || s == '-' {
			skip = 2
		}
		if isDigit(l.peek(skip)) {
			l.pos += skip
			l.digits()
		}
	}
	if l.peek(0) == '.' {
		return token{}, newError(KindSyntax, span{start, l.pos + 1}, "malformed number")
	}
	return l.emit(tokNumber, start), nil
}

func (l *lexer) digits() int {
	start := l.pos
	for l.pos < len(l.src) && isDigit(l.src[l.pos]) {
		l.pos++
	}
	return l.pos - start
}

// peek returns the byte ahead of the current position, or 0 past the end.
func (l *lexer) peek(ahead int) byte {
	if i := l.pos + ahead; i < len(l.src) {
		return l.src[i]
	}
	return 0
}

func (l *lexer) emit(kind byte, start int) token {
	return token{kind: kind, text: l.src[start:l.pos], span: span{start, l.pos}}
}

func isDigit(c byte) bool  { return '0' <= c && c <= '9' }
func isLetter(c byte) bool { return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' }
