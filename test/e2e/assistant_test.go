//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"sigs.k8s.io/yaml"

	"github.com/Yelethe1st/aegis/test/utils"
)

// Needs make build and metrics-server (make scaling-up). The suite drives
// bin/aegisctl mcp as an MCP client would, with a token for the tenant's
// assistant ServiceAccount that a developer minted. The token is written to
// a private kubeconfig and never printed.
var _ = Describe("AI assistant (aegisctl mcp)", Ordered, Label("assistant"), func() {
	const (
		ns    = "team-payments"
		other = "team-orders"
	)
	var dir, kubeconfig, repo, declaration string

	// connect starts the server with extra flags and returns a client session.
	connect := func(flags ...string) *mcp.ClientSession {
		GinkgoHelper()
		root, err := utils.ProjectDir()
		Expect(err).NotTo(HaveOccurred())
		args := append([]string{"mcp", "--kubeconfig", kubeconfig}, flags...)
		cmd := exec.Command(filepath.Join(root, "bin", "aegisctl"), args...)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		DeferCleanup(cancel)
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "aegis-e2e", Version: "v0"}, nil).
			Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = cs.Close() })
		return cs
	}
	// call runs a tool and decodes its result into out, or returns the tool's error.
	call := func(cs *mcp.ClientSession, tool string, args map[string]any, out any) string {
		GinkgoHelper()
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		Expect(err).NotTo(HaveOccurred())
		if res.IsError {
			return res.Content[0].(*mcp.TextContent).Text
		}
		b, err := json.Marshal(res.StructuredContent)
		Expect(err).NotTo(HaveOccurred())
		Expect(json.Unmarshal(b, out)).To(Succeed())
		return ""
	}
	generation := func() string {
		GinkgoHelper()
		return kubectl("-n", ns, "get", "platformapplication", "hello", "-o", "jsonpath={.metadata.generation}/{.spec.replicas}")
	}

	BeforeAll(func() {
		kubectl("-n", "kube-system", "rollout", "status", "deployment/metrics-server", "--timeout=120s")
		kubectl("-n", ns, "wait", "--for=condition=Ready", "platformapplication/hello", "--timeout=120s")
		root, err := utils.ProjectDir()
		Expect(err).NotTo(HaveOccurred())
		_, err = os.Stat(filepath.Join(root, "bin", "aegisctl"))
		Expect(err).NotTo(HaveOccurred(), "run make build first")

		dir = GinkgoT().TempDir()
		By("minting a short-lived assistant token as the tenant's developer")
		res, err := utils.Kubectl("-n", ns, "create", "token", "assistant", "--duration=15m",
			"--as=system:serviceaccount:"+ns+":developer")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.ExitCode).To(BeZero(), "a developer could not mint the assistant token: %s", res.Stderr)
		token := strings.TrimSpace(res.Stdout)

		By("writing a kubeconfig that holds only that token")
		var view struct {
			Clusters []struct {
				Cluster map[string]any `json:"cluster"`
			} `json:"clusters"`
		}
		Expect(json.Unmarshal([]byte(kubectl("config", "view", "--raw", "--minify", "--flatten", "-o", "json")), &view)).To(Succeed())
		Expect(view.Clusters).To(HaveLen(1))
		config, err := yaml.Marshal(map[string]any{
			"apiVersion": "v1", "kind": "Config", "current-context": "assistant",
			"clusters": []any{map[string]any{"name": "lab", "cluster": view.Clusters[0].Cluster}},
			"users":    []any{map[string]any{"name": "assistant", "user": map[string]any{"token": token}}},
			"contexts": []any{map[string]any{"name": "assistant", "context": map[string]any{"cluster": "lab", "user": "assistant", "namespace": ns}}},
		})
		Expect(err).NotTo(HaveOccurred())
		kubeconfig = filepath.Join(dir, "kubeconfig")
		Expect(os.WriteFile(kubeconfig, config, 0o600)).To(Succeed())

		By("copying the sample declaration into a scratch Git checkout")
		repo = filepath.Join(dir, "repo")
		Expect(os.MkdirAll(filepath.Join(repo, "team-payments"), 0o755)).To(Succeed())
		sample, err := os.ReadFile(filepath.Join(root, "config", "samples", "application.yaml"))
		Expect(err).NotTo(HaveOccurred())
		declaration = filepath.Join(repo, "team-payments", "hello.yaml")
		Expect(os.WriteFile(declaration, sample, 0o644)).To(Succeed())
	})

	It("reads the tenant's applications, Pods, Events, logs and usage", func() {
		cs := connect("--namespace", ns)
		var list struct {
			Applications []struct {
				Name, State string
			} `json:"applications"`
		}
		Expect(call(cs, "list_applications", map[string]any{"namespace": ns}, &list)).To(BeEmpty())
		Expect(list.Applications).To(ContainElement(HaveField("Name", "hello")))

		var desc struct {
			State       string `json:"state"`
			Diagnostics struct {
				Pods []struct{ Name string } `json:"pods"`
			} `json:"diagnostics"`
		}
		Expect(call(cs, "describe_application", map[string]any{"namespace": ns, "name": "hello"}, &desc)).To(BeEmpty())
		Expect(desc.State).To(Equal("Ready"))
		Expect(desc.Diagnostics.Pods).NotTo(BeEmpty())

		var logs struct{ Pod, Notice string }
		Expect(call(cs, "get_logs", map[string]any{"namespace": ns, "name": "hello", "tailLines": 20}, &logs)).To(BeEmpty())
		Expect(logs.Pod).To(HavePrefix("hello-"))
		Expect(logs.Notice).To(ContainSubstring("untrusted"))

		var usage struct {
			CPURequest  string `json:"cpuRequest"`
			ReservedCPU string `json:"reservedCPU"`
			Pods        []struct {
				Pod string `json:"pod"`
			} `json:"pods"`
		}
		// metrics-server reports a Pod after its first scrape.
		Eventually(func(g Gomega) {
			g.Expect(call(cs, "get_usage", map[string]any{"namespace": ns, "name": "hello"}, &usage)).To(BeEmpty())
			g.Expect(usage.Pods).NotTo(BeEmpty())
		}).WithTimeout(2 * time.Minute).WithPolling(5 * time.Second).Should(Succeed())
		Expect(usage.CPURequest).To(Equal("100m"))
		AddReportEntry("assistant: usage of team-payments/hello", usage)
	})

	It("refuses another tenant in the server and again in RBAC", func() {
		cs := connect("--namespace", ns)
		var out map[string]any
		Expect(call(cs, "list_applications", map[string]any{"namespace": other}, &out)).
			To(ContainSubstring("is not one this server was given"))

		By("letting the server reach team-orders: the API server still refuses the token")
		cs = connect("--namespace", ns, "--namespace", other)
		Expect(call(cs, "list_applications", map[string]any{"namespace": other}, &out)).To(ContainSubstring("forbidden"))
		Expect(call(cs, "get_logs", map[string]any{"namespace": other, "name": "hello"}, &out)).To(ContainSubstring("forbidden"))

		By("refusing writes with the token itself, outside aegisctl")
		res, err := utils.Run(nil, "kubectl", "--kubeconfig", kubeconfig, "-n", ns, "patch", "platformapplication", "hello",
			"--type=merge", "-p", `{"spec":{"replicas":2}}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.ExitCode).NotTo(BeZero())
		Expect(res.Stderr).To(ContainSubstring("forbidden"))
	})

	It("proposes right-sizing as a reviewed file change, never a cluster write", func() {
		cs := connect("--namespace", ns, "--repo", repo)
		before := generation()

		var rec struct {
			Source, Confidence string
			Change             map[string]any `json:"change"`
		}
		Expect(call(cs, "recommend_rightsizing", map[string]any{"namespace": ns, "name": "hello"}, &rec)).To(BeEmpty())
		Expect(rec.Confidence).To(Equal("low"), "metrics-server is one sample")
		Expect(rec.Change).To(HaveKeyWithValue("name", "hello"))
		AddReportEntry("assistant: recommendation for team-payments/hello", rec)

		By("holding a change to the server's caps")
		var preview struct{ File, Diff, Token string }
		Expect(call(cs, "preview_change", map[string]any{"namespace": ns, "name": "hello", "replicas": 50}, &preview)).
			To(ContainSubstring("between 1 and 10"))
		Expect(call(cs, "preview_change", map[string]any{"namespace": ns, "name": "hello", "replicas": 0}, &preview)).
			To(ContainSubstring("never scales to zero"))

		By("previewing, then writing with the token")
		change := map[string]any{"namespace": ns, "name": "hello", "replicas": 2, "cpuRequest": "50m"}
		Expect(call(cs, "preview_change", change, &preview)).To(BeEmpty())
		Expect(preview.File).To(Equal("team-payments/hello.yaml"))
		Expect(preview.Diff).To(And(ContainSubstring("-  replicas: 1"), ContainSubstring("+  replicas: 2"), ContainSubstring("cpu: 50m")))
		var written struct{ File string }
		Expect(call(cs, "write_change", map[string]any{"change": change, "token": preview.Token}, &written)).To(BeEmpty())
		b, err := os.ReadFile(declaration)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(b)).To(ContainSubstring("replicas: 2"))

		By("leaving the cluster's application as it was")
		Consistently(generation).WithTimeout(10 * time.Second).WithPolling(2 * time.Second).Should(Equal(before))
	})
})
