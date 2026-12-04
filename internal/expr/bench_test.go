package expr

import "testing"

// BenchmarkWorstCase measures the inputs in worstCases at the hard caps.
// Their timings are the basis of the time bound stated in doc.go.
func BenchmarkWorstCase(b *testing.B) {
	for _, in := range worstCases {
		b.Run(in, func(b *testing.B) {
			for b.Loop() {
				_, _ = Evaluate(in, hardCaps)
			}
		})
	}
}

func BenchmarkDefaults(b *testing.B) {
	for _, in := range []string{"1+2*3", "sin(1)", "1000!", "exp(100)", "2^0.5"} {
		b.Run(in, func(b *testing.B) {
			for b.Loop() {
				_, _ = Evaluate(in, DefaultOptions())
			}
		})
	}
}
