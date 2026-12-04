// Package expr parses and evaluates calculator expressions in decimal
// arithmetic, rounded half to even to Options.Precision digits.
//
// The grammar, in EBNF; whitespace is ignored and names are case-insensitive:
//
//	expr    = term { ("+" | "-") term } .
//	term    = unary { ("*" | "/") unary } .
//	unary   = ("+" | "-") unary | power .
//	power   = postfix [ "^" unary ] .
//	postfix = primary { "!" | "%" } .
//	primary = number | name | name "(" [ expr { "," expr } ] ")" | "(" expr ")" .
//	number  = ( digits [ "." digits ] | "." digits ) [ ("e" | "E") [ "+" | "-" ] digits ] .
//	digits  = digit { digit } .
//	name    = letter { letter | digit | "_" } .
//
// So -2^2 is -4, 2^3^2 is 2^9, 50% is 0.5, and 2pi is an error.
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
