mod common;

use std::time::Duration;

use common::{close, finishes_within, parts};
use magnitude::{Magnitude, ParseMagnitudeError, Suffix, SuffixSet};

fn parse(s: &str) -> Result<Magnitude, ParseMagnitudeError> {
    Magnitude::from_suffix_str(s, SuffixSet::Standard)
}

fn m(mantissa: f64, exponent: i32) -> Magnitude {
    Magnitude::new(mantissa, exponent)
}

#[test]
fn plain_numbers() {
    assert_eq!(parts(parse("1").unwrap()), (1.0, 0));
    assert_eq!(parts(parse("1500").unwrap()), (1.5, 3));
    assert_eq!(parts(parse("0.25").unwrap()), (2.5, -1));
    assert_eq!(parts(parse("-42").unwrap()), (-4.2, 1));
    assert_eq!(parts(parse(".5").unwrap()), (5.0, -1));
    assert_eq!(parts(parse("2.").unwrap()), (2.0, 0));
}

#[test]
fn zero_with_and_without_suffix() {
    assert_eq!(parts(parse("0").unwrap()), (0.0, 0));
    assert_eq!(parts(parse("0K").unwrap()), (0.0, 0));
    assert_eq!(parts(parse("-0.0Sp").unwrap()).1, 0);
}

#[test]
fn every_standard_suffix() {
    for (i, s) in ["", "K", "M", "B", "T", "Qa", "Qi", "Sx", "Sp"]
        .iter()
        .enumerate()
    {
        let e = i32::try_from(i * 3).unwrap();
        assert_eq!(
            parts(parse(&format!("1.5{s}")).unwrap()),
            (1.5, e),
            "suffix {s:?}"
        );
    }
}

#[test]
fn every_suffix_in_every_set() {
    for set in SuffixSet::ALL {
        for (i, suffix) in Suffix::ALL.iter().enumerate() {
            let text = format!("-12.5{}", suffix.symbol(set));
            let e = i32::try_from(i * 3 + 1).unwrap();
            let got = Magnitude::from_suffix_str(&text, set).unwrap();
            assert!(close(got, m(-1.25, e), 1e-15), "{set}: {text} -> {got:?}");
        }
    }
}

#[test]
fn mantissa_above_one_thousand_with_suffix() {
    assert!(close(parse("2500K").unwrap(), m(2.5, 6), 1e-15));
    assert!(close(parse("1000000Sp").unwrap(), m(1.0, 30), 1e-15));
}

#[test]
fn whitespace_between_number_and_suffix() {
    assert_eq!(parts(parse("1.5 K").unwrap()), (1.5, 3));
    assert_eq!(parts(parse("1.5K ").unwrap()), (1.5, 3));
    assert_eq!(parts(parse("7 ").unwrap()), (7.0, 0));
}

#[test]
fn leading_and_trailing_whitespace_is_trimmed() {
    assert_eq!(parts(parse(" 1.5K").unwrap()), (1.5, 3));
    assert_eq!(parts(parse("\t1.5 K\n").unwrap()), (1.5, 3));
    assert_eq!(parts(parse("  -7  ").unwrap()), (-7.0, 0));
    assert_eq!(" 1.5K ".parse::<Magnitude>().map(parts), Ok((1.5, 3)));
}

#[test]
fn whitespace_only_is_no_number() {
    assert!(matches!(
        parse("   "),
        Err(ParseMagnitudeError::NoNumberPart)
    ));
    assert!(matches!(
        parse(" K"),
        Err(ParseMagnitudeError::NoNumberPart)
    ));
}

#[test]
fn whitespace_inside_the_number_is_not_ignored() {
    assert!(matches!(
        parse("- 1"),
        Err(ParseMagnitudeError::InvalidNumber(n)) if n == "-"
    ));
    assert!(matches!(
        parse("1 5"),
        Err(ParseMagnitudeError::UnknownSuffix(s)) if s == "5"
    ));
}

#[test]
fn empty_input_is_no_number() {
    assert!(matches!(parse(""), Err(ParseMagnitudeError::NoNumberPart)));
}

#[test]
fn suffix_only_is_no_number() {
    assert!(matches!(parse("K"), Err(ParseMagnitudeError::NoNumberPart)));
    assert!(matches!(
        parse("NaN"),
        Err(ParseMagnitudeError::NoNumberPart)
    ));
    assert!(matches!(
        parse("inf"),
        Err(ParseMagnitudeError::NoNumberPart)
    ));
}

