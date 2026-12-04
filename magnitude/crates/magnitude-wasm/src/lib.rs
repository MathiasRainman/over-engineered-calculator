//! A C-ABI surface over [`magnitude`] for the Go `game` service, which runs
//! this crate as WebAssembly with wazero (ADR 0008). `ABI.md` next to this
//! crate is the contract the Go side is written from.
//!
//! Amounts cross the boundary as a mantissa (`f64`) and an exponent (`i32`),
//! the shape the `game` schema stores. Inputs need not be normalized; every
//! result is. Results come back through a caller-owned [`MagValue`] and a
//! status code, never a panic.

use std::alloc::{Layout, alloc, dealloc};
use std::cmp::Ordering;
use std::ptr;

use magnitude::{Magnitude, SuffixSet};

/// Version of this ABI. Raised on any change a host must know about.
pub const MAG_ABI_VERSION: u32 = 1;

/// Success.
pub const MAG_OK: i32 = 0;
/// An input mantissa or factor is NaN or infinite.
pub const MAG_E_NOT_FINITE: i32 = 1;
/// The result, or an input once normalized, leaves the exponent range: it
/// would be infinite or would underflow to zero.
pub const MAG_E_RANGE: i32 = 2;
/// A null pointer where one is required, or `places` above [`MAG_MAX_PLACES`].
pub const MAG_E_ARG: i32 = 3;
/// The text does not fit the buffer; the needed length is in `out_len`.
pub const MAG_E_BUFFER: i32 = 4;

/// What [`mag_cmp`] returns when either input is not a finite amount.
pub const MAG_CMP_INVALID: i32 = 2;

/// The most decimal places [`mag_format`] accepts.
pub const MAG_MAX_PLACES: u32 = 20;

/// Every text [`mag_format`] makes fits this many bytes.
pub const MAG_FORMAT_MAX_LEN: usize = 64;

/// A normalized amount as written by the exports: 16 bytes, mantissa at
/// offset 0 (little-endian `f64`), exponent at offset 8 (`i32`), then 4
/// bytes of padding. Zero is always mantissa `+0.0`, exponent 0.
#[repr(C)]
#[derive(Debug, Clone, Copy, Default, PartialEq)]
pub struct MagValue {
    /// Zero or in `1.0..10.0` by absolute value.
    pub mantissa: f64,
    /// The power of ten.
    pub exponent: i32,
    /// Always 0.
    pub padding: i32,
}

/// Returns [`MAG_ABI_VERSION`].
#[unsafe(no_mangle)]
pub extern "C" fn mag_abi_version() -> u32 {
    MAG_ABI_VERSION
}

/// Allocates `size` bytes aligned to 8 in the module's memory, or returns
/// null when `size` is 0 or memory runs out. Release with [`mag_free`] and
/// the same `size`.
#[unsafe(no_mangle)]
pub extern "C" fn mag_alloc(size: usize) -> *mut u8 {
    match Layout::from_size_align(size, 8) {
        // SAFETY: the layout has a non-zero size.
        Ok(layout) if size > 0 => unsafe { alloc(layout) },
        _ => ptr::null_mut(),
    }
}

/// Frees a block from [`mag_alloc`]. A null `ptr` is ignored.
///
/// # Safety
///
/// `ptr` is null or came from `mag_alloc(size)` with this same `size` and
/// has not been freed.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn mag_free(ptr: *mut u8, size: usize) {
    if ptr.is_null() {
        return;
    }
    if let Ok(layout) = Layout::from_size_align(size, 8) {
        // SAFETY: the caller passes a live block from mag_alloc(size).
        unsafe { dealloc(ptr, layout) }
    }
}

/// Normalizes a stored pair, such as `(1500, 0)` to `(1.5, 3)`.
///
/// # Safety
///
/// `out` is null or valid for writing 16 bytes.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn mag_normalize(mantissa: f64, exponent: i32, out: *mut MagValue) -> i32 {
    // SAFETY: passed on from the caller.
    unsafe { finish(out, input(mantissa, exponent)) }
}

/// `a + b`.
///
/// # Safety
///
/// `out` is null or valid for writing 16 bytes.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn mag_add(am: f64, ae: i32, bm: f64, be: i32, out: *mut MagValue) -> i32 {
    // SAFETY: passed on from the caller.
    unsafe { finish(out, binary(am, ae, bm, be, Magnitude::checked_add)) }
}

/// `a - b`. The result may be negative.
///
/// # Safety
///
/// `out` is null or valid for writing 16 bytes.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn mag_sub(am: f64, ae: i32, bm: f64, be: i32, out: *mut MagValue) -> i32 {
    // SAFETY: passed on from the caller.
    unsafe { finish(out, binary(am, ae, bm, be, Magnitude::checked_sub)) }
}

