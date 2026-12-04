// Command series prints, one per line, the Prometheus series the services
// register. scripts/check.sh gives the list to tools/obscheck, which checks
// the dashboards and alert rules against it.
package main

import (
	"fmt"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry"
)

func main() {
	for _, name := range telemetry.PrometheusSeries() {
		fmt.Println(name)
	}
}
