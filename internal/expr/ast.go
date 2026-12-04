package expr

import (
	"strings"

	"github.com/cockroachdb/apd/v3"
)

type node interface {
	nodeSpan() span
}

// numberNode keeps every digit as written; evaluation rounds it.
type numberNode struct {
	value *apd.Decimal
	sp    span
}

// constNode is a constant by its lowercase name, a key of constants.
type constNode struct {
	name string
	sp   span
}

// unaryNode is a prefix '+' or '-'.
type unaryNode struct {
	op byte
	x  node
	sp span
}

// binaryNode is '+', '-', '*', '/' or '^'.
type binaryNode struct {
	op   byte
	x, y node
	sp   span
}

// postfixNode is '!' or '%'.
type postfixNode struct {
	op byte
	x  node
	sp span
}

// callNode is a call of fn, a key of functions.
type callNode struct {
	fn   string
	args []node
	sp   span
}

func (n *numberNode) nodeSpan() span  { return n.sp }
func (n *constNode) nodeSpan() span   { return n.sp }
func (n *unaryNode) nodeSpan() span   { return n.sp }
func (n *binaryNode) nodeSpan() span  { return n.sp }
func (n *postfixNode) nodeSpan() span { return n.sp }
func (n *callNode) nodeSpan() span    { return n.sp }

// Binding strength when printed, loosest first, as in the grammar.
const (
	precAdd = iota + 1
	precMul
	precUnary
	precPow
	precPostfix
	precAtom
)

func precedence(n node) int {
	switch n := n.(type) {
	case *binaryNode:
		switch n.op {
		case '+', '-':
			return precAdd
		case '*', '/':
			return precMul
		}
		return precPow
	case *unaryNode:
		return precUnary
	case *postfixNode:
		return precPostfix
	}
	return precAtom
}

// format writes the canonical text of n. It keeps parentheses that regroup
// equal-precedence operators, because rounding makes (a+b)+c and a+(b+c) differ.
func format(b *strings.Builder, n node) {
	switch n := n.(type) {
	case *numberNode:
		b.WriteString(formatDecimal(n.value))
	case *constNode:
		b.WriteString(n.name)
	case *unaryNode:
		// Signs nest without parentheses ("--5"), so the canonical form is
		// never nested deeper than the input and always fits MaxDepth.
		b.WriteByte(n.op)
		formatOperand(b, n.x, precUnary)
	case *binaryNode:
		if n.op == '^' {
			formatOperand(b, n.x, precPostfix)
			b.WriteByte('^')
			formatOperand(b, n.y, precUnary)
			return
		}
		p := precedence(n)
		formatOperand(b, n.x, p)
		b.WriteString(" " + string(n.op) + " ")
		formatOperand(b, n.y, p+1)
	case *postfixNode:
		formatOperand(b, n.x, precPostfix)
		b.WriteByte(n.op)
	case *callNode:
		b.WriteString(n.fn + "(")
		for i, a := range n.args {
			if i > 0 {
				b.WriteString(", ")
			}
			format(b, a)
		}
		b.WriteByte(')')
	}
}

// formatOperand writes n, in parentheses when it binds looser than minPrec.
func formatOperand(b *strings.Builder, n node, minPrec int) {
	if precedence(n) >= minPrec {
		format(b, n)
		return
	}
	b.WriteByte('(')
	format(b, n)
	b.WriteByte(')')
}
