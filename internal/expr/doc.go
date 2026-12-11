// Package expr parses and evaluates calculator expressions in decimal
// arithmetic, rounded half to even to Options.Precision digits.
//
// The grammar, in EBNF; whitespace is ignored and names are case-insensitive:
//
//	expr    = term { ("+" | "-") term } .
//	term    = unary { ("*" | "/") unary | implied } .
//	implied = atom { "!" | "%" } [ "^" unary ] .
//	unary   = ("+" | "-") unary | power .
//	power   = postfix [ "^" unary ] .
//	postfix = primary { "!" | "%" } .
//	primary = number | atom .
//	atom    = name | name "(" [ expr { "," expr } ] ")" | "(" expr ")" .
//	number  = ( digits [ "." digits ] | "." digits ) [ ("e" | "E") [ "+" | "-" ] digits ] .
//	digits  = digit { digit } .
//	name    = letter { letter | digit | "_" } .
//
// So -2^2 is -4, 2^3^2 is 2^9 and 50% is 0.5. An implied factor multiplies
// as '*' does: 2pi is 2*pi, 1/2pi is (1/2)*pi, 2pi^2 is 2*(pi^2). It never
// starts with a number or a sign and never follows '%'. A function name
// before '(' is a call, a constant multiplies: pi(2) is pi*2. The canonical
// form prints the '*'. See ADR 0001.
//
// A Result lists its steps: every operation, function call, constant and
// sign on anything but a number literal, with its value at the result's
// precision and whether that value is exact.
// Constants: pi, e. Functions: sqrt, exp, ln, log10 (alias log), abs, sin,
// cos, tan, asin, acos, atan, pow(x, y), root(x, n).
//
// Evaluation time grows linearly with input length: with DefaultOptions the
// slowest 1 KiB inputs take about 0.3 s on one x86-64 core, and at the hard
// caps one operation takes at most about 8 ms (see BenchmarkWorstCase).
package expr
