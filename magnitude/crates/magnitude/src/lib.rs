//! A number type for very large and very small amounts: an `f64` mantissa
//! times a power of ten with an `i32` exponent, with suffix formatting such
//! as `1.5K`. See the README for the rules and the known limits.

#![forbid(unsafe_code)]
#![warn(missing_docs)]

mod magnitude;
mod suffix;

pub use magnitude::{Magnitude, ParseMagnitudeError};
pub use suffix::{Suffix, SuffixSet, SuffixTier};
