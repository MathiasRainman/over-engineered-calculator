package expr

import (
	"strings"

	"github.com/cockroachdb/apd/v3"
)

// formatDecimal prints d without trailing zeros, in scientific notation
// outside the exponent range [-7, 20] that JavaScript's Number#toString uses.
// The output is valid input to the lexer.
func formatDecimal(d *apd.Decimal) string {
	if d.IsZero() {
		return "0"
	}
	var r apd.Decimal
	r.Reduce(d)
	if adj := adjustedExponent(&r); adj < -7 || adj > 20 {
		return strings.Replace(r.Text('e'), "e+", "e", 1)
	}
	return r.Text('f')
}
