//! The exports called natively, as the Go host will call them through wasm.

use std::ptr;

use magnitude_wasm::{
    MAG_ABI_VERSION, MAG_CMP_INVALID, MAG_E_ARG, MAG_E_BUFFER, MAG_E_NOT_FINITE, MAG_E_RANGE,
    MAG_FORMAT_MAX_LEN, MAG_MAX_PLACES, MAG_OK, MagValue, mag_abi_version, mag_add, mag_alloc,
    mag_cmp, mag_format, mag_free, mag_mul, mag_mul_f64, mag_normalize, mag_sub,
};

type Binary = unsafe extern "C" fn(f64, i32, f64, i32, *mut MagValue) -> i32;

fn value(mantissa: f64, exponent: i32) -> MagValue {
    MagValue {
        mantissa,
        exponent,
        padding: 0,
    }
}

fn call(op: Binary, a: (f64, i32), b: (f64, i32)) -> Result<MagValue, i32> {
    let mut out = MagValue::default();
    match unsafe { op(a.0, a.1, b.0, b.1, &mut out) } {
        MAG_OK => Ok(out),
        status => Err(status),
    }
}

fn normalize(m: f64, e: i32) -> Result<MagValue, i32> {
    let mut out = MagValue::default();
    match unsafe { mag_normalize(m, e, &mut out) } {
        MAG_OK => Ok(out),
        status => Err(status),
    }
}

fn mul_f64(m: f64, e: i32, factor: f64) -> Result<MagValue, i32> {
    let mut out = MagValue::default();
    match unsafe { mag_mul_f64(m, e, factor, &mut out) } {
        MAG_OK => Ok(out),
        status => Err(status),
    }
}

fn format(m: f64, e: i32, places: u32) -> Result<String, i32> {
    let mut buf = [0u8; MAG_FORMAT_MAX_LEN];
    let mut len = 0usize;
    match unsafe { mag_format(m, e, places, buf.as_mut_ptr(), buf.len(), &mut len) } {
        MAG_OK => Ok(String::from_utf8(buf[..len].to_vec()).unwrap()),
        status => Err(status),
    }
}

#[test]
fn version() {
    assert_eq!(mag_abi_version(), MAG_ABI_VERSION);
    assert_eq!(MAG_ABI_VERSION, 1);
}

#[test]
fn value_layout_is_16_bytes() {
    assert_eq!(size_of::<MagValue>(), 16);
    assert_eq!(std::mem::offset_of!(MagValue, mantissa), 0);
    assert_eq!(std::mem::offset_of!(MagValue, exponent), 8);
}

#[test]
fn normalize_stored_pairs() {
    assert_eq!(normalize(1500.0, 0), Ok(value(1.5, 3)));
    assert_eq!(normalize(0.25, 10), Ok(value(2.5, 9)));
    assert_eq!(normalize(1.5, 3), Ok(value(1.5, 3)));
    assert_eq!(normalize(-3.0, 0), Ok(value(-3.0, 0)));
    assert_eq!(normalize(0.0, 77), Ok(value(0.0, 0)));
}

#[test]
fn zero_is_always_positive_zero() {
    let out = normalize(-0.0, 5).unwrap();
    assert!(out.mantissa.is_sign_positive());
    let out = call(mag_mul, (-1.0, 0), (0.0, 0)).unwrap();
    assert!(out.mantissa.is_sign_positive());
    assert_eq!(out.exponent, 0);
}

#[test]
fn normalize_rejects_non_finite_and_out_of_range() {
    assert_eq!(normalize(f64::NAN, 0), Err(MAG_E_NOT_FINITE));
    assert_eq!(normalize(f64::INFINITY, 0), Err(MAG_E_NOT_FINITE));
    assert_eq!(normalize(-f64::INFINITY, 0), Err(MAG_E_NOT_FINITE));
    // 15 * 10^MAX needs exponent MAX + 1.
    assert_eq!(normalize(15.0, i32::MAX), Err(MAG_E_RANGE));
    // 0.5 * 10^MIN needs exponent MIN - 1.
    assert_eq!(normalize(0.5, i32::MIN), Err(MAG_E_RANGE));
    assert_eq!(normalize(9.0, i32::MAX), Ok(value(9.0, i32::MAX)));
}

