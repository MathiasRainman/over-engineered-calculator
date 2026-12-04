package expr

import "fmt"

// Kind classifies an Error; it is itself an error, for errors.Is.
type Kind uint8

// The kinds of error the package reports.
const (
	KindSyntax         Kind = iota + 1 // not a well-formed expression
	KindUnknownName                    // neither a known function nor a constant
	KindArgCount                       // wrong number of arguments
	KindDivisionByZero                 // division by zero or a negative power of zero
	KindDomain                         // argument outside the function's domain
	KindLimit                          // input or value exceeds a configured limit
	KindOverflow                       // exponent outside the allowed range
	KindInvalidOptions                 // the Options are not valid
)

// String returns a short lowercase name for the kind.
func (k Kind) String() string {
	switch k {
	case KindSyntax:
		return "syntax error"
	case KindUnknownName:
		return "unknown name"
	case KindArgCount:
		return "wrong argument count"
	case KindDivisionByZero:
		return "division by zero"
	case KindDomain:
		return "domain error"
	case KindLimit:
		return "limit exceeded"
	case KindOverflow:
		return "overflow"
	case KindInvalidOptions:
		return "invalid options"
	}
	return fmt.Sprintf("Kind(%d)", uint8(k))
}

// Error returns the kind's name.
func (k Kind) Error() string { return k.String() }

// Error is the package's only error type, apart from the context's error.
// Pos and Len are the input's byte range (Len 0 for the whole input); Msg is
// meant for end users and echoes at most a name or a character.
type Error struct {
	Kind Kind
	Pos  int
	Len  int
	Msg  string
}

// Error returns Msg and its position.
func (e *Error) Error() string {
	return fmt.Sprintf("%s at position %d", e.Msg, e.Pos)
}

// Is reports whether target is this error's Kind.
func (e *Error) Is(target error) bool {
	k, ok := target.(Kind)
	return ok && k == e.Kind
}

func newError(kind Kind, sp span, format string, args ...any) *Error {
	return &Error{Kind: kind, Pos: sp.pos, Len: sp.end - sp.pos, Msg: fmt.Sprintf(format, args...)}
}
