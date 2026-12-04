package expr

// AngleUnit is the unit trigonometric functions take and return.
type AngleUnit uint8

// The supported angle units.
const (
	Radians AngleUnit = iota
	Degrees
)

// Options control parsing and evaluation; start from DefaultOptions, as the zero value is invalid.
type Options struct {
	Precision    uint32    // significant digits of the result, 1 to 100
	Angle        AngleUnit // unit of trigonometric arguments and inverse results
	MaxLength    int       // longest input in bytes, 1 to 65536
	MaxDepth     int       // deepest nesting of parentheses, calls, signs and powers, 1 to 1000
	MaxExponent  int       // every nonzero value lies in [1e-MaxExponent, 1e(MaxExponent+1)), 1 to 9000
	MaxFactorial int       // largest argument of "!", 0 to 10000
}

// Hard bounds for Options, which keep the cost of one operation bounded.
const (
	maxPrecision    = 100
	maxLength       = 1 << 16
	maxDepth        = 1000
	maxExponent     = 9000
	maxFactorialArg = 10000
)

// DefaultOptions returns 34 digits, radians, 1 KiB of input, depth 64, decimal128's exponents and up to 1000!.
func DefaultOptions() Options {
	return Options{
		Precision:    34,
		Angle:        Radians,
		MaxLength:    1024,
		MaxDepth:     64,
		MaxExponent:  6144,
		MaxFactorial: 1000,
	}
}

// Validate reports the first field out of range as a KindInvalidOptions Error.
func (o Options) Validate() error {
	bad := func(format string, args ...any) error {
		return newError(KindInvalidOptions, span{}, format, args...)
	}
	switch {
	case o.Precision < 1 || o.Precision > maxPrecision:
		return bad("precision must be between 1 and %d", maxPrecision)
	case o.Angle != Radians && o.Angle != Degrees:
		return bad("angle unit must be radians or degrees")
	case o.MaxLength < 1 || o.MaxLength > maxLength:
		return bad("maximum length must be between 1 and %d", maxLength)
	case o.MaxDepth < 1 || o.MaxDepth > maxDepth:
		return bad("maximum depth must be between 1 and %d", maxDepth)
	case o.MaxExponent < 1 || o.MaxExponent > maxExponent:
		return bad("maximum exponent must be between 1 and %d", maxExponent)
	case o.MaxFactorial < 0 || o.MaxFactorial > maxFactorialArg:
		return bad("maximum factorial must be between 0 and %d", maxFactorialArg)
	}
	return nil
}
