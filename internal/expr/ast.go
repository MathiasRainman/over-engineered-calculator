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
	op      byte
	operand node
	sp      span
}

// binaryNode is '+', '-', '*', '/' or '^'.
type binaryNode struct {
	op          byte
	left, right node
	sp          span
}

// postfixNode is '!' or '%'.
type postfixNode struct {
	op      byte
	operand node
	sp      span
}

// callNode is a call of fn, a key of functions.
type callNode struct {
	fn   string
	args []node
	sp   span
}

func (lit *numberNode) nodeSpan() span      { return lit.sp }
func (constant *constNode) nodeSpan() span  { return constant.sp }
func (unary *unaryNode) nodeSpan() span     { return unary.sp }
func (binary *binaryNode) nodeSpan() span   { return binary.sp }
func (postfix *postfixNode) nodeSpan() span { return postfix.sp }
func (call *callNode) nodeSpan() span       { return call.sp }

// Binding strength when printed, loosest first, as in the grammar.
const (
	precAdd = iota + 1
	precMul
	precUnary
	precPow
	precPostfix
	precAtom
)

func precedence(subtree node) int {
	switch n := subtree.(type) {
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

// format writes the canonical text of subtree. It keeps parentheses that regroup
// equal-precedence operators, because rounding makes (a+b)+c and a+(b+c) differ.
func format(out *strings.Builder, subtree node) {
	switch n := subtree.(type) {
	case *numberNode:
		out.WriteString(formatDecimal(n.value))
	case *constNode:
		out.WriteString(n.name)
	case *unaryNode:
		// Signs nest without parentheses ("--5"), so the canonical form is
		// never nested deeper than the input and always fits MaxDepth.
		out.WriteByte(n.op)
		formatOperand(out, n.operand, precUnary)
	case *binaryNode:
		if n.op == '^' {
			formatOperand(out, n.left, precPostfix)
			out.WriteByte('^')
			formatOperand(out, n.right, precUnary)
			return
		}
		prec := precedence(n)
		formatOperand(out, n.left, prec)
		out.WriteString(" " + string(n.op) + " ")
		formatOperand(out, n.right, prec+1)
	case *postfixNode:
		formatOperand(out, n.operand, precPostfix)
		out.WriteByte(n.op)
	case *callNode:
		out.WriteString(n.fn + "(")
		for idx, arg := range n.args {
			if idx > 0 {
				out.WriteString(", ")
			}
			format(out, arg)
		}
		out.WriteByte(')')
	}
}

// formatOperand writes subtree, in parentheses when it binds looser than minPrec.
func formatOperand(out *strings.Builder, subtree node, minPrec int) {
	if precedence(subtree) >= minPrec {
		format(out, subtree)
		return
	}
	out.WriteByte('(')
	format(out, subtree)
	out.WriteByte(')')
}
