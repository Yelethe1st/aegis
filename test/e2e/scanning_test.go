//go:build e2e

package e2e

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Yelethe1st/aegis/test/utils"
)

// Needs make scanning-up (after make monitoring-up). Checks that Trivy
// Operator scans each tenant's running workloads, that a planted secret is
// reported by file and rule but never by value, and that each tenant reads
// only its own reports (ADR 0019).
//
// Report contents are never printed: a failed assertion on a report shows
// only a count or a boolean, so a real finding cannot leak into CI logs.
var _ = Describe("Workload scanning (Trivy Operator)", Ordered, Label("scanning"), func() {
	const (
		probeImage = "aegis.local/probe:dev"
		outside    = "scan-probe"
		// The fake key's body planted in the secret fixture
		// (examples/secret-fixture/Dockerfile). It opens nothing.
		plantedBody = "MIIEowIBAAKCAQEAaegisFixtureNotARealKeyForTrivyOperatorEndToEndTests0123456789"
	)
	run := "scan-" + randomSuffix()
	var images map[string]string

	// Only these fields are decoded, so a failed assertion that prints a
	// report shows no finding's matched text.
	type report struct {
		Metadata struct {
			Name   string            `json:"name"`
			Labels map[string]string `json:"labels"`
		} `json:"metadata"`
		Report struct {
			Artifact struct {
				Repository string `json:"repository"`
			} `json:"artifact"`
			Summary map[string]int `json:"summary"`
			Checks  []struct {
				CheckID string `json:"checkID"`
				Success bool   `json:"success"`
			} `json:"checks"`
			Secrets []struct {
				RuleID   string `json:"ruleID"`
				Severity string `json:"severity"`
				Target   string `json:"target"`
			} `json:"secrets"`
		} `json:"report"`
	}
	// reports lists one kind of report in a namespace. The raw JSON is
	// returned too, for checks that must not print it.
	reports := func(ns, kind string) ([]report, string, error) {
		res, err := utils.Kubectl("-n", ns, "get", kind, "-o", "json")
		if err != nil {
			return nil, "", err
		}
		if res.ExitCode != 0 {
			return nil, "", fmt.Errorf("kubectl get %s -n %s: exit %d", kind, ns, res.ExitCode)
		}
		var list struct {
			Items []report `json:"items"`
		}
		if err := jsonUnmarshal(res.Stdout, &list); err != nil {
			return nil, "", err
		}
		return list.Items, res.Stdout, nil
	}
	// forWorkload keeps the reports about a ReplicaSet of the named
	// Deployment, or about the named Pod.
	forWorkload := func(items []report, name string) []report {
		var out []report
		for _, r := range items {
			l := r.Metadata.Labels
			switch l["trivy-operator.resource.kind"] {
			case "ReplicaSet":
				if strings.HasPrefix(l["trivy-operator.resource.name"], name+"-") {
					out = append(out, r)
				}
			case "Pod":
				if l["trivy-operator.resource.name"] == name {
					out = append(out, r)
				}
			}
		}
		return out
	}
	pod := func(name, ns, image string, args ...string) []byte {
		policy := "IfNotPresent"
		if strings.HasPrefix(image, "aegis.local/") {
			policy = "Never"
		}
		return toJSON(map[string]any{"apiVersion": "v1", "kind": "Pod",
			"metadata": map[string]any{"name": name, "namespace": ns, "labels": map[string]string{"aegis-test-run": run}},
			"spec": map[string]any{
				"automountServiceAccountToken": false,
				"securityContext":              map[string]any{"runAsNonRoot": true, "runAsUser": 10001, "seccompProfile": map[string]string{"type": "RuntimeDefault"}},
				"containers": []map[string]any{{
					"name": "main", "image": image, "imagePullPolicy": policy, "args": args,
					"resources": map[string]any{
						"requests": map[string]string{"cpu": "10m", "memory": "16Mi"},
						"limits":   map[string]string{"cpu": "100m", "memory": "32Mi"},
					},
					"securityContext": map[string]any{"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true, "capabilities": map[string]any{"drop": []string{"ALL"}}},
				}},
			}})
	}
	createFrom := func(obj []byte) {
		GinkgoHelper()
		res, err := utils.KubectlStdin(obj, "create", "-f", "-")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Err()).NotTo(HaveOccurred())
	}

	BeforeAll(func() {
		kubectl("-n", "trivy-system", "rollout", "status", "deployment/trivy-operator", "--timeout=120s")
		Expect(jsonUnmarshal(readTestdata("signed-images.json"), &images)).To(Succeed())
		kubectl("create", "namespace", outside)
		DeferCleanup(func() { kubectl("delete", "namespace", outside, "--ignore-not-found", "--timeout=120s") })
	})

	It("runs the operator under the restricted profile", func() {
		Expect(kubectl("get", "namespace", "trivy-system", "-o", "jsonpath={.metadata.labels.pod-security\\.kubernetes\\.io/enforce}")).
			To(Equal("restricted"))
		var pods struct {
			Items []struct {
				Spec struct {
					SecurityContext struct {
						RunAsNonRoot *bool `json:"runAsNonRoot"`
					} `json:"securityContext"`
					Containers []struct {
						SecurityContext struct {
							ReadOnlyRootFilesystem *bool `json:"readOnlyRootFilesystem"`
						} `json:"securityContext"`
					} `json:"containers"`
				} `json:"spec"`
			} `json:"items"`
		}
		Expect(jsonUnmarshal(kubectl("-n", "trivy-system", "get", "pods", "-l", "app.kubernetes.io/name=trivy-operator", "-o", "json"), &pods)).To(Succeed())
		Expect(pods.Items).To(HaveLen(1))
		Expect(pods.Items[0].Spec.SecurityContext.RunAsNonRoot).To(HaveValue(BeTrue()))
		for _, c := range pods.Items[0].Spec.Containers {
			Expect(c.SecurityContext.ReadOnlyRootFilesystem).To(HaveValue(BeTrue()))
		}
	})

	It("scans each tenant's running workloads", func() {
		for _, ns := range Tenants {
			name := run
			By("running the tenant's signed release in " + ns)
			createFrom(toJSON(map[string]any{
				"apiVersion": "platform.aegishq.dev/v1alpha1", "kind": "PlatformApplication",
				"metadata": map[string]any{"name": name, "namespace": ns, "labels": map[string]string{"aegis-test-run": run}},
				"spec":     map[string]any{"image": images[ns], "replicas": 1},
			}))
			DeferCleanup(func() { kubectl("-n", ns, "delete", "papp", name, "--ignore-not-found", "--timeout=90s") })
			kubectl("-n", ns, "wait", "--for=condition=Ready", "platformapplication/"+name, "--timeout=180s")

			By("reporting the image's vulnerabilities, scanned from its registry")
			repo := strings.TrimPrefix(strings.SplitN(images[ns], "@", 2)[0], "ghcr.io/")
			Eventually(func(g Gomega) {
				items, _, err := reports(ns, "vulnerabilityreports")
				g.Expect(err).NotTo(HaveOccurred())
				found := forWorkload(items, name)
				g.Expect(found).To(HaveLen(1), "vulnerability reports for %s/%s", ns, name)
				g.Expect(found[0].Report.Artifact.Repository).To(Equal(repo))
				g.Expect(found[0].Report.Summary).To(HaveKey("criticalCount"))
			}).WithTimeout(10*time.Minute).WithPolling(15*time.Second).Should(Succeed(), ns)

			By("auditing the configuration Aegis rendered: no high or critical findings, and a group ID above 10000")
			Eventually(func(g Gomega) {
				items, _, err := reports(ns, "configauditreports")
				g.Expect(err).NotTo(HaveOccurred())
				found := forWorkload(items, name)
				g.Expect(found).To(HaveLen(1), "config audit reports for %s/%s", ns, name)
				g.Expect(found[0].Report.Summary["criticalCount"]).To(BeZero())
				g.Expect(found[0].Report.Summary["highCount"]).To(BeZero())
				for _, c := range found[0].Report.Checks {
					g.Expect(c.CheckID == "KSV-0021" && !c.Success).To(BeFalse(), "KSV-0021: runAsGroup at or below 10000")
				}
			}).WithTimeout(5*time.Minute).WithPolling(15*time.Second).Should(Succeed(), ns)
		}
	})

	It("reports a planted secret by file and rule, never by value", func() {
		name := run + "-secret"
		createFrom(pod(name, outside, images["secret-fixture"]))
		kubectl("-n", outside, "wait", "--for=condition=Ready", "pod/"+name, "--timeout=180s")

		By("reporting the private key in the image")
		var raw string
		Eventually(func(g Gomega) {
			items, out, err := reports(outside, "exposedsecretreports")
			g.Expect(err).NotTo(HaveOccurred())
			found := forWorkload(items, name)
			g.Expect(found).To(HaveLen(1), "exposed-secret reports for %s", name)
			g.Expect(found[0].Report.Secrets).To(ContainElement(And(
				HaveField("RuleID", "private-key"),
				HaveField("Severity", "HIGH"),
				HaveField("Target", HaveSuffix("etc/aegis/deploy-key.pem")),
			)))
			raw = out
		}).WithTimeout(10 * time.Minute).WithPolling(15 * time.Second).Should(Succeed())

		By("leaving the key's value out of the report and the metrics")
		Expect(strings.Contains(raw, plantedBody)).To(BeFalse(), "an exposed-secret report contains the planted value")
		for _, query := range []string{
			`trivy_image_exposedsecrets{namespace="` + outside + `"} > 0`,
			`ALERTS{alertname="AegisExposedSecret", namespace="` + outside + `"}`,
		} {
			Eventually(values(query)).WithTimeout(5*time.Minute).WithPolling(15*time.Second).ShouldNot(BeEmpty(), query)
		}
		series, err := promGet("/api/v1/series", url.Values{"match[]": {`{namespace="` + outside + `"}`}})
		Expect(err).NotTo(HaveOccurred())
		Expect(strings.Contains(string(series), plantedBody)).To(BeFalse(), "a Prometheus series contains the planted value")
	})

	It("keeps reports within their tenant, by RBAC and by the network", func() {
		kinds := []string{"vulnerabilityreports", "configauditreports", "exposedsecretreports"}
		for i, ns := range Tenants {
			actor := "system:serviceaccount:" + ns + ":developer"
			other := Tenants[1-i]
			for _, kind := range kinds {
				By(fmt.Sprintf("letting %s read its own %s and no one else's", ns, kind))
				can := func(where string) string {
					return strings.TrimSpace(tryKubectl("auth", "can-i", "list", kind+".aquasecurity.github.io", "-n", where, "--as", actor).Stdout)
				}
				Expect(can(ns)).To(Equal("yes"), "%s %s", ns, kind)
				Expect(can(other)).To(Equal("no"), "%s reads %s in %s", ns, kind, other)
				Expect(can(outside)).To(Equal("no"), "%s reads %s in %s", ns, kind, outside)
				res := tryKubectl("-n", other, "get", kind, "--as", actor)
				Expect(res.ExitCode).NotTo(BeZero(), "%s listed %s in %s", ns, kind, other)
				Expect(res.Stderr).To(ContainSubstring("forbidden"))
			}
			for _, check := range [][]string{
				{"list", "clustervulnerabilityreports.aquasecurity.github.io"},
				{"list", "clusterconfigauditreports.aquasecurity.github.io"},
				{"get", "pods", "-n", "trivy-system"},
				{"get", "secrets", "-n", "trivy-system"},
				{"get", "configmaps", "-n", "trivy-system"},
			} {
				res := tryKubectl(append([]string{"auth", "can-i", "--as", actor}, check...)...)
				Expect(strings.TrimSpace(res.Stdout)).To(Equal("no"), "%s %v", actor, check)
			}
		}

		By("dropping connections to the operator and the Trivy server from a tenant and from a namespace without network policy")
		res, err := utils.Run(nil, "docker", "build", "-t", probeImage, "-f", "examples/probe/Dockerfile", ".")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Err()).NotTo(HaveOccurred())
		Expect(utils.LoadImageToKind(probeImage)).To(Succeed())
		// The operator's metrics (its Service is headless, so the name
		// resolves to the Pod and the container port is used) and the Trivy
		// server, which has no token.
		targets := []string{
			"http://trivy-operator.trivy-system.svc.cluster.local:8080/metrics",
			"http://trivy-service.trivy-system.svc.cluster.local:4954/healthz",
		}
		for _, ns := range []string{Tenants[0], Tenants[1], outside} {
			name := run + "-probe"
			createFrom(pod(name, ns, probeImage, "hold"))
			DeferCleanup(func() { kubectl("-n", ns, "delete", "pod", name, "--ignore-not-found", "--timeout=90s") })
			kubectl("-n", ns, "wait", "--for=condition=Ready", "pod/"+name, "--timeout=120s")
			for _, target := range targets {
				res, err := utils.Kubectl("-n", ns, "exec", name, "--", "/probe", "deny", target)
				Expect(err).NotTo(HaveOccurred())
				Expect(res.Err()).NotTo(HaveOccurred(), "%s reached %s: %s", ns, target, res.Stderr)
			}
		}
	})
})
