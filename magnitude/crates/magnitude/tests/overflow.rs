mod common;

use common::{is_normalized, parts};
use magnitude::{Magnitude, SuffixSet};
use proptest::prelude::*;

const MAX: i32 = i32::MAX;
const MIN: i32 = i32::MIN;
const INF: (f64, i32) = (f64::INFINITY, 0);
const NEG_INF: (f64, i32) = (f64::NEG_INFINITY, 0);
const ZERO: (f64, i32) = (0.0, 0);

fn m(mantissa: f64, exponent: i32) -> Magnitude {
    Magnitude::new(mantissa, exponent)
}

// One test per place where the exponent used to overflow. Each runs in both
// build profiles: none may panic in debug or wrap in release.

#[test]
fn normalize_carry_past_the_top_saturates_to_infinity() {
    assert_eq!(parts(m(10.0, MAX)), INF);
    assert_eq!(parts(m(-10.0, MAX)), NEG_INF);
    assert_eq!(parts(m(1e300, MAX - 10)), INF);
    assert_eq!(parts(m(5.0, MAX) + m(5.0, MAX)), INF);
    assert_eq!(parts(m(5.0, MAX) * m(2.0, 0)), INF);
    assert_eq!(parts(m(9.9996, MAX).round_mantissa(3)), INF);
}

#[test]
fn normalize_borrow_past_the_bottom_saturates_to_zero() {
    assert_eq!(parts(m(0.5, MIN)), ZERO);
    assert_eq!(parts(m(-0.5, MIN)), ZERO);
    assert_eq!(parts(m(1e-300, MIN + 10)), ZERO);
    assert_eq!(parts(m(1.0, MIN) / m(2.0, 0)), ZERO);
    assert_eq!(parts(m(1.5, MIN) - m(1.0, MIN)), ZERO);
}

#[test]
fn scientific_carry_past_the_top_prints_inf() {
    assert_eq!(m(9.9996, MAX).to_scientific(3), "inf");
    assert_eq!(m(-9.9996, MAX).to_scientific(3), "-inf");
    assert_eq!(m(9.9996, MAX).to_suffix(3, SuffixSet::Standard), "inf");
    assert_eq!(m(9.9996, MAX).to_string(), "inf");
    assert_eq!(m(9.9994, MAX).to_scientific(3), format!("9.999e{MAX}"));
}

#[test]
fn div_exponent_difference_saturates() {
    assert_eq!(parts(m(1.0, MIN) / m(1.0, 1)), ZERO);
    assert_eq!(parts(m(1.0, MAX) / m(1.0, -1)), INF);
    assert_eq!(parts(m(-1.0, MAX) / m(1.0, -1)), NEG_INF);
    let mut x = m(1.0, MIN);
    x /= m(1.0, 1);
    assert_eq!(parts(x), ZERO);
}

#[test]
fn add_exponent_difference_keeps_the_larger_operand() {
    assert_eq!(parts(m(1.0, MAX) + m(1.0, -1)), (1.0, MAX));
    assert_eq!(parts(m(1.0, -1) + m(1.0, MAX)), (1.0, MAX));
    assert_eq!(parts(m(1.0, MIN) + m(1.0, 1)), (1.0, 1));
    assert_eq!(parts(m(1.0, MAX) - m(1.0, MIN)), (1.0, MAX));
    assert_eq!(parts(m(1.0, MIN) - m(1.0, MAX)), (-1.0, MAX));
}

#[test]
fn mul_exponent_sum_saturates() {
    assert_eq!(parts(m(1.0, MAX) * m(1.0, 1)), INF);
    assert_eq!(parts(m(-1.0, MAX) * m(1.0, 1)), NEG_INF);
    assert_eq!(parts(m(1.0, MIN) * m(1.0, -1)), ZERO);
    let mut x = m(1.0, MAX);
    x *= m(1.0, 1);
    assert_eq!(parts(x), INF);
}

#[test]
fn sum_saturates() {
    let total: Magnitude = [m(5.0, MAX), m(5.0, MAX), m(-1.0, 0)].into_iter().sum();
    assert_eq!(parts(total), INF);
}

#[test]
fn checked_add_edges() {
    assert_eq!(m(1.5, 3).checked_add(m(2.0, 3)).map(parts), Some((3.5, 3)));
    assert_eq!(
        m(9.0, MAX).checked_add(m(9.0, MAX - 2)).map(parts),
        Some((9.09, MAX))
    );
    assert_eq!(m(5.0, MAX).checked_add(m(5.0, MAX)), None);
    assert_eq!(
        m(2.0, MIN).checked_add(m(-1.0, MIN)).map(parts),
        Some((1.0, MIN))
    );
    assert_eq!(m(1.5, MIN).checked_add(m(-1.0, MIN)), None);
    assert_eq!(
        m(1.0, MAX).checked_add(m(1.0, -1)).map(parts),
        Some((1.0, MAX))
    );
    assert_eq!(m(7.0, 5).checked_add(m(-7.0, 5)).map(parts), Some(ZERO));
    assert_eq!(m(f64::INFINITY, 0).checked_add(m(1.0, 0)), None);
    assert_eq!(m(f64::NAN, 0).checked_add(m(1.0, 0)), None);
}

#[test]
fn checked_sub_edges() {
    assert_eq!(m(5.0, 3).checked_sub(m(2.0, 3)).map(parts), Some((3.0, 3)));
    assert_eq!(m(5.0, MAX).checked_sub(m(-5.0, MAX)), None);
    assert_eq!(m(-5.0, MAX).checked_sub(m(5.0, MAX)), None);
    assert_eq!(m(1.5, MIN).checked_sub(m(1.0, MIN)), None);
    assert_eq!(
        m(2.0, MIN).checked_sub(m(1.0, MIN)).map(parts),
        Some((1.0, MIN))
    );
    assert_eq!(m(1.0, 0).checked_sub(m(f64::INFINITY, 0)), None);
}

