mod common;

use common::{close, is_normalized, parts};
use magnitude::Magnitude;

fn m(mantissa: f64, exponent: i32) -> Magnitude {
    Magnitude::new(mantissa, exponent)
}

fn zero() -> Magnitude {
    Magnitude::new(0.0, 0)
}

#[test]
fn add_same_exponent() {
    assert_eq!(parts(m(1.5, 3) + m(2.0, 3)), (3.5, 3));
}

#[test]
fn add_carries_into_next_exponent() {
    assert_eq!(parts(m(6.0, 3) + m(5.0, 3)), (1.1, 4));
}

#[test]
fn add_different_exponents() {
    assert!(close(m(1.0, 3) + m(5.0, 1), m(1.05, 3), 1e-15));
    assert!(close(m(5.0, 1) + m(1.0, 3), m(1.05, 3), 1e-15));
}

#[test]
fn add_zero_is_identity() {
    let x = m(4.2, 17);
    assert_eq!(parts(x + zero()), parts(x));
    assert_eq!(parts(zero() + x), parts(x));
    assert_eq!(parts(zero() + zero()), (0.0, 0));
}

#[test]
fn add_negative_numbers() {
    assert_eq!(parts(m(-1.5, 3) + m(-2.0, 3)), (-3.5, 3));
    assert!(close(m(1.0, 3) + m(-1.0, 2), m(9.0, 2), 1e-15));
}

#[test]
fn add_opposites_gives_canonical_zero() {
    assert_eq!(parts(m(7.5, 12) + m(-7.5, 12)), (0.0, 0));
}

#[test]
fn add_cancellation_renormalizes_downwards() {
    let r = m(1.0001, 4) + m(-1.0, 4);
    assert!(is_normalized(r));
    assert!(close(r, m(1.0, 0), 1e-9));
}

#[test]
fn add_ignores_operand_more_than_twenty_orders_smaller() {
    assert_eq!(parts(m(1.0, 30) + m(9.0, 9)), (1.0, 30));
    assert_eq!(parts(m(9.0, 9) + m(1.0, 30)), (1.0, 30));
}

#[test]
fn add_within_twenty_orders_rounds_in_f64() {
    let r = m(1.0, 10) + m(1.0, 0);
    assert!(close(r, m(1.0000000001, 10), 1e-15));
    let r = m(1.0, 20) + m(1.0, 0);
    assert_eq!(parts(r), (1.0, 20));
}

#[test]
fn add_huge_and_tiny_exponents() {
    assert_eq!(
        parts(m(1.0, 1_000_000) + m(1.0, -1_000_000)),
        (1.0, 1_000_000)
    );
    assert_eq!(parts(m(2.0, -500) + m(3.0, -500)), (5.0, -500));
}

#[test]
fn add_with_nan_is_nan() {
    assert!(parts(m(f64::NAN, 0) + m(1.0, 0)).0.is_nan());
    assert!(parts(m(1.0, 0) + m(f64::NAN, 0)).0.is_nan());
}

#[test]
fn add_with_infinity_is_infinity_at_any_size() {
    let inf = m(f64::INFINITY, 0);
    assert_eq!(parts(inf + m(1.0, 30)), (f64::INFINITY, 0));
    assert_eq!(parts(m(1.0, 30) + inf), (f64::INFINITY, 0));
    assert_eq!(parts(m(1.0, -30) - inf), (f64::NEG_INFINITY, 0));
    assert!(parts(inf - inf).0.is_nan());
}

#[test]
fn add_with_nan_is_nan_at_any_size() {
    assert!(parts(m(f64::NAN, 0) + m(1.0, 30)).0.is_nan());
    assert!(parts(m(1.0, 30) + m(f64::NAN, 0)).0.is_nan());
}

#[test]
fn infinite_results_have_exponent_zero() {
    let inf = m(f64::INFINITY, 0);
    assert_eq!(parts(inf * m(5.0, 100)), (f64::INFINITY, 0));
    assert_eq!(parts(m(-5.0, 100) * inf), (f64::NEG_INFINITY, 0));
    assert_eq!(parts(inf / m(5.0, -100)), (f64::INFINITY, 0));
    assert_eq!(parts(m(5.0, 100) / inf), (0.0, 0));
    assert_eq!(parts(-inf), (f64::NEG_INFINITY, 0));
    assert!(parts(inf * Magnitude::ZERO).0.is_nan());
}

#[test]
fn add_assign_matches_add() {
    let mut x = m(1.5, 3);
    x += m(2.5, 2);
    assert_eq!(parts(x), parts(m(1.5, 3) + m(2.5, 2)));
}

#[test]
fn add_assign_accumulates_an_idle_tick_loop() {
    let mut total = zero();
    for _ in 0..1000 {
        total += Magnitude::from_f64(0.1);
    }
    assert!(close(total, m(1.0, 2), 1e-12));
}

#[test]
fn sub_basic() {
    assert!(close(m(5.0, 3) - m(2.0, 3), m(3.0, 3), 1e-15));
    assert!(close(m(1.0, 3) - m(1.0, 0), m(9.99, 2), 1e-15));
}

#[test]
fn sub_going_negative() {
    assert!(close(m(1.0, 0) - m(1.0, 3), m(-9.99, 2), 1e-15));
}

