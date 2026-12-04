use std::cmp::Ordering;
use std::error::Error;
use std::fmt;
use std::iter::Sum;
use std::ops::{Add, AddAssign, Div, DivAssign, Mul, MulAssign, Neg, Sub, SubAssign};
use std::str::FromStr;

use crate::suffix::{Suffix, SuffixSet};

/// Why [`Magnitude::from_suffix_str`] or [`str::parse`] rejected its input.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum ParseMagnitudeError {
    /// The input, after leading whitespace, does not start with a digit, `.`
    /// or `-`.
    NoNumberPart,
    /// The number part is not a valid number, or is too large for an `f64`.
    InvalidNumber(String),
    /// The text after the number is not a suffix of the requested set.
    UnknownSuffix(String),
}

impl fmt::Display for ParseMagnitudeError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Self::NoNumberPart => write!(f, "no number at the start of the input"),
            Self::InvalidNumber(number) => write!(f, "invalid number {number:?}"),
            Self::UnknownSuffix(suffix) => write!(f, "unknown suffix {suffix:?}"),
        }
    }
}

impl Error for ParseMagnitudeError {}

/// A number stored as `mantissa * 10^exponent`, with an `f64` mantissa and an
/// `i32` exponent.
///
/// After every constructor and operation the mantissa is either zero (with
/// exponent 0), in `1.0..10.0` by absolute value, or not finite (NaN or
/// infinity, kept as given, with exponent 0).
///
/// A result whose exponent would leave the `i32` range saturates as `f64`
/// does: above it the value becomes infinity with the sign of the mantissa,
/// below it the value becomes (positive) zero. The `checked_*` methods return
/// `None` instead.
///
/// ```
/// use magnitude::{Magnitude, SuffixSet};
///
/// let gold = Magnitude::from_f64(1500.0);
/// let cost = Magnitude::new(2.5, 2); // 250
/// let left = gold - cost;
///
/// assert_eq!(left.to_string(), "1.250K");
/// assert!(left > cost);
/// assert!(cost - gold < Magnitude::ZERO);
///
/// let parsed: Magnitude = "1.25K".parse().unwrap();
/// assert_eq!(parsed, left);
///
/// assert_eq!(Magnitude::new(5.0, -3).to_suffix(3, SuffixSet::Standard), "0.005");
/// assert_eq!(Magnitude::new(1.0, 30).to_suffix(2, SuffixSet::Standard), "1.00e30");
/// ```
#[derive(Debug, Clone, Copy, Default)]
pub struct Magnitude {
    mantissa: f64,
    exponent: i32,
}

impl Magnitude {
    /// Zero, stored as mantissa 0 and exponent 0. Same as `Magnitude::default()`.
    pub const ZERO: Self = Self {
        mantissa: 0.0,
        exponent: 0,
    };

    /// Creates `mantissa * 10^exponent` and normalizes it. A result past the
    /// exponent range saturates to infinity or zero.
    pub fn new(mantissa: f64, exponent: i32) -> Self {
        saturated(Self::normalized(mantissa, exponent.into()))
    }

    /// Converts an `f64`, taking the shortest decimal digits that read back
    /// as the same value, so 0.3 becomes 3.0e-1. Zero becomes the canonical
    /// zero; NaN and infinity become the mantissa with exponent 0.
    pub fn from_f64(value: f64) -> Self {
        if value == 0.0 {
            return Self::ZERO;
        }
        if !value.is_finite() {
            return Self::new(value, 0);
        }

        // `{:e}` prints the shortest digits that read back as `value`, such as
        // "3e-1" for 0.3. Dividing by 10^exp instead is not exact.
        let text = format!("{value:e}");
        let (mantissa, exponent) = text
            .split_once('e')
            .expect("a finite f64 prints with an exponent");
        Self::new(
            mantissa.parse().expect("mantissa is a number"),
            exponent.parse().expect("exponent is an integer"),
        )
    }

    /// Returns the mantissa: zero, in `1.0..10.0` by absolute value, or not
    /// finite.
    pub const fn mantissa(self) -> f64 {
        self.mantissa
    }

    /// Returns the power of ten the mantissa is multiplied by.
    pub const fn exponent(self) -> i32 {
        self.exponent
    }

