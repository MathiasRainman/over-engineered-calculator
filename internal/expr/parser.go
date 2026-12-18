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
func (expr *Expr) String() string {
	var out strings.Builder
	format(&out, expr.root)
	return out.String()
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
	par := &parser{lex: lexer{src: input}, maxDepth: opts.MaxDepth}
	if err := par.advance(); err != nil {
		return nil, err
	}
	if par.tok.kind == tokEOF {
		return nil, newError(KindSyntax, par.tok.span, "empty expression")
	}
	root, err := par.parseExpr()
	if err != nil {
		return nil, err
	}
	switch par.tok.kind {
	case tokEOF:
		return &Expr{root: root}, nil
	case ')':
		return nil, newError(KindSyntax, par.tok.span, "unmatched ')'")
	}
	return nil, par.unexpected()
}

// parser is recursive descent with one token of lookahead; each parse
// method is one rule of the grammar in doc.go.
type parser struct {
	lex      lexer
	tok      token // not yet consumed
	prevEnd  int   // end of the last consumed token
	depth    int   // nesting of the rule being parsed
	deepest  int   // deepest nesting inside the implied product being parsed
	maxDepth int
}

func (par *parser) advance() error {
	par.prevEnd = par.tok.span.end
	tok, err := par.lex.next()
	par.tok = tok
	return err
}

// spanFrom returns the span from start to the end of the last consumed token.
func (par *parser) spanFrom(start int) span { return span{start, par.prevEnd} }

func (par *parser) parseExpr() (node, error) {
	start := par.tok.span.pos
	left, err := par.parseTerm()
	for err == nil && (par.tok.kind == '+' || par.tok.kind == '-') {
		left, err = par.parseBinary(start, left, par.parseTerm)
	}
	return left, err
}

func (par *parser) parseTerm() (node, error) {
	start := par.tok.span.pos
	left, err := par.parseUnary()
	for err == nil && (par.tok.kind == '*' || par.tok.kind == '/') {
		left, err = par.parseBinary(start, left, par.parseUnary)
	}
	return left, err
}

// parseBinary consumes the operator and the right operand and joins them to left.
func (par *parser) parseBinary(start int, left node, operand func() (node, error)) (node, error) {
	op := par.tok.kind
	if err := par.advance(); err != nil {
		return nil, err
	}
	right, err := operand()
	if err != nil {
		return nil, err
	}
	return &binaryNode{op: op, left: left, right: right, sp: par.spanFrom(start)}, nil
}

func (par *parser) parseUnary() (node, error) { return par.parseSigned(par.parseImplied) }

// parseExponent takes no implied product: 2^3pi is (2^3)*pi.
func (par *parser) parseExponent() (node, error) { return par.parseSigned(par.parsePower) }

// parseSigned parses the signs before operand. It enforces the depth limit,
// since every nesting passes through it.
func (par *parser) parseSigned(operand func() (node, error)) (node, error) {
	par.depth++
	defer func() { par.depth-- }()
	if par.depth > par.maxDepth {
		return nil, par.tooDeep()
	}
	par.deepest = max(par.deepest, par.depth)
	if par.tok.kind != '+' && par.tok.kind != '-' {
		return operand()
	}
	op := par.tok
	if err := par.advance(); err != nil {
		return nil, err
	}
	left, err := par.parseSigned(operand)
	if err != nil {
		return nil, err
	}
	return &unaryNode{op: op.kind, operand: left, sp: par.spanFrom(op.span.pos)}, nil
}

// parseImplied parses a power and the factors written straight after it with
// no operator, which multiply left to right: 2pi(3) is (2*pi)*3. It sits
// below '*' and '/', so 1/2pi is 1/(2*pi); parsePostfix has already refused
// what may not follow an operand.
//
// The canonical form writes that as 1 / (2 * pi), so an implied product
// counts as the level of nesting those parentheses are, its first factor
// included. Without that the canonical form could be too deep to parse.
func (par *parser) parseImplied() (node, error) {
	start := par.tok.span.pos
	outer := par.deepest
	par.deepest = par.depth
	defer func() { par.deepest = max(par.deepest, outer) }()
	left, err := par.parsePower()
	if err != nil || !par.atFactor() {
		return left, err
	}
	par.deepest++
	par.depth++
	defer func() { par.depth-- }()
	if par.deepest > par.maxDepth {
		return nil, par.tooDeep()
	}
	for err == nil && par.atFactor() {
		var right node
		if right, err = par.parsePower(); err == nil {
			left = &binaryNode{op: '*', left: left, right: right, sp: par.spanFrom(start)}
		}
	}
	return left, err
}

