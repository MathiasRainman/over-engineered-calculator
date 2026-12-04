# magnitude-wasm ABI, version 1

The `game` service runs `magnitude` as WebAssembly with wazero (ADR 0008).
This is the contract between that module and the Go host.

## Build

```sh
cd magnitude
cargo build --profile wasm --target wasm32-unknown-unknown -p magnitude-wasm
# -> target/wasm32-unknown-unknown/wasm/magnitude_wasm.wasm
```

The module imports nothing (no WASI, no host functions), so a bare
`wazero.NewRuntime` instantiates it. It exports its linear memory as
`memory` and the functions below. It has no start function and no globals
the host needs.

## Types

Wasm has no unsigned types; the column "wasm" is what wazero sees. Pointers
and sizes are 32-bit offsets into `memory`.

| Rust      | wasm | Go (`api.Function.Call` arg / result) |
|-----------|------|----------------------------------------|
| `f64`     | f64  | `math.Float64bits(x)` / `math.Float64frombits(r)` |
| `i32`     | i32  | `uint64(uint32(x))` (`api.EncodeI32`) / `int32(r)` |
| `u32`, `usize`, pointer | i32 | `uint64(x)` / `uint32(r)` |

An amount is a pair `(m f64, e i32)`, meaning `m * 10^e`, the two columns
the `game` schema stores. Inputs need not be normalized: `(1500, 0)` and
`(1.5, 3)` are the same amount. Every amount written back is normalized:
`m` is in `1.0..10.0` by absolute value with any exponent, or the zero
`(+0.0, 0)`. Normalized values sort by `(e, m)` for positive amounts.

### `MagValue` (16 bytes, caller-owned)

| Offset | Type | Field |
|--------|------|-------|
| 0      | f64, little-endian | mantissa |
| 8      | i32, little-endian | exponent |
| 12     | 4 bytes | padding, written as 0 |

The pointer need not be aligned; `mag_alloc` returns 8-aligned blocks anyway.

## Status codes

Every function that can fail returns an `i32` status.

| Code | Name | Meaning |
|------|------|---------|
| 0 | `MAG_OK` | Success; outputs written. |
| 1 | `MAG_E_NOT_FINITE` | An input mantissa or the factor is NaN or infinite. |
| 2 | `MAG_E_RANGE` | An input (once normalized) or the result leaves the exponent range: it would be infinite or underflow to zero. |
| 3 | `MAG_E_ARG` | A required pointer is null, or `places` > 20. |
| 4 | `MAG_E_BUFFER` | `mag_format` only: the text does not fit; the needed length is in `*out_len`. |

On any status other than `MAG_OK` the `MagValue` output is not written.
Inputs are checked in argument order, so with two bad inputs the first one's
code is returned.

## Functions

| Export | Signature (wasm) | Returns |
|--------|------------------|---------|
| `mag_abi_version` | `() -> i32` | `1`. Check it once at startup. |
| `mag_alloc` | `(size i32) -> i32` | Pointer to `size` bytes, 8-aligned; `0` if `size` is 0 or memory is exhausted. |
| `mag_free` | `(ptr i32, size i32)` | Frees a `mag_alloc` block; `size` must be the one it was allocated with. `ptr` 0 is ignored. |
| `mag_normalize` | `(m f64, e i32, out i32) -> i32` | Status; `*out` = normalized `(m, e)`. Use it on values read from the database or the contract. |
| `mag_add` | `(am f64, ae i32, bm f64, be i32, out i32) -> i32` | Status; `*out = a + b`. |
| `mag_sub` | `(am f64, ae i32, bm f64, be i32, out i32) -> i32` | Status; `*out = a - b` (may be negative). |
| `mag_mul` | `(am f64, ae i32, bm f64, be i32, out i32) -> i32` | Status; `*out = a * b`. |
| `mag_mul_f64` | `(m f64, e i32, factor f64, out i32) -> i32` | Status; `*out = a * factor`, for plain numbers such as seconds or 0.5. The factor is read by its shortest decimal digits, so 0.1 is exactly one tenth. |
| `mag_cmp` | `(am f64, ae i32, bm f64, be i32) -> i32` | `-1` if a < b, `0` if equal, `1` if a > b; `2` if either input is not a finite, in-range amount. No status code. |
| `mag_format` | `(m f64, e i32, places i32, buf i32, cap i32, out_len i32) -> i32` | Status; writes the display text to `buf` and its byte length to `*out_len` (u32). |

`mag_format` makes `magnitude`'s suffix style with the `Standard` set, the
same as its `Display` at `places` = 3: `1.500K`, `12.345M`, `0.005`, `0`, and
`3.200e45` from 1e27 up. The text is ASCII, without a terminating zero.
`places` is 0 to 20. A buffer of 64 bytes always fits; on `MAG_E_BUFFER`
nothing is written to `buf`, and `*out_len` holds the length needed.
`out_len` must not be null; `buf` may be null with `cap` 0 to ask for the
length.

## Memory ownership

- The host owns every pointer it passes in. The module never keeps a
  pointer past the call and never frees what the host allocated.
- Get guest memory only from `mag_alloc`, and return it with `mag_free`
  and the same size. Nothing else is returned to the host as a pointer.
- The cheap pattern: per module instance, allocate once a 16-byte `out`
  block, a 64-byte text buffer and a 4-byte length slot, and reuse them for
  every call. Calls then do no allocation on the host side; `mag_format`
  allocates and frees its own temporary inside the module.
- `mag_alloc` may grow `memory`, which invalidates any `[]byte` the host got
  from `Memory().Read` earlier. Read results after the call, not before.
- An instance is not safe for concurrent calls (wazero modules are not);
  use one per goroutine or a pool.

## Panics

No export panics on any input; failures are status codes. Should a bug
panic anyway, the module is built with `panic = "abort"` and wasm turns it
into a trap, which wazero returns as an error from `Call`. Discard that
instance after a trap.

## Arithmetic rules

These are `magnitude`'s (see `magnitude/README.md`), with the saturating
cases turned into `MAG_E_RANGE`:

- About 15 significant digits. Addition drops a term more than 20 orders of
  magnitude smaller than the other.
- Results whose exponent would leave the `i32` range return `MAG_E_RANGE`
  instead of saturating to infinity or zero.
- Equality in `mag_cmp` is exact equality of the normalized mantissa and
  exponent.