#[test]
fn sub_self_is_zero() {
    let x = m(2.71, 88);
    assert_eq!(parts(x - x), (0.0, 0));
}

#[test]
fn sub_zero_and_from_zero() {
    let x = m(3.0, 5);
    assert_eq!(parts(x - zero()), parts(x));
    assert_eq!(parts(zero() - x), (-3.0, 5));
}

#[test]
fn sub_ignores_operand_more_than_twenty_orders_smaller() {
    assert_eq!(parts(m(1.0, 30) - m(1.0, 0)), (1.0, 30));
    assert_eq!(parts(m(1.0, 0) - m(1.0, 30)), (-1.0, 30));
}

#[test]
fn mul_basic() {
    assert_eq!(parts(m(2.0, 3) * m(3.0, 4)), (6.0, 7));
    assert_eq!(parts(m(5.0, 3) * m(4.0, 2)), (2.0, 6));
}

#[test]
fn mul_signs() {
    assert_eq!(parts(m(-2.0, 1) * m(3.0, 1)), (-6.0, 2));
    assert_eq!(parts(m(-2.0, 1) * m(-3.0, 1)), (6.0, 2));
}

#[test]
fn mul_by_zero_is_zero() {
    assert_eq!(parts(m(5.0, 100) * zero()).0, 0.0);
    assert_eq!(parts(m(5.0, 100) * zero()).1, 0);
}

#[test]
fn mul_large_and_small_exponents() {
    assert_eq!(parts(m(2.0, 1_000_000) * m(3.0, -999_990)), (6.0, 10));
    assert_eq!(parts(m(1.0, 500) * m(1.0, 500)), (1.0, 1000));
}

#[test]
fn div_basic() {
    assert_eq!(parts(m(6.0, 7) / m(3.0, 4)), (2.0, 3));
    assert_eq!(parts(m(1.0, 0) / m(4.0, 0)), (2.5, -1));
}

#[test]
fn div_signs() {
    assert_eq!(parts(m(-6.0, 2) / m(3.0, 1)), (-2.0, 1));
    assert_eq!(parts(m(-6.0, 2) / m(-3.0, 1)), (2.0, 1));
}

#[test]
fn div_zero_numerator() {
    assert_eq!(parts(zero() / m(3.0, 9)), (0.0, 0));
}

#[test]
#[should_panic(expected = "attempt to divide by zero")]
fn div_by_zero_panics() {
    let _ = m(1.0, 0) / zero();
}

#[test]
fn div_by_nan_is_nan() {
    assert!(parts(m(1.0, 0) / m(f64::NAN, 0)).0.is_nan());
}

#[test]
fn div_extreme_exponents() {
    assert_eq!(
        parts(m(1.0, -1_000_000) / m(1.0, 1_000_000)),
        (1.0, -2_000_000)
    );
}

#[test]
fn neg_flips_the_sign() {
    assert_eq!(parts(-m(1.5, 3)), (-1.5, 3));
    assert_eq!(parts(-m(-2.0, -4)), (2.0, -4));
    assert_eq!(parts(-zero()).1, 0);
    assert_eq!(-zero(), zero());
    assert!(parts(-m(f64::NAN, 0)).0.is_nan());
}

#[test]
fn neg_then_add_is_sub() {
    let (a, b) = (m(1.0, 3), m(2.5, 2));
    assert_eq!(parts(a + -b), parts(a - b));
}

#[test]
fn sub_assign_matches_sub() {
    let mut x = m(1.5, 3);
    x -= m(2.5, 2);
    assert_eq!(parts(x), parts(m(1.5, 3) - m(2.5, 2)));
}

#[test]
fn mul_assign_matches_mul() {
    let mut x = m(1.5, 3);
    x *= m(4.0, 2);
    assert_eq!(parts(x), (6.0, 5));
}

#[test]
fn div_assign_matches_div() {
    let mut x = m(6.0, 7);
    x /= m(3.0, 4);
    assert_eq!(parts(x), (2.0, 3));
}

#[test]
#[should_panic(expected = "attempt to divide by zero")]
fn div_assign_by_zero_panics() {
    let mut x = m(1.0, 0);
    x /= zero();
}

#[test]
fn checked_div_divides() {
    assert_eq!(m(6.0, 7).checked_div(m(3.0, 4)).map(parts), Some((2.0, 3)));
    assert_eq!(zero().checked_div(m(3.0, 9)).map(parts), Some((0.0, 0)));
}

#[test]
fn checked_div_by_zero_is_none() {
    assert_eq!(m(1.0, 0).checked_div(zero()), None);
    assert_eq!(m(1.0, 0).checked_div(m(-0.0, 0)), None);
    assert_eq!(zero().checked_div(zero()), None);
}

#[test]
fn checked_div_by_nan_is_none() {
    assert_eq!(m(1.0, 0).checked_div(m(f64::NAN, 0)), None);
}

#[test]
fn sum_adds_from_zero() {
    let values = [m(1.5, 3), m(2.5, 2), m(-1.0, 0)];
    let total: Magnitude = values.into_iter().sum();
    assert_eq!(parts(total), parts(m(1.5, 3) + m(2.5, 2) + m(-1.0, 0)));
}

#[test]
fn sum_of_nothing_is_zero() {
    let total: Magnitude = std::iter::empty().sum();
    assert_eq!(parts(total), (0.0, 0));
}
