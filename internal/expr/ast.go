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
	switch typed := subtree.(type) {
	case *binaryNode:
		switch typed.op {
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
	switch typed := subtree.(type) {
	case *numberNode:
		out.WriteString(formatDecimal(typed.value))
	case *constNode:
		out.WriteString(typed.name)
	case *unaryNode:
		// Signs nest without parentheses ("--5"), and the parser counts an
		// implied product as the parentheses it gets here, so the canonical
		// form always fits MaxDepth.
		out.WriteByte(typed.op)
		formatOperand(out, typed.operand, precUnary)
	case *binaryNode:
		if typed.op == '^' {
			formatOperand(out, typed.left, precPostfix)
			out.WriteByte('^')
			formatOperand(out, typed.right, precUnary)
			return
		}
		prec := precedence(typed)
		formatOperand(out, typed.left, prec)
		out.WriteString(" " + string(typed.op) + " ")
		formatOperand(out, typed.right, prec+1)
	case *postfixNode:
		formatOperand(out, typed.operand, precPostfix)
		out.WriteByte(typed.op)
	case *callNode:
		out.WriteString(typed.fn + "(")
		for idx, arg := range typed.args {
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
