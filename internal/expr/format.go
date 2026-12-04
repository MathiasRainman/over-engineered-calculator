package expr

import (
	"strings"

	"github.com/cockroachdb/apd/v3"
)

// formatDecimal prints dec without trailing zeros, in scientific notation
// outside the exponent range [-7, 20] that JavaScript's Number#toString uses.
// The output is valid input to the lexer.
func formatDecimal(dec *apd.Decimal) string {
	if dec.IsZero() {
		return "0"
	}
	var reduced apd.Decimal
	reduced.Reduce(dec)
	if adj := adjustedExponent(&reduced); adj < -7 || adj > 20 {
		return strings.Replace(reduced.Text('e'), "e+", "e", 1)
	}
	return reduced.Text('f')
}
