#![allow(dead_code, reason = "each test crate uses a different subset")]

use std::sync::mpsc;
use std::thread;
use std::time::Duration;

use magnitude::Magnitude;

pub fn parts(m: Magnitude) -> (f64, i32) {
    (m.mantissa(), m.exponent())
}

pub fn mantissa(m: Magnitude) -> f64 {
    parts(m).0
}

pub fn exponent(m: Magnitude) -> i32 {
    parts(m).1
}

pub fn is_normalized(m: Magnitude) -> bool {
    let (mant, exp) = parts(m);
    if mant == 0.0 {
        exp == 0
    } else {
        (1.0..10.0).contains(&mant.abs())
    }
}

pub fn value_at(m: Magnitude, reference_exponent: i32) -> f64 {
    let (mant, exp) = parts(m);
    if mant == 0.0 {
        return 0.0;
    }
    let shift = i64::from(exp) - i64::from(reference_exponent);
    if shift < -400 {
        return 0.0;
    }
    mant * 10f64.powi(i32::try_from(shift).expect("shift fits in i32"))
}

pub fn value(m: Magnitude) -> f64 {
    value_at(m, 0)
}

pub fn scale_exponent(values: &[Magnitude]) -> i32 {
    values
        .iter()
        .filter(|m| mantissa(**m) != 0.0)
        .map(|m| exponent(*m))
        .max()
        .unwrap_or(0)
}

pub fn close_relative_to(
    actual: Magnitude,
    expected: Magnitude,
    scale: &[Magnitude],
    rel: f64,
) -> bool {
    let reference = scale_exponent(scale);
    let diff = (value_at(actual, reference) - value_at(expected, reference)).abs();
    let bound = scale
        .iter()
        .map(|m| value_at(*m, reference).abs())
        .fold(0.0, f64::max);
    diff <= rel * bound
}

pub fn close(actual: Magnitude, expected: Magnitude, rel: f64) -> bool {
    close_relative_to(actual, expected, &[actual, expected], rel)
}

pub fn rel_close(actual: f64, expected: f64, rel: f64) -> bool {
    (actual - expected).abs() <= rel * actual.abs().max(expected.abs())
}

pub fn finishes_within<T: Send + 'static>(
    limit: Duration,
    f: impl FnOnce() -> T + Send + 'static,
) -> Option<T> {
    let (tx, rx) = mpsc::channel();
    thread::spawn(move || {
        let _ = tx.send(f());
    });
    rx.recv_timeout(limit).ok()
}
