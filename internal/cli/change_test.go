package cli

import (
	"context"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
)

type schemaGVR = schema.GroupVersionResource

const declaration = `# Payments team: reviewed by the payments owners.
apiVersion: platform.aegishq.dev/v1alpha1
kind: PlatformApplication
metadata:
  name: hello
  namespace: team-payments
spec:
  image: aegis.local/hello:dev
  port: 8080
  replicas: 6 # sized for launch week
  resources:
    requests: {cpu: "2", memory: 256Mi}
    limits: {cpu: "2", memory: 512Mi}
---
apiVersion: platform.aegishq.dev/v1alpha1
kind: PlatformApplication
metadata:
  name: worker
  namespace: team-payments
spec:
  image: aegis.local/hello:dev
  autoscaling: {minReplicas: 2, maxReplicas: 4}
`

func writeRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestPreviewAndWriteChange(t *testing.T) {
	repo := writeRepo(t, map[string]string{"apps/payments.yaml": declaration, "README.md": "not yaml"})
	cs := session(t, newTestTools(t, repo))
	change := map[string]any{"namespace": "team-payments", "name": "hello", "replicas": 3, "cpuRequest": "500m"}

	var p previewOutput
	if msg := call(t, cs, "preview_change", change, &p); msg != "" {
		t.Fatal(msg)
	}
	for _, want := range []string{"--- a/apps/payments.yaml", "-  replicas: 6 # sized for launch week", "+  replicas: 3 # sized for launch week", "cpu: 500m"} {
		if !strings.Contains(p.Diff, want) {
			t.Errorf("diff lacks %q:\n%s", want, p.Diff)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(repo, "apps/payments.yaml")); string(b) != declaration {
		t.Fatal("preview wrote the file")
	}

	var w writeOutput
	if msg := call(t, cs, "write_change", map[string]any{"change": change, "token": "0000"}, &w); !strings.Contains(msg, "token does not match") {
		t.Fatalf("wrong token: %q", msg)
	}
	other := map[string]any{"namespace": "team-payments", "name": "hello", "replicas": 4}
	if msg := call(t, cs, "write_change", map[string]any{"change": other, "token": p.Token}, &w); !strings.Contains(msg, "token does not match") {
		t.Fatalf("a different change with the previewed token: %q", msg)
	}
	if msg := call(t, cs, "write_change", map[string]any{"change": change, "token": p.Token}, &w); msg != "" {
		t.Fatal(msg)
	}
	b, err := os.ReadFile(filepath.Join(repo, "apps/payments.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	for _, want := range []string{"# Payments team: reviewed by the payments owners.", "replicas: 3 # sized for launch week", "name: worker", "image: aegis.local/hello:dev"} {
		if !strings.Contains(got, want) {
			t.Errorf("written file lacks %q:\n%s", want, got)
		}
	}
	// Written once, the same token no longer matches the file.
	if msg := call(t, cs, "write_change", map[string]any{"change": change, "token": p.Token}, &w); msg == "" {
		t.Fatal("a token was accepted twice")
	}
}

func TestChangeLimitsAndRules(t *testing.T) {
	repo := writeRepo(t, map[string]string{"apps.yaml": declaration})
	cs := session(t, newTestTools(t, repo))
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"replicas": 0}, "never scales to zero"},
		{map[string]any{"replicas": 11}, "between 1 and 10"},
		{map[string]any{"cpuRequest": "3"}, "above this server's cap of 2"},
		{map[string]any{"memoryLimit": "4Gi"}, "above this server's cap of 2Gi"},
		{map[string]any{"cpuRequest": "lots"}, "positive quantity"},
		{map[string]any{}, "sets nothing"},
		// The API's own rule: a request may not exceed its limit.
		{map[string]any{"cpuRequest": "1", "cpuLimit": "500m"}, "rejected by shared validation"},
		{map[string]any{"replicas": 6}, "leaves the declaration as it is"},
		{map[string]any{"name": "worker", "replicas": 3}, "autoscaling owns the replica count"},
		{map[string]any{"replicas": 3, "autoscaling": map[string]any{"maxReplicas": 5}}, "not both"},
		{map[string]any{"autoscaling": map[string]any{"maxReplicas": 5}}, "needs both minReplicas and maxReplicas"},
		{map[string]any{"name": "missing", "replicas": 2}, "no file under the repository declares"},
	} {
		args := map[string]any{"namespace": "team-payments", "name": "hello"}
		for k, v := range c.args {
			args[k] = v
		}
		var p previewOutput
		if msg := call(t, cs, "preview_change", args, &p); !strings.Contains(msg, c.want) {
			t.Errorf("%v: got %q, want %q", c.args, msg, c.want)
		}
	}

	// Turning autoscaling on drops the fixed count.
	var p previewOutput
	args := map[string]any{"namespace": "team-payments", "name": "hello", "autoscaling": map[string]any{"minReplicas": 2, "maxReplicas": 5}}
	if msg := call(t, cs, "preview_change", args, &p); msg != "" {
		t.Fatal(msg)
	}
	if !strings.Contains(p.Diff, "-  replicas: 6") || !strings.Contains(p.Diff, "+    maxReplicas: 5") {
		t.Fatalf("diff:\n%s", p.Diff)
	}
}

