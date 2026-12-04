# magnitude

`Magnitude` is a number type for amounts that grow far past what fits in an
`f64`, such as resources, costs and rates in an idle game. It prints them as
`1.500K`, `12.345M` or `3.20e45`.

In this repository it is for the idle game's amounts and for displaying very
large calculator results. The Go core computes every calculator result; this
crate never does.

It is an `f64` underneath, so it keeps about 15 significant digits. That is
enough for a counter on screen, but it is not exact decimal arithmetic. Do not
use it for money or anything else that must add up exactly.

The crate uses only the standard library and has no unsafe code.

## Representation

A value is `mantissa * 10^exponent`, with an `f64` mantissa and an `i32`
exponent. Every constructor and operation normalizes the result, so one of
these holds:

- the value is zero, stored as mantissa 0 and exponent 0;
- the mantissa is in `1.0..10.0` by absolute value;
- the mantissa is NaN or infinite. It is kept as given and the exponent is
  set to 0, so there is one infinity of each sign.

The range is therefore about `10^-2147483648` to `10^2147483647`, with the
precision of an `f64`. `mantissa()` and `exponent()` return the two parts.

## Overflow

A result whose exponent would leave the `i32` range saturates, as `f64`
does. Above the range it becomes infinity with the sign of the mantissa;
below it, it becomes positive zero. This holds for `new` and every operator,
and nothing panics or wraps in either the debug or the release build. `checked_add`,
`checked_sub`, `checked_mul` and `checked_div` return `None` where the
operator would saturate, and also when the result is infinite or NaN, so
`Some` always holds a finite value.

## Usage

```rust
use magnitude::{Magnitude, SuffixSet};

let gold = Magnitude::from_f64(1500.0);
let cost = Magnitude::new(2.5, 2); // 250
let left = gold - cost;

assert_eq!(left.to_string(), "1.250K");
assert!(left > cost);
assert!(cost - gold < Magnitude::ZERO);

let parsed: Magnitude = "1.25K".parse().unwrap();
assert_eq!(parsed, left);

assert_eq!(Magnitude::new(5.0, -3).to_suffix(3, SuffixSet::Standard), "0.005");
assert_eq!(Magnitude::new(1.0, 30).to_suffix(2, SuffixSet::Standard), "1.00e30");
```

The same example runs as a doctest on `Magnitude`.

## Construction and comparison

- `new(mantissa, exponent)` normalizes the pair. A NaN or infinite mantissa is
  stored as it is, with exponent 0.
- `from_f64`, and `From<f64>`, take the shortest decimal digits that read back
  as the same `f64`, so `0.3` becomes `3e-1` and `1e100` becomes `1e100`
  exactly.
- `to_f64` converts back. It returns `Some` for every value from the smallest
  subnormal up to `f64::MAX` by absolute value, and for zero. It returns
  `None` for a larger value, for a non-zero value so small that it would
  become 0.0, and for NaN and infinity. It reads the mantissa as its shortest
  decimal digits, so `new(1.1, 1)` gives exactly `11.0`.
- `Magnitude::ZERO` and `Magnitude::default()` are zero.
- `from_suffix_str(text, set)` parses a number and an optional suffix of one
  set, such as `1.5K` or `-12.5`. Leading and trailing whitespace is
  trimmed, and whitespace between the number and the suffix is allowed, so
  `" 1.5 K "` reads as `1.5K`. `str::parse` does the same with the
  `Standard` set. A number too large for an `f64` is rejected with
  `ParseMagnitudeError::InvalidNumber`. The error implements
  `std::error::Error`.
- `+`, `-`, `*`, `/`, unary `-` and their assigning forms work as usual, and
  an iterator of values can be summed. `/` panics with "attempt to divide by
  zero" when the divisor is zero, as integer division does; `checked_div`
  returns `None` instead. Infinity and NaN follow `f64` rules, so infinity
  plus any finite value is infinity. Results past the exponent range
  saturate, see Overflow.
- Ordering follows ordinary numbers: negatives, then zero, then positives.
  Infinity is above every finite value and negative infinity below. NaN is
  unordered, so the type has `PartialEq` and `PartialOrd` but not `Eq`
  or `Ord`.

## Formatting

