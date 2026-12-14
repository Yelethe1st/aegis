package controller

// Measures what Aegis writes for a developer: for each sample in
// testdata/abstraction, the PlatformApplication the developer writes against
// every object the reconciler creates for it. The objects come from a real
// Reconcile over the fake client with every add-on available, recorded as
// they are created, so the numbers cannot drift from the controller. The
// result is the table in the README; run
//
//	go test ./internal/controller -run TestAbstraction -update
//
// to rewrite it after a change.

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	cnpgv1 "github.com/cloudnative-pg/api/pkg/api/v1"
	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
	"sigs.k8s.io/yaml"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
)

var update = flag.Bool("update", false, "rewrite the README's abstraction table")

const (
	readme         = "../../README.md"
	tableBegin     = "<!-- abstraction:begin -->"
	tableEnd       = "<!-- abstraction:end -->"
	tenantManifest = "../../config/tenants/team-orders.yaml"
)

// Settings a developer would otherwise have to get right for the Pod
// Security "restricted" profile, health checking and garbage collection.
var guardedKeys = map[string]bool{
	"securityContext":              true,
	"automountServiceAccountToken": true,
	"readinessProbe":               true,
	"livenessProbe":                true,
	"startupProbe":                 true,
	"readOnly":                     true,
	"ownerReferences":              true,
}

var sampleTitles = map[string]string{
	"1-minimal.yaml":     "An application",
	"2-canary.yaml":      "Canary delivery with analysis",
	"3-autoscaling.yaml": "Autoscaling",
	"4-exposure.yaml":    "HTTPS exposure",
	"5-secrets.yaml":     "A secret from the tenant's store",
	"6-database.yaml":    "A PostgreSQL database with migrations",
	"7-everything.yaml":  "All of the above",
}

type measurement struct {
	title          string
	writtenLines   int
	kinds          []string
	generatedLines int
	guarded        int
}

func TestAbstraction(t *testing.T) {
	samples, err := filepath.Glob("testdata/abstraction/*.yaml")
	if err != nil || len(samples) == 0 {
		t.Fatalf("no samples: %v", err)
	}
	sort.Strings(samples)
	var rows []measurement
	for _, path := range samples {
		title, ok := sampleTitles[filepath.Base(path)]
		if !ok {
			t.Fatalf("%s has no title in sampleTitles", path)
		}
		m := measure(t, path)
		m.title = title
		rows = append(rows, m)
	}
	objects, lines := countManifest(t, tenantManifest)
	table := render(rows, objects, lines)

	current, err := os.ReadFile(readme)
	if err != nil {
		t.Fatal(err)
	}
	begin, end := bytes.Index(current, []byte(tableBegin)), bytes.Index(current, []byte(tableEnd))
	if begin < 0 || end < begin {
		t.Fatalf("README has no %s ... %s section", tableBegin, tableEnd)
	}
	want := append(append(append([]byte{}, current[:begin+len(tableBegin)]...), "\n"+table...), current[end:]...)
	if bytes.Equal(current, want) {
		return
	}
	if *update {
		if err := os.WriteFile(readme, want, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Fatalf("the README's abstraction table is out of date; run\n\tgo test ./internal/controller -run TestAbstraction -update\nwant:\n%s", table)
}

// measure reconciles the sample once with every add-on available and
// measures the objects the controller created.
func measure(t *testing.T, path string) measurement {
	t.Helper()
	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var app platform.PlatformApplication
	if err := yaml.UnmarshalStrict(written, &app); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	app.UID = "5f3c2a1e-8d4b-4c6a-9e7f-1b2d3c4e5f60" // as the API server assigns
	app.Generation = 1

	s := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{platform.AddToScheme, appsv1.AddToScheme, corev1.AddToScheme, autoscalingv2.AddToScheme, gatewayv1.Install, cnpgv1.AddToScheme} {
		if err := add(s); err != nil {
			t.Fatal(err)
		}
	}
	// Argo Rollouts and the External Secrets Operator have no Go types here
	// (the controller handles them as unstructured objects).
	for _, gvk := range []schema.GroupVersionKind{RolloutGVK, ExternalSecretGVK} {
		s.AddKnownTypeWithName(gvk, &unstructured.Unstructured{})
		s.AddKnownTypeWithName(gvk.GroupVersion().WithKind(gvk.Kind+"List"), &unstructured.UnstructuredList{})
	}

	var created []client.Object
	c := fake.NewClientBuilder().WithScheme(s).
		WithStatusSubresource(&platform.PlatformApplication{}).
		WithObjects(&app).
		WithInterceptorFuncs(interceptor.Funcs{Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if err := c.Create(ctx, obj, opts...); err != nil {
				return err
			}
			created = append(created, obj.DeepCopyObject().(client.Object))
			return nil
		}}).Build()
	r := &ApplicationReconciler{
		Client: c, Scheme: s, Recorder: events.NewFakeRecorder(100),
		RolloutsAvailable: true,
		Exposure:          ExposureConfig{Domain: "apps.example.com", Gateway: types.NamespacedName{Namespace: "aegis-gateway", Name: "aegis"}, Available: true},
		Secrets:           SecretsConfig{Store: "aegis", RefreshInterval: time.Hour, Available: true},
		Databases:         DatabaseConfig{Image: "ghcr.io/cloudnative-pg/postgresql@sha256:c8caac9817d2b5e5e66297a3ccf86d9fcbd68f097aa6cc00161d83f9635e88cc", ObjectStore: "backups", BackupSchedule: "0 0 2 * * *", Available: true},
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(&app)}); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	if len(created) == 0 {
		t.Fatalf("%s: the controller created nothing", path)
	}

	m := measurement{writtenLines: contentLines(written)}
	for _, obj := range created {
		gvk, err := apiutil.GVKForObject(obj, s)
		if err != nil {
			t.Fatal(err)
		}
		u, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
		if err != nil {
			t.Fatal(err)
		}
		u["apiVersion"], u["kind"] = gvk.GroupVersion().String(), gvk.Kind
		// What the API server fills in, not what anyone writes.
		delete(u, "status")
		if md, ok := u["metadata"].(map[string]any); ok {
			for _, k := range []string{"resourceVersion", "creationTimestamp", "uid", "generation", "managedFields"} {
				delete(md, k)
			}
		}
		prune(u)
		out, err := yaml.Marshal(u)
		if err != nil {
			t.Fatal(err)
		}
		if testing.Verbose() {
			t.Logf("%s generates:\n%s", filepath.Base(path), out)
		}
		m.kinds = append(m.kinds, gvk.Kind)
		m.generatedLines += contentLines(out)
		m.guarded += countGuarded(u, false)
	}
	return m
}

