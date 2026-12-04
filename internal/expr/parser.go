package expr

import (
	"strings"

	"github.com/cockroachdb/apd/v3"
)

// Expr is a parsed expression, immutable and safe for concurrent use.
type Expr struct {
	root node
}

// String returns the canonical text, which parses back to the same result.
func (e *Expr) String() string {
	var b strings.Builder
	format(&b, e.root)
	return b.String()
}

// Parse checks input against the grammar and resolves every name.
func Parse(input string, opts Options) (*Expr, error) {
	if err := opts.Validate(); err != nil {
		return nil, err
	}
	if len(input) > opts.MaxLength {
		return nil, newError(KindLimit, span{opts.MaxLength, len(input)},
			"input is longer than %d bytes", opts.MaxLength)
	}
	p := &parser{lex: lexer{src: input}, maxDepth: opts.MaxDepth}
	if err := p.advance(); err != nil {
		return nil, err
	}
	if p.tok.kind == tokEOF {
		return nil, newError(KindSyntax, p.tok.span, "empty expression")
	}
	root, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	switch p.tok.kind {
	case tokEOF:
		return &Expr{root: root}, nil
	case ')':
		return nil, newError(KindSyntax, p.tok.span, "unmatched ')'")
	}
	return nil, p.unexpected()
}

// parser is recursive descent with one token of lookahead; each parse
// method is one rule of the grammar in doc.go.
type parser struct {
	lex      lexer
	tok      token // not yet consumed
	prevEnd  int   // end of the last consumed token
	depth    int
	maxDepth int
}

func (p *parser) advance() error {
	p.prevEnd = p.tok.span.end
	t, err := p.lex.next()
	p.tok = t
	return err
}

// spanFrom returns the span from start to the end of the last consumed token.
func (p *parser) spanFrom(start int) span { return span{start, p.prevEnd} }

func (p *parser) parseExpr() (node, error) {
	start := p.tok.span.pos
	x, err := p.parseTerm()
	for err == nil && (p.tok.kind == '+' || p.tok.kind == '-') {
		x, err = p.parseBinary(start, x, p.parseTerm)
	}
	return x, err
}

func (p *parser) parseTerm() (node, error) {
	start := p.tok.span.pos
	x, err := p.parseUnary()
	for err == nil && (p.tok.kind == '*' || p.tok.kind == '/') {
		x, err = p.parseBinary(start, x, p.parseUnary)
	}
	return x, err
}

// parseBinary consumes the operator and the right operand and joins them to x.
func (p *parser) parseBinary(start int, x node, operand func() (node, error)) (node, error) {
	op := p.tok.kind
	if err := p.advance(); err != nil {
		return nil, err
	}
	y, err := operand()
	if err != nil {
		return nil, err
	}
	return &binaryNode{op: op, x: x, y: y, sp: p.spanFrom(start)}, nil
}

// parseUnary enforces the depth limit, since every nesting passes through it.
func (p *parser) parseUnary() (node, error) {
	p.depth++
	defer func() { p.depth-- }()
	if p.depth > p.maxDepth {
		return nil, newError(KindLimit, p.tok.span, "expression is nested deeper than %d levels", p.maxDepth)
	}
	if p.tok.kind != '+' && p.tok.kind != '-' {
		return p.parsePower()
	}
	op := p.tok
	if err := p.advance(); err != nil {
		return nil, err
	}
	x, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	return &unaryNode{op: op.kind, x: x, sp: p.spanFrom(op.span.pos)}, nil
}

// parsePower takes a unary on the right, so ^ is right-associative and
// 2^-1 parses, and a postfix on the left, so -2^2 is -(2^2).
func (p *parser) parsePower() (node, error) {
	start := p.tok.span.pos
	base, err := p.parsePostfix()
	if err != nil || p.tok.kind != '^' {
		return base, err
	}
	return p.parseBinary(start, base, p.parseUnary)
}

func (p *parser) parsePostfix() (node, error) {
	start := p.tok.span.pos
	x, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	var op byte
	for p.tok.kind == '!' || p.tok.kind == '%' {
		op = p.tok.kind
		if err := p.advance(); err != nil {
			return nil, err
		}
		x = &postfixNode{op: op, x: x, sp: p.spanFrom(start)}
	}
	switch p.tok.kind {
	case tokNumber, tokIdent, '(':
		if op == '%' {
			// "7 % 2" reads as modulo to many users.
			return nil, newError(KindSyntax, p.tok.span,
				"'%%' is a postfix percent (50%% is 0.5) and there is no modulo; insert '*' before %s to multiply", p.tok.describe())
		}
		return nil, newError(KindSyntax, p.tok.span,
			"implicit multiplication is not supported; insert '*' before %s", p.tok.describe())
	}
	return x, nil
}

func (p *parser) parsePrimary() (node, error) {
	t := p.tok
	switch t.kind {
	case tokNumber:
		d, _, err := apd.NewFromString(t.text)
		if err != nil {
			// The lexer only produces valid numbers, so the exponent is too large.
			return nil, newError(KindOverflow, t.span, "number is out of range")
		}
		return &numberNode{value: d, sp: t.span}, p.advance()
	case tokIdent:
		if err := p.advance(); err != nil {
			return nil, err
		}
		if p.tok.kind == '(' {
			return p.parseCall(t)
		}
		name := strings.ToLower(t.text)
		if _, ok := constants[name]; ok {
			return &constNode{name: name, sp: t.span}, nil
		}
		if fn, ok := lookupFunction(name); ok {
			return nil, newError(KindSyntax, t.span, "%s is a function; call it as %s(x)", fn, fn)
		}
		return nil, newError(KindUnknownName, t.span, "unknown name %s", quote(t.text))
	case '(':
		if err := p.advance(); err != nil {
			return nil, err
		}
		x, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		return x, p.expectClose(t)
	}
	return nil, p.unexpected()
}

// parseCall parses the arguments after name; the current token is '('.
func (p *parser) parseCall(name token) (node, error) {
	fn, ok := lookupFunction(name.text)
	if !ok {
		if _, ok := constants[strings.ToLower(name.text)]; ok {
			return nil, newError(KindSyntax, name.span, "%s is a constant, not a function", strings.ToLower(name.text))
		}
		return nil, newError(KindUnknownName, name.span, "unknown function %s", quote(name.text))
	}
	open := p.tok
	if err := p.advance(); err != nil {
		return nil, err
	}
	var args []node
	// After a comma, ')' is left for parseExpr to reject.
	for p.tok.kind != ')' || len(args) > 0 {
		a, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		args = append(args, a)
		if p.tok.kind != ',' {
			break
		}
		if err := p.advance(); err != nil {
			return nil, err
		}
	}
	if err := p.expectClose(open); err != nil {
		return nil, err
	}
	sp := p.spanFrom(name.span.pos)
	if want := functions[fn]; len(args) != want {
		noun := "arguments"
		if want == 1 {
			noun = "argument"
		}
		return nil, newError(KindArgCount, sp, "%s takes %d %s, got %d", fn, want, noun, len(args))
	}
	return &callNode{fn: fn, args: args, sp: sp}, nil
}

// expectClose consumes the ')' that matches open.
func (p *parser) expectClose(open token) error {
	switch p.tok.kind {
	case ')':
		return p.advance()
	case tokEOF:
		return newError(KindSyntax, open.span, "missing ')' for this '('")
	}
	return p.unexpected()
}

func (p *parser) unexpected() error {
	if p.tok.kind == tokEOF {
		return newError(KindSyntax, p.tok.span, "unexpected end of input")
	}
	return newError(KindSyntax, p.tok.span, "unexpected %s", p.tok.describe())
}