    /// Moves the mantissa into `1.0..10.0` by absolute value and adjusts the
    /// exponent to match. Zero gets exponent 0. A NaN or infinite mantissa is
    /// left as it is and also gets exponent 0.
    ///
    /// This is the one place where the exponent range is checked. The exponent
    /// comes in as `i64`, where the sum or difference of two `i32` exponents
    /// and the steps below cannot overflow. If the result does not fit in
    /// `i32`, `Err` holds the saturated value: infinity with the sign of the
    /// mantissa above the range, zero below it.
    fn normalized(mut mantissa: f64, mut exponent: i64) -> Result<Self, Self> {
        // Neither can be scaled into 1..10: dividing infinity by 10 never
        // gets it below 10. A fixed exponent makes each one canonical.
        if mantissa == 0.0 || !mantissa.is_finite() {
            return Ok(Self {
                mantissa,
                exponent: 0,
            });
        }

        while mantissa.abs() >= 10.0 {
            mantissa /= 10.0;
            exponent += 1;
        }
        while mantissa.abs() < 1.0 {
            mantissa *= 10.0;
            exponent -= 1;
        }

        match i32::try_from(exponent) {
            Ok(exponent) => Ok(Self { mantissa, exponent }),
            Err(_) if exponent > 0 => Err(Self {
                mantissa: f64::INFINITY.copysign(mantissa),
                exponent: 0,
            }),
            Err(_) => Err(Self::ZERO),
        }
    }

    /// Converts to an `f64`, or returns `None` when the value does not fit.
    ///
    /// Every value from the smallest subnormal up to `f64::MAX` by absolute
    /// value converts, and zero gives zero. A larger value, a non-zero value so
    /// small that it would round to zero, NaN and infinity give `None`, so
    /// `Some` always holds a finite `f64`.
    ///
    /// The result is the nearest `f64` to the mantissa's shortest decimal
    /// digits times `10^exponent`, the same digits `from_f64` reads, so
    /// `Magnitude::new(1.01, -284)` gives `1.01e-284` exactly.
    pub fn to_f64(self) -> Option<f64> {
        if !self.mantissa.is_finite() {
            return None;
        }
        // Parsing rounds the decimal text correctly and saturates a huge
        // exponent to infinity or zero instead of overflowing.
        let value: f64 = format!("{}e{}", self.mantissa, self.exponent)
            .parse()
            .expect("a finite mantissa and an integer exponent form a float");
        let underflowed = value == 0.0 && self.mantissa != 0.0;
        (value.is_finite() && !underflowed).then_some(value)
    }

    /// Returns the value with its mantissa rounded to `decimal_places` places,
    /// half to even as formatting does, and normalized again. 1.25 rounded to
    /// 1 place becomes 1.2, and 9.9996 rounded to 3 places becomes 1.0 with
    /// the exponent one higher.
    ///
    /// The mantissa is scaled by `10^decimal_places` in `f64` before rounding,
    /// so a mantissa a little off a tie can be rounded as the tie.
    ///
    /// From 16 places up the value is returned unchanged. A carry past the
    /// top of the exponent range gives infinity.
    #[must_use]
    pub fn round_mantissa(self, decimal_places: u32) -> Self {
        // 17 significant digits already identify every f64, so 16 places or
        // more cannot change the mantissa. This also keeps the cast below
        // from wrapping a large count to a negative one.
        if decimal_places >= 16 {
            return self;
        }
        let factor = 10.0_f64.powi(decimal_places as i32);
        Self::new(
            (self.mantissa * factor).round_ties_even() / factor,
            self.exponent,
        )
    }

    /// Formats as `<mantissa>e<exponent>` with `decimal_places` places, such as
    /// `1.50e3`. A mantissa that rounds up to 10 moves to the next exponent, so
    /// 9.9996e5 at 3 places prints `1.000e6`. NaN and infinity print as `NaN`,
    /// `inf` and `-inf`, and so does a carry past the exponent range.
    pub fn to_scientific(self, decimal_places: u32) -> String {
        if !self.mantissa.is_finite() {
            return self.mantissa.to_string();
        }
        match format_below(self.mantissa, decimal_places, 10.0) {
            Some(mantissa) => format!("{mantissa}e{}", self.exponent),
            None => saturated(Self::normalized(
                1.0_f64.copysign(self.mantissa),
                i64::from(self.exponent) + 1,
            ))
            .to_scientific(decimal_places),
        }
    }