// apiDefaults are fields the controller sets to the API server's own
// default, so a rerun does not fight the server's defaulting. Nobody writes
// them by hand, so they are not counted.
var apiDefaults = map[string]string{
	"imagePullPolicy":          "IfNotPresent",
	"terminationMessagePath":   "/dev/termination-log",
	"terminationMessagePolicy": "File",
	"successThreshold":         "1",
	"failureThreshold":         "3",
	"periodSeconds":            "10",
	"protocol":                 "TCP",
	"type":                     "ClusterIP",
}

// prune removes API defaults, nulls and empty maps and lists, which
// serialise to nothing an author writes (such as an empty
// creationTimestamp).
func prune(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case map[string]any:
		for k, e := range x {
			if d, ok := apiDefaults[k]; ok && fmt.Sprint(e) == d {
				delete(x, k)
				continue
			}
			if prune(e) {
				delete(x, k)
			}
		}
		return len(x) == 0
	case []any:
		for _, e := range x {
			prune(e)
		}
		return len(x) == 0
	}
	return false
}

// countGuarded counts the scalar values in v that sit under a guarded key.
func countGuarded(v any, guarded bool) int {
	n := 0
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			n += countGuarded(e, guarded || guardedKeys[k])
		}
	case []any:
		for _, e := range x {
			n += countGuarded(e, guarded)
		}
	default:
		if guarded {
			n = 1
		}
	}
	return n
}

// contentLines counts the lines that are neither blank nor comments.
func contentLines(b []byte) int {
	n := 0
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		if l != "" && l != "---" && !strings.HasPrefix(l, "#") {
			n++
		}
	}
	return n
}

// countManifest counts the objects and content lines of a multi-document
// manifest.
func countManifest(t *testing.T, path string) (objects, lines int) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, doc := range strings.Split(string(b), "\n---") {
		var u map[string]any
		if err := yaml.Unmarshal([]byte(doc), &u); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if u["kind"] != nil {
			objects++
		}
	}
	return objects, contentLines(b)
}

func render(rows []measurement, tenantObjects, tenantLines int) string {
	var b strings.Builder
	b.WriteString("| A developer wants | They write | Aegis creates and keeps in sync | Lines Aegis writes | Of which security, probe and ownership settings |\n")
	b.WriteString("| --- | --- | --- | --- | --- |\n")
	for _, r := range rows {
		fmt.Fprintf(&b, "| %s | %d lines | %d objects: %s | %d (%.0f×) | %d |\n",
			r.title, r.writtenLines, len(r.kinds), kindList(r.kinds), r.generatedLines,
			float64(r.generatedLines)/float64(r.writtenLines), r.guarded)
	}
	fmt.Fprintf(&b, "\nOnce per tenant, the platform team also writes %d lines for %d objects\n"+
		"(namespace, RBAC, quotas, network and admission policy; see\n"+
		"[`config/tenants`](config/tenants)), which every application in the\n"+
		"tenant shares and the table leaves out.\n", tenantLines, tenantObjects)
	return b.String()
}

// kindList names each kind once, with a count when it repeats, in the order
// the controller creates them.
func kindList(kinds []string) string {
	counts := map[string]int{}
	var order []string
	for _, k := range kinds {
		if counts[k] == 0 {
			order = append(order, k)
		}
		counts[k]++
	}
	parts := make([]string, len(order))
	for i, k := range order {
		parts[i] = k
		if counts[k] > 1 {
			parts[i] = fmt.Sprintf("%d %ss", counts[k], k)
		}
	}
	return strings.Join(parts, ", ")
}