func TestFindDeclaration(t *testing.T) {
	repo := writeRepo(t, map[string]string{
		"a/one.yaml":       declaration,
		".git/copy.yaml":   declaration,
		"broken.yaml":      "{{ not: yaml",
		"other/orders.yml": strings.ReplaceAll(declaration, "team-payments", "team-orders"),
	})
	if err := os.Symlink(filepath.Join(repo, "a/one.yaml"), filepath.Join(repo, "link.yaml")); err != nil {
		t.Fatal(err)
	}
	path, err := findDeclaration(repo, "team-payments", "hello")
	if err != nil || path != filepath.Join(repo, "a/one.yaml") {
		t.Fatalf("found %q, %v", path, err)
	}
	if err := os.WriteFile(filepath.Join(repo, "dup.yaml"), []byte(declaration), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := findDeclaration(repo, "team-payments", "hello"); err == nil || !strings.Contains(err.Error(), "more than one file") {
		t.Fatalf("duplicate: %v", err)
	}
}

func TestRecommend(t *testing.T) {
	app := func(replicas int32, cpu, mem string) *platform.PlatformApplication {
		a := &platform.PlatformApplication{}
		a.Namespace, a.Name = "team-payments", "checkout"
		a.Spec.Replicas = &replicas
		a.Spec.Resources.Requests = corev1.ResourceList{"cpu": resource.MustParse(cpu), "memory": resource.MustParse(mem)}
		a.Spec.Resources.Limits = corev1.ResourceList{"cpu": resource.MustParse(cpu), "memory": resource.MustParse(mem)}
		return a
	}
	// Six copies reserving 2 CPUs each, using about 0.2 each.
	r := recommend(app(6, "2", "512Mi"), usageHistory{TotalCPUMilli: 1200, PodMemoryBytes: 100 << 20}, 6, testLimits(), recommendation{})
	if r.Change.Replicas == nil || *r.Change.Replicas != 2 || r.Change.CPURequest != "860m" || r.Change.MemoryRequest != "144Mi" {
		t.Fatalf("oversized: %+v", r.Change)
	}
	if r.Change.CPULimit != "" || r.Change.MemoryLimit != "" {
		t.Fatalf("limits only rise: %+v", r.Change)
	}
	if r.ReservedCPUBefore != "12" || r.ReservedCPUAfter != "1720m" {
		t.Fatalf("reserved: %s -> %s", r.ReservedCPUBefore, r.ReservedCPUAfter)
	}
	// Priced at the lab's OpenCost prices: 12 vCPU and 3GiB before, 1.72 vCPU
	// and 288Mi after, 730 hours a month.
	cost := prices{CPUHour: 0.031611, GiBHour: 0.004237}.estimate(r)
	if cost.MonthlyBefore != 286.19 || cost.MonthlyAfter != 40.56 || cost.MonthlySaving != 245.63 || cost.Currency != "USD" {
		t.Fatalf("cost: %+v", cost)
	}

	// One busy replica grows; its limits rise with the requests.
	r = recommend(app(1, "100m", "64Mi"), usageHistory{TotalCPUMilli: 900, PodMemoryBytes: 200 << 20}, 1, testLimits(), recommendation{})
	// 900m at 70% of 100m needs 13 replicas: held at the cap of 10, at 130m each.
	if r.Change.Replicas == nil || *r.Change.Replicas != 10 || r.Change.CPURequest != "130m" || r.Change.MemoryRequest != "272Mi" {
		t.Fatalf("busy: %+v", r.Change)
	}
	if r.Change.CPULimit != "130m" || r.Change.MemoryLimit != "272Mi" {
		t.Fatalf("busy limits: %+v", r.Change)
	}

	// Autoscaled: replicas stay with the autoscaler.
	a := app(1, "1", "512Mi")
	a.Spec.Replicas = nil
	a.Spec.Autoscaling = &platform.AutoscalingSpec{MinReplicas: 2, MaxReplicas: 8, TargetCPUUtilizationPercentage: 50}
	r = recommend(a, usageHistory{TotalCPUMilli: 400, PodMemoryBytes: 100 << 20}, 4, testLimits(), recommendation{})
	if r.Change.Replicas != nil || r.Change.Autoscaling != nil || r.Change.CPURequest != "200m" {
		t.Fatalf("autoscaled: %+v", r.Change)
	}

	// Scaled to zero: nothing to size from.
	if r = recommend(app(0, "1", "512Mi"), usageHistory{}, 0, testLimits(), recommendation{}); !r.Unchanged {
		t.Fatalf("zero: %+v", r)
	}

	// Capped CPU.
	r = recommend(app(10, "2", "512Mi"), usageHistory{TotalCPUMilli: 40000, PodMemoryBytes: 100 << 20}, 10, testLimits(), recommendation{})
	if r.Change.CPURequest != "" || !strings.Contains(strings.Join(r.Notes, " "), "--max-cpu") {
		t.Fatalf("capped: %+v %v", r.Change, r.Notes)
	}
}

func TestPrometheusHistory(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("Prometheus got %s", r.Method)
		}
		q := r.URL.Query().Get("query")
		queries = append(queries, q)
		switch {
		case strings.Contains(q, "container_cpu_usage_seconds_total"):
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1,"0.4321"]}]}}`))
		case strings.Contains(q, "empty"):
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
		default:
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1,"104857600"]}]}}`))
		}
	}))
	defer srv.Close()
	base, _ := url.Parse(srv.URL)
	p := &prometheusHistory{base: base, timeout: time.Second}
	h, err := p.history(context.Background(), "team-payments", "checkout", "7d")
	if err != nil {
		t.Fatal(err)
	}
	if h.TotalCPUMilli != 433 || h.PodMemoryBytes != 100<<20 {
		t.Fatalf("history: %+v", h)
	}
	for _, q := range queries {
		for _, want := range []string{`namespace="team-payments"`, `pod=~"checkout-[a-z0-9]+-[a-z0-9]+"`, `container="app"`, "7d"} {
			if !strings.Contains(q, want) {
				t.Errorf("query %q lacks %q", q, want)
			}
		}
	}
	if _, err := p.history(context.Background(), "team-payments", "empty", "7d"); err == nil || !strings.Contains(err.Error(), "no usage history") {
		t.Fatalf("empty history: %v", err)
	}
}

