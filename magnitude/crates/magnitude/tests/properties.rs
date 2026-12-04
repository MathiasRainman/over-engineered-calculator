mod common;

use std::cmp::Ordering;

use common::{close, close_relative_to, is_normalized, parts, rel_close, value_at};
use magnitude::{Magnitude, SuffixSet};
use proptest::prelude::*;

const ADD_SUB_TOLERANCE: f64 = 1e-12;
const MUL_DIV_TOLERANCE: f64 = 1e-14;
const F64_ROUND_TRIP_TOLERANCE: f64 = 1e-14;

fn mantissa() -> impl Strategy<Value = f64> {
    (1.0..10.0f64, any::<bool>()).prop_map(|(m, neg)| if neg { -m } else { m })
}

fn magnitude_in(exponents: std::ops::RangeInclusive<i32>) -> impl Strategy<Value = Magnitude> {
    (mantissa(), exponents).prop_map(|(m, e)| Magnitude::new(m, e))
}

fn positive_in(exponents: std::ops::RangeInclusive<i32>) -> impl Strategy<Value = Magnitude> {
    (1.0..10.0f64, exponents).prop_map(|(m, e)| Magnitude::new(m, e))
}

fn magnitude_or_zero(exponents: std::ops::RangeInclusive<i32>) -> impl Strategy<Value = Magnitude> {
    prop_oneof![
        9 => magnitude_in(exponents),
        1 => Just(Magnitude::new(0.0, 0)),
    ]
}

fn finite_f64() -> impl Strategy<Value = f64> {
    (1.0..10.0f64, -300..=300i32, any::<bool>()).prop_map(|(m, e, neg)| {
        let x = m * 10f64.powi(e);
        if neg { -x } else { x }
    })
}

fn suffix_set() -> impl Strategy<Value = SuffixSet> {
    proptest::sample::select(SuffixSet::ALL.to_vec())
}

fn display_unit_exponent(m: Magnitude, decimal_places: u32) -> i32 {
    let tier = parts(m).1.div_euclid(3).clamp(0, 8);
    tier * 3 - i32::try_from(decimal_places).unwrap()
}

fn suffix_round_trip_ok(
    x: Magnitude,
    decimal_places: u32,
    set: SuffixSet,
) -> Result<(), TestCaseError> {
    let text = x.to_suffix(decimal_places, set);
    let back = Magnitude::from_suffix_str(&text, set)
        .map_err(|e| TestCaseError::fail(format!("{text:?} did not parse: {e:?}")))?;
    let unit = display_unit_exponent(x, decimal_places);
    let diff = (value_at(back, unit) - value_at(x, unit)).abs();
    prop_assert!(
        diff <= 0.5 * (1.0 + 1e-9) + 1e-6,
        "{x:?} -> {text:?} -> {back:?}: off by {diff} units of 1e{unit}"
    );
    Ok(())
}

