mod common;

use std::cmp::Ordering;

use magnitude::Magnitude;

fn m(mantissa: f64, exponent: i32) -> Magnitude {
    Magnitude::new(mantissa, exponent)
}

fn zero() -> Magnitude {
    Magnitude::new(0.0, 0)
}

#[test]
fn eq_same_value() {
    assert_eq!(m(1.5, 3), m(1.5, 3));
    assert_eq!(m(1500.0, 0), m(1.5, 3));
    assert_ne!(m(1.5, 3), m(1.5, 4));
    assert_ne!(m(1.5, 3), m(-1.5, 3));
}

#[test]
fn eq_zero_ignores_sign_and_exponent() {
    assert_eq!(zero(), m(0.0, 99));
    assert_eq!(zero(), m(-0.0, 0));
    assert_ne!(zero(), m(1.0, -300));
    assert_ne!(m(1.0, -300), zero());
}

#[test]
fn eq_nan_is_never_equal() {
    let nan = m(f64::NAN, 0);
    assert_ne!(nan, nan);
}

#[test]
fn eq_from_f64_and_new_agree_on_exact_decimals() {
    assert_eq!(Magnitude::from_f64(1500.0), m(1.5, 3));
    assert_eq!(Magnitude::from_f64(250.0), m(2.5, 2));
}

#[test]
fn ord_positive_values() {
    assert!(m(1.0, 3) > m(9.0, 2));
    assert!(m(2.0, 3) > m(1.0, 3));
    assert!(m(1.0, -5) < m(1.0, -4));
    assert_eq!(m(1.0, 3).partial_cmp(&m(1.0, 3)), Some(Ordering::Equal));
}

#[test]
fn ord_zero_against_positive() {
    assert!(zero() < m(1.0, -300));
    assert!(m(1.0, -300) > zero());
    assert_eq!(zero().partial_cmp(&m(0.0, 5)), Some(Ordering::Equal));
}

#[test]
fn ord_zero_against_negative() {
    assert!(zero() > m(-5.0, 0));
    assert!(m(-5.0, 0) < zero());
}

#[test]
fn ord_negative_against_positive() {
    assert!(m(-1.0, 3) < m(1.0, 0));
    assert!(m(1.0, 0) > m(-1.0, 3));
}

#[test]
fn ord_two_negatives() {
    assert!(m(-1.0, 3) < m(-1.0, 0));
    assert!(m(-2.0, 0) < m(-1.0, 0));
}

#[test]
fn ord_negative_result_is_below_zero() {
    assert!(m(5.0, 2) - m(1.0, 3) < zero());
}

#[test]
fn ord_nan_with_same_exponent_is_unordered() {
    assert_eq!(m(f64::NAN, 0).partial_cmp(&m(1.0, 0)), None);
}

#[test]
fn ord_infinity_against_finite_values() {
    let inf = m(f64::INFINITY, 0);
    let neg_inf = m(f64::NEG_INFINITY, 0);
    for x in [m(1.0, 5), m(9.9, i32::MAX), zero(), m(-9.9, i32::MAX)] {
        assert!(inf > x, "{x:?}");
        assert!(neg_inf < x, "{x:?}");
    }
    assert!(neg_inf < inf);
}

#[test]
fn infinity_is_canonical() {
    let inf = m(f64::INFINITY, 0);
    assert_eq!(inf, m(f64::INFINITY, 7));
    assert_eq!(inf, Magnitude::from_f64(f64::INFINITY));
    assert_eq!(
        inf.partial_cmp(&m(f64::INFINITY, -3)),
        Some(Ordering::Equal)
    );
    assert_ne!(inf, m(f64::NEG_INFINITY, 0));
}

#[test]
fn ord_nan_against_infinity_is_unordered() {
    let nan = m(f64::NAN, 0);
    assert_eq!(nan.partial_cmp(&m(f64::INFINITY, 0)), None);
    assert_eq!(m(f64::NEG_INFINITY, 0).partial_cmp(&nan), None);
}

#[test]
fn ord_extreme_exponents() {
    assert!(m(1.0, i32::MAX) > m(9.9, i32::MAX - 1));
    assert!(m(1.0, i32::MIN) < m(1.0, i32::MIN + 1));
}