// The tenant-scoped endpoint (ADR 0020) authorizes the token for the
// namespace parameter. The token goes only over HTTPS, and only reads.
func TestPrometheusClientCredentials(t *testing.T) {
	type seen struct{ auth, ns, method string }
	var got []seen
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, seen{r.Header.Get("Authorization"), r.URL.Query().Get("namespace"), r.Method})
		switch r.URL.Query().Get("namespace") {
		case "team-orders":
			http.Error(w, "Forbidden", http.StatusForbidden)
		default:
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1,"1"]}]}}`))
		}
	})
	config := &rest.Config{BearerToken: "assistant-token"}
	config.Wrap(readOnly)

	tlsSrv := httptest.NewTLSServer(handler)
	defer tlsSrv.Close()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: tlsSrv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(tlsSrv.URL)
	if _, err := prometheusClient(u, "", "", config, time.Second); err != nil {
		t.Fatal(err)
	}
	wrongName, err := prometheusClient(u, ca, "prometheus-tenancy.monitoring.svc", config, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (&prometheusHistory{base: u, client: wrongName}).history(context.Background(), "team-payments", "checkout", "7d"); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("verified a certificate for another name: %v", err)
	}
	client, err := prometheusClient(u, ca, "", config, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	p := &prometheusHistory{base: u, client: client}
	if _, err := p.history(context.Background(), "team-payments", "checkout", "7d"); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != (seen{"Bearer assistant-token", "team-payments", http.MethodGet}) {
		t.Fatalf("over HTTPS: %+v", got)
	}
	if _, err := p.history(context.Background(), "team-orders", "checkout", "7d"); err == nil || !strings.Contains(err.Error(), "refused access to namespace team-orders") {
		t.Fatalf("forbidden namespace: %v", err)
	}
	if _, err := client.Post(tlsSrv.URL+"/api/v1/query", "application/x-www-form-urlencoded", strings.NewReader("query=up")); err == nil {
		t.Fatal("POST was sent")
	}

	plain := httptest.NewServer(handler)
	defer plain.Close()
	u, _ = url.Parse(plain.URL)
	if _, err := prometheusClient(u, ca, "", config, time.Second); err == nil {
		t.Fatal("accepted a CA file for plain HTTP")
	}
	if _, err := prometheusClient(u, "", "prometheus", config, time.Second); err == nil {
		t.Fatal("accepted a TLS server name for plain HTTP")
	}
	client, err = prometheusClient(u, "", "", config, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	got = nil
	p = &prometheusHistory{base: u, client: client}
	if _, err := p.history(context.Background(), "team-payments", "checkout", "7d"); err != nil {
		t.Fatal(err)
	}
	if got[0].auth != "" {
		t.Fatal("sent the token over plain HTTP")
	}
	if _, err := client.Post(plain.URL+"/api/v1/query", "application/x-www-form-urlencoded", strings.NewReader("query=up")); err == nil {
		t.Fatal("POST was sent over plain HTTP")
	}
}

func TestRedact(t *testing.T) {
	in := strings.Join([]string{
		`connecting to postgres://app:hunter2@db:5432/orders`,
		`Authorization: Bearer abcdefgh12345678`,
		`{"password": "s3cr3t", "user": "app"}`,
		`api_key=AKIAABCDEFGHIJKLMNOP retries=3`,
		`token ghp_` + strings.Repeat("x", 36),
		`-----BEGIN RSA PRIVATE KEY-----`, `MIIEow`, `-----END RSA PRIVATE KEY-----`,
		`GET /healthz 200 12ms`,
	}, "\n")
	out, n := redact(in)
	for _, leaked := range []string{"hunter2", "abcdefgh12345678", "s3cr3t", "AKIAABCDEFGHIJKLMNOP", "ghp_", "MIIEow"} {
		if strings.Contains(out, leaked) {
			t.Errorf("%q survived:\n%s", leaked, out)
		}
	}
	for _, kept := range []string{"postgres://", "@db:5432/orders", `"user": "app"`, "retries=3", "GET /healthz 200 12ms"} {
		if !strings.Contains(out, kept) {
			t.Errorf("%q was lost:\n%s", kept, out)
		}
	}
	if n < 6 {
		t.Errorf("counted %d redactions", n)
	}
}

func TestMCPPriceFlags(t *testing.T) {
	for _, tc := range []struct {
		cpu, mem float64
		ok       bool
	}{
		{0.031611, 0.004237, true},
		{0.031611, 0, false}, // both or neither
		{-1, 0.004237, false},
		{5000, 0.004237, false},
	} {
		o := &mcpOptions{namespaces: []string{"team-payments"}, maxReplicas: 10, maxCPU: "2", maxMemory: "2Gi",
			timeout: time.Second, cpuPrice: tc.cpu, memoryPrice: tc.mem, kubeconfig: filepath.Join(t.TempDir(), "missing")}
		_, err := o.server()
		priceErr := err != nil && strings.Contains(err.Error(), "price")
		if priceErr == tc.ok {
			t.Errorf("cpu %v memory %v: %v", tc.cpu, tc.mem, err)
		}
	}
}
