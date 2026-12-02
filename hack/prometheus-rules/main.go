// Command prometheus-rules prints the rule groups of a PrometheusRule
// manifest as a plain Prometheus rule file, so promtool can check and
// unit-test the rules the cluster loads.
//
// Usage: go run ./hack/prometheus-rules config/prometheus/rules.yaml
package main

import (
	"fmt"
	"os"

	"sigs.k8s.io/yaml"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: prometheus-rules PROMETHEUSRULE.yaml")
		os.Exit(2)
	}
	in, err := os.ReadFile(os.Args[1])
	check(err)
	var rule struct {
		Kind string `json:"kind"`
		Spec struct {
			Groups []any `json:"groups"`
		} `json:"spec"`
	}
	check(yaml.Unmarshal(in, &rule))
	if rule.Kind != "PrometheusRule" || len(rule.Spec.Groups) == 0 {
		check(fmt.Errorf("%s: want a PrometheusRule with rule groups", os.Args[1]))
	}
	out, err := yaml.Marshal(map[string]any{"groups": rule.Spec.Groups})
	check(err)
	_, err = os.Stdout.Write(out)
	check(err)
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