#[test]
fn checked_mul_edges() {
    assert_eq!(m(2.0, 3).checked_mul(m(3.0, 4)).map(parts), Some((6.0, 7)));
    assert_eq!(
        m(1.0, MAX - 1).checked_mul(m(1.0, 1)).map(parts),
        Some((1.0, MAX))
    );
    assert_eq!(m(1.0, MAX).checked_mul(m(1.0, 1)), None);
    assert_eq!(m(5.0, MAX).checked_mul(m(2.0, 0)), None);
    assert_eq!(
        m(1.0, MIN).checked_mul(m(1.0, 0)).map(parts),
        Some((1.0, MIN))
    );
    assert_eq!(m(1.0, MIN).checked_mul(m(1.0, -1)), None);
    assert_eq!(
        m(1.0, MIN).checked_mul(Magnitude::ZERO).map(parts),
        Some(ZERO)
    );
    assert_eq!(m(f64::INFINITY, 0).checked_mul(m(2.0, 0)), None);
}

#[test]
fn checked_div_edges() {
    assert_eq!(m(6.0, 7).checked_div(m(3.0, 4)).map(parts), Some((2.0, 3)));
    assert_eq!(m(1.0, 0).checked_div(Magnitude::ZERO), None);
    assert_eq!(
        m(1.0, MAX - 1).checked_div(m(1.0, -1)).map(parts),
        Some((1.0, MAX))
    );
    assert_eq!(m(1.0, MAX).checked_div(m(1.0, -1)), None);
    assert_eq!(
        m(2.0, MIN).checked_div(m(2.0, 0)).map(parts),
        Some((1.0, MIN))
    );
    assert_eq!(m(1.0, MIN).checked_div(m(2.0, 0)), None);
    assert_eq!(
        m(1.0, 0).checked_div(m(f64::INFINITY, 0)).map(parts),
        Some(ZERO)
    );
    assert_eq!(m(f64::INFINITY, 0).checked_div(m(2.0, 0)), None);
}

/// Normalized and finite, zero, or infinity with exponent 0.
fn is_canonical(x: Magnitude) -> bool {
    is_normalized(x) || (x.mantissa().is_infinite() && x.exponent() == 0)
}

/// Any finite f64 as a mantissa, from subnormals up to `f64::MAX`.
fn finite_mantissa() -> impl Strategy<Value = f64> {
    use proptest::num::f64::{NEGATIVE, NORMAL, POSITIVE, SUBNORMAL, ZERO};
    POSITIVE | NEGATIVE | NORMAL | SUBNORMAL | ZERO
}

fn any_magnitude() -> impl Strategy<Value = Magnitude> {
    (finite_mantissa(), any::<i32>()).prop_map(|(m, e)| Magnitude::new(m, e))
}

/// The checked result is the operator's result, or `None` exactly when the
/// operator saturated to infinity or zero.
fn agrees(checked: Option<Magnitude>, plain: Magnitude) -> Result<(), TestCaseError> {
    match checked {
        Some(value) => prop_assert_eq!(parts(value), parts(plain)),
        None => prop_assert!(
            plain.mantissa().is_infinite() || plain.mantissa() == 0.0,
            "None but the operator gave {:?}",
            plain
        ),
    }
    Ok(())
}

proptest! {
    #[test]
    fn no_operation_panics_and_every_result_is_canonical(
        a in any_magnitude(),
        b in any_magnitude(),
        places in 0u32..=20,
        wild_places in any::<u32>(),
    ) {
        prop_assert!(is_canonical(a) && is_canonical(b));
        let mut results = vec![a + b, a - b, a * b, -a, a.round_mantissa(wild_places)];
        let mut assigned = a;
        assigned += b;
        assigned -= b;
        assigned *= b;
        results.push(assigned);
        results.push([a, b, a].into_iter().sum());
        if b.mantissa() != 0.0 {
            results.push(a / b);
            assigned /= b;
            results.push(assigned);
        }
        for r in results {
            prop_assert!(is_canonical(r), "{:?} and {:?} gave {:?}", a, b, r);
        }
        let _ = (a.to_scientific(places), a.to_suffix(places, SuffixSet::Standard));
        let _ = (a.to_string(), a.to_f64());
    }

    #[test]
    fn checked_methods_agree_with_the_operators(a in any_magnitude(), b in any_magnitude()) {
        agrees(a.checked_add(b), a + b)?;
        agrees(a.checked_sub(b), a - b)?;
        agrees(a.checked_mul(b), a * b)?;
        if b.mantissa() != 0.0 {
            agrees(a.checked_div(b), a / b)?;
        }
    }

    #[test]
    fn checked_methods_succeed_well_inside_the_range(
        a in (finite_mantissa(), -1_000_000..=1_000_000i32).prop_map(|(m, e)| Magnitude::new(m, e)),
        b in (finite_mantissa(), -1_000_000..=1_000_000i32).prop_map(|(m, e)| Magnitude::new(m, e)),
    ) {
        prop_assert!(a.checked_add(b).is_some());
        prop_assert!(a.checked_sub(b).is_some());
        prop_assert!(a.checked_mul(b).is_some());
        prop_assert_eq!(a.checked_div(b).is_some(), b.mantissa() != 0.0);
    }
}