    /// Formats with the largest suffix of `set` that is not above the value,
    /// such as `1.500K`, with `decimal_places` places.
    ///
    /// Zero prints as `0`. Values below 1000 use the empty suffix, so fractions
    /// print as plain decimals, such as `0.005`. A fraction that rounds to zero
    /// at `decimal_places` prints as zero without a sign, so -5e-9 at 3 places
    /// prints `0.000`, never `-0.000`. Values of 1e27 and up, past
    /// the last suffix, print as [`to_scientific`](Self::to_scientific) does.
    /// A value that rounds up to 1000 moves to the next suffix, so 999.9996 at
    /// 3 places prints `1.000K`.
    pub fn to_suffix(self, decimal_places: u32, set: SuffixSet) -> String {
        if self.mantissa == 0.0 {
            return "0".to_string();
        }

        // Below 1000 the empty suffix is used, fractions included.
        let index = (self.exponent / 3).max(0) as usize;
        let Some(&suffix) = Suffix::ALL.get(index) else {
            // Past the last suffix there is no suffix to show.
            return self.to_scientific(decimal_places);
        };

        // The powers of ten the suffix does not cover: 0 to 2, or below 0 for
        // fractions.
        let scaled = self.mantissa * 10.0_f64.powi(self.exponent - suffix.exponent());
        match format_below(scaled, decimal_places, 1000.0) {
            Some(shown) => {
                // A sign on a figure that shows only zeros reads as a
                // different number.
                let shown = match shown.strip_prefix('-') {
                    Some(unsigned) if unsigned.chars().all(|c| c == '0' || c == '.') => unsigned,
                    _ => &shown,
                };
                format!("{shown}{}", suffix.symbol(set))
            }
            None => Self::new(1.0_f64.copysign(self.mantissa), suffix.exponent() + 3)
                .to_suffix(decimal_places, set),
        }
    }

    /// Parses a number followed by an optional suffix of `set`, such as
    /// `1.5K` or `-12.5`. Whitespace before, between and after the parts is
    /// ignored, so ` 1.5 K ` reads as `1.5K`.
    ///
    /// The number is ASCII digits with an optional `-` and `.`. A number too
    /// large for an `f64` is rejected with
    /// [`ParseMagnitudeError::InvalidNumber`]. Exponent notation such as
    /// `1e30`, `inf` and `NaN` are not accepted, but with
    /// [`SuffixSet::Scientific`] the suffixes are themselves exponents, so
    /// `1.5e3` reads as 1.5 with the suffix `e3`; `1.5e4` is an unknown
    /// suffix there.
    pub fn from_suffix_str(text: &str, set: SuffixSet) -> Result<Self, ParseMagnitudeError> {
        let text = text.trim();
        // The number is everything up to the first character that is not an
        // ASCII digit, '.' or '-'. f64 parsing accepts only ASCII digits, so
        // any other digit belongs to the suffix and is reported there.
        let split_at = text
            .find(|c: char| !c.is_ascii_digit() && c != '.' && c != '-')
            .unwrap_or(text.len());
        let (number, suffix) = text.split_at(split_at);
        let suffix = suffix.trim();

        if number.is_empty() {
            return Err(ParseMagnitudeError::NoNumberPart);
        }
        let mantissa: f64 = number
            .parse()
            .map_err(|_| ParseMagnitudeError::InvalidNumber(number.to_string()))?;
        // A digit string past f64 range parses to infinity.
        if !mantissa.is_finite() {
            return Err(ParseMagnitudeError::InvalidNumber(number.to_string()));
        }

        let suffix = Suffix::ALL
            .into_iter()
            .find(|s| s.symbol(set) == suffix)
            .ok_or_else(|| ParseMagnitudeError::UnknownSuffix(suffix.to_string()))?;

        Ok(Self::new(mantissa, suffix.exponent()))
    }

    /// Adds, or returns `None` when the sum leaves the exponent range, where
    /// `+` would saturate to infinity or zero. It also returns `None` when the
    /// sum is infinite or NaN, which only an infinite or NaN operand can
    /// cause, so `Some` always holds a finite value.
    pub fn checked_add(self, other: Self) -> Option<Self> {
        finite(self.add_in_range(other))
    }

