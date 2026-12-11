//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"net/url"

	"github.com/Yelethe1st/aegis/test/utils"
)

// The lab Prometheus (make monitoring-up), read through the API server's
// service proxy so no port-forward is needed.
const prometheus = "/api/v1/namespaces/monitoring/services/http:prometheus-operated:9090/proxy"

// promGet calls a Prometheus HTTP API endpoint and returns its data field.
func promGet(path string, params url.Values) (json.RawMessage, error) {
	u := prometheus + path
	if len(params) > 0 {
		u += "?" + params.Encode()
	}
	out, err := utils.MustKubectl("get", "--raw", u)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Status string          `json:"status"`
		Error  string          `json:"error"`
		Data   json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		return nil, err
	}
	if resp.Status != "success" {
		return nil, fmt.Errorf("%s: %s", path, resp.Error)
	}
	return resp.Data, nil
}

type sample struct {
	Metric map[string]string `json:"metric"`
	Value  [2]any            `json:"value"`
}

// query runs an instant PromQL query and returns its vector result.
func query(q string) ([]sample, error) {
	data, err := promGet("/api/v1/query", url.Values{"query": {q}})
	if err != nil {
		return nil, err
	}
	var res struct {
		ResultType string   `json:"resultType"`
		Result     []sample `json:"result"`
	}
	if err := json.Unmarshal(data, &res); err != nil {
		return nil, err
	}
	if res.ResultType != "vector" {
		return nil, fmt.Errorf("query %q: result type %s, want vector", q, res.ResultType)
	}
	return res.Result, nil
}

// values returns a poller for the sample values of an instant query.
func values(q string) func() ([]string, error) {
	return func() ([]string, error) {
		res, err := query(q)
		var out []string
		for _, s := range res {
			out = append(out, fmt.Sprint(s.Value[1]))
		}
		return out, err
	}
}

// alertStates maps "alertname namespace/name" to each active alert's state
// (pending or firing). Database alerts name the application in their
// application label instead of name.
func alertStates() (map[string]string, error) {
	data, err := promGet("/api/v1/alerts", nil)
	if err != nil {
		return nil, err
	}
	var res struct {
		Alerts []struct {
			Labels map[string]string `json:"labels"`
			State  string            `json:"state"`
		} `json:"alerts"`
	}
	if err := json.Unmarshal(data, &res); err != nil {
		return nil, err
	}
	states := map[string]string{}
	for _, a := range res.Alerts {
		key := a.Labels["alertname"]
		if a.Labels["namespace"] != "" {
			name := a.Labels["name"]
			if name == "" {
				name = a.Labels["application"]
			}
			key += " " + a.Labels["namespace"] + "/" + name
		}
		states[key] = a.State
	}
	return states, nil
}
