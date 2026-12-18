# 0001. Exact decimals with a hand-written parser

Status: Accepted. Date: 2026-12-02.

## Context

Users expect `0.1 + 0.2` to be `0.3` and `sin(30°)` to be `0.5`. Input comes from
the network, so every input must end in a result or a positioned error, fast.

## Decision

- `internal/expr` computes with `apd` decimals: 34 significant digits by
  default, up to 100, half-even rounding. Trigonometry runs on decimals too,
  with an exact table for multiples of 30 and 45 degrees.
- Lexer and recursive-descent parser are hand-written; errors carry a range.
- Hard limits on input length, nesting, precision, exponent and factorial.

## Alternatives

- `float64`: `0.1 + 0.2` is not `0.3`; about 16 digits.
- `math/big.Float`: binary, so `0.1` is still inexact; no `exp` or `ln`.
- Other decimal libraries: precision counts digits after the point.
- A parser generator: a build step, and less control over error positions.

## Consequences

- Results are deterministic and carry an `exact` flag.
- We maintain the trigonometry; tests against GNU `bc`, property and fuzz tests guard it.
- Slower than `float64`; `internal/expr/doc.go` states the time bounds.

## Addition: calculation steps (2026-12-03)

Status: Accepted.

The steps of each calculation are stored, so a user can see where a result
became inexact.

- The evaluator records every operation, function call and constant as a
  step: its canonical text, its value rounded to the calculation's precision
  as the result is, and whether that shown value is exact. A sign is a step
  when it applies to anything but a number literal (`-sin(30) = -0.5`), so
  the last step is always the whole expression and matches the result; a
  number literal, signed or not, is not a step, and a bare `-5` has none. A
  repeated sub-expression is listed each time it is evaluated
  (`(1+2)*(1+2)` lists `1 + 2` twice).
- A step's exactness is judged on the value shown at the requested
  precision, not on the working value. A step that rounds is honest about its
  shown value, so a step can be rounded while the final result is exact
  (`1e40 + 1 - 1e40`), and a step can be rounded before the working value is
  inexact: at precision 3, `123456*1/3` shows `123456 * 1 = 123000`, rounded,
  although the product itself is exact and only the division loses
  exactness.
- At most 32 steps (`expr.MaxSteps`); a longer calculation carries none. This
  bounds what every response, event and history row carries, since a step's
  text can be as long as the input.
- `steps` is an optional member of `Calculation` in every contract, a field of
  `CalculationPerformed`, and a nullable `jsonb` column of `history.entries`.
  Absent or `NULL` means no steps: old events and old rows still work.
- The page marks the first inexact step of an inexact calculation. The mark
  means "the numbers shown are rounded from here", which by the rule above
  can come before the working value itself is inexact; the contract carries
  no mark of its own.

Rejected: recording intermediate values at the working precision (more digits
than asked for, and guard digits are an implementation detail); keeping the
first 32 steps of a long calculation (it drops the outer steps, which matter
most); a step table in `history` (the steps are only ever read with their
entry).

## Addition: implicit multiplication (2026-12-11)

Status: Proposed.

A name or an opening parenthesis written straight after a complete operand
multiplies: `2pi`, `2(3)`, `(1+2)(3+4)`, `2 sin(30)`, `3!pi`. In the grammar
of `internal/expr/doc.go`:

```ebnf
term     = unary { ("*" | "/") unary } .
unary    = ("+" | "-") unary | implied .
implied  = power { factor } .
factor   = atom { "!" | "%" } [ "^" exponent ] .
power    = postfix [ "^" exponent ] .
exponent = ("+" | "-") exponent | power .
```

- **Precedence.** An implied product binds tighter than `*`, `/` and a sign,
  and looser than `^` and the postfix operators, as it reads on paper:
  `1/2pi` is `1/(2*pi)`, `2pi/2pi` is `1`, `6/2(1+2)` is `1` and `-2pi` is
  `-(2*pi)`; `2pi^2` is `2*(pi^2)`, `2pi!` is `2*(pi!)` and `2(3)!` is `12`.
  Inside the product the factors multiply left to right: `2pi(3)` is
  `(2*pi)*3`.
- **An exponent takes no implied product.** `2^3pi` is `(2^3)*pi` and
  `2^-3pi` is `(2^-3)*pi`, as `3x^2y` reads in a line of text. A longer
  exponent needs parentheses: `2^(3pi)`.
- **A number never starts an implied factor.** `2 3`, `(1+2)3`, `pi 2` and
  `3!2` are errors, "missing operator before number", at the second number:
  `2 3` is as likely a mistyped `23` as a product, and `3!2` reads as
  nothing.
- **A sign never starts one.** `2 -3` is `-1`; `2(-3)` is `-6`.
- **Names.** A function name before `(` is a call (`sin(2)`); a constant
  before `(` multiplies (`pi(2)` is `2pi`). A name is read whole: `pie` is an
  unknown name, not `pi*e`, and `2e3` is the number 2000 while `2e`, `2e(3)`
  and `2e+x` multiply by `e`, as the lexer already decides.
- **Not after `%`.** `7%(2)` and `50%pi` stay errors with the modulo hint, as
  `7 % 2` does, since many read `%` there as modulo.
- **Output.** The canonical form and the steps print the `*`, and
  parentheses where the product binds tighter than `*` would: `2pi` is
  `2 * pi`, `1/2pi` is `1 / (2 * pi)`, `-2pi` is `-(2 * pi)`. So the steps
  show how the input was read, and the canonical form still parses back to
  the same tree.
- **Depth.** Because the canonical form may put an implied product in
  parentheses, the product counts as one level of nesting against
  `max_depth`. Otherwise an input within the limit could have a canonical
  form beyond it.

Rejected: implicit multiplication at the precedence of `*` (`1/2pi` as
`(1/2)*pi`), which makes `2pi` and `2*pi` the same everywhere but is not how
`1/2pi` reads; an exponent that takes an implied product (`2^3pi` as
`2^(3pi)`), which reads `3x^2y` wrongly; a canonical form that keeps the
implied product (`1 / 2 pi`), which repeats the ambiguity the steps are there
to remove; a number after a closing parenthesis or a postfix operator
(`(1+2)3`, `3!2`), for the reason above; splitting unknown names into
constants (`pie`), which guesses.
