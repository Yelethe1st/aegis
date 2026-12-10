//go:build e2e

package e2e

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"sigs.k8s.io/yaml"

	"github.com/Yelethe1st/aegis/test/utils"
)

// The tenant-scoped Prometheus API (ADR 0020): kube-rbac-proxy and
// prom-label-proxy in front of the platform Prometheus. Needs make
// monitoring-up, cost-up, scaling-up and tenant-metrics-up. Each tenant's
// developer and assistant tokens query it through a port-forward, standing
// in for however a real cluster reaches it; the tokens are never printed.
var _ = Describe("Tenant-scoped Prometheus API", Ordered, Label("tenant-metrics"), func() {
	const (
		serverName = "prometheus-tenancy.monitoring.svc"
		probeImage = "aegis.local/probe:dev"
		outside    = "metrics-probe"
	)
	var base, caFile string
	var client *http.Client
	tokens := map[string]string{} // "<namespace>/<serviceaccount>" -> token

	// get sends a GET as the identity (no token if empty) and returns the
	// status and body. Failure messages show neither the token nor the body
	// of a refused request beyond its status.
	get := func(path, identity string, params url.Values) (int, []byte) {
		GinkgoHelper()
		req, err := http.NewRequest(http.MethodGet, base+path+"?"+params.Encode(), nil)
		Expect(err).NotTo(HaveOccurred())
		if identity != "" {
			req.Header.Set("Authorization", "Bearer "+tokens[identity])
		}
		resp, err := client.Do(req)
		Expect(err).NotTo(HaveOccurred())
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		Expect(err).NotTo(HaveOccurred())
		return resp.StatusCode, body
	}
	// namespaces runs an instant query as the identity, scoped to ns, and
	// returns the namespace label of every result.
	namespaces := func(identity, ns, q string) func(g Gomega) []string {
		return func(g Gomega) []string {
			status, body := get("/api/v1/query", identity, url.Values{"query": {q}, "namespace": {ns}})
			g.Expect(status).To(Equal(http.StatusOK), "%s querying %s", identity, ns)
			var resp struct {
				Data struct {
					Result []sample `json:"result"`
				} `json:"data"`
			}
			g.Expect(json.Unmarshal(body, &resp)).To(Succeed())
			out := make([]string, 0, len(resp.Data.Result))
			for _, s := range resp.Data.Result {
				out = append(out, s.Metric["namespace"])
			}
			return out
		}
	}

	BeforeAll(func() {
		kubectl("-n", "monitoring", "rollout", "status", "deployment/prometheus-tenancy", "--timeout=120s")

		By("trusting the lab CA that signed the proxy's certificate")
		ca, err := base64.StdEncoding.DecodeString(kubectl("-n", "monitoring", "get", "secret", "prometheus-tenancy-tls", "-o", `jsonpath={.data.ca\.crt}`))
		Expect(err).NotTo(HaveOccurred())
		pool := x509.NewCertPool()
		Expect(pool.AppendCertsFromPEM(ca)).To(BeTrue())
		caFile = filepath.Join(GinkgoT().TempDir(), "ca.crt")
		Expect(os.WriteFile(caFile, ca, 0o600)).To(Succeed())
		client = &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: serverName, MinVersion: tls.VersionTLS12},
		}}

		By("forwarding a local port to the proxy")
		ctx, cancel := context.WithCancel(context.Background())
		cmd := exec.CommandContext(ctx, "kubectl", "--context", utils.KubeContext, "-n", "monitoring",
			"port-forward", "service/prometheus-tenancy", ":8443")
		out, err := cmd.StdoutPipe()
		Expect(err).NotTo(HaveOccurred())
		Expect(cmd.Start()).To(Succeed())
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
		base = "https://127.0.0.1:" + port

		By("minting short-lived developer and assistant tokens for both tenants")
		for _, ns := range Tenants {
			for _, sa := range []string{"developer", "assistant"} {
				res, err := utils.Kubectl("-n", ns, "create", "token", sa, "--duration=15m")
				Expect(err).NotTo(HaveOccurred())
				Expect(res.ExitCode).To(BeZero(), "minting %s/%s: %s", ns, sa, res.Stderr)
				tokens[ns+"/"+sa] = strings.TrimSpace(res.Stdout)
			}
		}
	})

	It("runs restricted, with the service account token in kube-rbac-proxy only", func() {
		var pods struct {
			Items []struct {
				Spec struct {
					AutomountServiceAccountToken *bool `json:"automountServiceAccountToken"`
					SecurityContext              struct {
						RunAsNonRoot *bool `json:"runAsNonRoot"`
					} `json:"securityContext"`
					Containers []struct {
						Name            string `json:"name"`
						SecurityContext struct {
							ReadOnlyRootFilesystem   *bool `json:"readOnlyRootFilesystem"`
							AllowPrivilegeEscalation *bool `json:"allowPrivilegeEscalation"`
						} `json:"securityContext"`
						VolumeMounts []struct {
							Name string `json:"name"`
						} `json:"volumeMounts"`
					} `json:"containers"`
				} `json:"spec"`
			} `json:"items"`
		}
		Expect(json.Unmarshal([]byte(kubectl("-n", "monitoring", "get", "pods", "-l", "app.kubernetes.io/name=prometheus-tenancy", "-o", "json")), &pods)).To(Succeed())
		Expect(pods.Items).NotTo(BeEmpty())
		Expect(kubectl("get", "namespace", "monitoring", "-o", "jsonpath={.metadata.labels.pod-security\\.kubernetes\\.io/enforce}")).To(Equal("restricted"))
		for _, p := range pods.Items {
			Expect(p.Spec.AutomountServiceAccountToken).To(HaveValue(BeFalse()))
			Expect(p.Spec.SecurityContext.RunAsNonRoot).To(HaveValue(BeTrue()))
			Expect(p.Spec.Containers).To(HaveLen(2))
			for _, c := range p.Spec.Containers {
				Expect(c.SecurityContext.ReadOnlyRootFilesystem).To(HaveValue(BeTrue()), c.Name)
				Expect(c.SecurityContext.AllowPrivilegeEscalation).To(HaveValue(BeFalse()), c.Name)
				mounts := []string{}
				for _, m := range c.VolumeMounts {
					mounts = append(mounts, m.Name)
				}
				if c.Name == "kube-rbac-proxy" {
					Expect(mounts).To(ContainElement("token"))
				} else {
					Expect(mounts).NotTo(ContainElement("token"), c.Name)
				}
			}
		}
	})

	It("shows each tenant its own namespace's series and nothing else", func() {
		const q = "count by (namespace) (container_memory_working_set_bytes)"
		for i, ns := range Tenants {
			other := Tenants[1-i]
			for _, sa := range []string{"developer", "assistant"} {
				identity := ns + "/" + sa
				By(identity + ": its own namespace only")
				Eventually(namespaces(identity, ns, q)).WithTimeout(2 * time.Minute).WithPolling(10 * time.Second).
					Should(And(Not(BeEmpty()), HaveEach(ns)))

				By(identity + ": refused the other tenant's namespace, alone or alongside its own")
				status, _ := get("/api/v1/query", identity, url.Values{"query": {q}, "namespace": {other}})
				Expect(status).To(Equal(http.StatusForbidden))
				status, _ = get("/api/v1/query", identity, url.Values{"query": {q}, "namespace": {ns, other}})
				Expect(status).To(Equal(http.StatusForbidden))
				status, _ = get("/api/v1/query", identity, url.Values{"query": {q}, "namespace": {"monitoring"}})
				Expect(status).To(Equal(http.StatusForbidden))
				status, _ = get("/api/v1/query", identity, url.Values{"query": {q}, "namespace": {""}})
				Expect(status).To(Equal(http.StatusForbidden))
			}
			identity := ns + "/developer"

			By(identity + ": a query naming the other tenant fails rather than being rewritten")
			status, _ := get("/api/v1/query", identity, url.Values{"query": {`container_memory_working_set_bytes{namespace="` + other + `"}`}, "namespace": {ns}})
			Expect(status).To(Equal(http.StatusBadRequest))

			By(identity + ": a request without a namespace is refused")
			status, _ = get("/api/v1/query", identity, url.Values{"query": {q}})
			Expect(status).To(Equal(http.StatusBadRequest))

			By(identity + ": series metadata is scoped too")
			status, body := get("/api/v1/series", identity, url.Values{"match[]": {"container_memory_working_set_bytes"}, "namespace": {ns}})
			Expect(status).To(Equal(http.StatusOK))
			var series struct {
				Data []map[string]string `json:"data"`
			}
			Expect(json.Unmarshal(body, &series)).To(Succeed())
			Expect(series.Data).NotTo(BeEmpty())
			for _, s := range series.Data {
				Expect(s["namespace"]).To(Equal(ns))
			}

			By(identity + ": POST, which RBAC sees as create, is refused")
			req, err := http.NewRequest(http.MethodPost, base+"/api/v1/query?namespace="+ns, strings.NewReader(url.Values{"query": {q}}.Encode()))
			Expect(err).NotTo(HaveOccurred())
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Authorization", "Bearer "+tokens[identity])
			resp, err := client.Do(req)
			Expect(err).NotTo(HaveOccurred())
			resp.Body.Close()
			Expect(resp.StatusCode).To(Equal(http.StatusForbidden))

			By(identity + ": endpoints the label is not enforced on are not served")
			for _, path := range []string{"/api/v1/labels", "/api/v1/label/namespace/values", "/federate", "/api/v1/status/config", "/api/v1/targets", "/api/v1/rules"} {
				status, _ := get(path, identity, url.Values{"namespace": {ns}})
				Expect(status).To(Equal(http.StatusNotFound), path)
			}
		}

		By("refusing a request without a token, and with another cluster identity's")
		status, _ := get("/api/v1/query", "", url.Values{"query": {q}, "namespace": {Tenants[0]}})
		Expect(status).To(Equal(http.StatusUnauthorized))
		res, err := utils.Kubectl("-n", "monitoring", "create", "token", "prometheus-tenancy", "--duration=10m")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.ExitCode).To(BeZero())
		tokens["monitoring/prometheus-tenancy"] = strings.TrimSpace(res.Stdout)
		status, _ = get("/api/v1/query", "monitoring/prometheus-tenancy", url.Values{"query": {q}, "namespace": {Tenants[0]}})
		Expect(status).To(Equal(http.StatusForbidden))
	})

	It("shows each tenant its own cost, per application", func() {
		const q = "namespace_application:aegis_cost_dollars_per_hour:sum"
		for i, ns := range Tenants {
			identity := ns + "/developer"
			Eventually(namespaces(identity, ns, q)).WithTimeout(3 * time.Minute).WithPolling(15 * time.Second).
				Should(And(Not(BeEmpty()), HaveEach(ns)), identity)
			status, _ := get("/api/v1/query", identity, url.Values{"query": {q}, "namespace": {Tenants[1-i]}})
			Expect(status).To(Equal(http.StatusForbidden))
		}
		By("keeping the cluster's node and idle cost, which has no namespace, from tenants")
		Expect(namespaces(Tenants[0]+"/developer", Tenants[0], "cluster:aegis_idle_cost_dollars_per_hour:sum")(Default)).To(BeEmpty())
	})

	It("gives the assistant's right-sizing a usage history from its own namespace", func() {
		const ns = "team-payments"
		kubectl("-n", ns, "wait", "--for=condition=Ready", "platformapplication/hello", "--timeout=120s")
		root, err := utils.ProjectDir()
		Expect(err).NotTo(HaveOccurred())

		By("writing a kubeconfig that holds only the assistant's token")
		var view struct {
			Clusters []struct {
				Cluster map[string]any `json:"cluster"`
			} `json:"clusters"`
		}
		Expect(json.Unmarshal([]byte(kubectl("config", "view", "--raw", "--minify", "--flatten", "-o", "json")), &view)).To(Succeed())
		config, err := yaml.Marshal(map[string]any{
			"apiVersion": "v1", "kind": "Config", "current-context": "assistant",
			"clusters": []any{map[string]any{"name": "lab", "cluster": view.Clusters[0].Cluster}},
			"users":    []any{map[string]any{"name": "assistant", "user": map[string]any{"token": tokens[ns+"/assistant"]}}},
			"contexts": []any{map[string]any{"name": "assistant", "context": map[string]any{"cluster": "lab", "user": "assistant", "namespace": ns}}},
		})
		Expect(err).NotTo(HaveOccurred())
		kubeconfig := filepath.Join(GinkgoT().TempDir(), "kubeconfig")
		Expect(os.WriteFile(kubeconfig, config, 0o600)).To(Succeed())

		By("asking aegisctl mcp for a recommendation over the last 10 minutes")
		cmd := exec.Command(filepath.Join(root, "bin", "aegisctl"), "mcp", "--kubeconfig", kubeconfig, "--namespace", ns,
			"--prometheus-url", base, "--prometheus-ca-file", caFile, "--prometheus-tls-server-name", serverName)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "aegis-e2e", Version: "v0"}, nil).
			Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = cs.Close() }()
		var rec struct {
			Source     string `json:"source"`
			Confidence string `json:"confidence"`
		}
		Eventually(func(g Gomega) {
			res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "recommend_rightsizing",
				Arguments: map[string]any{"namespace": ns, "name": "hello", "window": "10m"}})
			g.Expect(err).NotTo(HaveOccurred())
			if res.IsError {
				g.Expect(res.Content[0].(*mcp.TextContent).Text).To(BeEmpty())
			}
			b, err := json.Marshal(res.StructuredContent)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(json.Unmarshal(b, &rec)).To(Succeed())
		}).WithTimeout(time.Minute).WithPolling(10 * time.Second).Should(Succeed())
		Expect(rec.Source).To(Equal("Prometheus: 95th percentile over 10m"))
		Expect(rec.Confidence).To(Equal("normal"))
	})

	It("lets only tenants reach the proxy, and no tenant reach Prometheus itself", func() {
		res, err := utils.Run(nil, "docker", "build", "-t", probeImage, "-f", "examples/probe/Dockerfile", ".")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Err()).NotTo(HaveOccurred())
		Expect(utils.LoadImageToKind(probeImage)).To(Succeed())
		kubectl("create", "namespace", outside)
		DeferCleanup(func() { kubectl("delete", "namespace", outside, "--ignore-not-found", "--timeout=120s") })
		for _, ns := range append([]string{outside}, Tenants...) {
			name := "metrics-probe"
			pod := toJSON(map[string]any{"apiVersion": "v1", "kind": "Pod",
				"metadata": map[string]any{"name": name, "namespace": ns},
				"spec": map[string]any{
					"automountServiceAccountToken": false,
					"securityContext":              map[string]any{"runAsNonRoot": true, "runAsUser": 10001, "runAsGroup": 10001, "seccompProfile": map[string]string{"type": "RuntimeDefault"}},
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
			probe := func(args ...string) utils.Result {
				res, err := utils.Kubectl(append([]string{"-n", ns, "exec", name, "--", "/probe"}, args...)...)
				Expect(err).NotTo(HaveOccurred())
				return res
			}
			if ns == outside {
				By("dropping connections to the proxy from a namespace that is not a tenant")
				res := probe("deny", "http://"+serverName+":8443/")
				Expect(res.Err()).NotTo(HaveOccurred(), "%s reached the proxy: %s", ns, res.Stderr)
				continue
			}
			By(ns + ": connecting to the proxy, and not to Prometheus")
			res = probe("tcp", serverName+":8443")
			Expect(res.Err()).NotTo(HaveOccurred(), "%s could not reach the proxy: %s", ns, res.Stderr)
			res = probe("deny", "http://kube-prometheus-stack-prometheus.monitoring.svc:9090/-/ready")
			Expect(res.Err()).NotTo(HaveOccurred(), "%s reached Prometheus: %s", ns, res.Stderr)
		}
	})
})