    /// Subtracts, with the same rules as [`checked_add`](Self::checked_add).
    pub fn checked_sub(self, other: Self) -> Option<Self> {
        self.checked_add(-other)
    }

    /// Multiplies, with the same rules as [`checked_add`](Self::checked_add).
    pub fn checked_mul(self, other: Self) -> Option<Self> {
        finite(self.mul_in_range(other))
    }

    /// Divides, or returns `None` when `other` is zero, with the same rules
    /// as [`checked_add`](Self::checked_add) otherwise.
    pub fn checked_div(self, other: Self) -> Option<Self> {
        if other.mantissa == 0.0 {
            return None;
        }
        finite(self.div_in_range(other))
    }

    /// Adds in `f64` after aligning exponents; see `impl Add`. `Err` holds the
    /// saturated sum when it leaves the exponent range.
    fn add_in_range(self, other: Self) -> Result<Self, Self> {
        if self.mantissa == 0.0 {
            return Ok(other);
        }
        if other.mantissa == 0.0 {
            return Ok(self);
        }
        // Infinity and NaN have no size to align, and the 20-order cut below
        // would drop them. The f64 sum decides: inf, -inf or NaN.
        if !self.mantissa.is_finite() || !other.mantissa.is_finite() {
            return Self::normalized(self.mantissa + other.mantissa, 0);
        }

        // In i64 the difference cannot wrap and drop the larger operand.
        let exp_diff = i64::from(self.exponent) - i64::from(other.exponent);
        if exp_diff > 20 {
            return Ok(self);
        }
        if exp_diff < -20 {
            return Ok(other);
        }
        // Within 20 orders now, so the cast cannot truncate.
        let exp_diff = exp_diff as i32;

        if self.exponent > other.exponent {
            let mantissa = self.mantissa + other.mantissa * 10.0_f64.powi(-exp_diff);
            Self::normalized(mantissa, self.exponent.into())
        } else {
            let mantissa = self.mantissa * 10.0_f64.powi(exp_diff) + other.mantissa;
            Self::normalized(mantissa, other.exponent.into())
        }
    }

    /// Multiplies; `Err` holds the saturated product.
    fn mul_in_range(self, other: Self) -> Result<Self, Self> {
        Self::normalized(
            self.mantissa * other.mantissa,
            i64::from(self.exponent) + i64::from(other.exponent),
        )
    }

    /// Divides by a non-zero `other`; `Err` holds the saturated quotient.
    fn div_in_range(self, other: Self) -> Result<Self, Self> {
        Self::normalized(
            self.mantissa / other.mantissa,
            i64::from(self.exponent) - i64::from(other.exponent),
        )
    }
}

/// The value of a result, saturated or not.
fn saturated(result: Result<Magnitude, Magnitude>) -> Magnitude {
    match result {
        Ok(value) | Err(value) => value,
    }
}

/// A result that stayed in range and is finite, or `None`.
fn finite(result: Result<Magnitude, Magnitude>) -> Option<Magnitude> {
    result.ok().filter(|value| value.mantissa.is_finite())
}

/// Formats `value` with `places` decimal places, or returns `None` when the
/// rounding carries it up to `limit`, such as 9.9996 at 3 places with limit 10.
///
/// `format!` rounds the exact binary value half to even, so 2.5 at 0 places
/// prints `2`. The carry is read from that same text, compared with the limit
/// printed the same way, so the check always agrees with what is shown.
fn format_below(value: f64, places: u32, limit: f64) -> Option<String> {
    let places = places as usize;
    let shown = format!("{value:.places$}");
    if shown.trim_start_matches('-') == format!("{limit:.places$}") {
        None
    } else {
        Some(shown)
    }
}

/// Same as `Magnitude::from_f64`.
impl From<f64> for Magnitude {
    fn from(value: f64) -> Self {
        Self::from_f64(value)
    }
}

/// Same as `Magnitude::from_suffix_str` with [`SuffixSet::Standard`].
impl FromStr for Magnitude {
    type Err = ParseMagnitudeError;

    fn from_str(text: &str) -> Result<Self, Self::Err> {
        Self::from_suffix_str(text, SuffixSet::Standard)
    }
}

/// Adds in `f64` after aligning exponents. A term more than 20 orders of
/// magnitude smaller than the other is dropped. Infinity and NaN follow
/// `f64` addition, and a sum past the exponent range saturates.
impl Add for Magnitude {
    type Output = Self;

