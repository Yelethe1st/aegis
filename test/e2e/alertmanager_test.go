//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"strings"

	"sigs.k8s.io/yaml"

	"github.com/Yelethe1st/aegis/test/utils"
)

// The lab's stand-in alert receiver (config/alerting/receiver.yaml) and the
// lab Alertmanager, read through the API server's service proxy.
const (
	alertReceiver = "/api/v1/namespaces/monitoring/services/http:alert-receiver:8080/proxy"
	alertmanager  = "/api/v1/namespaces/monitoring/services/http:alertmanager-operated:9093/proxy"
)

// notification is one alert the receiver was sent.
type notification struct {
	Status string            `json:"status"`
	Labels map[string]string `json:"labels"`
}

// delivered lists every alert sent to a receiver path, oldest first.
func delivered(receiver string) ([]notification, error) {
	out, err := utils.MustKubectl("get", "--raw", alertReceiver+"/"+receiver)
	if err != nil {
		return nil, err
	}
	var list []notification
	return list, json.Unmarshal([]byte(out), &list)
}

// amRoute is the part of Alertmanager's routing tree the tests read.
type amRoute struct {
	Receiver string    `json:"receiver"`
	Matchers []string  `json:"matchers"`
	Continue bool      `json:"continue"`
	Routes   []amRoute `json:"routes"`
}

// loadedRoutes returns the top-level routes of the configuration Alertmanager
// has loaded, as the operator generated it.
func loadedRoutes() ([]amRoute, error) {
	out, err := utils.MustKubectl("get", "--raw", alertmanager+"/api/v2/status")
	if err != nil {
		return nil, err
	}
	var status struct {
		Config struct {
			Original string `json:"original"`
		} `json:"config"`
	}
	if err := json.Unmarshal([]byte(out), &status); err != nil {
		return nil, err
	}
	var cfg struct {
		Route amRoute `json:"route"`
	}
	if err := yaml.Unmarshal([]byte(status.Config.Original), &cfg); err != nil {
		return nil, err
	}
	return cfg.Route.Routes, nil
}

// routeFor finds the top-level route whose receiver name contains name (the
// operator prefixes a tenant's receivers with its namespace and object).
func routeFor(routes []amRoute, name string) (amRoute, error) {
	for _, r := range routes {
		if strings.Contains(r.Receiver, name) {
			return r, nil
		}
	}
	return amRoute{}, fmt.Errorf("no loaded route sends to a receiver named like %q", name)
}