`to_scientific(places)` prints `<mantissa>e<exponent>`, such as `1.50e3`.

`to_suffix(places, set)` picks the largest suffix not above the value and
prints the mantissa scaled to it, such as `15.000K` or `150.000M`. `Display`
is `to_suffix(3, SuffixSet::Standard)`. It honours width, fill and alignment,
so `{:>10}` gives `    1.500K`. A precision cuts the text to that many
characters, as it does for a string.

The rules at the edges:

- Zero prints as `0`.
- Below 1000 the empty suffix is used. This includes fractions, which print as
  plain decimals: `0.005`, and `0.000` once the value is below the last place.
- From 1e27 up there is no suffix left in the table, so the value prints as
  `to_scientific` does: `1.000e27`.
- Rounding happens before the exponent or suffix is chosen. `999.9996` at 3
  places prints `1.000K`, and `9.9996e5` prints `1.000e6`.
- Rounding follows Rust's formatter, which rounds half to even: `2.5K` at 0
  places prints `2K`. `round_mantissa` uses the same rule, and from 16
  places up it returns the value unchanged.
- NaN and infinity print as `NaN`, `inf` and `-inf` in every format. A
  rounding carry past the top of the exponent range prints `inf`.

Inside the suffix range, and for fractions, `from_suffix_str` reads the output
of `to_suffix` back to within half of the last printed place. It does not read
the scientific form.

The suffix sets are `Standard` (K, M, B, T, Qa, Qi, Sx, Sp), `Binary`,
`Scientific` (e3 to e24), `Greek` and `Magical`. All of them step by 1000.
`Suffix` lists the powers of 1000 from `Suffix::Empty` (no suffix) to
`Suffix::Yotta`; `Suffix::symbol(set)` gives the text in a set, and
`Suffix::full_name()` the English short-scale name, such as `Billion` for
1e9, or the empty string for `Suffix::Empty`.

## Known limits

These are known and accepted.

- Addition drops a term that is more than 20 orders of magnitude smaller than
  the other one.
- Negative zero, for example from `-1 * 0` or `-Magnitude::ZERO`, prints as
  `-0.00e0` in `to_scientific`. A tiny negative value prints as `-0.000` in
  `to_suffix`.
- The parser does not accept exponent notation, so `to_suffix` output from
  1e27 up does not parse back.
- The `Binary` set uses the names Ki, Mi, Gi and so on at powers of 1000, not
  1024.
- Equality is exact float equality of mantissa and exponent. Two results that
  differ in the last bit are not equal.
- NaN passes through arithmetic and prints as `NaN`.
- A value saturated to infinity or zero cannot be told apart from one that
  was infinite or zero to begin with. Use the `checked_*` methods to detect
  it.

## Tests

```sh
cargo test
cargo test --release
cargo clippy --all-targets -- -D warnings
cargo fmt --check
```

Run them from this directory. The tests in `crates/magnitude/tests/` cover
construction, arithmetic, comparison, formatting, parsing and the suffix
tables, and `overflow.rs` the saturation rule and the checked methods.
`properties.rs` and `overflow.rs` check invariants on random inputs with
`proptest`, the library's only dev-dependency.

## WebAssembly for the game service

`crates/magnitude-wasm` wraps the library in a small C ABI that the Go
`game` service runs as WebAssembly with wazero (ADR 0008). It is a separate
crate so the library keeps `#![forbid(unsafe_code)]` and no FFI in its API.
[`crates/magnitude-wasm/ABI.md`](crates/magnitude-wasm/ABI.md) lists every
export, its memory rules and its status codes. Build the module with

```sh
cargo build --profile wasm --target wasm32-unknown-unknown -p magnitude-wasm
```

which writes `target/wasm32-unknown-unknown/wasm/magnitude_wasm.wasm`. The
module imports nothing, so it needs no WASI.

`cargo test` needs the target as well (`rustup target add
wasm32-unknown-unknown`): `tests/wasm.rs` in that crate builds the module
and calls it through `wasmi`, a pure-Rust wasm interpreter and that crate's
only dev-dependency.

The library's declared `rust-version` is 1.85, the first release with edition
2024. `magnitude-wasm` declares 1.86, because `wasmi` needs it. The code uses
nothing newer, but it is only tested on the pinned compiler.
