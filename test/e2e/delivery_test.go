//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Yelethe1st/aegis/test/utils"
)

// Needs make delivery-up (and so make monitoring-up). One application in
// team-payments, under steady load from a probe Pod, goes through a strategy
// switch, a healthy canary, a deliberately failing canary that must abort,
// the revert that recovers it, and a switch back. Each change is a re-apply
// of the declaration, as an Argo CD sync of a reviewed commit would be.
// Timings and the requests callers saw fail are reported for
// docs/validation-delivery.md. Run on its own (make test-delivery).
var _ = Describe("Progressive delivery", Ordered, Label("delivery"), func() {
	const (
		ns         = "team-payments"
		app        = "canary-demo"
		load       = "canary-load"
		probeImage = "aegis.local/probe:dev"
		v1         = "aegis.local/hello:canary-v1"
		v2         = "aegis.local/hello:canary-v2"
		faulty     = "aegis.local/hello:canary-faulty"
	)

	// declaration is the PlatformApplication a team would commit. Small
	// resources keep the strategy switch, which briefly runs both
	// workloads, inside the tenant's quota.
	declaration := func(image string, canary bool) []byte {
		spec := map[string]any{
			"image": image, "port": 8080, "replicas": 4,
			"resources": map[string]any{
				"requests": map[string]string{"cpu": "50m", "memory": "32Mi"},
				"limits":   map[string]string{"cpu": "200m", "memory": "64Mi"},
			},
		}
		if canary {
			spec["rollout"] = map[string]any{
				"strategy": "Canary",
				"canary": map[string]any{
					"steps":    []map[string]int{{"weight": 25, "pauseSeconds": 30}, {"weight": 50, "pauseSeconds": 30}},
					"analysis": map[string]int{"minSuccessPercent": 95},
				},
			}
		}
		return toJSON(map[string]any{
			"apiVersion": "platform.aegishq.dev/v1alpha1", "kind": "PlatformApplication",
			"metadata": map[string]any{"name": app, "namespace": ns}, "spec": spec,
		})
	}
	apply := func(image string, canary bool) {
		GinkgoHelper()
		res, err := utils.KubectlStdin(declaration(image, canary), "apply", "--validate=strict", "-f", "-")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Err()).NotTo(HaveOccurred())
	}

	type condition struct {
		Type               string `json:"type"`
		Status             string `json:"status"`
		Reason             string `json:"reason"`
		Message            string `json:"message"`
		ObservedGeneration int64  `json:"observedGeneration"`
	}
	// readyFor polls until the Ready condition, computed for the current
	// generation, has the given status and reason.
	readyFor := func(status, reason string, timeout time.Duration) {
		GinkgoHelper()
		Eventually(func(g Gomega) {
			var obj struct {
				Metadata struct {
					Generation int64 `json:"generation"`
				} `json:"metadata"`
				Status struct {
					Conditions []condition `json:"conditions"`
				} `json:"status"`
			}
			g.Expect(utils.GetJSON(&obj, ns, "platformapplication", app)).To(Succeed())
			var ready *condition
			for i := range obj.Status.Conditions {
				if obj.Status.Conditions[i].Type == "Ready" {
					ready = &obj.Status.Conditions[i]
				}
			}
			g.Expect(ready).NotTo(BeNil())
			g.Expect(ready.ObservedGeneration).To(Equal(obj.Metadata.Generation))
			g.Expect([]string{ready.Status, ready.Reason}).To(Equal([]string{status, reason}), ready.Message)
		}).WithTimeout(timeout).WithPolling(2 * time.Second).Should(Succeed())
	}

	type tally struct{ ok, failed int }
	// requests reads the load generator's latest cumulative counts.
	requests := func() tally {
		GinkgoHelper()
		var t tally
		Eventually(func() error {
			out, err := utils.MustKubectl("-n", ns, "logs", load, "--tail=1")
			if err != nil {
				return err
			}
			_, err = fmt.Sscanf(strings.TrimSpace(out), "ok=%d failed=%d", &t.ok, &t.failed)
			return err
		}).WithTimeout(30 * time.Second).Should(Succeed())
		return t
	}
	// served reports what callers saw between two readings.
	served := func(from, to tally) (int, int) { return to.ok - from.ok, to.failed - from.failed }
	report := func(name string, took time.Duration, from, to tally) {
		ok, failed := served(from, to)
		entry := fmt.Sprintf("%s in %s; requests ok=%d failed=%d", name, took.Round(time.Second), ok, failed)
		AddReportEntry("delivery: "+name, entry)
		_, _ = fmt.Fprintln(GinkgoWriter, "delivery: "+entry)
	}
	// atMostOnePercentFailed bounds the requests lost while Pods are
	// replaced: the sample image has no graceful shutdown, so a request in
	// flight on a stopping Pod can fail.
	atMostOnePercentFailed := func(from, to tally) {
		GinkgoHelper()
		ok, failed := served(from, to)
		Expect(ok).To(BeNumerically(">", 0), "the load generator made no progress")
		Expect(failed*100).To(BeNumerically("<=", ok+failed), "failed %d of %d requests", failed, ok+failed)
	}

	rolloutField := func(path string) func() (string, error) {
		return jsonpath(ns, "rollouts.argoproj.io", app, path)
	}
	// analysisRuns maps each AnalysisRun for the Rollout's current pod
	// template hash to its phase.
	analysisRuns := func() (map[string]string, error) {
		hash, err := rolloutField("{.status.currentPodHash}")()
		if err != nil {
			return nil, err
		}
		out, err := utils.MustKubectl("-n", ns, "get", "analysisruns.argoproj.io", "-l", "rollouts-pod-template-hash="+hash, "-o", "json")
		if err != nil {
			return nil, err
		}
		var list struct {
			Items []struct {
				Metadata struct {
					Name string `json:"name"`
				} `json:"metadata"`
				Status struct {
					Phase string `json:"phase"`
				} `json:"status"`
			} `json:"items"`
		}
		if err := json.Unmarshal([]byte(out), &list); err != nil {
			return nil, err
		}
		phases := map[string]string{}
		for _, r := range list.Items {
			phases[r.Metadata.Name] = r.Status.Phase
		}
		return phases, nil
	}
	// podsRunning counts the application's Pods running image that are not
	// terminating.
	podsRunning := func(image string) func() (int, error) {
		return func() (int, error) {
			out, err := utils.MustKubectl("-n", ns, "get", "pods", "-l", "platform.aegishq.dev/application="+app, "-o", "json")
			if err != nil {
				return 0, err
			}
			var list struct {
				Items []struct {
					Metadata struct {
						DeletionTimestamp *string `json:"deletionTimestamp"`
					} `json:"metadata"`
					Spec struct {
						Containers []struct {
							Image string `json:"image"`
						} `json:"containers"`
					} `json:"spec"`
				} `json:"items"`
			}
			if err := json.Unmarshal([]byte(out), &list); err != nil {
				return 0, err
			}
			n := 0
			for _, p := range list.Items {
				if p.Metadata.DeletionTimestamp == nil && p.Spec.Containers[0].Image == image {
					n++
				}
			}
			return n, nil
		}
	}
	restrictedPod := func(name, namespace string, args []string) []byte {
		return toJSON(map[string]any{"apiVersion": "v1", "kind": "Pod",
			"metadata": map[string]any{"name": name, "namespace": namespace},
			"spec": map[string]any{
				"automountServiceAccountToken": false,
				"securityContext":              map[string]any{"runAsNonRoot": true, "runAsUser": 10001, "seccompProfile": map[string]string{"type": "RuntimeDefault"}},
				"containers": []map[string]any{{
					"name": "probe", "image": probeImage, "imagePullPolicy": "Never", "args": args,
					"resources": map[string]any{
						"requests": map[string]string{"cpu": "50m", "memory": "16Mi"},
						"limits":   map[string]string{"cpu": "100m", "memory": "32Mi"},
					},
					"securityContext": map[string]any{"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true, "capabilities": map[string]any{"drop": []string{"ALL"}}},
				}},
			}})
	}
	createPod := func(name, namespace string, args []string) {
		GinkgoHelper()
		res, err := utils.KubectlStdin(restrictedPod(name, namespace, args), "create", "-f", "-")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Err()).NotTo(HaveOccurred())
		DeferCleanup(func() {
			kubectl("-n", namespace, "delete", "pod", name, "--ignore-not-found", "--timeout=90s")
		})
		kubectl("-n", namespace, "wait", "--for=condition=Ready", "pod/"+name, "--timeout=120s")
	}

	BeforeAll(func() {
		kubectl("-n", "argo-rollouts", "rollout", "status", "deployment/argo-rollouts", "--timeout=120s")
		kubectl("-n", "aegis-system", "rollout", "status", "deployment/aegis-controller", "--timeout=120s")
		kubectl("get", "clusteranalysistemplates.argoproj.io", "aegis-success-rate")

		By("building the sample releases and the load generator")
		for _, build := range [][]string{
			{"build", "-t", v1, "-t", v2, "-f", "examples/hello/Dockerfile", "."},
			{"build", "--build-arg", "FAULT=1", "-t", faulty, "-f", "examples/hello/Dockerfile", "."},
			{"build", "-t", probeImage, "-f", "examples/probe/Dockerfile", "."},
		} {
			res, err := utils.Run(nil, "docker", build...)
			Expect(err).NotTo(HaveOccurred())
			Expect(res.Err()).NotTo(HaveOccurred())
		}
		for _, image := range []string{v1, v2, faulty, probeImage} {
			Expect(utils.LoadImageToKind(image)).To(Succeed())
		}
		DeferCleanup(func() {
			kubectl("-n", ns, "delete", "platformapplication", app, "--ignore-not-found", "--timeout=120s")
		})

		By("running the application as a rolling update, under load")
		apply(v1, false)
		readyFor("True", "Available", 3*time.Minute)
		createPod(load, ns, []string{"load", "http://" + app + "." + ns + ".svc.cluster.local:8080/"})
		Eventually(func() int { return requests().ok }).WithTimeout(time.Minute).Should(BeNumerically(">", 0))
	})

	It("switches a rolling update to a canary without dropping requests", func() {
		before, start := requests(), time.Now()
		apply(v1, true)
		readyFor("True", "Available", 4*time.Minute)
		Eventually(notFound(ns, "deployment", app)).WithTimeout(time.Minute).Should(BeTrue())
		Expect(rolloutField("{.metadata.ownerReferences[0].kind}")()).To(Equal("PlatformApplication"))
		Expect(rolloutField("{.status.phase}")()).To(Equal("Healthy"))
		after := requests()
		report("switch from Deployment to Rollout", time.Since(start), before, after)
		atMostOnePercentFailed(before, after)
	})

	It("promotes a healthy release through every analysis gate", func() {
		before, start := requests(), time.Now()
		apply(v2, true)
		readyFor("False", "Progressing", time.Minute)
		readyFor("True", "Available", 6*time.Minute)
		after, took := requests(), time.Since(start)
		Expect(podsRunning(v2)()).To(Equal(4))
		// One gate per step, each passed on real measurements of the canary.
		Expect(analysisRuns()).To(And(HaveLen(2), HaveEach("Successful")))
		report("healthy canary promoted (25% and 50% steps, 30s pauses, two analysis gates)", took, before, after)
		atMostOnePercentFailed(before, after)

		By("scraping the canary Pods through the tenant's network policy")
		Eventually(values(`count(up{namespace="` + ns + `", application="` + app + `"} == 1)`)).
			WithTimeout(2 * time.Minute).Should(Equal([]string{"4"}))
	})

	It("admits only the platform Prometheus to tenant application ports", func() {
		// A Pod in the monitoring namespace that is not Prometheus, against
		// the analysed application here and the sample in the other tenant.
		const intruder = "delivery-intruder"
		createPod(intruder, "monitoring", []string{"hold"})
		for _, target := range []struct{ namespace, selector string }{
			{ns, "platform.aegishq.dev/application=" + app},
			{"team-orders", "platform.aegishq.dev/application=hello"},
		} {
			ip := kubectl("-n", target.namespace, "get", "pods", "-l", target.selector, "-o", "jsonpath={.items[0].status.podIP}")
			Expect(ip).NotTo(BeEmpty())
			Eventually(func() error {
				res, err := utils.Kubectl("-n", "monitoring", "exec", intruder, "--", "/probe", "deny", "http://"+ip+":8080/metrics")
				if err != nil {
					return err
				}
				return res.Err()
			}).WithTimeout(35*time.Second).WithPolling(time.Second).Should(Succeed(), target.namespace)
		}
	})

	It("aborts a failing release at its first gate and keeps serving the stable version", func() {
		before, start := requests(), time.Now()
		apply(faulty, true)
		readyFor("False", "RolloutFailed", 4*time.Minute)
		aborted := time.Since(start)
		Expect(rolloutField("{.status.abort}")()).To(Equal("true"))
		Expect(analysisRuns()).To(And(HaveLen(1), HaveEach("Failed")), "the first gate fails and no later step runs")
		Expect(kubectl("-n", ns, "get", "events", "--field-selector", "involvedObject.name="+app+",reason=RolloutFailed", "-o", "name")).NotTo(BeEmpty())

		By("scaling the canary away while every stable Pod keeps serving")
		Eventually(podsRunning(faulty)).WithTimeout(2 * time.Minute).Should(BeZero())
		Eventually(podsRunning(v2)).WithTimeout(2 * time.Minute).Should(Equal(4))
		after := requests()
		report("failing canary aborted (time to RolloutFailed)", aborted, before, after)
		// Callers saw failures only while the canary had its share of Pods;
		// once it is gone, none.
		quiet := requests()
		time.Sleep(20 * time.Second)
		_, failed := served(quiet, requests())
		Expect(failed).To(BeZero(), "requests still failing after the abort")

		By("paging the tenant through the readiness alert")
		Eventually(alertStates).WithTimeout(3 * time.Minute).
			Should(HaveKeyWithValue("AegisApplicationNotReady "+ns+"/"+app, "pending"))
	})

	It("recovers when the release is reverted in the declaration", func() {
		before, start := requests(), time.Now()
		apply(v2, true)
		readyFor("True", "Available", 3*time.Minute)
		after := requests()
		report("revert to the stable release", time.Since(start), before, after)
		Expect(rolloutField("{.status.abort}")()).NotTo(Equal("true"))
		Expect(podsRunning(faulty)()).To(BeZero())
		Expect(podsRunning(v2)()).To(Equal(4))
		_, failed := served(before, after)
		Expect(failed).To(BeZero(), "the revert went straight back to the stable Pods")
		Eventually(alertStates).WithTimeout(3 * time.Minute).
			ShouldNot(HaveKey("AegisApplicationNotReady " + ns + "/" + app))
	})

	It("switches back to a rolling update, removing the Rollout and its AnalysisRuns", func() {
		before, start := requests(), time.Now()
		apply(v2, false)
		readyFor("True", "Available", 4*time.Minute)
		Eventually(notFound(ns, "rollouts.argoproj.io", app)).WithTimeout(time.Minute).Should(BeTrue())
		Expect(jsonpath(ns, "deployment", app, "{.metadata.ownerReferences[0].kind}")()).To(Equal("PlatformApplication"))
		// AnalysisRuns are owned by the Rollout; the garbage collector
		// removes them with it.
		Eventually(func() (string, error) {
			return utils.MustKubectl("-n", ns, "get", "analysisruns.argoproj.io", "-o", "name")
		}).WithTimeout(2 * time.Minute).Should(BeEmpty())
		after := requests()
		report("switch from Rollout to Deployment", time.Since(start), before, after)
		atMostOnePercentFailed(before, after)
	})
})
