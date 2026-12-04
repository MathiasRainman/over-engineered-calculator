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
