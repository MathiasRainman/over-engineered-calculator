mod common;

use magnitude::{Magnitude, SuffixSet};

fn m(mantissa: f64, exponent: i32) -> Magnitude {
    Magnitude::new(mantissa, exponent)
}

#[test]
fn scientific_basic() {
    assert_eq!(m(1.5, 3).to_scientific(2), "1.50e3");
    assert_eq!(m(-2.25, -7).to_scientific(1), "-2.2e-7");
    assert_eq!(m(1.0, 1_000_000).to_scientific(0), "1e1000000");
}

#[test]
fn scientific_zero() {
    assert_eq!(m(0.0, 0).to_scientific(2), "0.00e0");
}

#[test]
fn scientific_rounds_mantissa() {
    assert_eq!(m(1.23456, 4).to_scientific(3), "1.235e4");
    assert_eq!(m(1.23449, 4).to_scientific(3), "1.234e4");
}

#[test]
fn scientific_rounding_carry() {
    assert_eq!(m(9.9996, 5).to_scientific(3), "1.000e6");
    assert_eq!(m(9.96, 0).to_scientific(1), "1.0e1");
}

#[test]
fn scientific_nan() {
    assert_eq!(m(f64::NAN, 0).to_scientific(2), "NaN");
}

#[test]
fn scientific_infinity() {
    assert_eq!(m(f64::INFINITY, 0).to_scientific(2), "inf");
    assert_eq!(m(f64::NEG_INFINITY, 0).to_scientific(0), "-inf");
}

#[test]
fn suffix_zero() {
    assert_eq!(m(0.0, 0).to_suffix(3, SuffixSet::Standard), "0");
    assert_eq!(m(-0.0, 0).to_suffix(3, SuffixSet::Standard), "0");
}

#[test]
fn suffix_below_one_thousand() {
    assert_eq!(m(1.0, 0).to_suffix(3, SuffixSet::Standard), "1.000");
    assert_eq!(m(1.234, 2).to_suffix(2, SuffixSet::Standard), "123.40");
    assert_eq!(m(-9.99, 2).to_suffix(1, SuffixSet::Standard), "-999.0");
}

#[test]
fn suffix_each_standard_tier() {
    let expected = ["", "K", "M", "B", "T", "Qa", "Qi", "Sx", "Sp"];
    for (i, s) in expected.iter().enumerate() {
        let e = i32::try_from(i * 3).unwrap();
        assert_eq!(
            m(1.5, e).to_suffix(3, SuffixSet::Standard),
            format!("1.500{s}")
        );
        assert_eq!(
            m(1.5, e + 1).to_suffix(3, SuffixSet::Standard),
            format!("15.000{s}")
        );
        assert_eq!(
            m(1.5, e + 2).to_suffix(3, SuffixSet::Standard),
            format!("150.000{s}")
        );
    }
}

#[test]
fn suffix_every_set() {
    let table = [
        (
            SuffixSet::Standard,
            ["", "K", "M", "B", "T", "Qa", "Qi", "Sx", "Sp"],
        ),
        (
            SuffixSet::Binary,
            ["", "Ki", "Mi", "Gi", "Ti", "Pi", "Ei", "Zi", "Yi"],
        ),
        (
            SuffixSet::Scientific,
            ["", "e3", "e6", "e9", "e12", "e15", "e18", "e21", "e24"],
        ),
        (
            SuffixSet::Greek,
            ["", "α", "β", "γ", "δ", "ε", "ζ", "η", "θ"],
        ),
        (
            SuffixSet::Magical,
            ["", "✨", "🌟", "💫", "🌌", "⚡", "🔮", "🎇", "🌠"],
        ),
    ];
    for (set, suffixes) in table {
        for (i, s) in suffixes.iter().enumerate() {
            let e = i32::try_from(i * 3 + 1).unwrap();
            assert_eq!(
                m(-2.5, e).to_suffix(2, set),
                format!("-25.00{s}"),
                "{set} tier {i}"
            );
        }
    }
}

