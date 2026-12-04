mod common;

use std::time::Duration;

use common::{finishes_within, is_normalized, parts, rel_close};
use magnitude::Magnitude;

#[test]
fn new_keeps_an_already_normalized_pair() {
    assert_eq!(parts(Magnitude::new(1.5, 3)), (1.5, 3));
    assert_eq!(parts(Magnitude::new(-9.25, -7)), (-9.25, -7));
}

#[test]
fn new_normalizes_large_mantissa() {
    assert_eq!(parts(Magnitude::new(1500.0, 0)), (1.5, 3));
    assert_eq!(parts(Magnitude::new(-25.0, 1)), (-2.5, 2));
}

#[test]
fn new_normalizes_small_mantissa() {
    assert_eq!(parts(Magnitude::new(0.5, 0)), (5.0, -1));
    assert_eq!(parts(Magnitude::new(-0.025, 4)), (-2.5, 2));
}

#[test]
fn new_with_zero_mantissa_resets_exponent() {
    assert_eq!(parts(Magnitude::new(0.0, 42)), (0.0, 0));
    assert_eq!(parts(Magnitude::new(-0.0, -42)).1, 0);
}

#[test]
fn new_handles_extreme_exponents() {
    assert_eq!(parts(Magnitude::new(1.0, i32::MAX)), (1.0, i32::MAX));
    assert_eq!(parts(Magnitude::new(1.0, i32::MIN)), (1.0, i32::MIN));
    assert_eq!(parts(Magnitude::new(5.0, 1_000_000)), (5.0, 1_000_000));
}

#[test]
fn new_normalizes_extreme_finite_mantissas() {
    let big = Magnitude::new(f64::MAX, 0);
    assert!(is_normalized(big));
    assert_eq!(parts(big).1, 308);

    let tiny = Magnitude::new(f64::MIN_POSITIVE, 0);
    assert!(is_normalized(tiny));
    assert_eq!(parts(tiny).1, -308);

    let subnormal = Magnitude::new(5e-324, 0);
    assert!(is_normalized(subnormal));
    assert_eq!(parts(subnormal).1, -324);
}

#[test]
fn new_with_nan_mantissa_returns() {
    let m = Magnitude::new(f64::NAN, 3);
    assert!(parts(m).0.is_nan());
}

#[test]
fn new_with_infinite_mantissa_returns() {
    let result = finishes_within(Duration::from_secs(2), || Magnitude::new(f64::INFINITY, 0));
    let m = result.expect("Magnitude::new(inf, 0) did not return");
    assert_eq!(parts(m), (f64::INFINITY, 0));
    assert_eq!(
        parts(Magnitude::new(f64::NEG_INFINITY, 7)),
        (f64::NEG_INFINITY, 0)
    );
}

#[test]
fn new_with_non_finite_mantissa_sets_exponent_zero() {
    assert_eq!(
        parts(Magnitude::new(f64::INFINITY, -99)),
        (f64::INFINITY, 0)
    );
    assert_eq!(parts(Magnitude::new(f64::INFINITY, i32::MAX)).1, 0);
    assert_eq!(parts(Magnitude::new(f64::NAN, 3)).1, 0);
}

#[test]
fn normalize_is_idempotent() {
    let m = Magnitude::new(12345.0, 2);
    assert_eq!(parts(Magnitude::new(m.mantissa(), m.exponent())), parts(m));
}

#[test]
fn from_f64_zero() {
    assert_eq!(parts(Magnitude::from_f64(0.0)), (0.0, 0));
    assert_eq!(parts(Magnitude::from_f64(-0.0)), (0.0, 0));
}

#[test]
fn from_f64_integers_and_fractions() {
    assert_eq!(parts(Magnitude::from_f64(1.0)), (1.0, 0));
    assert_eq!(parts(Magnitude::from_f64(1500.0)), (1.5, 3));
    assert_eq!(parts(Magnitude::from_f64(-1500.0)), (-1.5, 3));
    assert_eq!(parts(Magnitude::from_f64(0.5)), (5.0, -1));
    assert_eq!(parts(Magnitude::from_f64(1e-100)).1, -100);
}