#[test]
fn malformed_numbers_are_invalid_number() {
    for bad in [".", "-", "1.2.3", "1-2", "--1", "-.", "1..5K"] {
        match parse(bad) {
            Err(ParseMagnitudeError::InvalidNumber(n)) => {
                assert!(bad.starts_with(&n), "{bad}: {n}")
            }
            other => panic!("{bad:?} gave {other:?}"),
        }
    }
}

#[test]
fn unknown_suffixes() {
    for (input, suffix) in [
        ("1.5k", "k"),
        ("1.5KK", "KK"),
        ("1e3", "e3"),
        ("1.5X", "X"),
        ("2 Ki", "Ki"),
    ] {
        match parse(input) {
            Err(ParseMagnitudeError::UnknownSuffix(s)) => assert_eq!(s, suffix, "{input}"),
            other => panic!("{input:?} gave {other:?}"),
        }
    }
}

#[test]
fn only_ascii_digits_are_the_number() {
    for (input, suffix) in [
        ("1\u{663}", "\u{663}"),
        ("2\u{bd}K", "\u{bd}K"),
        ("\u{663}", ""),
    ] {
        match parse(input) {
            Err(ParseMagnitudeError::UnknownSuffix(s)) => assert_eq!(s, suffix, "{input}"),
            Err(ParseMagnitudeError::NoNumberPart) => assert!(suffix.is_empty(), "{input}"),
            other => panic!("{input:?} gave {other:?}"),
        }
    }
}

#[test]
fn suffix_from_another_set_is_rejected() {
    assert!(matches!(
        Magnitude::from_suffix_str("1.5K", SuffixSet::Greek),
        Err(ParseMagnitudeError::UnknownSuffix(_))
    ));
    assert!(matches!(
        Magnitude::from_suffix_str("1.5α", SuffixSet::Standard),
        Err(ParseMagnitudeError::UnknownSuffix(_))
    ));
}

#[test]
fn scientific_set_accepts_only_multiples_of_three() {
    assert_eq!(
        parts(Magnitude::from_suffix_str("1.5e3", SuffixSet::Scientific).unwrap()),
        (1.5, 3)
    );
    assert!(matches!(
        Magnitude::from_suffix_str("1.5e4", SuffixSet::Scientific),
        Err(ParseMagnitudeError::UnknownSuffix(_))
    ));
}

#[test]
fn unicode_digits_are_rejected_not_misparsed() {
    assert!(parse("1²K").is_err());
    assert!(parse("١٢K").is_err());
}

#[test]
fn very_long_digit_string_returns() {
    let digits = format!("1{}", "0".repeat(400));
    let result = finishes_within(Duration::from_secs(2), move || {
        Magnitude::from_suffix_str(&digits, SuffixSet::Standard).map(parts)
    });
    let outcome = result.expect("from_suffix_str on a 401-digit number did not return");
    assert!(
        matches!(outcome, Err(ParseMagnitudeError::InvalidNumber(_))),
        "got {outcome:?}"
    );
}

#[test]
fn long_digit_string_within_f64_range() {
    let digits = format!("1{}", "0".repeat(300));
    assert!(close(parse(&digits).unwrap(), m(1.0, 300), 1e-14));
}

#[test]
fn from_str_uses_the_standard_set() {
    assert_eq!("1.5K".parse::<Magnitude>().map(parts), Ok((1.5, 3)));
    assert_eq!("-12.5Qa".parse::<Magnitude>(), parse("-12.5Qa"));
    assert_eq!(
        "1.5α".parse::<Magnitude>(),
        Err(ParseMagnitudeError::UnknownSuffix("α".to_string()))
    );
}

#[test]
fn from_str_gives_the_same_errors_as_from_suffix_str() {
    for input in ["", "K", "1.2.3", "1.5k", " 1K", "1e3"] {
        assert_eq!(input.parse::<Magnitude>(), parse(input), "{input:?}");
    }
}

#[test]
fn error_display_texts() {
    assert_eq!(
        ParseMagnitudeError::NoNumberPart.to_string(),
        "no number at the start of the input"
    );
    assert_eq!(
        ParseMagnitudeError::InvalidNumber("1.2.3".to_string()).to_string(),
        "invalid number \"1.2.3\""
    );
    assert_eq!(
        ParseMagnitudeError::UnknownSuffix("k".to_string()).to_string(),
        "unknown suffix \"k\""
    );
}

#[test]
fn error_is_a_std_error_and_comparable() {
    let err = parse("1.5X").unwrap_err();
    assert_eq!(
        err.clone(),
        ParseMagnitudeError::UnknownSuffix("X".to_string())
    );
    let boxed: Box<dyn std::error::Error> = Box::new(err);
    assert_eq!(boxed.to_string(), "unknown suffix \"X\"");
    assert!(boxed.source().is_none());
}