#[test]
fn suffix_zero_decimal_places() {
    assert_eq!(m(1.5, 3).to_suffix(0, SuffixSet::Standard), "2K");
    assert_eq!(m(2.5, 3).to_suffix(0, SuffixSet::Standard), "2K");
}

#[test]
fn suffix_rounding_carry_moves_to_next_suffix() {
    assert_eq!(m(9.999996, 2).to_suffix(3, SuffixSet::Standard), "1.000K");
    assert_eq!(m(9.9996, 5).to_suffix(1, SuffixSet::Standard), "1.0M");
}

#[test]
fn suffix_fractions_one_and_two_places_down() {
    assert_eq!(m(5.0, -1).to_suffix(3, SuffixSet::Standard), "0.500");
    assert_eq!(m(5.0, -2).to_suffix(3, SuffixSet::Standard), "0.050");
}

#[test]
fn suffix_small_fractions() {
    assert_eq!(m(5.0, -4).to_suffix(3, SuffixSet::Standard), "0.001");
    assert_eq!(m(5.0, -3).to_suffix(3, SuffixSet::Standard), "0.005");
    assert_eq!(m(5.0, -9).to_suffix(3, SuffixSet::Standard), "0.000");
}

#[test]
fn suffix_negative_fraction_rounding_to_zero_has_no_sign() {
    assert_eq!(m(-5.0, -9).to_suffix(3, SuffixSet::Standard), "0.000");
    assert_eq!(m(-4.0, -1).to_suffix(0, SuffixSet::Standard), "0");
    assert_eq!(m(-5.0, -3).to_suffix(3, SuffixSet::Standard), "-0.005");
    assert_eq!(m(-6.0, -1).to_suffix(0, SuffixSet::Standard), "-1");
}

#[test]
fn suffix_beyond_last_tier_is_scientific() {
    assert_eq!(m(1.0, 27).to_suffix(3, SuffixSet::Standard), "1.000e27");
    assert_eq!(m(1.0, 30).to_suffix(0, SuffixSet::Standard), "1e30");
    assert_eq!(m(-2.5, 100).to_suffix(2, SuffixSet::Greek), "-2.50e100");
    assert_eq!(m(9.99, 26).to_suffix(1, SuffixSet::Standard), "999.0Sp");
}

#[test]
fn suffix_nan() {
    assert_eq!(m(f64::NAN, 0).to_suffix(2, SuffixSet::Standard), "NaN");
}

#[test]
fn infinity_prints_as_inf_at_any_exponent() {
    for e in [0, 3, 30, -5] {
        assert_eq!(m(f64::INFINITY, e).to_string(), "inf");
        assert_eq!(m(f64::NEG_INFINITY, e).to_string(), "-inf");
    }
    assert_eq!(
        (m(f64::INFINITY, 0) * m(1.0, 3)).to_suffix(1, SuffixSet::Greek),
        "inf"
    );
}

#[test]
fn display_honours_width_fill_and_alignment() {
    let x = m(1.5, 3);
    assert_eq!(format!("{x:>10}"), "    1.500K");
    assert_eq!(format!("{x:<8}|"), "1.500K  |");
    assert_eq!(format!("{x:*^10}"), "**1.500K**");
    assert_eq!(format!("{x:3}"), "1.500K");
    assert_eq!(format!("{:>5}", m(0.0, 0)), "    0");
}

#[test]
fn display_precision_cuts_the_text() {
    assert_eq!(format!("{:.3}", m(1.5, 3)), "1.5");
}

#[test]
fn display_uses_standard_suffix_with_three_places() {
    assert_eq!(m(1.5, 3).to_string(), "1.500K");
    assert_eq!(m(-1.2345, 7).to_string(), "-12.345M");
    assert_eq!(m(0.0, 0).to_string(), "0");
    assert_eq!(format!("{}", m(7.0, 0)), "7.000");
}