#[test]
fn add_and_sub() {
    assert_eq!(call(mag_add, (1.5, 3), (2.5, 2)), Ok(value(1.75, 3)));
    assert_eq!(call(mag_sub, (1.5, 3), (2.5, 2)), Ok(value(1.25, 3)));
    assert_eq!(call(mag_sub, (2.5, 2), (1.5, 3)), Ok(value(-1.25, 3)));
    assert_eq!(call(mag_sub, (1.5, 3), (1500.0, 0)), Ok(value(0.0, 0)));
    // Inputs need not be normalized.
    assert_eq!(call(mag_add, (1000.0, 0), (500.0, 0)), Ok(value(1.5, 3)));
}

#[test]
fn mul() {
    assert_eq!(call(mag_mul, (2.0, 3), (3.0, 4)), Ok(value(6.0, 7)));
    assert_eq!(call(mag_mul, (5.0, 100), (4.0, 200)), Ok(value(2.0, 301)));
}

#[test]
fn mul_by_plain_factor() {
    // Half rate for 90 seconds of a 1.5K-per-second rate.
    assert_eq!(mul_f64(1.5, 3, 0.5), Ok(value(7.5, 2)));
    assert_eq!(mul_f64(1.5, 3, 90.0), Ok(value(1.35, 5)));
    assert_eq!(mul_f64(4.0, 0, 0.1), Ok(value(4.0, -1)));
    assert_eq!(mul_f64(4.0, 0, 0.0), Ok(value(0.0, 0)));
    assert_eq!(mul_f64(4.0, 0, f64::NAN), Err(MAG_E_NOT_FINITE));
    assert_eq!(mul_f64(4.0, 0, f64::INFINITY), Err(MAG_E_NOT_FINITE));
    assert_eq!(mul_f64(5.0, i32::MAX, 10.0), Err(MAG_E_RANGE));
    // Inputs are checked in argument order: the amount before the factor.
    assert_eq!(mul_f64(15.0, i32::MAX, f64::NAN), Err(MAG_E_RANGE));
}

#[test]
fn arithmetic_errors() {
    assert_eq!(
        call(mag_add, (f64::NAN, 0), (1.0, 0)),
        Err(MAG_E_NOT_FINITE)
    );
    assert_eq!(
        call(mag_add, (1.0, 0), (f64::INFINITY, 0)),
        Err(MAG_E_NOT_FINITE)
    );
    assert_eq!(
        call(mag_add, (9.0, i32::MAX), (9.0, i32::MAX)),
        Err(MAG_E_RANGE)
    );
    assert_eq!(call(mag_mul, (1.0, i32::MAX), (1.0, 1)), Err(MAG_E_RANGE));
    assert_eq!(call(mag_mul, (1.0, i32::MIN), (1.0, -1)), Err(MAG_E_RANGE));
}

#[test]
fn null_out_is_an_argument_error() {
    unsafe {
        assert_eq!(mag_normalize(1.0, 0, ptr::null_mut()), MAG_E_ARG);
        assert_eq!(mag_add(1.0, 0, 1.0, 0, ptr::null_mut()), MAG_E_ARG);
        assert_eq!(mag_sub(1.0, 0, 1.0, 0, ptr::null_mut()), MAG_E_ARG);
        assert_eq!(mag_mul(1.0, 0, 1.0, 0, ptr::null_mut()), MAG_E_ARG);
        assert_eq!(mag_mul_f64(1.0, 0, 1.0, ptr::null_mut()), MAG_E_ARG);
    }
}

#[test]
fn out_need_not_be_aligned() {
    let mut bytes = [0u8; 17];
    let out = unsafe { bytes.as_mut_ptr().add(1) }.cast::<MagValue>();
    assert_eq!(unsafe { mag_add(1.0, 0, 2.0, 0, out) }, MAG_OK);
    assert_eq!(f64::from_le_bytes(bytes[1..9].try_into().unwrap()), 3.0);
    assert_eq!(i32::from_le_bytes(bytes[9..13].try_into().unwrap()), 0);
}