    fn add(self, other: Self) -> Self {
        saturated(self.add_in_range(other))
    }
}

impl AddAssign for Magnitude {
    fn add_assign(&mut self, other: Self) {
        *self = *self + other;
    }
}

/// Flips the sign of the mantissa.
impl Neg for Magnitude {
    type Output = Self;

    fn neg(self) -> Self {
        Self::new(-self.mantissa, self.exponent)
    }
}

/// Adds the negated right-hand side, with the same rules as `+`.
impl Sub for Magnitude {
    type Output = Self;

    fn sub(self, other: Self) -> Self {
        self + -other
    }
}

impl SubAssign for Magnitude {
    fn sub_assign(&mut self, other: Self) {
        *self = *self - other;
    }
}

/// Multiplies; a product past the exponent range saturates.
impl Mul for Magnitude {
    type Output = Self;

    fn mul(self, other: Self) -> Self {
        saturated(self.mul_in_range(other))
    }
}

impl MulAssign for Magnitude {
    fn mul_assign(&mut self, other: Self) {
        *self = *self * other;
    }
}

/// Divides; a quotient past the exponent range saturates. Panics with
/// "attempt to divide by zero" when the divisor is zero, as integer division
/// does. Use [`Magnitude::checked_div`] to get `None` instead.
impl Div for Magnitude {
    type Output = Self;

    fn div(self, other: Self) -> Self {
        assert!(other.mantissa != 0.0, "attempt to divide by zero");
        saturated(self.div_in_range(other))
    }
}

/// Panics when the divisor is zero, like `/`.
impl DivAssign for Magnitude {
    fn div_assign(&mut self, other: Self) {
        *self = *self / other;
    }
}

/// Adds up the values, starting from zero.
impl Sum for Magnitude {
    fn sum<I: Iterator<Item = Self>>(iter: I) -> Self {
        iter.fold(Self::ZERO, Add::add)
    }
}

/// Exact equality of mantissa and exponent. All zeros are equal; NaN is not
/// equal to anything.
impl PartialEq for Magnitude {
    fn eq(&self, other: &Self) -> bool {
        if self.mantissa == 0.0 {
            other.mantissa == 0.0
        } else if other.mantissa == 0.0 {
            false
        } else {
            self.mantissa == other.mantissa && self.exponent == other.exponent
        }
    }
}

/// Orders as ordinary numbers: negatives below zero below positives.
/// Infinity is above every finite value and negative infinity below. NaN is
/// unordered.
impl PartialOrd for Magnitude {
    fn partial_cmp(&self, other: &Self) -> Option<Ordering> {
        if self.mantissa.is_nan() || other.mantissa.is_nan() {
            return None;
        }
        // An infinite mantissa has no exponent to compare; the f64 order is
        // already right against any finite mantissa or the other infinity.
        if self.mantissa.is_infinite() || other.mantissa.is_infinite() {
            return self.mantissa.partial_cmp(&other.mantissa);
        }

        // Different signs decide on their own.
        match sign(self.mantissa).cmp(&sign(other.mantissa)) {
            Ordering::Equal => {}
            by_sign => return Some(by_sign),
        }
        if self.mantissa == 0.0 {
            return Some(Ordering::Equal);
        }

        // Same sign: a larger exponent means a larger size, which is a larger
        // value for positives and a smaller one for negatives.
        match self.exponent.cmp(&other.exponent) {
            Ordering::Equal => self.mantissa.partial_cmp(&other.mantissa),
            by_exponent if self.mantissa > 0.0 => Some(by_exponent),
            by_exponent => Some(by_exponent.reverse()),
        }
    }
}

/// -1 for negative, 0 for zero (either sign), 1 for positive.
fn sign(mantissa: f64) -> i8 {
    if mantissa > 0.0 {
        1
    } else if mantissa < 0.0 {
        -1
    } else {
        0
    }
}

/// Same as `to_suffix(3, SuffixSet::Standard)`. Width, fill and alignment
/// apply to the whole text, so `{:>8}` gives `  1.500K`. A precision cuts
/// the text to that many characters, as it does for `str`.
impl fmt::Display for Magnitude {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.pad(&self.to_suffix(3, SuffixSet::Standard))
    }
}
