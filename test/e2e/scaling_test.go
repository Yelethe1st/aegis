//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Yelethe1st/aegis/test/utils"
)

// Needs make scaling-up (metrics-server) and make monitoring-up (the
// benchmark reads the controller's metrics from Prometheus). Run on its own
// (make test-scaling): the benchmark's numbers are only meaningful without
// other suites loading the controller.
var _ = Describe("Scaling", Ordered, Label("scaling"), func() {
	const probeImage = "aegis.local/probe:dev"

	BeforeAll(func() {
		kubectl("-n", "kube-system", "rollout", "status", "deployment/metrics-server", "--timeout=120s")
		kubectl("-n", "aegis-system", "rollout", "status", "deployment/aegis-controller", "--timeout=120s")
		res, err := utils.Run(nil, "docker", "build", "-t", probeImage, "-f", "examples/probe/Dockerfile", ".")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Err()).NotTo(HaveOccurred())
		Expect(utils.LoadImageToKind(probeImage)).To(Succeed())
	})

	// apply submits manifest JSON with strict validation.
	apply := func(manifest []byte) {
		GinkgoHelper()
		res, err := utils.KubectlStdin(manifest, "apply", "--validate=strict", "-f", "-")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Err()).NotTo(HaveOccurred())
	}
	report := func(name, value string) {
		AddReportEntry("scaling: "+name, value)
		_, _ = fmt.Fprintf(GinkgoWriter, "scaling: %s: %s\n", name, value)
	}

	Describe("an autoscaled application", Ordered, func() {
		const (
			ns   = "team-orders"
			app  = "autoscale-demo"
			load = "autoscale-load"
		)
		declaration := func(autoscaling bool) []byte {
			spec := map[string]any{
				"image": "aegis.local/hello:dev", "port": 8080, "replicas": 2,
				// A small CPU request, so the load generator alone pushes
				// utilisation past the target.
				"resources": map[string]any{
					"requests": map[string]string{"cpu": "10m", "memory": "32Mi"},
					"limits":   map[string]string{"cpu": "100m", "memory": "64Mi"},
				},
			}
			if autoscaling {
				spec["autoscaling"] = map[string]int{"minReplicas": 1, "maxReplicas": 3, "targetCPUUtilizationPercentage": 50}
			}
			return toJSON(map[string]any{
				"apiVersion": "platform.aegishq.dev/v1alpha1", "kind": "PlatformApplication",
				"metadata": map[string]any{"name": app, "namespace": ns}, "spec": spec,
			})
		}
		replicas := jsonpath(ns, "deployment", app, "{.spec.replicas}")
		readyReplicas := jsonpath(ns, "deployment", app, "{.status.readyReplicas}")

		BeforeAll(func() {
			DeferCleanup(func() {
				kubectl("-n", ns, "delete", "pod", load, "--ignore-not-found", "--timeout=90s")
				kubectl("-n", ns, "delete", "platformapplication", app, "--ignore-not-found", "--timeout=120s")
			})
			apply(declaration(true))
			kubectl("-n", ns, "wait", "--for=condition=Ready", "platformapplication/"+app, "--timeout=180s")
		})

		It("hands the replica count to a controlled HPA", func() {
			Expect(jsonpath(ns, "hpa", app, "{.metadata.ownerReferences[0].kind}")()).To(Equal("PlatformApplication"))
			Expect(jsonpath(ns, "hpa", app, "{.spec.scaleTargetRef.kind}/{.spec.minReplicas}/{.spec.maxReplicas}")()).To(Equal("Deployment/1/3"))
			// spec.replicas (2) is ignored; the HPA settles on what CPU needs.
			Eventually(jsonpath(ns, "hpa", app, "{.status.currentMetrics[0].resource.current.averageUtilization}")).
				WithTimeout(3 * time.Minute).ShouldNot(BeEmpty())
		})

		It("scales out under load, without Aegis undoing the autoscaler", func() {
			start := time.Now()
			pod := map[string]any{"apiVersion": "v1", "kind": "Pod", "metadata": map[string]any{"name": load, "namespace": ns},
				"spec": map[string]any{
					"automountServiceAccountToken": false,
					"securityContext":              map[string]any{"runAsNonRoot": true, "runAsUser": 10001, "seccompProfile": map[string]string{"type": "RuntimeDefault"}},
					"containers": []map[string]any{{
						"name": "probe", "image": probeImage, "imagePullPolicy": "Never",
						"args": []string{"load", "http://" + app + "." + ns + ".svc.cluster.local:8080/", "200"},
						"resources": map[string]any{
							"requests": map[string]string{"cpu": "100m", "memory": "16Mi"},
							"limits":   map[string]string{"cpu": "200m", "memory": "32Mi"},
						},
						"securityContext": map[string]any{"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true, "capabilities": map[string]any{"drop": []string{"ALL"}}},
					}},
				}}
			res, err := utils.KubectlStdin(toJSON(pod), "create", "-f", "-")
			Expect(err).NotTo(HaveOccurred())
			Expect(res.Err()).NotTo(HaveOccurred())
			Eventually(replicas).WithTimeout(5 * time.Minute).WithPolling(5 * time.Second).Should(Equal("3"))
			Eventually(readyReplicas).WithTimeout(2 * time.Minute).Should(Equal("3"))
			kubectl("-n", ns, "wait", "--for=condition=Ready", "platformapplication/"+app, "--timeout=120s")
			report("scale out 1 → 3 under load", time.Since(start).Round(time.Second).String())

			// Aegis resyncs every 30s; across several resyncs it must leave
			// the autoscaler's count alone and not touch the Deployment.
			generation, err := jsonpath(ns, "deployment", app, "{.metadata.generation}")()
			Expect(err).NotTo(HaveOccurred())
			Consistently(jsonpath(ns, "deployment", app, "{.metadata.generation}/{.spec.replicas}")).
				WithTimeout(75 * time.Second).WithPolling(5 * time.Second).Should(Equal(generation + "/3"))
		})

		It("scales back in once the load stops", func() {
			kubectl("-n", ns, "delete", "pod", load, "--timeout=90s")
			start := time.Now()
			// The HPA scales in after its default 5-minute stabilisation
			// window, which holds the highest recommendation of the last 5
			// minutes. While the load drains it can recommend 2 for a moment,
			// so scale-in can come in two steps, the second up to 5 minutes
			// after the first.
			Eventually(replicas).WithTimeout(8 * time.Minute).WithPolling(10 * time.Second).ShouldNot(Equal("3"))
			first := time.Since(start)
			Eventually(replicas).WithTimeout(12*time.Minute - first).WithPolling(10 * time.Second).Should(Equal("1"))
			kubectl("-n", ns, "wait", "--for=condition=Ready", "platformapplication/"+app, "--timeout=120s")
			report("scale in after the load stopped", fmt.Sprintf("first step down after %s, at minReplicas (1) after %s",
				first.Round(time.Second), time.Since(start).Round(time.Second)))
		})

		It("returns to spec.replicas and removes the HPA when autoscaling is turned off", func() {
			apply(declaration(false))
			Eventually(notFound(ns, "hpa", app)).WithTimeout(time.Minute).Should(BeTrue())
			Eventually(replicas).WithTimeout(time.Minute).Should(Equal("2"))
			kubectl("-n", ns, "wait", "--for=condition=Ready", "platformapplication/"+app, "--timeout=120s")
		})
	})

	// The controller under 10, 50 and 100 applications. The applications run
	// zero replicas, so this measures the control plane (reconciles, API
	// writes, memory), not Pod scheduling on the two-node lab. They live in a
	// namespace of their own, outside the tenants' quotas.
	Describe("the controller", Ordered, func() {
		const ns = "aegis-scale"
		job := `job="aegis-controller-metrics"`

		// scalar runs an instant query that returns at most one sample.
		scalar := func(q string) float64 {
			GinkgoHelper()
			res, err := query(q)
			Expect(err).NotTo(HaveOccurred(), q)
			if len(res) == 0 {
				return 0
			}
			Expect(res).To(HaveLen(1), q)
			v, err := strconv.ParseFloat(fmt.Sprint(res[0].Value[1]), 64)
			Expect(err).NotTo(HaveOccurred())
			return v
		}
		// window is a PromQL range covering everything since start, plus a
		// scrape interval so the last scrape is included.
		window := func(start time.Time) string {
			return fmt.Sprintf("%ds", int(time.Since(start).Seconds())+30)
		}
		// settle waits for Prometheus to scrape the controller after start.
		settle := func() { time.Sleep(35 * time.Second) }
		readyCount := func() (int, error) {
			out, err := utils.MustKubectl("-n", ns, "get", "platformapplications", "-o", "json")
			if err != nil {
				return 0, err
			}
			var list struct {
				Items []struct {
					Metadata struct {
						Generation int64 `json:"generation"`
					} `json:"metadata"`
					Status struct {
						Conditions []struct {
							Type               string `json:"type"`
							Status             string `json:"status"`
							ObservedGeneration int64  `json:"observedGeneration"`
						} `json:"conditions"`
					} `json:"status"`
				} `json:"items"`
			}
			if err := json.Unmarshal([]byte(out), &list); err != nil {
				return 0, err
			}
			n := 0
			for _, a := range list.Items {
				for _, c := range a.Status.Conditions {
					if c.Type == "Ready" && c.Status == "True" && c.ObservedGeneration == a.Metadata.Generation {
						n++
					}
				}
			}
			return n, nil
		}
		total := func() (int, error) {
			out, err := utils.MustKubectl("-n", ns, "get", "platformapplications", "-o", "name")
			return len(strings.Fields(out)), err
		}
		applications := func(n int) []byte {
			items := make([]any, n)
			for i := range items {
				items[i] = map[string]any{
					"apiVersion": "platform.aegishq.dev/v1alpha1", "kind": "PlatformApplication",
					"metadata": map[string]any{"name": fmt.Sprintf("bench-%03d", i), "namespace": ns},
					"spec":     map[string]any{"image": "aegis.local/hello:dev", "replicas": 0},
				}
			}
			return toJSON(map[string]any{"apiVersion": "v1", "kind": "List", "items": items})
		}
		measure := func(start time.Time) string {
			GinkgoHelper()
			w := window(start)
			ctl := `controller="platformapplication"`
			return fmt.Sprintf("reconciles %.0f, reconcile errors %.0f, p99 reconcile %.3fs, max queue depth %.0f, API requests %.0f (writes %.0f), max memory %.0f MiB",
				scalar(`sum(increase(controller_runtime_reconcile_total{`+job+`,`+ctl+`}[`+w+`]))`),
				scalar(`sum(increase(controller_runtime_reconcile_errors_total{`+job+`,`+ctl+`}[`+w+`]))`),
				scalar(`histogram_quantile(0.99, sum by (le) (increase(controller_runtime_reconcile_time_seconds_bucket{`+job+`,`+ctl+`}[`+w+`])))`),
				scalar(`max(max_over_time(workqueue_depth{`+job+`,name="platformapplication"}[`+w+`]))`),
				scalar(`sum(increase(rest_client_requests_total{`+job+`}[`+w+`]))`),
				scalar(`sum(increase(rest_client_requests_total{`+job+`,method=~"POST|PUT|PATCH|DELETE"}[`+w+`]))`),
				scalar(`max(max_over_time(process_resident_memory_bytes{`+job+`}[`+w+`]))`)/(1<<20))
		}

		BeforeAll(func() {
			kubectl("-n", "monitoring", "rollout", "status", "statefulset/prometheus-kube-prometheus-stack-prometheus", "--timeout=120s")
			apply(toJSON(map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{
				"name": ns, "labels": map[string]string{"pod-security.kubernetes.io/enforce": "restricted"},
			}}))
			DeferCleanup(func() {
				kubectl("delete", "namespace", ns, "--ignore-not-found", "--timeout=5m")
			})
		})

		It("measures the idle baseline with no applications in the namespace", func() {
			start := time.Now()
			time.Sleep(2 * time.Minute)
			report("baseline, idle for 2m", measure(start))
		})

		for _, n := range []int{10, 50, 100} {
			It(fmt.Sprintf("converges and cleans up %d applications", n), func() {
				By("creating them in one apply")
				start := time.Now()
				apply(applications(n))
				Eventually(readyCount).WithTimeout(5 * time.Minute).WithPolling(time.Second).Should(Equal(n))
				ready := time.Since(start)
				settle()
				report(fmt.Sprintf("%d applications created", n), fmt.Sprintf("all Ready in %s; %s", ready.Round(time.Second), measure(start)))

				if n == 100 {
					By("idling with 100 applications for two minutes")
					versions := func() (string, error) {
						return utils.MustKubectl("-n", ns, "get", "platformapplications,deployments,services", "-o",
							`jsonpath={range .items[*]}{.kind}/{.metadata.name}={.metadata.resourceVersion}{"\n"}{end}`)
					}
					before, err := versions()
					Expect(err).NotTo(HaveOccurred())
					Expect(strings.Count(before, "\n")).To(Equal(300))
					idle := time.Now()
					time.Sleep(2 * time.Minute)
					// Resyncs read from the cache and write nothing when
					// nothing changed: no application or child may have a new
					// resourceVersion. The client's write count is reported,
					// not asserted: it has no per-resource label and includes
					// leader election renewing its Lease every 2 seconds.
					Expect(versions()).To(Equal(before), "an idle controller rewrote objects")
					report("100 applications idle for 2m", "no object rewritten; "+measure(idle))
				}

				By("deleting them all")
				start = time.Now()
				kubectl("-n", ns, "delete", "platformapplications", "--all", "--wait=false")
				Eventually(total).WithTimeout(5 * time.Minute).WithPolling(time.Second).Should(BeZero())
				deleted := time.Since(start)
				Eventually(func() (string, error) {
					return utils.MustKubectl("-n", ns, "get", "deployments,services", "-o", "name")
				}).WithTimeout(2 * time.Minute).Should(BeEmpty())
				settle()
				report(fmt.Sprintf("%d applications deleted", n), fmt.Sprintf("all gone in %s; %s", deleted.Round(time.Second), measure(start)))
			})
		}
	})
})