/// `a * b`.
///
/// # Safety
///
/// `out` is null or valid for writing 16 bytes.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn mag_mul(am: f64, ae: i32, bm: f64, be: i32, out: *mut MagValue) -> i32 {
    // SAFETY: passed on from the caller.
    unsafe { finish(out, binary(am, ae, bm, be, Magnitude::checked_mul)) }
}

/// `a * factor` for a plain number such as seconds or 0.5. The factor is
/// read by its shortest decimal digits, so 0.1 is exactly one tenth.
///
/// # Safety
///
/// `out` is null or valid for writing 16 bytes.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn mag_mul_f64(m: f64, e: i32, factor: f64, out: *mut MagValue) -> i32 {
    // Inputs in argument order: the amount, then the factor.
    let result = input(m, e).and_then(|a| {
        if !factor.is_finite() {
            return Err(MAG_E_NOT_FINITE);
        }
        a.checked_mul(Magnitude::from_f64(factor))
            .ok_or(MAG_E_RANGE)
    });
    // SAFETY: passed on from the caller.
    unsafe { finish(out, result) }
}

/// Compares `a` with `b`: -1 if less, 0 if equal, 1 if greater, or
/// [`MAG_CMP_INVALID`] when either is not a finite amount once normalized.
#[unsafe(no_mangle)]
pub extern "C" fn mag_cmp(am: f64, ae: i32, bm: f64, be: i32) -> i32 {
    match (input(am, ae), input(bm, be)) {
        (Ok(a), Ok(b)) => match a.partial_cmp(&b) {
            Some(Ordering::Less) => -1,
            Some(Ordering::Equal) => 0,
            Some(Ordering::Greater) => 1,
            None => MAG_CMP_INVALID,
        },
        _ => MAG_CMP_INVALID,
    }
}

/// Writes the display text, `to_suffix(places, SuffixSet::Standard)` such
/// as `1.500K`, as UTF-8 (ASCII in practice) into `buf`, without a
/// terminating zero. The length goes to `out_len` on success and on
/// [`MAG_E_BUFFER`]; a buffer of [`MAG_FORMAT_MAX_LEN`] bytes always fits.
///
/// # Safety
///
/// `buf` is null or valid for writing `cap` bytes; `out_len` is null or
/// valid for writing 4 bytes on wasm32 (a `usize`).
#[unsafe(no_mangle)]
pub unsafe extern "C" fn mag_format(
    m: f64,
    e: i32,
    places: u32,
    buf: *mut u8,
    cap: usize,
    out_len: *mut usize,
) -> i32 {
    if out_len.is_null() || places > MAG_MAX_PLACES {
        return MAG_E_ARG;
    }
    let value = match input(m, e) {
        Ok(value) => value,
        Err(status) => return status,
    };
    let text = value.to_suffix(places, SuffixSet::Standard);
    // SAFETY: out_len is non-null and the caller vouches for it.
    unsafe { out_len.write_unaligned(text.len()) };
    if buf.is_null() || cap < text.len() {
        return MAG_E_BUFFER;
    }
    // SAFETY: the caller vouches that buf holds at least text.len()
    // writable bytes. Host and module share one linear memory, so a host
    // could pass a buf that overlaps the string's heap block; `copy` is
    // defined for overlapping ranges.
    unsafe { ptr::copy(text.as_ptr(), buf, text.len()) };
    MAG_OK
}

/// A stored pair as a finite, in-range amount.
fn input(mantissa: f64, exponent: i32) -> Result<Magnitude, i32> {
    if !mantissa.is_finite() {
        return Err(MAG_E_NOT_FINITE);
    }
    let value = Magnitude::new(mantissa, exponent);
    // `new` saturates: to infinity above the range, to zero below it.
    let underflowed = value.mantissa() == 0.0 && mantissa != 0.0;
    if !value.mantissa().is_finite() || underflowed {
        return Err(MAG_E_RANGE);
    }
    Ok(value)
}

fn binary(
    am: f64,
    ae: i32,
    bm: f64,
    be: i32,
    op: fn(Magnitude, Magnitude) -> Option<Magnitude>,
) -> Result<Magnitude, i32> {
    let a = input(am, ae)?;
    let b = input(bm, be)?;
    op(a, b).ok_or(MAG_E_RANGE)
}

/// Writes a result to `out` and returns its status.
///
/// # Safety
///
/// `out` is null or valid for writing a `MagValue`.
unsafe fn finish(out: *mut MagValue, result: Result<Magnitude, i32>) -> i32 {
    if out.is_null() {
        return MAG_E_ARG;
    }
    match result {
        Ok(value) => {
            // One zero: -0.0 from `-1 * 0` is stored as +0.0.
            let mantissa = if value.mantissa() == 0.0 {
                0.0
            } else {
                value.mantissa()
            };
            let value = MagValue {
                mantissa,
                exponent: value.exponent(),
                padding: 0,
            };
            // SAFETY: out is non-null and the caller vouches for it; the
            // write does not assume alignment.
            unsafe { out.write_unaligned(value) };
            MAG_OK
        }
        Err(status) => status,
    }
}
