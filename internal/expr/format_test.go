package expr

import (
	"testing"

	"github.com/cockroachdb/apd/v3"
)

func TestFormatDecimal(test *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"0", "0"},
		{"0.000", "0"},
		{"1", "1"},
		{"-1", "-1"},
		{"1.500", "1.5"},
		{"1200", "1200"},
		{"1.2E+3", "1200"},
		{"0.001", "0.001"},
		{"-0.0000001", "-0.0000001"},
		{"0.00000001", "1e-8"},
		{"0.000000015", "1.5e-8"},
		{"100000000000000000000", "100000000000000000000"},
		{"1000000000000000000000", "1e21"},
		{"-2.50E+30", "-2.5e30"},
		{"123.456", "123.456"},
	} {
		dec, _, err := apd.NewFromString(tc.in)
		if err != nil {
			test.Fatal(err)
		}
		got := formatDecimal(dec)
		if got != tc.want {
			test.Errorf("formatDecimal(%s) = %q, want %q", tc.in, got, tc.want)
		}
		// The output must read back as the same value.
		back, _, err := apd.NewFromString(got)
		if err != nil || back.Cmp(dec) != 0 {
			test.Errorf("formatDecimal(%s) = %q does not read back", tc.in, got)
		}
	}
}
