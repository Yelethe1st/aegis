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
	const job = "aegis-controller-metrics"

	BeforeAll(func() {
		kubectl("-n", "monitoring", "rollout", "status", "statefulset/prometheus-kube-prometheus-stack-prometheus", "--timeout=120s")
		kubectl("-n", "monitoring", "rollout", "status", "statefulset/alertmanager-kube-prometheus-stack-alertmanager", "--timeout=120s")
		kubectl("-n", "monitoring", "rollout", "status", "deployment/alert-receiver", "--timeout=120s")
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
				"AegisWorkQueueBacklog", "AegisApplicationNotReady", "AegisModelDeploymentNotReady"))
		}).WithTimeout(3 * time.Minute).Should(Succeed())
		// A Prometheus that has just started can evaluate AegisControllerDown
		// before its first scrape of the controller and hold it pending until
		// the next evaluation (30s), so wait for that to settle. Nothing in a
		// healthy lab may stay active.
		Eventually(alertStates).WithTimeout(2 * time.Minute).WithPolling(5 * time.Second).Should(BeEmpty())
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

		// The receiver keeps every alert it was sent; count only new ones.
		seen := map[string]int{}
		for _, r := range []string{"platform", "team-payments", "team-orders"} {
			list, err := delivered(r)
			Expect(err).NotTo(HaveOccurred())
			seen[r] = len(list)
		}
		controllerDown := func(receiver string) func() ([]string, error) {
			return func() ([]string, error) {
				list, err := delivered(receiver)
				if err != nil {
					return nil, err
				}
				var states []string
				for _, n := range list[seen[receiver]:] {
					if n.Labels["alertname"] == "AegisControllerDown" {
						states = append(states, n.Status)
					}
				}
				return states, nil
			}
		}

		By("stopping every controller replica")
		start := time.Now()
		kubectl("-n", "aegis-system", "scale", "deployment/aegis-controller", "--replicas=0")
		Eventually(alertStates).WithTimeout(4 * time.Minute).Should(HaveKeyWithValue("AegisControllerDown", "pending"))
		pending := time.Since(start)
		// for: 5m, plus target discovery, a scrape and a rule evaluation.
		Eventually(alertStates).WithTimeout(9 * time.Minute).WithPolling(10 * time.Second).
			Should(HaveKeyWithValue("AegisControllerDown", "firing"))
		firing := time.Since(start)

		By("paging the platform team, and no tenant")
		// group_wait (30s) after Alertmanager first hears of it.
		Eventually(controllerDown("platform")).WithTimeout(3 * time.Minute).WithPolling(5 * time.Second).Should(ContainElement("firing"))
		paged := time.Since(start)
		for _, ns := range Tenants {
			Expect(controllerDown(ns)()).To(BeEmpty(), ns+" was paged for the platform's alert")
		}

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
				fmt.Sprintf("platform receiver paged after %s", paged.Round(time.Second)),
				fmt.Sprintf("alert resolved %s after the controller was restored", resolved.Round(time.Second)),
			}, "; "))
		_, _ = fmt.Fprintf(GinkgoWriter, "incident exercise: pending %s, firing %s, paged %s, resolved %s after restore\n",
			pending.Round(time.Second), firing.Round(time.Second), paged.Round(time.Second), resolved.Round(time.Second))
	})

	It("routes each tenant's alerts to that tenant only, and critical ones to the platform too", func() {
		receivers := []string{"platform", "team-payments", "team-orders", "nosy"}
		seen := map[string]int{}
		for _, r := range receivers {
			list, err := delivered(r)
			Expect(err).NotTo(HaveOccurred())
			seen[r] = len(list)
		}
		run := fmt.Sprint(time.Now().UnixNano())

		By("adding a team-orders route that tries to take team-payments' alerts")
		// A tenant's own AlertmanagerConfig, however it matches, sees only
		// its own namespace's alerts: the operator adds the matcher.
		nosy := `apiVersion: monitoring.coreos.com/v1alpha1
kind: AlertmanagerConfig
metadata:
  name: e2e-nosy
  namespace: team-orders
  labels: {app.kubernetes.io/part-of: aegis}
spec:
  route:
    receiver: nosy
    matchers: [{name: namespace, value: team-payments}]
  receivers:
    - name: nosy
      webhookConfigs: [{url: "http://alert-receiver.monitoring.svc:8080/nosy", sendResolved: true}]
`
		res, err := utils.KubectlStdin([]byte(nosy), "apply", "--validate=strict", "-f", "-")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Err()).NotTo(HaveOccurred())
		DeferCleanup(func() {
			kubectl("-n", "team-orders", "delete", "alertmanagerconfig", "e2e-nosy", "--ignore-not-found")
		})
		// The operator regenerates the configuration and the reloader loads it.
		Eventually(func(g Gomega) {
			routes, err := loadedRoutes()
			g.Expect(err).NotTo(HaveOccurred())
			for _, ns := range Tenants {
				r, err := routeFor(routes, ns+"/tenant-alerts")
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(r.Continue).To(BeTrue())
				g.Expect(r.Matchers).To(ContainElement(`namespace="` + ns + `"`))
			}
			r, err := routeFor(routes, "nosy")
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(r.Matchers).To(ContainElements(`namespace="team-payments"`, `namespace="team-orders"`))
		}).WithTimeout(3 * time.Minute).WithPolling(5 * time.Second).Should(Succeed())

		By("firing a warning in team-payments, a critical alert in team-orders and a platform warning")
		rule := fmt.Sprintf(`apiVersion: monitoring.coreos.com/v1
kind: PrometheusRule
metadata:
  name: e2e-routing
  namespace: aegis-system
  labels: {app.kubernetes.io/part-of: aegis}
spec:
  groups:
    - name: e2e-routing
      interval: 10s
      rules:
        - {alert: AegisE2ERouting, expr: vector(1), labels: {case: payments, namespace: team-payments, severity: warning, run: "%[1]s"}}
        - {alert: AegisE2ERouting, expr: vector(1), labels: {case: orders, namespace: team-orders, severity: critical, run: "%[1]s"}}
        - {alert: AegisE2ERouting, expr: vector(1), labels: {case: platform, severity: warning, run: "%[1]s"}}
`, run)
		start := time.Now()
		res, err = utils.KubectlStdin([]byte(rule), "apply", "--validate=strict", "-f", "-")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Err()).NotTo(HaveOccurred())
		DeferCleanup(func() {
			kubectl("-n", "aegis-system", "delete", "prometheusrule", "e2e-routing", "--ignore-not-found")
		})
		cases := func(receiver string) ([]string, error) {
			list, err := delivered(receiver)
			if err != nil {
				return nil, err
			}
			found := map[string]bool{}
			for _, n := range list[seen[receiver]:] {
				if n.Labels["alertname"] == "AegisE2ERouting" && n.Labels["run"] == run && n.Status == "firing" {
					found[n.Labels["case"]] = true
				}
			}
			var out []string
			for c := range found {
				out = append(out, c)
			}
			return out, nil
		}
		Eventually(func(g Gomega) {
			for receiver, want := range map[string][]string{
				"team-payments": {"payments"},
				"team-orders":   {"orders"},
				"platform":      {"orders", "platform"},
			} {
				got, err := cases(receiver)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(got).To(ConsistOf(want), receiver)
			}
		}).WithTimeout(4 * time.Minute).WithPolling(5 * time.Second).Should(Succeed())
		routed := time.Since(start)

		By("telling no one else, over another group_wait")
		Consistently(func(g Gomega) {
			for receiver, want := range map[string][]string{
				"team-payments": {"payments"},
				"team-orders":   {"orders"},
				"platform":      {"orders", "platform"},
				"nosy":          nil,
			} {
				got, err := cases(receiver)
				g.Expect(err).NotTo(HaveOccurred())
				if want == nil {
					g.Expect(got).To(BeEmpty(), receiver)
				} else {
					g.Expect(got).To(ConsistOf(want), receiver)
				}
			}
		}).WithTimeout(45 * time.Second).WithPolling(5 * time.Second).Should(Succeed())
		AddReportEntry("alert routing", fmt.Sprintf("every receiver had its alerts %s after the rules were applied", routed.Round(time.Second)))
		_, _ = fmt.Fprintf(GinkgoWriter, "alert routing: delivered %s after the rules were applied\n", routed.Round(time.Second))
	})
})
