//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Yelethe1st/aegis/test/utils"
)

// Needs make monitoring-up. Reads Prometheus through the API server's service
// proxy, so no port-forward is needed. The incident exercise scales the
// controller to zero, so run this stage on its own (make test-observability).
var _ = Describe("Observability", Ordered, Label("observability"), func() {
	const (
		prometheus = "/api/v1/namespaces/monitoring/services/http:prometheus-operated:9090/proxy"
		job        = "aegis-controller-metrics"
	)

	// promGet calls a Prometheus HTTP API endpoint and returns its data field.
	promGet := func(path string, params url.Values) (json.RawMessage, error) {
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
	query := func(q string) ([]sample, error) {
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
	values := func(q string) func() ([]string, error) {
		return func() ([]string, error) {
			res, err := query(q)
			var out []string
			for _, s := range res {
				out = append(out, fmt.Sprint(s.Value[1]))
			}
			return out, err
		}
	}

	type alert struct {
		Labels map[string]string `json:"labels"`
		State  string            `json:"state"`
	}
	// alertStates maps "alertname namespace/name" to each active alert's state
	// (pending or firing).
	alertStates := func() (map[string]string, error) {
		data, err := promGet("/api/v1/alerts", nil)
		if err != nil {
			return nil, err
		}
		var res struct {
			Alerts []alert `json:"alerts"`
		}
		if err := json.Unmarshal(data, &res); err != nil {
			return nil, err
		}
		states := map[string]string{}
		for _, a := range res.Alerts {
			key := a.Labels["alertname"]
			if a.Labels["namespace"] != "" {
				key += " " + a.Labels["namespace"] + "/" + a.Labels["name"]
			}
			states[key] = a.State
		}
		return states, nil
	}

	BeforeAll(func() {
		kubectl("-n", "monitoring", "rollout", "status", "statefulset/prometheus-kube-prometheus-stack-prometheus", "--timeout=120s")
		kubectl("-n", "aegis-system", "rollout", "status", "deployment/aegis-controller", "--timeout=120s")
	})

	It("scrapes every controller replica over HTTPS", func() {
		replicas := kubectl("-n", "aegis-system", "get", "deployment/aegis-controller", "-o", "jsonpath={.spec.replicas}")
		Eventually(func(g Gomega) {
			data, err := promGet("/api/v1/targets", url.Values{"state": {"active"}})
			g.Expect(err).NotTo(HaveOccurred())
			var res struct {
				ActiveTargets []struct {
					Labels    map[string]string `json:"labels"`
					ScrapeURL string            `json:"scrapeUrl"`
					Health    string            `json:"health"`
					LastError string            `json:"lastError"`
				} `json:"activeTargets"`
			}
			g.Expect(json.Unmarshal(data, &res)).To(Succeed())
			healthy := 0
			for _, t := range res.ActiveTargets {
				if t.Labels["job"] != job {
					continue
				}
				g.Expect(t.ScrapeURL).To(HavePrefix("https://"))
				g.Expect(t.Health).To(Equal("up"), t.LastError)
				healthy++
			}
			g.Expect(fmt.Sprint(healthy)).To(Equal(replicas))
		}).WithTimeout(3 * time.Minute).Should(Succeed())
	})

	It("refuses to serve metrics to an unauthenticated client", func() {
		// The API server's service proxy does not forward the caller's
		// credentials, so the controller sees an anonymous request.
		res := tryKubectl("get", "--raw", "/api/v1/namespaces/aegis-system/services/https:aegis-controller-metrics:https/proxy/metrics")
		Expect(res.ExitCode).NotTo(BeZero())
		Expect(res.Stdout).NotTo(ContainSubstring("controller_runtime_reconcile_total"))
		// kubectl's wording for the controller's 401. The same credentials
		// reach Prometheus through the same proxy, so the 401 is the controller's.
		Expect(res.Stderr).To(ContainSubstring("the server has asked for the client to provide credentials"))
	})

	It("reports reconciles and each application's readiness", func() {
		Eventually(values(`sum(controller_runtime_reconcile_total{job="` + job + `", controller="platformapplication"}) > 0`)).
			WithTimeout(2 * time.Minute).Should(HaveLen(1))
		for _, ns := range Tenants {
			Eventually(values(`max(aegis_platformapplication_ready{job="`+job+`", namespace="`+ns+`", name="hello"})`)).
				WithTimeout(2*time.Minute).Should(Equal([]string{"1"}), ns)
		}
	})

	It("loads the alert rules, with none firing in a healthy lab", func() {
		Eventually(func(g Gomega) {
			data, err := promGet("/api/v1/rules", url.Values{"type": {"alert"}})
			g.Expect(err).NotTo(HaveOccurred())
			var res struct {
				Groups []struct {
					Name  string `json:"name"`
					Rules []struct {
						Name   string `json:"name"`
						Health string `json:"health"`
						Error  string `json:"lastError"`
					} `json:"rules"`
				} `json:"groups"`
			}
			g.Expect(json.Unmarshal(data, &res)).To(Succeed())
			var names []string
			for _, grp := range res.Groups {
				if grp.Name != "aegis-controller" {
					continue
				}
				for _, r := range grp.Rules {
					g.Expect(r.Health).To(Equal("ok"), r.Name+": "+r.Error)
					names = append(names, r.Name)
				}
			}
			g.Expect(names).To(ConsistOf("AegisControllerDown", "AegisReconcileErrorsHigh", "AegisReconcileSlow",
				"AegisWorkQueueBacklog", "AegisApplicationNotReady"))
		}).WithTimeout(3 * time.Minute).Should(Succeed())
		states, err := alertStates()
		Expect(err).NotTo(HaveOccurred())
		Expect(states).To(BeEmpty())
	})

	It("runs every dashboard query, and Grafana loads the dashboard", func() {
		root, err := utils.ProjectDir()
		Expect(err).NotTo(HaveOccurred())
		raw, err := os.ReadFile(filepath.Join(root, "config", "prometheus", "dashboards", "aegis-controller.json"))
		Expect(err).NotTo(HaveOccurred())
		var dashboard struct {
			Panels []struct {
				Title   string `json:"title"`
				Targets []struct {
					Expr string `json:"expr"`
				} `json:"targets"`
			} `json:"panels"`
		}
		Expect(json.Unmarshal(raw, &dashboard)).To(Succeed())
		Expect(dashboard.Panels).NotTo(BeEmpty())
		for _, p := range dashboard.Panels {
			for _, t := range p.Targets {
				_, err := query(t.Expr)
				Expect(err).NotTo(HaveOccurred(), p.Title)
			}
		}
		Eventually(func() string {
			return kubectl("-n", "monitoring", "logs", "deployment/kube-prometheus-stack-grafana", "-c", "grafana-sc-dashboard")
		}).WithTimeout(2 * time.Minute).Should(ContainSubstring("aegis-controller.json"))
	})

	It("flags an application that cannot become Ready", func() {
		// A tenant incident: an image that cannot be pulled. aegis.local is the
		// lab-only registry host, so admission allows it, but nothing serves it.
		const ns, app = "team-orders", "metrics-probe"
		manifest := fmt.Sprintf(`apiVersion: platform.aegishq.dev/v1alpha1
kind: PlatformApplication
metadata: {name: %s, namespace: %s}
spec: {image: aegis.local/does-not-exist:dev, port: 8080, replicas: 1}
`, app, ns)
		res, err := utils.KubectlStdin([]byte(manifest), "apply", "--validate=strict", "-f", "-")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Err()).NotTo(HaveOccurred())
		DeferCleanup(func() {
			kubectl("-n", ns, "delete", "platformapplication", app, "--ignore-not-found", "--timeout=90s")
		})
		Eventually(values(`max(aegis_platformapplication_ready{job="` + job + `", namespace="` + ns + `", name="` + app + `"})`)).
			WithTimeout(3 * time.Minute).Should(Equal([]string{"0"}))
		// The alert waits 15 minutes before firing; pending shows the rule
		// matches the real series.
		Eventually(alertStates).WithTimeout(2 * time.Minute).
			Should(HaveKeyWithValue("AegisApplicationNotReady "+ns+"/"+app, "pending"))
		Expect(alertStates()).NotTo(HaveKey("AegisApplicationNotReady " + ns + "/hello"))

		kubectl("-n", ns, "delete", "platformapplication", app, "--timeout=90s")
		Eventually(alertStates).WithTimeout(3 * time.Minute).
			ShouldNot(HaveKey("AegisApplicationNotReady " + ns + "/" + app))
	})

	It("pages when the controller is down and recovers when it returns (incident exercise)", func() {
		replicas := kubectl("-n", "aegis-system", "get", "deployment/aegis-controller", "-o", "jsonpath={.spec.replicas}")
		DeferCleanup(func() {
			kubectl("-n", "aegis-system", "scale", "deployment/aegis-controller", "--replicas="+replicas)
			kubectl("-n", "aegis-system", "rollout", "status", "deployment/aegis-controller", "--timeout=120s")
		})

		By("stopping every controller replica")
		start := time.Now()
		kubectl("-n", "aegis-system", "scale", "deployment/aegis-controller", "--replicas=0")
		Eventually(alertStates).WithTimeout(4 * time.Minute).Should(HaveKeyWithValue("AegisControllerDown", "pending"))
		pending := time.Since(start)
		// for: 5m, plus target discovery, a scrape and a rule evaluation.
		Eventually(alertStates).WithTimeout(9 * time.Minute).WithPolling(10 * time.Second).
			Should(HaveKeyWithValue("AegisControllerDown", "firing"))
		firing := time.Since(start)

		By("restoring the controller")
		restored := time.Now()
		kubectl("-n", "aegis-system", "scale", "deployment/aegis-controller", "--replicas="+replicas)
		kubectl("-n", "aegis-system", "rollout", "status", "deployment/aegis-controller", "--timeout=120s")
		Eventually(alertStates).WithTimeout(3 * time.Minute).WithPolling(5 * time.Second).ShouldNot(HaveKey("AegisControllerDown"))
		resolved := time.Since(restored)
		// The tenants' applications were untouched while the controller was
		// away and are still Ready once it is back.
		for _, ns := range Tenants {
			kubectl("-n", ns, "wait", "--for=condition=Ready", "platformapplication/hello", "--timeout=120s")
		}
		AddReportEntry("incident exercise: controller down",
			strings.Join([]string{
				fmt.Sprintf("alert pending after %s", pending.Round(time.Second)),
				fmt.Sprintf("alert firing after %s", firing.Round(time.Second)),
				fmt.Sprintf("alert resolved %s after the controller was restored", resolved.Round(time.Second)),
			}, "; "))
		_, _ = fmt.Fprintf(GinkgoWriter, "incident exercise: pending %s, firing %s, resolved %s after restore\n",
			pending.Round(time.Second), firing.Round(time.Second), resolved.Round(time.Second))
	})
})