#[test]
fn from_f64_powers_of_ten_land_on_mantissa_one() {
    for e in -300..=300 {
        let x: f64 = format!("1e{e}").parse().unwrap();
        let (mant, exp) = parts(Magnitude::from_f64(x));
        assert_eq!(exp, e, "exponent of 1e{e}");
        assert!(rel_close(mant, 1.0, 1e-14), "mantissa of 1e{e} was {mant}");
    }
}

#[test]
fn from_f64_short_decimals_get_the_nearest_mantissa() {
    assert_eq!(Magnitude::from_f64(0.3), Magnitude::new(3.0, -1));
    assert_eq!(Magnitude::from_f64(0.7), Magnitude::new(7.0, -1));
    assert_eq!(Magnitude::from_f64(1e100).to_scientific(2), "1.00e100");
}

#[test]
fn from_f64_extremes_of_normal_range() {
    let max = Magnitude::from_f64(f64::MAX);
    assert!(is_normalized(max));
    assert_eq!(parts(max).1, 308);

    let min = Magnitude::from_f64(f64::MIN_POSITIVE);
    assert!(is_normalized(min));
    assert_eq!(parts(min).1, -308);
}

#[test]
fn from_f64_keeps_infinity_and_subnormals() {
    assert_eq!(
        parts(Magnitude::from_f64(f64::INFINITY)),
        (f64::INFINITY, 0)
    );
    assert_eq!(parts(Magnitude::from_f64(1e-310)), (1.0, -310));
}

#[test]
fn from_f64_nan_stays_nan() {
    let m = Magnitude::from_f64(f64::NAN);
    assert!(parts(m).0.is_nan());
    assert_eq!(m.to_f64(), None);
}

#[test]
fn to_f64_round_trips_ordinary_values() {
    for x in [
        1.0,
        -1.0,
        0.5,
        1500.0,
        -2.5e-7,
        6.02214076e23,
        1e-300,
        1e300,
    ] {
        let back = Magnitude::from_f64(x).to_f64().unwrap();
        assert!(rel_close(back, x, 1e-14), "{x} came back as {back}");
    }
}

#[test]
fn to_f64_of_zero() {
    assert_eq!(Magnitude::new(0.0, 0).to_f64(), Some(0.0));
}

#[test]
fn to_f64_beyond_f64_range_is_none() {
    assert_eq!(Magnitude::new(1.0, 400).to_f64(), None);
    assert_eq!(Magnitude::new(1.0, -400).to_f64(), None);
    assert_eq!(Magnitude::new(-1.0, 309).to_f64(), None);
}

#[test]
fn to_f64_reaches_the_ends_of_the_f64_range() {
    for x in [f64::MAX, f64::MIN, f64::MIN_POSITIVE, 1e308, -1e-308] {
        assert_eq!(Magnitude::from_f64(x).to_f64(), Some(x), "{x:e}");
    }
    assert_eq!(
        Magnitude::new(1.7976931348623157, 308).to_f64(),
        Some(f64::MAX)
    );
    assert_eq!(Magnitude::new(1.797_693_134_862_316, 308).to_f64(), None);
}

#[test]
fn to_f64_keeps_subnormals_and_rejects_underflow() {
    let smallest = f64::from_bits(1);
    assert_eq!(Magnitude::from_f64(smallest).to_f64(), Some(smallest));
    assert_eq!(Magnitude::from_f64(1e-310).to_f64(), Some(1e-310));
    // 3e-324 rounds up to the smallest subnormal, 2e-324 down to zero.
    assert_eq!(Magnitude::new(3.0, -324).to_f64(), Some(smallest));
    assert_eq!(Magnitude::new(2.0, -324).to_f64(), None);
    assert_eq!(Magnitude::new(-2.0, -324).to_f64(), None);
}

#[test]
fn to_f64_at_extreme_exponents_does_not_panic() {
    assert_eq!(Magnitude::new(1.0, i32::MAX).to_f64(), None);
    assert_eq!(Magnitude::new(1.0, i32::MIN).to_f64(), None);
    assert_eq!(Magnitude::new(-9.9, i32::MIN).to_f64(), None);
}

