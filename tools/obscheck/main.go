// Command obscheck checks the observability files of ADR 0012: every
// dashboard parses and has a stable uid, every rule file parses with the
// Prometheus rule format, and every metric a dashboard or rule selects is a
// series the services register. It parses PromQL with the Prometheus parser,
// so an expression is read the way Prometheus reads it.
//
// The registered series come from the services' own list: scripts/check.sh
// writes `go run ./internal/platform/telemetry/series` to a file, one name per
// line, and passes it here.
//
// Usage: go run ./obscheck SERIES DASHBOARDS_DIR ALERTS_DIR   (from tools/)
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/promql/parser"
	"go.yaml.in/yaml/v3"
)

func main() {
	if len(os.Args) != 4 {
		fmt.Fprintln(os.Stderr, "usage: obscheck SERIES DASHBOARDS_DIR ALERTS_DIR")
		os.Exit(2)
	}
	series, err := readSeries(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	failed := false
	report := func(errs []error) {
		for _, err := range errs {
			fmt.Fprintln(os.Stderr, err)
			failed = true
		}
	}
	files, err := filepath.Glob(filepath.Join(os.Args[2], "*.json"))
	if err != nil || len(files) == 0 {
		fmt.Fprintf(os.Stderr, "obscheck: no dashboards in %s\n", os.Args[2])
		os.Exit(1)
	}
	for _, path := range files {
		report(checkDashboard(path, series))
	}
	files, err = filepath.Glob(filepath.Join(os.Args[3], "*.yaml"))
	if err != nil || len(files) == 0 {
		fmt.Fprintf(os.Stderr, "obscheck: no rule files in %s\n", os.Args[3])
		os.Exit(1)
	}
	for _, path := range files {
		report(checkRules(path, series))
	}
	if failed {
		os.Exit(1)
	}
}

func readSeries(path string) (map[string]bool, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	series := map[string]bool{}
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		if name := strings.TrimSpace(scanner.Text()); name != "" {
			series[name] = true
		}
	}
	if len(series) == 0 {
		return nil, fmt.Errorf("obscheck: %s lists no series", path)
	}
	return series, scanner.Err()
}

// dashboard is the part of Grafana's JSON model that is checked.
type dashboard struct {
	ID         *int    `json:"id"`
	UID        string  `json:"uid"`
	Title      string  `json:"title"`
	Panels     []panel `json:"panels"`
	Templating struct {
		List []struct {
			Name  string `json:"name"`
			Query any    `json:"query"`
		} `json:"list"`
	} `json:"templating"`
}

type panel struct {
	Title   string `json:"title"`
	Targets []struct {
		Expr string `json:"expr"`
	} `json:"targets"`
	Panels []panel `json:"panels"` // a row's children
}

// promParser is the default PromQL parser.
var promParser = parser.NewParser(parser.Options{})

func checkDashboard(path string, series map[string]bool) []error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return []error{err}
	}
	var board dashboard
	if err := json.Unmarshal(raw, &board); err != nil {
		return []error{fmt.Errorf("%s: %w", path, err)}
	}
	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(path+": "+format, args...)) }
	if board.UID == "" || board.Title == "" {
		fail("a dashboard needs a uid and a title")
	}
	if board.ID != nil {
		fail("the dashboard has an id; Grafana assigns it, the file keeps only the uid")
	}
	if len(board.Panels) == 0 {
		fail("the dashboard has no panels")
	}
	var walk func(panels []panel)
	walk = func(panels []panel) {
		for _, one := range panels {
			for _, target := range one.Targets {
				errs = append(errs, checkExpr(path+": panel "+one.Title, target.Expr, series)...)
			}
			walk(one.Panels)
		}
	}
	walk(board.Panels)
	for _, variable := range board.Templating.List {
		query, ok := variable.Query.(map[string]any)
		if !ok {
			continue
		}
		text, _ := query["query"].(string)
		if inner, found := strings.CutPrefix(text, "label_values("); found {
			// label_values(selector, label): the selector is the expression.
			if cut := strings.LastIndex(inner, ","); cut >= 0 {
				errs = append(errs, checkExpr(path+": variable "+variable.Name, inner[:cut], series)...)
			}
		}
	}
	return errs
}

// grafanaVars are the Grafana variables in an expression; they stand for a
// duration or a label value, so they are replaced before parsing.
var (
	grafanaDuration = regexp.MustCompile(`\$(__rate_interval|__interval|__range)`)
	grafanaValue    = regexp.MustCompile(`\$\{?[A-Za-z_]\w*\}?`)
)

func checkExpr(where, expr string, series map[string]bool) []error {
	if strings.TrimSpace(expr) == "" {
		return []error{fmt.Errorf("%s: empty expression", where)}
	}
	expr = grafanaDuration.ReplaceAllString(expr, "5m")
	expr = grafanaValue.ReplaceAllString(expr, "x")
	return checkParsed(where, expr, series)
}

func checkParsed(where, expr string, series map[string]bool) []error {
	node, err := promParser.ParseExpr(expr)
	if err != nil {
		return []error{fmt.Errorf("%s: %w", where, err)}
	}
	var errs []error
	parser.Inspect(node, func(node parser.Node, _ []parser.Node) error {
		selector, ok := node.(*parser.VectorSelector)
		if !ok {
			return nil
		}
		name := selector.Name
		if name == "" {
			for _, matcher := range selector.LabelMatchers {
				if matcher.Name == model.MetricNameLabel {
					name = matcher.Value
				}
			}
		}
		if !series[name] {
			errs = append(errs, fmt.Errorf("%s: %q is not a registered metric (internal/platform/telemetry or deploy/observability/platform-series)", where, name))
		}
		return nil
	})
	return errs
}

// ruleFile is the Prometheus rule file format: groups of alerting or recording rules.
type ruleFile struct {
	Groups []struct {
		Name  string `yaml:"name"`
		Rules []struct {
			Alert       string            `yaml:"alert"`
			Record      string            `yaml:"record"`
			Expr        string            `yaml:"expr"`
			For         string            `yaml:"for"`
			Labels      map[string]string `yaml:"labels"`
			Annotations map[string]string `yaml:"annotations"`
		} `yaml:"rules"`
	} `yaml:"groups"`
}

func checkRules(path string, series map[string]bool) []error {
	file, err := os.Open(path)
	if err != nil {
		return []error{err}
	}
	defer func() { _ = file.Close() }()
	var rules ruleFile
	decoder := yaml.NewDecoder(file)
	decoder.KnownFields(true) // a misspelt key is an error, as in promtool
	if err := decoder.Decode(&rules); err != nil {
		return []error{fmt.Errorf("%s: %w", path, err)}
	}
	var errs []error
	if len(rules.Groups) == 0 {
		errs = append(errs, errors.New(path+": no rule groups"))
	}
	for _, group := range rules.Groups {
		if group.Name == "" || len(group.Rules) == 0 {
			errs = append(errs, fmt.Errorf("%s: a group needs a name and rules", path))
		}
		for _, rule := range group.Rules {
			where := path + ": rule " + rule.Alert + rule.Record
			if (rule.Alert == "") == (rule.Record == "") {
				errs = append(errs, fmt.Errorf("%s: a rule has exactly one of alert and record", where))
			}
			if _, err := model.ParseDuration(rule.For); rule.For != "" && err != nil {
				errs = append(errs, fmt.Errorf("%s: for: %w", where, err))
			}
			errs = append(errs, checkParsed(where, rule.Expr, series)...)
		}
	}
	return errs
}