proptest! {
    #[test]
    fn new_always_normalizes(m in -1e300..1e300f64, e in -1_000_000..=1_000_000i32) {
        prop_assert!(is_normalized(Magnitude::new(m, e)));
    }

    #[test]
    fn from_f64_normalizes(x in finite_f64()) {
        prop_assert!(is_normalized(Magnitude::from_f64(x)));
    }

    #[test]
    fn arithmetic_results_are_normalized(
        a in magnitude_or_zero(-1000..=1000),
        b in magnitude_or_zero(-1000..=1000),
    ) {
        prop_assert!(is_normalized(a + b));
        prop_assert!(is_normalized(a - b));
        prop_assert!(is_normalized(a * b));
        if parts(b).0 != 0.0 {
            prop_assert!(is_normalized(a / b));
        }
    }

    #[test]
    fn round_mantissa_normalizes_and_stays_close(a in magnitude_in(-1000..=1000), places in 0u32..=12) {
        let r = a.round_mantissa(places);
        prop_assert!(is_normalized(r));
        let half_unit = 0.5 * 10f64.powi(-i32::try_from(places).unwrap());
        let diff = (value_at(r, parts(a).1) - parts(a).0).abs();
        prop_assert!(diff <= half_unit + 4.0 * 10.0 * f64::EPSILON, "{a:?} rounded to {r:?}");
    }

    #[test]
    fn add_is_commutative(a in magnitude_or_zero(-60..=60), b in magnitude_or_zero(-60..=60)) {
        prop_assert_eq!(parts(a + b), parts(b + a));
    }

    #[test]
    fn mul_is_commutative(a in magnitude_or_zero(-1000..=1000), b in magnitude_or_zero(-1000..=1000)) {
        prop_assert_eq!(parts(a * b), parts(b * a));
    }

    #[test]
    fn add_then_sub_recovers_value(a in magnitude_or_zero(-60..=60), b in magnitude_or_zero(-60..=60)) {
        let r = a + b - b;
        prop_assert!(
            close_relative_to(r, a, &[a, b], ADD_SUB_TOLERANCE),
            "({a:?} + {b:?}) - b = {r:?}"
        );
    }

    #[test]
    fn mul_then_div_recovers_value(a in magnitude_or_zero(-1000..=1000), b in magnitude_in(-1000..=1000)) {
        let r = a * b / b;
        prop_assert!(close(r, a, MUL_DIV_TOLERANCE), "({a:?} * {b:?}) / b = {r:?}");
        let s = a / b * b;
        prop_assert!(close(s, a, MUL_DIV_TOLERANCE), "({a:?} / {b:?}) * b = {s:?}");
    }

    #[test]
    fn f64_round_trip(x in finite_f64()) {
        let back = Magnitude::from_f64(x).to_f64();
        prop_assert!(back.is_some_and(|y| rel_close(y, x, F64_ROUND_TRIP_TOLERANCE)), "{x} -> {back:?}");
    }

    #[test]
    fn to_f64_is_finite_or_none_at_any_exponent(m in mantissa(), e in any::<i32>()) {
        let x = Magnitude::new(m, e);
        if let Some(y) = x.to_f64() {
            prop_assert!(y.is_finite() && y != 0.0, "{x:?} -> {y}");
        }
    }

    #[test]
    fn ordering_matches_f64_for_positive_values(a in positive_in(-300..=300), b in positive_in(-300..=300)) {
        let (fa, fb) = (a.to_f64().unwrap(), b.to_f64().unwrap());
        if fa != fb {
            prop_assert_eq!(a.partial_cmp(&b), fa.partial_cmp(&fb), "{:?} vs {:?}", a, b);
        }
    }

    #[test]
    fn eq_is_consistent_with_partial_cmp(a in magnitude_or_zero(-5..=5), b in magnitude_or_zero(-5..=5)) {
        prop_assert_eq!(a == b, a.partial_cmp(&b) == Some(Ordering::Equal));
    }

    #[test]
    fn suffix_round_trip_within_suffix_range(
        x in magnitude_or_zero(-2..=26),
        places in 0u32..=6,
        set in suffix_set(),
    ) {
        suffix_round_trip_ok(x, places, set)?;
    }
}

proptest! {
    #[test]
    fn ordering_matches_f64_for_all_signs(a in magnitude_or_zero(-300..=300), b in magnitude_or_zero(-300..=300)) {
        let (fa, fb) = (a.to_f64().unwrap(), b.to_f64().unwrap());
        if fa != fb {
            prop_assert_eq!(a.partial_cmp(&b), fa.partial_cmp(&fb), "{:?} vs {:?}", a, b);
        }
    }

    #[test]
    fn suffix_round_trip_below_one_hundredth(x in magnitude_in(-40..=-3), places in 0u32..=6, set in suffix_set()) {
        suffix_round_trip_ok(x, places, set)?;
    }

    #[test]
    fn suffix_beyond_last_suffix_is_scientific(x in magnitude_in(27..=1_000_000), places in 0u32..=6, set in suffix_set()) {
        prop_assert_eq!(x.to_suffix(places, set), x.to_scientific(places));
    }
}
