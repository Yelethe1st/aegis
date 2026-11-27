//go:build e2e

package e2e

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"aegis.dev/aegis/test/utils"
)

// Destructive only to uniquely labelled fixtures in the disposable lab. Runs
// as administrator: impersonation exercises developer privileges, while the
// network and quota fixtures need permissions denied to developers.
var _ = Describe("Tenant isolation", Ordered, Label("isolation"), func() {
	const probeImage = "aegis-probe:dev"
	run := "isolation-" + randomSuffix()
	// Per tenant: the hello Service URL and the backing Pod IP URL.
	targets := map[string][2]string{}

	meta := func(name, ns string) map[string]any {
		return map[string]any{"name": name, "namespace": ns, "labels": map[string]string{"aegis-test-run": run}}
	}
	application := func(name, ns string) map[string]any {
		return map[string]any{
			"apiVersion": "platform.aegis.dev/v1alpha1", "kind": "PlatformApplication",
			"metadata": meta(name, ns), "spec": map[string]any{"image": "aegis-hello:dev", "replicas": 0},
		}
	}
	probePod := func(name, ns, cpu string) map[string]any {
		return map[string]any{"apiVersion": "v1", "kind": "Pod", "metadata": meta(name, ns), "spec": map[string]any{
			"automountServiceAccountToken": false,
			// The probe runs on the control-plane node so traffic to the
			// worker-hosted server crosses nodes.
			"nodeSelector":    map[string]string{"kubernetes.io/hostname": "aegis-control-plane"},
			"tolerations":     []map[string]string{{"key": "node-role.kubernetes.io/control-plane", "operator": "Exists", "effect": "NoSchedule"}},
			"securityContext": map[string]any{"runAsNonRoot": true, "runAsUser": 10001, "seccompProfile": map[string]string{"type": "RuntimeDefault"}},
			"containers": []map[string]any{{
				"name": "probe", "image": probeImage, "imagePullPolicy": "Never",
				"resources": map[string]any{
					"requests": map[string]string{"cpu": cpu, "memory": "16Mi"},
					"limits":   map[string]string{"cpu": cpu, "memory": "32Mi"},
				},
				"securityContext": map[string]any{"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true, "capabilities": map[string]any{"drop": []string{"ALL"}}},
			}},
		}}
	}
	networkPolicy := func(name, ns, direction, other string) map[string]any {
		peer := map[string]any{"namespaceSelector": map[string]any{"matchLabels": map[string]string{"kubernetes.io/metadata.name": other}}}
		ports := []map[string]any{{"protocol": "TCP", "port": 8080}}
		var selector map[string]any
		var rule map[string]any
		if direction == "Egress" {
			peer["podSelector"] = map[string]any{"matchLabels": map[string]string{"platform.aegis.dev/application": "hello"}}
			selector = map[string]any{"matchLabels": map[string]string{"aegis-test-run": run}}
			rule = map[string]any{"to": []any{peer}, "ports": ports}
		} else {
			peer["podSelector"] = map[string]any{"matchLabels": map[string]string{"aegis-test-run": run}}
			selector = map[string]any{"matchLabels": map[string]string{"platform.aegis.dev/application": "hello"}}
			rule = map[string]any{"from": []any{peer}, "ports": ports}
		}
		return map[string]any{"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicy", "metadata": meta(name, ns),
			"spec": map[string]any{"podSelector": selector, "policyTypes": []string{direction}, strings.ToLower(direction): []any{rule}}}
	}

	// create submits obj, optionally impersonating actor, and registers
	// cleanup. With a non-empty rejection it expects admission to fail with
	// that message instead.
	create := func(obj map[string]any, actor, rejection string) {
		GinkgoHelper()
		args := []string{"create", "-f", "-", "-o", "name"}
		if actor != "" {
			args = append(args, "--as", actor)
		}
		res, err := utils.KubectlStdin(toJSON(obj), args...)
		Expect(err).NotTo(HaveOccurred())
		m := obj["metadata"].(map[string]any)
		kind, name, ns := obj["kind"].(string), m["name"].(string), m["namespace"].(string)
		if res.ExitCode == 0 {
			DeferCleanup(func() {
				kubectl("-n", ns, "delete", kind, name, "--ignore-not-found", "--timeout=90s")
			})
		}
		if rejection != "" {
			Expect(res.ExitCode).NotTo(BeZero(), "unexpected admission of %s %s/%s", kind, ns, name)
			Expect(res.Stderr).To(ContainSubstring(rejection))
			return
		}
		Expect(res.Err()).NotTo(HaveOccurred())
	}
	deletePolicy := func(name, ns string) {
		GinkgoHelper()
		kubectl("-n", ns, "delete", "networkpolicy", name, "--ignore-not-found", "--timeout=90s")
	}
	// probe runs the probe binary in the tenant's probe Pod. converge retries
	// for 35s while network policy changes propagate.
	probe := func(ns, mode, target string, converge bool) {
		GinkgoHelper()
		attempt := func() error {
			res, err := utils.Kubectl("-n", ns, "exec", run, "--", "/probe", mode, target)
			if err != nil {
				return err
			}
			return res.Err()
		}
		if !converge {
			Expect(attempt()).To(Succeed(), "%s %s %s", ns, mode, target)
			return
		}
		Eventually(attempt).WithTimeout(35*time.Second).WithPolling(time.Second).Should(Succeed(), "%s %s %s", ns, mode, target)
	}
	access := func(actor, ns, verb, resource string, allowed bool) {
		GinkgoHelper()
		res := tryKubectl("auth", "can-i", verb, resource, "-n", ns, "--as", actor)
		want, code := "no", 1
		if allowed {
			want, code = "yes", 0
		}
		Expect(strings.TrimSpace(res.Stdout)).To(Equal(want), "%s %s %s in %s: %s", actor, verb, resource, ns, res.Stderr)
		Expect(res.ExitCode).To(Equal(code))
	}
	developer := func(ns string) string { return "system:serviceaccount:" + ns + ":developer" }

	BeforeAll(func() {
		By("loading the probe image into Kind")
		kubectl("-n", "kube-system", "rollout", "status", "daemonset/calico-node", "--timeout=60s")
		res, err := utils.Run(nil, "docker", "build", "-t", probeImage, "-f", "examples/probe/Dockerfile", ".")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Err()).NotTo(HaveOccurred())
		Expect(utils.LoadImageToKind(probeImage)).To(Succeed())

		for _, ns := range Tenants {
			By("requiring a fresh lab in " + ns)
			// Refuse a populated lab rather than consume its quota or change its policies.
			Expect(strings.Fields(kubectl("-n", ns, "get", "papp", "-o", "jsonpath={.items[*].metadata.name}"))).
				To(Equal([]string{"hello"}), "%s must contain only the hello sample; use a fresh lab", ns)
			Expect(strings.Fields(kubectl("-n", ns, "get", "networkpolicy", "-o", "jsonpath={.items[*].metadata.name}"))).
				To(Equal([]string{"tenant-isolation"}), "%s has unexpected policies; use a fresh lab", ns)
			kubectl("-n", ns, "wait", "--for=condition=Ready", "papp/hello", "--timeout=90s")
			kubectl("-n", ns, "wait", `--for=jsonpath={.status.used.count/platformapplications\.platform\.aegis\.dev}`, "quota/tenant-budget", "--timeout=90s")
			create(probePod(run, ns, "50m"), "", "")
			kubectl("-n", ns, "wait", "--for=condition=Ready", "pod/"+run, "--timeout=90s")
		}
	})

	It("serves DNS and HTTP within each tenant across nodes", func() {
		for _, ns := range Tenants {
			var pods struct {
				Items []struct {
					Metadata struct {
						DeletionTimestamp *string `json:"deletionTimestamp"`
					} `json:"metadata"`
					Spec   struct{ NodeName string } `json:"spec"`
					Status struct {
						PodIP      string `json:"podIP"`
						Conditions []struct{ Type, Status string }
					} `json:"status"`
				} `json:"items"`
			}
			out := kubectl("-n", ns, "get", "pods", "-l", "platform.aegis.dev/application=hello", "-o", "json")
			Expect(jsonUnmarshal(out, &pods)).To(Succeed())
			var serverNode, serverIP string
			for _, p := range pods.Items {
				if p.Metadata.DeletionTimestamp != nil {
					continue
				}
				for _, c := range p.Status.Conditions {
					if c.Type == "Ready" && c.Status == "True" && serverIP == "" {
						serverNode, serverIP = p.Spec.NodeName, p.Status.PodIP
					}
				}
			}
			Expect(serverIP).NotTo(BeEmpty(), "no Ready hello Pod in %s", ns)
			probeNode := kubectl("-n", ns, "get", "pod", run, "-o", "jsonpath={.spec.nodeName}")
			Expect(serverNode).NotTo(Equal(probeNode), "probe and server must run on different nodes")

			targets[ns] = [2]string{
				fmt.Sprintf("http://hello.%s.svc.cluster.local:8080", ns),
				fmt.Sprintf("http://%s:8080", serverIP),
			}
			for _, protocol := range []string{"dns-udp", "dns-tcp"} {
				probe(ns, protocol, "hello."+ns+".svc.cluster.local", true)
			}
			for _, target := range targets[ns] {
				probe(ns, "allow", target, true)
			}
		}
	})

	for i, src := range Tenants {
		dst := Tenants[1-i]
		It(fmt.Sprintf("isolates %s from %s with RBAC and independent ingress/egress policy", src, dst), func() {
			actor := developer(src)
			By("limiting the developer to its own tenant's declarations")
			access(actor, src, "create", "platformapplications", true)
			access(actor, src, "list", "events", true) // the controller's Events about its applications
			for _, vr := range [][2]string{{"create", "platformapplications"}, {"get", "pods"}, {"list", "events"}, {"get", "secrets"}} {
				access(actor, dst, vr[0], vr[1], false)
			}
			for _, vr := range [][2]string{{"create", "deployments"}, {"patch", "networkpolicies"}, {"patch", "resourcequotas"}, {"create", "rolebindings"}, {"get", "secrets"}} {
				access(actor, src, vr[0], vr[1], false)
			}
			create(application(run+"-forbidden", dst), actor, "is forbidden")

			probeAll := func(mode string) {
				GinkgoHelper()
				for _, target := range targets[dst] {
					probe(src, mode, target, true)
				}
			}
			By("denying cross-tenant traffic by default")
			probeAll("deny")
			By("still denying when only the source opens egress")
			create(networkPolicy(run+"-egress", src, "Egress", dst), "", "")
			probeAll("deny")
			By("allowing once both sides grant: proves routing and server health, not just a timeout")
			create(networkPolicy(run+"-ingress", dst, "Ingress", src), "", "")
			probeAll("allow")
			By("denying again when the destination revokes ingress after a successful connection")
			deletePolicy(run+"-ingress", dst)
			probeAll("deny")
			create(networkPolicy(run+"-ingress", dst, "Ingress", src), "", "")
			probeAll("allow")
			By("denying when the source removes egress while ingress stays open")
			deletePolicy(run+"-egress", src)
			probeAll("deny")
			deletePolicy(run+"-ingress", dst)
		})
	}

	for i, ns := range Tenants {
		other := Tenants[1-i]
		It("enforces CPU and application-count quotas in "+ns, func() {
			actor := developer(ns)
			// Three requested CPUs exceed the tenant's two-CPU aggregate budget.
			create(probePod(run+"-oversized", ns, "3"), "", "exceeded quota")
			// Ten application slots include hello; exercise the real count quota.
			for j := range 9 {
				create(application(fmt.Sprintf("%s-%d", run, j), ns), actor, "")
			}
			create(application(run+"-overflow", ns), actor, "exceeded quota")
			By("keeping the other tenant's serving path available")
			probe(other, "allow", targets[other][0], false)
		})
	}
})

func randomSuffix() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
