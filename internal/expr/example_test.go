package expr_test

import (
	"errors"
	"fmt"

	"github.com/MathiasRainman/over-engineered-calculator/internal/expr"
)

func Example() {
	for _, in := range []string{"0.1 + 0.2", "1/3*3", "-2^2", "2^3^2", "50%", "sqrt(2)", "2(3+4)"} {
		result, err := expr.Evaluate(in, expr.DefaultOptions())
		if err != nil {
			fmt.Println(err)
			continue
		}
		fmt.Printf("%s = %s (exact: %t)\n", in, result, result.Exact)
	}

	opts := expr.DefaultOptions()
	opts.Angle = expr.Degrees
	result, _ := expr.Evaluate("sin(30)", opts)
	fmt.Println("sin(30°) =", result)

	_, err := expr.Evaluate("2 3", expr.DefaultOptions())
	var exprErr *expr.Error
	if errors.As(err, &exprErr) {
		fmt.Println(exprErr.Kind, "at", exprErr.Pos, "length", exprErr.Len)
	}
	// Output:
	// 0.1 + 0.2 = 0.3 (exact: true)
	// 1/3*3 = 1 (exact: false)
	// -2^2 = -4 (exact: true)
	// 2^3^2 = 512 (exact: true)
	// 50% = 0.5 (exact: true)
	// sqrt(2) = 1.414213562373095048801688724209698 (exact: false)
	// 2(3+4) = 14 (exact: true)
	// sin(30°) = 0.5
	// syntax error at 2 length 1
}

func ExampleParse() {
	parsed, err := expr.Parse("2*(3+4)^2 - -SIN( pi )", expr.DefaultOptions())
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(parsed)
	result, _ := parsed.Evaluate(expr.DefaultOptions())
	fmt.Println(result)
	// Output:
	// 2 * (3 + 4)^2 - -sin(pi)
	// 98
}
