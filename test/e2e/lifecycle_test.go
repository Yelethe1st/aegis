//go:build e2e

package e2e

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// Mutates only the disposable sample application in team-payments, so it must
// run before Argo CD adopts the samples (make gitops-up).
var _ = Describe("Application lifecycle", Ordered, Label("lifecycle"), func() {
	const ns, app = "team-payments", "hello"
	appLabel := "platform.aegis.dev/application=" + app

	BeforeAll(func() {
		res := tryKubectl("-n", "argocd", "get", "application", "aegis-payments-dev")
		if res.ExitCode == 0 {
			Fail("Argo CD manages the samples; run the lifecycle suite before make gitops-up and use make test-gitops after adoption")
		}
		kubectl("-n", ns, "wait", "--for=condition=Ready", "platformapplication/"+app, "--timeout=120s")
	})

	It("scales the generated Deployment when the application changes", func() {
		kubectl("-n", ns, "patch", "platformapplication", app, "--type=merge", "-p", `{"spec":{"replicas":2}}`)
		Eventually(jsonpath(ns, "deployment", app, "{.spec.replicas}")).WithTimeout(time.Minute).Should(Equal("2"))
		kubectl("-n", ns, "rollout", "status", "deployment/"+app, "--timeout=120s")
	})

	It("recreates a deleted owned Service without duplicating the application", func() {
		kubectl("-n", ns, "delete", "service", app)
		Eventually(func() int { return tryKubectl("-n", ns, "get", "service", app).ExitCode }).WithTimeout(time.Minute).Should(BeZero())
		Expect(kubectl("-n", ns, "get", "deployments", "-l", appLabel, "-o", "name")).To(Equal("deployment.apps/" + app + "\n"))
	})

	It("converges after a controller restart, since desired state lives in Kubernetes", func() {
		kubectl("-n", "aegis-system", "rollout", "restart", "deployment/aegis-controller")
		kubectl("-n", "aegis-system", "rollout", "status", "deployment/aegis-controller", "--timeout=120s")
		kubectl("-n", ns, "wait", "--for=condition=Ready", "platformapplication/"+app, "--timeout=120s")
	})

	It("finalizes deletion and garbage-collects dependents", func() {
		kubectl("-n", ns, "delete", "platformapplication", app, "--timeout=90s")
		kubectl("-n", ns, "wait", "--for=delete", "deployment/"+app, "--timeout=90s")
		kubectl("-n", ns, "wait", "--for=delete", "service/"+app, "--timeout=90s")
		// ReplicaSets and Pods are removed by the garbage collector, which
		// envtest does not run.
		Eventually(func() string {
			return kubectl("-n", ns, "get", "replicasets,pods", "-l", appLabel, "-o", "name")
		}).WithTimeout(2 * time.Minute).Should(BeEmpty())
	})

	It("recreates the application from its declaration", func() {
		kubectl("apply", "--validate=strict", "-f", "config/samples/application.yaml")
		kubectl("-n", ns, "wait", "--for=condition=Ready", "platformapplication/"+app, "--timeout=120s")
	})
})