#[test]
fn to_f64_reads_the_mantissa_as_its_shortest_decimal() {
    assert_eq!(Magnitude::new(1.01, -284).to_f64(), Some(1.01e-284));
    assert_eq!(Magnitude::new(1.1, 1).to_f64(), Some(11.0));
}

#[test]
fn to_f64_of_non_finite_values_is_none() {
    assert_eq!(Magnitude::new(f64::INFINITY, 5).to_f64(), None);
    assert_eq!(Magnitude::new(f64::NEG_INFINITY, 0).to_f64(), None);
    assert_eq!(Magnitude::new(f64::NAN, 0).to_f64(), None);
}

#[test]
fn round_mantissa_rounds_half_to_even() {
    assert_eq!(parts(Magnitude::new(1.25, 3).round_mantissa(1)), (1.2, 3));
    assert_eq!(parts(Magnitude::new(-1.25, 3).round_mantissa(1)), (-1.2, 3));
    assert_eq!(parts(Magnitude::new(2.5, 3).round_mantissa(0)), (2.0, 3));
    assert_eq!(parts(Magnitude::new(3.5, 3).round_mantissa(0)), (4.0, 3));
    assert_eq!(parts(Magnitude::new(-3.5, 3).round_mantissa(0)), (-4.0, 3));
}

#[test]
fn round_mantissa_agrees_with_formatting_on_ties() {
    for (mantissa, places) in [(1.25, 1), (1.75, 1), (2.5, 0), (3.5, 0), (1.125, 2)] {
        let x = Magnitude::new(mantissa, 0);
        assert_eq!(
            x.round_mantissa(places).to_scientific(places),
            x.to_scientific(places),
            "{mantissa} at {places}"
        );
    }
}

#[test]
fn round_mantissa_to_zero_places() {
    assert_eq!(parts(Magnitude::new(4.4, 7).round_mantissa(0)), (4.0, 7));
}

#[test]
fn round_mantissa_carry_renormalizes() {
    assert_eq!(parts(Magnitude::new(9.9996, 5).round_mantissa(3)), (1.0, 6));
    assert_eq!(
        parts(Magnitude::new(-9.6, -2).round_mantissa(0)),
        (-1.0, -1)
    );
}

#[test]
fn round_mantissa_on_zero() {
    assert_eq!(parts(Magnitude::new(0.0, 0).round_mantissa(3)), (0.0, 0));
}

#[test]
fn round_mantissa_with_many_places_is_a_no_op() {
    let m = Magnitude::new(1.2345678901234567, 10);
    assert_eq!(parts(m.round_mantissa(20)), parts(m));
}

#[test]
fn round_mantissa_with_huge_place_counts_is_a_no_op() {
    let m = Magnitude::new(5.0, 3);
    for places in [16, 308, 309, 1 << 31, u32::MAX] {
        assert_eq!(parts(m.round_mantissa(places)), (5.0, 3), "{places}");
    }
}

#[test]
fn round_mantissa_leaves_the_original_unchanged() {
    let m = Magnitude::new(1.25, 3);
    let _ = m.round_mantissa(0);
    assert_eq!(parts(m), (1.25, 3));
}

#[test]
fn zero_constant_and_default() {
    assert_eq!(parts(Magnitude::ZERO), (0.0, 0));
    assert_eq!(parts(Magnitude::default()), (0.0, 0));
}

#[test]
fn accessors_return_the_normalized_parts() {
    let m = Magnitude::new(1500.0, 0);
    assert_eq!(m.mantissa(), 1.5);
    assert_eq!(m.exponent(), 3);
}

#[test]
fn from_trait_matches_from_f64() {
    for x in [0.0, -0.0, 0.3, 1500.0, -2.5e-7, 1e300, f64::INFINITY] {
        assert_eq!(
            parts(Magnitude::from(x)),
            parts(Magnitude::from_f64(x)),
            "{x}"
        );
    }
    let m: Magnitude = 250.0.into();
    assert_eq!(parts(m), (2.5, 2));
    assert!(Magnitude::from(f64::NAN).mantissa().is_nan());
}
