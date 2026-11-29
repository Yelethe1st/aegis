//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Yelethe1st/aegis/test/utils"
)

// Mutates only the disposable sample application in team-payments, so it must
// run before Argo CD adopts the samples (make gitops-up).
var _ = Describe("Application lifecycle", Ordered, Label("lifecycle"), func() {
	const ns, app = "team-payments", "hello"
	appLabel := "platform.aegishq.dev/application=" + app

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

	It("records Events for what it changed, with the RBAC generated from its markers", func() {
		// Read through events.k8s.io/v1, the API the controller writes.
		events := func() string {
			return kubectl("-n", ns, "get", "events.events.k8s.io", "-o",
				`jsonpath={range .items[?(@.regarding.kind=="PlatformApplication")]}{.regarding.name} {.reportingController} {.type} {.reason}{"\n"}{end}`)
		}
		Eventually(events).WithTimeout(time.Minute).Should(SatisfyAll(
			ContainSubstring(app+" aegis-controller Normal Created"),
			ContainSubstring(app+" aegis-controller Normal Available"),
		))
		Expect(kubectl("-n", "aegis-system", "logs", "deployment/aegis-controller")).NotTo(ContainSubstring("forbidden"))
	})

	It("diagnoses the application with aegisctl as the tenant developer", func() {
		// A short-lived token for the developer ServiceAccount proves the
		// tenant Role covers every read that status --diagnose makes.
		token := strings.TrimSpace(kubectl("-n", ns, "create", "token", "developer", "--duration=10m"))
		server := kubectl("config", "view", "--raw", "--minify", "-o", "jsonpath={.clusters[0].cluster.server}")
		ca := kubectl("config", "view", "--raw", "--minify", "-o", "jsonpath={.clusters[0].cluster.certificate-authority-data}")
		config := filepath.Join(GinkgoT().TempDir(), "developer.kubeconfig")
		Expect(os.WriteFile(config, []byte(fmt.Sprintf(
			"apiVersion: v1\nkind: Config\ncurrent-context: developer\nclusters:\n- name: lab\n  cluster:\n    server: %s\n    certificate-authority-data: %s\n"+
				"contexts:\n- name: developer\n  context: {cluster: lab, user: developer, namespace: %s}\nusers:\n- name: developer\n  user:\n    token: %s\n",
			server, ca, ns, token)), 0o600)).To(Succeed())

		res, err := utils.Run(nil, "go", "run", "./cmd/aegisctl", "status", "--name", app, "--namespace", ns,
			"--kubeconfig", config, "--diagnose", "--require-ready")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Err()).NotTo(HaveOccurred(), res.Stdout)
		Expect(res.Stdout).To(SatisfyAll(
			ContainSubstring("State: Ready"),
			MatchRegexp(`(?m)^  `+app+`-[a-z0-9]+-[a-z0-9]+: Running, ready, 0 restarts$`),
			MatchRegexp(`(?m) Normal Created PlatformApplication/`+app+`: Created Deployment `+app+`$`),
		))
	})
})
