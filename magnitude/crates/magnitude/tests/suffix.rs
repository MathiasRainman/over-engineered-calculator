mod common;

use magnitude::{Suffix, SuffixSet, SuffixTier};

#[test]
fn variants_are_in_ascending_order() {
    let values: Vec<&str> = Suffix::ALL
        .iter()
        .map(|s| s.symbol(SuffixSet::Standard))
        .collect();
    assert_eq!(values, ["", "K", "M", "B", "T", "Qa", "Qi", "Sx", "Sp"]);
}

#[test]
fn display_is_the_standard_symbol() {
    for s in Suffix::ALL {
        assert_eq!(s.to_string(), s.symbol(SuffixSet::Standard));
    }
}

#[test]
fn exponents_step_by_three() {
    let exponents: Vec<i32> = Suffix::ALL.iter().map(|s| s.exponent()).collect();
    assert_eq!(exponents, [0, 3, 6, 9, 12, 15, 18, 21, 24]);
}

#[test]
fn every_set_has_nine_distinct_suffixes_with_empty_base() {
    for set in SuffixSet::ALL {
        let mapped: Vec<&str> = Suffix::ALL.iter().map(|s| s.symbol(set)).collect();
        assert_eq!(mapped.len(), 9);
        assert_eq!(mapped[0], "", "{set}");
        for (i, a) in mapped.iter().enumerate() {
            assert!(!a.is_empty() || i == 0, "{set}: tier {i} is empty");
            for b in &mapped[i + 1..] {
                assert_ne!(a, b, "{set}: duplicate suffix");
            }
        }
    }
}

#[test]
fn no_suffix_starts_with_a_number_character() {
    for set in SuffixSet::ALL {
        for s in Suffix::ALL {
            let text = s.symbol(set);
            if let Some(c) = text.chars().next() {
                assert!(!c.is_numeric() && c != '.' && c != '-', "{set}: {text}");
            }
        }
    }
}

#[test]
fn sets_map_to_expected_strings() {
    assert_eq!(Suffix::Giga.symbol(SuffixSet::Binary), "Gi");
    assert_eq!(Suffix::Yotta.symbol(SuffixSet::Scientific), "e24");
    assert_eq!(Suffix::Tera.symbol(SuffixSet::Greek), "δ");
    assert_eq!(Suffix::Peta.symbol(SuffixSet::Magical), "⚡");
}

#[test]
fn tiers() {
    let expected = [
        (Suffix::Empty, SuffixTier::Early),
        (Suffix::Kilo, SuffixTier::Early),
        (Suffix::Mega, SuffixTier::Mid),
        (Suffix::Giga, SuffixTier::Mid),
        (Suffix::Tera, SuffixTier::Late),
        (Suffix::Peta, SuffixTier::Late),
        (Suffix::Exa, SuffixTier::Endgame),
        (Suffix::Zetta, SuffixTier::Endgame),
        (Suffix::Yotta, SuffixTier::Endgame),
    ];
    for (suffix, tier) in expected {
        assert_eq!(suffix.tier(), tier, "{suffix}");
    }
}

#[test]
fn full_names() {
    let names: Vec<&str> = Suffix::ALL.iter().map(|s| s.full_name()).collect();
    assert_eq!(
        names,
        [
            "",
            "Thousand",
            "Million",
            "Billion",
            "Trillion",
            "Quadrillion",
            "Quintillion",
            "Sextillion",
            "Septillion"
        ]
    );
}

#[test]
fn display() {
    assert_eq!(SuffixSet::Greek.to_string(), "greek");
    assert_eq!(SuffixTier::Late.to_string(), "late");
    assert_eq!(Suffix::Mega.to_string(), "M");
    assert_eq!(Suffix::Empty.to_string(), "");
}

#[test]
fn display_of_every_set_and_tier() {
    let sets: Vec<String> = SuffixSet::ALL.iter().map(|s| s.to_string()).collect();
    assert_eq!(
        sets,
        ["standard", "binary", "scientific", "greek", "magical"]
    );
    let tiers: Vec<String> = SuffixTier::ALL.iter().map(|t| t.to_string()).collect();
    assert_eq!(tiers, ["early", "mid", "late", "endgame"]);
}
