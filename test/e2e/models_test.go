//go:build e2e

package e2e

import (
	"fmt"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Yelethe1st/aegis/test/utils"
)

// Model deployments (ADR 0024), after make models-up (and monitoring-up for
// the metrics). A tenant developer declares a ModelDeployment; the
// controller serves it with the pinned llama.cpp runtime, the model mounted
// from its image. Checks serving, tenant isolation, a failed model rollout
// that never interrupts serving, the revert, metrics and cleanup.
var _ = Describe("Model deployments", Ordered, Label("models"), func() {
	const (
		ns          = "team-payments"
		other       = "team-orders"
		name        = "chat"
		modelImage  = "aegis.local/models/smollm2-135m-instruct:dev"
		brokenImage = "aegis.local/models/absent:dev" // never loaded into Kind
		probeImage  = "aegis.local/probe:dev"
	)
	run := "models-" + randomSuffix()
	developer := "system:serviceaccount:" + ns + ":developer"
	url := fmt.Sprintf("http://%s.%s.svc:8080", name, ns)

	declare := func(image string) {
		GinkgoHelper()
		manifest := map[string]any{
			"apiVersion": "platform.aegishq.dev/v1alpha1", "kind": "ModelDeployment",
			"metadata": map[string]any{"name": name, "namespace": ns},
			"spec":     map[string]any{"model": map[string]any{"image": image, "file": "model.gguf"}},
		}
		res, err := utils.KubectlStdin(toJSON(manifest), "apply", "--validate=strict", "-f", "-", "--as", developer)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Err()).NotTo(HaveOccurred())
	}
	client := func(namespace string) {
		GinkgoHelper()
		pod := map[string]any{"apiVersion": "v1", "kind": "Pod",
			"metadata": map[string]any{"name": run, "namespace": namespace},
			"spec": map[string]any{
				"automountServiceAccountToken": false,
				"securityContext":              map[string]any{"runAsNonRoot": true, "runAsUser": 10001, "seccompProfile": map[string]string{"type": "RuntimeDefault"}},
				"containers": []map[string]any{{
					"name": "probe", "image": probeImage, "imagePullPolicy": "Never", "args": []string{"hold"},
					"resources": map[string]any{
						"requests": map[string]string{"cpu": "10m", "memory": "16Mi"},
						"limits":   map[string]string{"cpu": "100m", "memory": "32Mi"},
					},
					"securityContext": map[string]any{"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true, "capabilities": map[string]any{"drop": []string{"ALL"}}},
				}},
			}}
		res, err := utils.KubectlStdin(toJSON(pod), "apply", "-f", "-")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Err()).NotTo(HaveOccurred())
		DeferCleanup(func() { kubectl("-n", namespace, "delete", "pod", run, "--ignore-not-found", "--timeout=90s") })
		kubectl("-n", namespace, "wait", "--for=condition=Ready", "pod/"+run, "--timeout=90s")
	}
	probe := func(namespace string, args ...string) error {
		res, err := utils.Kubectl(append([]string{"-n", namespace, "exec", run, "--", "/probe"}, args...)...)
		if err != nil {
			return err
		}
		return res.Err()
	}
	ready := jsonpath(ns, "modeldeployment", name, `{.status.conditions[?(@.type=="Ready")].status}`)
	served := jsonpath(ns, "modeldeployment", name, "{.status.model}")

	BeforeAll(func() {
		kubectl("-n", "aegis-system", "get", "podmonitor", "aegis-models") // make models-up after monitoring-up
		Expect(tryKubectl("-n", ns, "get", "modeldeployment", name).ExitCode).NotTo(BeZero(), "%s/%s exists; use a fresh lab", ns, name)
		By("loading the probe image into Kind")
		res, err := utils.Run(nil, "docker", "build", "-t", probeImage, "-f", "examples/probe/Dockerfile", ".")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Err()).NotTo(HaveOccurred())
		Expect(utils.LoadImageToKind(probeImage)).To(Succeed())
		client(ns)
		client(other)
		DeferCleanup(func() {
			kubectl("-n", ns, "delete", "modeldeployment", name, "--ignore-not-found", "--timeout=120s")
		})
	})

	It("serves a model declared by a tenant developer once it is loaded", func() {
		start := time.Now()
		declare(modelImage)
		Eventually(ready).WithTimeout(5 * time.Minute).Should(Equal("True"))
		By(fmt.Sprintf("Ready after %s", time.Since(start).Round(time.Second)))
		Expect(served()).To(Equal(modelImage))
		Expect(jsonpath(ns, "modeldeployment", name, "{.status.url}")()).To(Equal(url))
		// The Pod runs as the restricted profile requires; PSA enforces it too.
		Expect(kubectl("-n", ns, "get", "pods", "-l", "platform.aegishq.dev/model="+name, "-o", "jsonpath={.items[*].spec.securityContext.runAsUser}")).To(Equal("10001"))
		Eventually(func() error { return probe(ns, "complete", url) }).WithTimeout(time.Minute).Should(Succeed())
	})

	It("is unreachable from another tenant", func() {
		Expect(probe(other, "deny", url+"/health")).To(Succeed())
	})

	It("keeps serving the previous model through a failed rollout, until the revert", func() {
		declare(brokenImage)
		// The new replica cannot mount its model, so it never becomes Ready.
		Eventually(jsonpath(ns, "modeldeployment", name, `{.status.conditions[?(@.type=="Ready")].reason}`)).Should(BeElementOf("Progressing", "RolloutFailed"))
		Consistently(func(g Gomega) {
			g.Expect(served()).To(Equal(modelImage), "status.model names the model still serving")
			g.Expect(jsonpath(ns, "modeldeployment", name, "{.status.readyReplicas}")()).To(Equal("1"))
			g.Expect(probe(ns, "complete", url)).To(Succeed())
		}).WithTimeout(90 * time.Second).WithPolling(15 * time.Second).Should(Succeed())
		reason := kubectl("-n", ns, "get", "pods", "-l", "platform.aegishq.dev/model="+name,
			"-o", `jsonpath={.items[*].status.containerStatuses[0].state.waiting.reason}`)
		By("the new replica is waiting: " + reason)

		By("reverting the declaration, as a Git revert would")
		declare(modelImage)
		Eventually(ready).WithTimeout(3 * time.Minute).Should(Equal("True"))
		Eventually(func() int {
			return len(strings.Fields(kubectl("-n", ns, "get", "pods", "-l", "platform.aegishq.dev/model="+name, "-o", "jsonpath={.items[*].metadata.name}")))
		}).Should(Equal(1))
		Expect(probe(ns, "complete", url)).To(Succeed())
	})

	It("exports the runtime's metrics and its readiness to Prometheus, labelled with the tenant", func() {
		Eventually(values(fmt.Sprintf(`sum(llamacpp:tokens_predicted_total{namespace=%q, model=%q})`, ns, name))).
			WithTimeout(3 * time.Minute).Should(ContainElement(Not(Equal("0"))))
		Eventually(values(fmt.Sprintf(`max(aegis_modeldeployment_ready{namespace=%q, name=%q})`, ns, name))).
			WithTimeout(3 * time.Minute).Should(Equal([]string{"1"}))
	})

	It("removes what it created when the model is deleted", func() {
		kubectl("-n", ns, "delete", "modeldeployment", name, "--as", developer, "--timeout=120s")
		for _, kind := range []string{"deployment", "service", "serviceaccount"} {
			Eventually(notFound(ns, kind, name)).Should(BeTrue(), "%s %s/%s remains", kind, ns, name)
		}
		Eventually(func() string {
			return kubectl("-n", ns, "get", "pods", "-l", "platform.aegishq.dev/model="+name, "-o", "name")
		}).Should(BeEmpty())
	})
})
