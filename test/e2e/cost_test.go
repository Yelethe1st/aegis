//go:build e2e

package e2e

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/Yelethe1st/aegis/test/utils"
)

// Needs make cost-up (after make monitoring-up). Checks OpenCost's hardening,
// cost per tenant and per application against the lab prices, and that
// tenants cannot reach OpenCost by the API or the network (ADR 0018).
var _ = Describe("Cost attribution (OpenCost)", Ordered, Label("cost"), func() {
	const (
		// The lab prices in deploy/opencost/values.yaml, in US dollars per hour.
		cpuPrice    = 0.031611
		memoryPrice = 0.004237
		probeImage  = "aegis.local/probe:dev"
		outside     = "cost-probe"
	)
	var api string // the OpenCost API through a port-forward

	// portForward forwards a free local port to OpenCost's API, as the
	// platform team reads it, and returns its base URL.
	portForward := func() string {
		GinkgoHelper()
		ctx, cancel := context.WithCancel(context.Background())
		cmd := exec.CommandContext(ctx, "kubectl", "--context", utils.KubeContext, "-n", "opencost",
			"port-forward", "service/opencost", ":9003")
		out, err := cmd.StdoutPipe()
		Expect(err).NotTo(HaveOccurred())
		Expect(cmd.Start()).To(Succeed())
		// Stop kubectl, then reap it.
		DeferCleanup(func() { cancel(); _ = cmd.Wait() })
		ready := make(chan string, 1)
		go func() {
			defer GinkgoRecover()
			s := bufio.NewScanner(out)
			for s.Scan() {
				if m := regexp.MustCompile(`Forwarding from 127\.0\.0\.1:(\d+)`).FindStringSubmatch(s.Text()); m != nil {
					ready <- m[1]
					break
				}
			}
			_, _ = io.Copy(io.Discard, out)
		}()
		var port string
		Eventually(ready).WithTimeout(30 * time.Second).Should(Receive(&port))
		return "http://127.0.0.1:" + port
	}

	type allocation struct {
		Name       string  `json:"name"`
		Minutes    float64 `json:"minutes"`
		CPURequest float64 `json:"cpuCoreRequestAverage"`
		RAMRequest float64 `json:"ramByteRequestAverage"`
		TotalCost  float64 `json:"totalCost"`
		Properties struct {
			Namespace string `json:"namespace"`
		} `json:"properties"`
	}
	allocations := func(aggregate string) (map[string]allocation, error) {
		q := url.Values{"window": {"1h"}, "aggregate": {aggregate}, "accumulate": {"true"}}
		resp, err := http.Get(api + "/allocation?" + q.Encode())
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		var body struct {
			Code    int                     `json:"code"`
			Message string                  `json:"message"`
			Data    []map[string]allocation `json:"data"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			return nil, err
		}
		if body.Code != http.StatusOK {
			return nil, fmt.Errorf("allocation API: %d %s", body.Code, body.Message)
		}
		out := map[string]allocation{}
		for _, step := range body.Data {
			for k, v := range step {
				out[k] = v
			}
		}
		return out, nil
	}
	// requests returns the CPU (cores) and memory (bytes) the application's
	// running Pod requests, as the cluster reports them.
	requests := func(ns string) (float64, float64) {
		GinkgoHelper()
		cpu := kubectl("-n", ns, "get", "pods", "-l", "platform.aegishq.dev/application=hello",
			"-o", "jsonpath={.items[0].spec.containers[0].resources.requests.cpu}")
		mem := kubectl("-n", ns, "get", "pods", "-l", "platform.aegishq.dev/application=hello",
			"-o", "jsonpath={.items[0].spec.containers[0].resources.requests.memory}")
		cores, err := quantity(cpu)
		Expect(err).NotTo(HaveOccurred())
		bytes, err := quantity(mem)
		Expect(err).NotTo(HaveOccurred())
		return cores, bytes
	}

	BeforeAll(func() {
		kubectl("-n", "opencost", "rollout", "status", "deployment/opencost", "--timeout=120s")
		for _, ns := range Tenants {
			kubectl("-n", ns, "wait", "--for=condition=Ready", "platformapplication/hello", "--timeout=120s")
		}
		api = portForward()
	})

	It("runs only OpenCost's API, under the restricted profile", func() {
		Expect(kubectl("get", "namespace", "opencost", "-o", "jsonpath={.metadata.labels.pod-security\\.kubernetes\\.io/enforce}")).
			To(Equal("restricted"))
		var pods struct {
			Items []struct {
				Spec struct {
					SecurityContext struct {
						RunAsNonRoot *bool `json:"runAsNonRoot"`
					} `json:"securityContext"`
					Containers []struct {
						Name  string `json:"name"`
						Ports []struct {
							ContainerPort int `json:"containerPort"`
						} `json:"ports"`
						SecurityContext struct {
							ReadOnlyRootFilesystem *bool `json:"readOnlyRootFilesystem"`
						} `json:"securityContext"`
					} `json:"containers"`
				} `json:"spec"`
			} `json:"items"`
		}
		Expect(jsonUnmarshal(kubectl("-n", "opencost", "get", "pods", "-o", "json"), &pods)).To(Succeed())
		Expect(pods.Items).To(HaveLen(1))
		spec := pods.Items[0].Spec
		Expect(spec.SecurityContext.RunAsNonRoot).To(HaveValue(BeTrue()))
		// No UI container, and no MCP server port: neither has authentication.
		Expect(spec.Containers).To(HaveLen(1))
		Expect(spec.Containers[0].Ports).To(ConsistOf(HaveField("ContainerPort", 9003)))
		Expect(spec.Containers[0].SecurityContext.ReadOnlyRootFilesystem).To(HaveValue(BeTrue()))
	})

	It("records cost per tenant and per application at the lab prices", func() {
		for _, ns := range Tenants {
			cores, bytes := requests(ns)
			// hello is idle, so its allocation is its request.
			want := cores*cpuPrice + bytes/(1<<30)*memoryPrice
			Eventually(func(g Gomega) {
				got, err := query(`namespace_application:aegis_cost_dollars_per_hour:sum{namespace="` + ns + `", application="hello"}`)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(got).To(HaveLen(1))
				v, err := strconv.ParseFloat(fmt.Sprint(got[0].Value[1]), 64)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(v).To(BeNumerically("~", want, want/100))
			}).WithTimeout(5*time.Minute).WithPolling(15*time.Second).Should(Succeed(), ns)
			Eventually(values(`namespace:aegis_cost_dollars_per_hour:sum{namespace="`+ns+`"} > 0`)).
				WithTimeout(time.Minute).Should(HaveLen(1), ns)
			AddReportEntry(fmt.Sprintf("cost: %s/hello, US dollars a month", ns), fmt.Sprintf("%.2f", want*730))
		}
		Eventually(values(`cluster:aegis_idle_cost_dollars_per_hour:sum > 0`)).WithTimeout(time.Minute).Should(HaveLen(1))
	})

	It("answers the allocation API per tenant and per application", func() {
		Eventually(func(g Gomega) {
			got, err := allocations("namespace,label:platform.aegishq.dev/application")
			g.Expect(err).NotTo(HaveOccurred())
			for _, ns := range Tenants {
				cores, bytes := requests(ns)
				a, ok := got[ns+"/hello"]
				g.Expect(ok).To(BeTrue(), "%s/hello missing from %v", ns, keys(got))
				g.Expect(a.Properties.Namespace).To(Equal(ns))
				g.Expect(a.CPURequest).To(BeNumerically("~", cores, cores/100))
				g.Expect(a.RAMRequest).To(BeNumerically("~", bytes, bytes/100))
				g.Expect(a.TotalCost).To(BeNumerically(">", 0))
			}
		}).WithTimeout(10 * time.Minute).WithPolling(30 * time.Second).Should(Succeed())
	})

	It("keeps OpenCost from tenants, by RBAC and by the network", func() {
		By("refusing developers the API through the API server and a port-forward")
		for _, ns := range Tenants {
			actor := "system:serviceaccount:" + ns + ":developer"
			for _, check := range [][]string{
				{"get", "services", "--subresource=proxy"},
				{"create", "pods", "--subresource=portforward"},
				{"get", "pods"},
			} {
				res := tryKubectl(append([]string{"auth", "can-i", "--as", actor, "-n", "opencost"}, check...)...)
				Expect(strings.TrimSpace(res.Stdout)).To(Equal("no"), "%s %v", actor, check)
			}
		}

		By("dropping connections from a tenant and from a namespace without network policy")
		res, err := utils.Run(nil, "docker", "build", "-t", probeImage, "-f", "examples/probe/Dockerfile", ".")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Err()).NotTo(HaveOccurred())
		Expect(utils.LoadImageToKind(probeImage)).To(Succeed())
		kubectl("create", "namespace", outside)
		DeferCleanup(func() { kubectl("delete", "namespace", outside, "--ignore-not-found", "--timeout=120s") })
		target := "http://opencost.opencost.svc.cluster.local:9003/healthz"
		for _, ns := range []string{Tenants[0], Tenants[1], outside} {
			name := "cost-probe"
			pod := toJSON(map[string]any{"apiVersion": "v1", "kind": "Pod",
				"metadata": map[string]any{"name": name, "namespace": ns},
				"spec": map[string]any{
					"automountServiceAccountToken": false,
					"securityContext":              map[string]any{"runAsNonRoot": true, "runAsUser": 10001, "seccompProfile": map[string]string{"type": "RuntimeDefault"}},
					"containers": []map[string]any{{
						"name": "probe", "image": probeImage, "imagePullPolicy": "Never", "args": []string{"hold"},
						"resources": map[string]any{
							"requests": map[string]string{"cpu": "50m", "memory": "16Mi"},
							"limits":   map[string]string{"cpu": "100m", "memory": "32Mi"},
						},
						"securityContext": map[string]any{"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true, "capabilities": map[string]any{"drop": []string{"ALL"}}},
					}},
				}})
			res, err := utils.KubectlStdin(pod, "create", "-f", "-")
			Expect(err).NotTo(HaveOccurred())
			Expect(res.Err()).NotTo(HaveOccurred())
			DeferCleanup(func() { kubectl("-n", ns, "delete", "pod", name, "--ignore-not-found", "--timeout=90s") })
			kubectl("-n", ns, "wait", "--for=condition=Ready", "pod/"+name, "--timeout=120s")
			res, err = utils.Kubectl("-n", ns, "exec", name, "--", "/probe", "deny", target)
			Expect(err).NotTo(HaveOccurred())
			Expect(res.Err()).NotTo(HaveOccurred(), "%s reached OpenCost: %s", ns, res.Stderr)
		}
	})
})

// quantity converts a CPU or memory quantity to cores or bytes.
func quantity(s string) (float64, error) {
	q, err := resource.ParseQuantity(s)
	return q.AsApproximateFloat64(), err
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
