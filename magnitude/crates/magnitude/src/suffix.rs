use std::fmt;

/// A naming scheme for the suffixes. Every set steps by powers of 1000,
/// `Binary` included.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash)]
pub enum SuffixSet {
    /// K, M, B, T, Qa, Qi, Sx, Sp.
    Standard,
    /// Ki, Mi, Gi, Ti, Pi, Ei, Zi, Yi, at powers of 1000.
    Binary,
    /// e3, e6 and so on up to e24.
    Scientific,
    /// Greek letters from alpha to theta.
    Greek,
    /// One emoji per power of 1000.
    Magical,
}

impl SuffixSet {
    /// All sets, in declaration order.
    pub const ALL: [Self; 5] = [
        Self::Standard,
        Self::Binary,
        Self::Scientific,
        Self::Greek,
        Self::Magical,
    ];
}

/// Prints the lowercase name of the set, such as `standard`.
impl fmt::Display for SuffixSet {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        let name = match self {
            Self::Standard => "standard",
            Self::Binary => "binary",
            Self::Scientific => "scientific",
            Self::Greek => "greek",
            Self::Magical => "magical",
        };
        f.write_str(name)
    }
}

/// A coarse stage of progression, see [`Suffix::tier`].
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash)]
pub enum SuffixTier {
    /// Up to the thousands.
    Early,
    /// Millions and billions.
    Mid,
    /// Trillions and quadrillions.
    Late,
    /// Quintillions and up.
    Endgame,
}

impl SuffixTier {
    /// All tiers, in declaration order.
    pub const ALL: [Self; 4] = [Self::Early, Self::Mid, Self::Late, Self::Endgame];
}

/// Prints the lowercase name of the tier, such as `early`.
impl fmt::Display for SuffixTier {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        let name = match self {
            Self::Early => "early",
            Self::Mid => "mid",
            Self::Late => "late",
            Self::Endgame => "endgame",
        };
        f.write_str(name)
    }
}

/// A power of 1000, from `Empty` (1, no suffix) to `Yotta` (1e24).
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash)]
pub enum Suffix {
    /// 1, shown with no suffix.
    Empty,
    /// 1e3.
    Kilo,
    /// 1e6.
    Mega,
    /// 1e9.
    Giga,
    /// 1e12.
    Tera,
    /// 1e15.
    Peta,
    /// 1e18.
    Exa,
    /// 1e21.
    Zetta,
    /// 1e24.
    Yotta,
}

impl Suffix {
    /// All suffixes, in ascending order. The suffix at index `i` stands for
    /// `10^(3 * i)`.
    pub const ALL: [Self; 9] = [
        Self::Empty,
        Self::Kilo,
        Self::Mega,
        Self::Giga,
        Self::Tera,
        Self::Peta,
        Self::Exa,
        Self::Zetta,
        Self::Yotta,
    ];

    /// Returns the power of ten this suffix stands for: 0 for `Empty`, 3 for
    /// `Kilo`, up to 24 for `Yotta`.
    pub const fn exponent(self) -> i32 {
        match self {
            Self::Empty => 0,
            Self::Kilo => 3,
            Self::Mega => 6,
            Self::Giga => 9,
            Self::Tera => 12,
            Self::Peta => 15,
            Self::Exa => 18,
            Self::Zetta => 21,
            Self::Yotta => 24,
        }
    }

    /// Returns the text for this suffix in `set`. `Empty` is the empty
    /// string in every set.
    pub const fn symbol(self, set: SuffixSet) -> &'static str {
        match set {
            SuffixSet::Standard => match self {
                Self::Empty => "",
                Self::Kilo => "K",
                Self::Mega => "M",
                Self::Giga => "B",
                Self::Tera => "T",
                Self::Peta => "Qa",
                Self::Exa => "Qi",
                Self::Zetta => "Sx",
                Self::Yotta => "Sp",
            },
            SuffixSet::Binary => match self {
                Self::Empty => "",
                Self::Kilo => "Ki",
                Self::Mega => "Mi",
                Self::Giga => "Gi",
                Self::Tera => "Ti",
                Self::Peta => "Pi",
                Self::Exa => "Ei",
                Self::Zetta => "Zi",
                Self::Yotta => "Yi",
            },
            SuffixSet::Scientific => match self {
                Self::Empty => "",
                Self::Kilo => "e3",
                Self::Mega => "e6",
                Self::Giga => "e9",
                Self::Tera => "e12",
                Self::Peta => "e15",
                Self::Exa => "e18",
                Self::Zetta => "e21",
                Self::Yotta => "e24",
            },
            SuffixSet::Greek => match self {
                Self::Empty => "",
                Self::Kilo => "α",  // alpha
                Self::Mega => "β",  // beta
                Self::Giga => "γ",  // gamma
                Self::Tera => "δ",  // delta
                Self::Peta => "ε",  // epsilon
                Self::Exa => "ζ",   // zeta
                Self::Zetta => "η", // eta
                Self::Yotta => "θ", // theta
            },
            SuffixSet::Magical => match self {
                Self::Empty => "",
                Self::Kilo => "✨",
                Self::Mega => "🌟",
                Self::Giga => "💫",
                Self::Tera => "🌌",
                Self::Peta => "⚡",
                Self::Exa => "🔮",
                Self::Zetta => "🎇",
                Self::Yotta => "🌠",
            },
        }
    }

    /// Returns the progression tier of this suffix, two suffixes per tier,
    /// with everything from `Exa` up in `Endgame`.
    pub const fn tier(self) -> SuffixTier {
        match self {
            Self::Empty | Self::Kilo => SuffixTier::Early,
            Self::Mega | Self::Giga => SuffixTier::Mid,
            Self::Tera | Self::Peta => SuffixTier::Late,
            Self::Exa | Self::Zetta | Self::Yotta => SuffixTier::Endgame,
        }
    }

    /// Returns the English short-scale name of the power of 1000, from
    /// "Thousand" for `Kilo` to "Septillion" for `Yotta`, with "Billion" for
    /// 1e9. `Empty` has no name and returns the empty string.
    pub const fn full_name(self) -> &'static str {
        match self {
            Self::Empty => "",
            Self::Kilo => "Thousand",
            Self::Mega => "Million",
            Self::Giga => "Billion",
            Self::Tera => "Trillion",
            Self::Peta => "Quadrillion",
            Self::Exa => "Quintillion",
            Self::Zetta => "Sextillion",
            Self::Yotta => "Septillion",
        }
    }
}

/// Prints the `Standard` symbol, such as `K`.
impl fmt::Display for Suffix {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(self.symbol(SuffixSet::Standard))
    }
}
