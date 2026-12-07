package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
)

type fakeUsage []podUsage

func (f fakeUsage) current(context.Context, string, string) ([]podUsage, error) { return f, nil }

func testApplication(t *testing.T, ns, name string, replicas int32) *unstructured.Unstructured {
	t.Helper()
	a := &platform.PlatformApplication{
		TypeMeta:   metav1.TypeMeta{APIVersion: platform.GroupVersion.String(), Kind: "PlatformApplication"},
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Generation: 2},
		Spec:       platform.PlatformApplicationSpec{Image: "registry.example/app@sha256:" + strings.Repeat("a", 64), Replicas: &replicas},
		Status: platform.PlatformApplicationStatus{ObservedGeneration: 2, ReadyReplicas: replicas, Conditions: []metav1.Condition{{
			Type: platform.ConditionReady, Status: metav1.ConditionTrue, Reason: platform.ReasonAvailable, ObservedGeneration: 2,
			LastTransitionTime: metav1.Now(),
		}}},
	}
	obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(a)
	if err != nil {
		t.Fatal(err)
	}
	return &unstructured.Unstructured{Object: obj}
}

func testPod(ns, name, app string, restarts int32) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: map[string]string{platform.ApplicationLabel: app}},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{Name: "app", RestartCount: restarts}}},
	}
}

func testLimits() changeLimits {
	return changeLimits{MaxReplicas: 10, MaxCPU: resource.MustParse("2"), MaxMemory: resource.MustParse("2Gi")}
}

// session starts the server over the SDK's in-memory transport and returns
// a connected client.
func session(t *testing.T, tl *tools) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	serverT, clientT := mcp.NewInMemoryTransports()
	go func() { _ = tl.server().Run(ctx, serverT) }()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil).Connect(ctx, clientT, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func newTestTools(t *testing.T, repo string, objs ...runtime.Object) *tools {
	t.Helper()
	scheme := runtime.NewScheme()
	gvr := platform.GroupVersion.WithResource("platformapplications")
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(scheme, map[schemaGVR]string{gvr: "PlatformApplicationList"},
		testApplication(t, "team-payments", "hello", 2), testApplication(t, "team-orders", "hello", 1))
	return &tools{
		namespaces: []string{"team-payments"}, cs: fake.NewClientset(objs...), dyn: dyn, repo: repo, limits: testLimits(),
		usage:   fakeUsage{{Pod: "hello-abc-1", CPUMilli: 20, MemoryBytes: 30 << 20}, {Pod: "hello-abc-2", CPUMilli: 40, MemoryBytes: 40 << 20}},
		timeout: 5 * time.Second,
	}
}

// call runs a tool and decodes its structured result, or returns its error text.
func call(t *testing.T, cs *mcp.ClientSession, name string, args any, out any) string {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if res.IsError {
		return res.Content[0].(*mcp.TextContent).Text
	}
	b, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, out); err != nil {
		t.Fatal(err)
	}
	return ""
}

func TestMCPToolsAreReadOnlyWithoutRepo(t *testing.T) {
	cs := session(t, newTestTools(t, ""))
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("%s is not marked read-only", tool.Name)
		}
	}
	if got := strings.Join(names, ","); got != "describe_application,get_logs,get_usage,list_applications,recommend_rightsizing" {
		t.Fatalf("tools without --repo: %s", got)
	}

	cs = session(t, newTestTools(t, t.TempDir()))
	res, err = cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tools) != 7 {
		t.Fatalf("with --repo: %d tools, want 7", len(res.Tools))
	}
	for _, tool := range res.Tools {
		if tool.Name == "write_change" && (tool.Annotations.ReadOnlyHint || tool.Annotations.DestructiveHint == nil || *tool.Annotations.DestructiveHint) {
			t.Errorf("write_change annotations: %+v", tool.Annotations)
		}
	}
}

func TestMCPRefusesOtherNamespaces(t *testing.T) {
	cs := session(t, newTestTools(t, t.TempDir()))
	for _, c := range []struct {
		tool string
		args any
	}{
		{"list_applications", map[string]any{"namespace": "team-orders"}},
		{"describe_application", map[string]any{"namespace": "team-orders", "name": "hello"}},
		{"get_logs", map[string]any{"namespace": "team-orders", "name": "hello"}},
		{"get_usage", map[string]any{"namespace": "team-orders", "name": "hello"}},
		{"recommend_rightsizing", map[string]any{"namespace": "team-orders", "name": "hello"}},
		{"preview_change", map[string]any{"namespace": "team-orders", "name": "hello", "replicas": 2}},
	} {
		var out map[string]any
		if msg := call(t, cs, c.tool, c.args, &out); !strings.Contains(msg, `namespace "team-orders" is not one this server was given`) {
			t.Errorf("%s in team-orders: %q", c.tool, msg)
		}
	}
}

func TestMCPReadTools(t *testing.T) {
	cs := session(t, newTestTools(t, "",
		testPod("team-payments", "hello-abc-1", "hello", 0), testPod("team-payments", "hello-abc-2", "hello", 3),
		testPod("team-payments", "other-abc-1", "other", 0)))

	var list applicationList
	if msg := call(t, cs, "list_applications", map[string]any{"namespace": "team-payments"}, &list); msg != "" {
		t.Fatal(msg)
	}
	if len(list.Applications) != 1 || list.Applications[0].Name != "hello" || list.Applications[0].State != "Ready" {
		t.Fatalf("list: %+v", list)
	}

	var desc applicationSummary
	if msg := call(t, cs, "describe_application", map[string]any{"namespace": "team-payments", "name": "hello"}, &desc); msg != "" {
		t.Fatal(msg)
	}
	if desc.Diagnostics == nil || len(desc.Diagnostics.Pods) != 2 || desc.Diagnostics.Pods[1].Restarts != 3 || len(desc.Conditions) != 1 {
		t.Fatalf("describe: %+v", desc.Diagnostics)
	}

	var logs logsOutput
	if msg := call(t, cs, "get_logs", map[string]any{"namespace": "team-payments", "name": "hello"}, &logs); msg != "" {
		t.Fatal(msg)
	}
	if logs.Pod != "hello-abc-1" || !strings.Contains(logs.Notice, "untrusted") {
		t.Fatalf("logs: %+v", logs)
	}
	if msg := call(t, cs, "get_logs", map[string]any{"namespace": "team-payments", "name": "hello", "pod": "other-abc-1"}, &logs); !strings.Contains(msg, "is not one of") {
		t.Fatalf("another application's Pod: %q", msg)
	}
	if msg := call(t, cs, "get_logs", map[string]any{"namespace": "team-payments", "name": "hello", "tailLines": 5000}, &logs); !strings.Contains(msg, "tailLines") {
		t.Fatalf("too many lines: %q", msg)
	}

	var usage usageOutput
	if msg := call(t, cs, "get_usage", map[string]any{"namespace": "team-payments", "name": "hello"}, &usage); msg != "" {
		t.Fatal(msg)
	}
	// Two Pods at Aegis's default requests of 100m and 64Mi.
	if usage.ReservedCPU != "200m" || usage.UsedCPU != "60m" || usage.ReservedMemory != "128Mi" || usage.Pods[1].CPUPercentOfRequest != 40 {
		t.Fatalf("usage: %+v", usage)
	}
}