// atFactor reports whether the current token starts an implied factor.
func (par *parser) atFactor() bool { return par.tok.kind == tokIdent || par.tok.kind == '(' }

func (par *parser) tooDeep() error {
	return newError(KindLimit, par.tok.span, "expression is nested deeper than %d levels", par.maxDepth)
}

// parsePower takes a signed power on the right, so ^ is right-associative
// and 2^-1 parses, and a postfix on the left, so -2^2 is -(2^2).
func (par *parser) parsePower() (node, error) {
	start := par.tok.span.pos
	base, err := par.parsePostfix()
	if err != nil || par.tok.kind != '^' {
		return base, err
	}
	return par.parseBinary(start, base, par.parseExponent)
}

func (par *parser) parsePostfix() (node, error) {
	start := par.tok.span.pos
	left, err := par.parsePrimary()
	if err != nil {
		return nil, err
	}
	var op byte
	for par.tok.kind == '!' || par.tok.kind == '%' {
		op = par.tok.kind
		if err := par.advance(); err != nil {
			return nil, err
		}
		left = &postfixNode{op: op, operand: left, sp: par.spanFrom(start)}
	}
	switch par.tok.kind {
	case tokNumber, tokIdent, '(':
		if op == '%' {
			// "7 % 2" reads as modulo to many users.
			return nil, newError(KindSyntax, par.tok.span,
				"'%%' is a postfix percent (50%% is 0.5) and there is no modulo; insert '*' before %s to multiply", par.tok.describe())
		}
		if par.tok.kind == tokNumber {
			// "2 3" is as likely a mistyped 23 as a product.
			return nil, newError(KindSyntax, par.tok.span, "missing operator before number; insert '*' to multiply")
		}
	}
	return left, nil
}

func (par *parser) parsePrimary() (node, error) {
	tok := par.tok
	switch tok.kind {
	case tokNumber:
		dec, _, err := apd.NewFromString(tok.text)
		if err != nil {
			// The lexer only produces valid numbers, so the exponent is too large.
			return nil, newError(KindOverflow, tok.span, "number is out of range")
		}
		return &numberNode{value: dec, sp: tok.span}, par.advance()
	case tokIdent:
		if err := par.advance(); err != nil {
			return nil, err
		}
		name := strings.ToLower(tok.text)
		if _, ok := constants[name]; ok {
			// Before '(' too: pi(2) is pi*2.
			return &constNode{name: name, sp: tok.span}, nil
		}
		if par.tok.kind == '(' {
			return par.parseCall(tok)
		}
		if fn, ok := lookupFunction(name); ok {
			return nil, newError(KindSyntax, tok.span, "%s is a function; call it as %s(x)", fn, fn)
		}
		return nil, newError(KindUnknownName, tok.span, "unknown name %s", quote(tok.text))
	case '(':
		if err := par.advance(); err != nil {
			return nil, err
		}
		left, err := par.parseExpr()
		if err != nil {
			return nil, err
		}
		return left, par.expectClose(tok)
	}
	return nil, par.unexpected()
}

// parseCall parses the arguments after name; the current token is '('.
func (par *parser) parseCall(name token) (node, error) {
	fn, ok := lookupFunction(name.text)
	if !ok {
		return nil, newError(KindUnknownName, name.span, "unknown function %s", quote(name.text))
	}
	open := par.tok
	if err := par.advance(); err != nil {
		return nil, err
	}
	var args []node
	// After a comma, ')' is left for parseExpr to reject.
	for par.tok.kind != ')' || len(args) > 0 {
		arg, err := par.parseExpr()
		if err != nil {
			return nil, err
		}
		args = append(args, arg)
		if par.tok.kind != ',' {
			break
		}
		if err := par.advance(); err != nil {
			return nil, err
		}
	}
	if err := par.expectClose(open); err != nil {
		return nil, err
	}
	sp := par.spanFrom(name.span.pos)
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
func (par *parser) expectClose(open token) error {
	switch par.tok.kind {
	case ')':
		return par.advance()
	case tokEOF:
		return newError(KindSyntax, open.span, "missing ')' for this '('")
	}
	return par.unexpected()
}

func (par *parser) unexpected() error {
	if par.tok.kind == tokEOF {
		return newError(KindSyntax, par.tok.span, "unexpected end of input")
	}
	return newError(KindSyntax, par.tok.span, "unexpected %s", par.tok.describe())
}