#[test]
fn compare() {
    assert_eq!(mag_cmp(1.5, 3, 2.5, 2), 1);
    assert_eq!(mag_cmp(2.5, 2, 1.5, 3), -1);
    assert_eq!(mag_cmp(1.5, 3, 1500.0, 0), 0);
    assert_eq!(mag_cmp(-1.0, 9, 1.0, 0), -1);
    assert_eq!(mag_cmp(-1.0, 9, -1.0, 3), -1);
    assert_eq!(mag_cmp(0.0, 0, -0.0, 4), 0);
    assert_eq!(mag_cmp(1.0, 1000, 9.0, 999), 1);
    assert_eq!(mag_cmp(f64::NAN, 0, 1.0, 0), MAG_CMP_INVALID);
    assert_eq!(mag_cmp(1.0, 0, f64::INFINITY, 0), MAG_CMP_INVALID);
    assert_eq!(mag_cmp(15.0, i32::MAX, 1.0, 0), MAG_CMP_INVALID);
}

#[test]
fn format_display_text() {
    assert_eq!(format(1.5, 3, 3).as_deref(), Ok("1.500K"));
    assert_eq!(format(1500.0, 0, 3).as_deref(), Ok("1.500K"));
    assert_eq!(format(1.2345, 7, 3).as_deref(), Ok("12.345M"));
    assert_eq!(format(3.2, 45, 2).as_deref(), Ok("3.20e45"));
    assert_eq!(format(0.0, 0, 3).as_deref(), Ok("0"));
    assert_eq!(format(5.0, -3, 3).as_deref(), Ok("0.005"));
    assert_eq!(format(-2.5, 3, 0).as_deref(), Ok("-2K"));
}

#[test]
fn format_errors() {
    assert_eq!(format(f64::NAN, 0, 3), Err(MAG_E_NOT_FINITE));
    assert_eq!(format(15.0, i32::MAX, 3), Err(MAG_E_RANGE));
    assert_eq!(format(1.0, 0, MAG_MAX_PLACES + 1), Err(MAG_E_ARG));

    let mut buf = [0u8; 4];
    let mut len = 0usize;
    let status = unsafe { mag_format(1.5, 3, 3, buf.as_mut_ptr(), buf.len(), &mut len) };
    assert_eq!(status, MAG_E_BUFFER);
    assert_eq!(len, "1.500K".len());
    assert_eq!(buf, [0; 4], "nothing is written on MAG_E_BUFFER");

    let status = unsafe { mag_format(1.5, 3, 3, ptr::null_mut(), 0, &mut len) };
    assert_eq!(status, MAG_E_BUFFER);
    assert_eq!(len, 6);

    let status = unsafe { mag_format(1.5, 3, 3, buf.as_mut_ptr(), 4, ptr::null_mut()) };
    assert_eq!(status, MAG_E_ARG);
}

#[test]
fn longest_texts_fit_the_documented_maximum() {
    for (m, e) in [
        (-9.999_999_999_999_9, i32::MAX),
        (-9.999_999_999_999_9, i32::MIN),
        (-1.0, i32::MIN),
        (-9.999_999_999_999_9, 26),
        (-9.999_999_999_999_9, 20),
        (-1.0, -1),
    ] {
        for places in 0..=MAG_MAX_PLACES {
            let text = format(m, e, places).unwrap();
            assert!(text.len() <= MAG_FORMAT_MAX_LEN, "{text:?}");
        }
    }
}

#[test]
fn alloc_and_free() {
    assert!(mag_alloc(0).is_null());
    let p = mag_alloc(16);
    assert!(!p.is_null());
    assert_eq!(p as usize % 8, 0);
    unsafe {
        assert_eq!(mag_add(1.0, 3, 2.0, 3, p.cast()), MAG_OK);
        assert_eq!(p.cast::<MagValue>().read(), value(3.0, 3));
        mag_free(p, 16);
        mag_free(ptr::null_mut(), 16);
    }
}
