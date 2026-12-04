package expr

import "testing"

// BenchmarkWorstCase measures the inputs in worstCases at the hard caps.
// Their timings are the basis of the time bound stated in doc.go.
func BenchmarkWorstCase(bench *testing.B) {
	for _, in := range worstCases {
		bench.Run(in, func(bench *testing.B) {
			for bench.Loop() {
				_, _ = Evaluate(in, hardCaps)
			}
		})
	}
}

func BenchmarkDefaults(bench *testing.B) {
	for _, in := range []string{"1+2*3", "sin(1)", "1000!", "exp(100)", "2^0.5"} {
		bench.Run(in, func(bench *testing.B) {
			for bench.Loop() {
				_, _ = Evaluate(in, DefaultOptions())
			}
		})
	}
}
