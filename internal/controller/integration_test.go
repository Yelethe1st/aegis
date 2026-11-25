//go:build integration

// Integration tests run the reconciler against a real kube-apiserver and etcd
// from envtest, with the generated CRD installed. They cover behaviour the fake
// client cannot: API-server defaulting, OpenAPI/CEL validation, the status
// subresource, finalizers and owner references.
//
// envtest runs no controllers: there is no garbage collector, Deployment
// controller or namespace controller. Deployment status is written by the
// tests, and garbage-collection assertions belong in the Kind e2e suite.
//
// Run with: make test-integration
package controller

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	platform "aegis.dev/aegis/api/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

var (
	k8s    client.Client
	scheme = runtime.NewScheme()
	nsSeq  atomic.Int64
)

func TestMain(m *testing.M) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		fmt.Fprintln(os.Stderr, "KUBEBUILDER_ASSETS is not set; run `make test-integration`")
		os.Exit(1)
	}
	env := &envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join("..", "..", "config", "crd", "platform.aegis.dev_platformapplications.yaml")},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := env.Start()
	if err != nil {
		fmt.Fprintln(os.Stderr, "start envtest:", err)
		os.Exit(1)
	}
	code := func() int {
		defer func() {
			if err := env.Stop(); err != nil {
				fmt.Fprintln(os.Stderr, "stop envtest:", err)
			}
		}()
		for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, platform.AddToScheme} {
			if err := add(scheme); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 1
			}
		}
		// An uncached client keeps every read consistent with the previous
		// write, so tests can call Reconcile directly without polling.
		if k8s, err = client.New(cfg, client.Options{Scheme: scheme}); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return m.Run()
	}()
	os.Exit(code)
}

// newNamespace returns a fresh namespace. envtest has no namespace controller,
// so namespaces are never cleaned up; unique names keep tests independent.
func newNamespace(t *testing.T) string {
	t.Helper()
	name := fmt.Sprintf("it-%d", nsSeq.Add(1))
	if err := k8s.Create(context.Background(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}); err != nil {
		t.Fatal(err)
	}
	return name
}

func newApp(ns string) *platform.PlatformApplication {
	return &platform.PlatformApplication{
		ObjectMeta: metav1.ObjectMeta{Name: "payments", Namespace: ns},
		Spec:       platform.PlatformApplicationSpec{Image: "registry.example.com/payments:v1"},
	}
}

func createApp(t *testing.T, app *platform.PlatformApplication) types.NamespacedName {
	t.Helper()
	if err := k8s.Create(context.Background(), app); err != nil {
		t.Fatal(err)
	}
	return client.ObjectKeyFromObject(app)
}

func reconciler() *ApplicationReconciler {
	return &ApplicationReconciler{Client: k8s, Scheme: scheme}
}

func reconcileOnce(t *testing.T, key types.NamespacedName) error {
	t.Helper()
	_, err := reconciler().Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	return err
}

func mustReconcile(t *testing.T, key types.NamespacedName) {
	t.Helper()
	if err := reconcileOnce(t, key); err != nil {
		t.Fatal(err)
	}
}

func mustGet(t *testing.T, key types.NamespacedName, obj client.Object) {
	t.Helper()
	if err := k8s.Get(context.Background(), key, obj); err != nil {
		t.Fatal(err)
	}
}

func readyCondition(t *testing.T, key types.NamespacedName) (*platform.PlatformApplication, *metav1.Condition) {
	t.Helper()
	var app platform.PlatformApplication
	mustGet(t, key, &app)
	c := meta.FindStatusCondition(app.Status.Conditions, platform.ConditionReady)
	if c == nil {
		t.Fatalf("no %s condition; status = %+v", platform.ConditionReady, app.Status)
	}
	return &app, c
}

// setDeploymentStatus stands in for the Deployment controller, which envtest
// does not run.
func setDeploymentStatus(t *testing.T, key types.NamespacedName, mutate func(*appsv1.Deployment)) {
	t.Helper()
	var dep appsv1.Deployment
	mustGet(t, key, &dep)
	mutate(&dep)
	if err := k8s.Status().Update(context.Background(), &dep); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrationAPIServerDefaults(t *testing.T) {
	key := createApp(t, newApp(newNamespace(t)))
	var app platform.PlatformApplication
	mustGet(t, key, &app)
	if app.Spec.Port != 8080 {
		t.Errorf("port = %d; want CRD default 8080", app.Spec.Port)
	}
	if app.Spec.Replicas == nil || *app.Spec.Replicas != 1 {
		t.Errorf("replicas = %v; want CRD default 1", app.Spec.Replicas)
	}
	// Resource defaults live in Go (Default()), not the CRD schema, so the
	// stored object has none but the Deployment does.
	if len(app.Spec.Resources.Requests) != 0 {
		t.Errorf("unexpected stored resource requests: %v", app.Spec.Resources.Requests)
	}
	mustReconcile(t, key)
	var dep appsv1.Deployment
	mustGet(t, key, &dep)
	if got := dep.Spec.Template.Spec.Containers[0].Resources.Requests.Cpu().String(); got != "100m" {
		t.Errorf("deployment cpu request = %s; want controller default 100m", got)
	}
}

func TestIntegrationSchemaRejectsInvalidSpecs(t *testing.T) {
	ns := newNamespace(t)
	i32 := func(v int32) *int32 { return &v }
	for _, tc := range []struct {
		name   string
		mutate func(*platform.PlatformApplication)
		want   string // substring of the API server's error
	}{
		{"empty image", func(a *platform.PlatformApplication) { a.Spec.Image = "" }, "spec.image"},
		{"port above range", func(a *platform.PlatformApplication) { a.Spec.Port = 65536 }, "spec.port"},
		{"negative port", func(a *platform.PlatformApplication) { a.Spec.Port = -1 }, "spec.port"},
		{"replicas above range", func(a *platform.PlatformApplication) { a.Spec.Replicas = i32(101) }, "spec.replicas"},
		{"negative replicas", func(a *platform.PlatformApplication) { a.Spec.Replicas = i32(-1) }, "spec.replicas"},
		// Valid DNS subdomains that the CEL rule rejects as non-labels.
		{"dotted name (CEL)", func(a *platform.PlatformApplication) { a.Name = "pay.ments" }, "name must be a DNS label"},
		{"64-char name (CEL)", func(a *platform.PlatformApplication) { a.Name = strings.Repeat("a", 64) }, "name must be a DNS label"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := newApp(ns)
			tc.mutate(app)
			err := k8s.Create(context.Background(), app)
			if !apierrors.IsInvalid(err) {
				t.Fatalf("err = %v; want Invalid", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %q; want it to mention %q", err, tc.want)
			}
		})
	}
}

func TestIntegrationStatusSubresource(t *testing.T) {
	app := newApp(newNamespace(t))
	app.Status.ReadyReplicas = 7
	key := createApp(t, app)
	var stored platform.PlatformApplication
	mustGet(t, key, &stored)
	if stored.Status.ReadyReplicas != 0 {
		t.Fatalf("status was writable through the main resource: %+v", stored.Status)
	}
}

func TestIntegrationCreatesOwnedHardenedResources(t *testing.T) {
	key := createApp(t, newApp(newNamespace(t)))
	mustReconcile(t, key)
	var app platform.PlatformApplication
	mustGet(t, key, &app)

	var dep appsv1.Deployment
	var svc corev1.Service
	mustGet(t, key, &dep)
	mustGet(t, key, &svc)
	for _, obj := range []client.Object{&dep, &svc} {
		ref := metav1.GetControllerOf(obj)
		if ref == nil || ref.UID != app.UID || ref.Kind != "PlatformApplication" {
			t.Fatalf("%T controller ref = %+v; want PlatformApplication %s", obj, ref, app.UID)
		}
		if ref.BlockOwnerDeletion == nil || !*ref.BlockOwnerDeletion {
			t.Errorf("%T owner reference does not block owner deletion", obj)
		}
	}

	pod := dep.Spec.Template.Spec
	psc := pod.SecurityContext
	if psc == nil || psc.RunAsNonRoot == nil || !*psc.RunAsNonRoot {
		t.Error("pod runAsNonRoot is not true")
	}
	if psc == nil || psc.RunAsUser == nil || *psc.RunAsUser != 10001 {
		t.Error("pod runAsUser is not 10001")
	}
	if psc == nil || psc.SeccompProfile == nil || psc.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Error("pod seccomp profile is not RuntimeDefault")
	}
	if pod.AutomountServiceAccountToken == nil || *pod.AutomountServiceAccountToken {
		t.Error("service account token is mounted")
	}
	if len(pod.Containers) != 1 {
		t.Fatalf("containers = %d; want 1", len(pod.Containers))
	}
	csc := pod.Containers[0].SecurityContext
	if csc == nil || csc.ReadOnlyRootFilesystem == nil || !*csc.ReadOnlyRootFilesystem {
		t.Error("root filesystem is writable")
	}
	if csc == nil || csc.AllowPrivilegeEscalation == nil || *csc.AllowPrivilegeEscalation {
		t.Error("privilege escalation is allowed")
	}
	if csc == nil || csc.Capabilities == nil || len(csc.Capabilities.Drop) != 1 || csc.Capabilities.Drop[0] != "ALL" || len(csc.Capabilities.Add) != 0 {
		t.Errorf("capabilities = %+v; want drop [ALL] and no adds", csc.Capabilities)
	}

	if svc.Spec.Type != corev1.ServiceTypeClusterIP || svc.Spec.Ports[0].Port != 8080 {
		t.Errorf("service = %s port %d; want ClusterIP 8080", svc.Spec.Type, svc.Spec.Ports[0].Port)
	}
}

// With real API-server defaulting in play, a second reconcile must not write
// anything: no resourceVersion may change.
func TestIntegrationSecondReconcileIsNoOp(t *testing.T) {
	key := createApp(t, newApp(newNamespace(t)))
	mustReconcile(t, key)
	objs := []client.Object{&platform.PlatformApplication{}, &appsv1.Deployment{}, &corev1.Service{}}
	before := make([]string, len(objs))
	for i, obj := range objs {
		mustGet(t, key, obj)
		before[i] = obj.GetResourceVersion()
	}
	mustReconcile(t, key)
	for i, obj := range objs {
		mustGet(t, key, obj)
		if obj.GetResourceVersion() != before[i] {
			t.Errorf("%T resourceVersion changed %s -> %s on second reconcile", obj, before[i], obj.GetResourceVersion())
		}
	}
}

func TestIntegrationReadyConditionTracksGeneration(t *testing.T) {
	key := createApp(t, newApp(newNamespace(t)))
	mustReconcile(t, key)
	if _, c := readyCondition(t, key); c.Status != metav1.ConditionFalse || c.Reason != platform.ReasonProgressing {
		t.Fatalf("before rollout: %s/%s; want False/%s", c.Status, c.Reason, platform.ReasonProgressing)
	}

	setDeploymentStatus(t, key, func(d *appsv1.Deployment) {
		d.Status = appsv1.DeploymentStatus{ObservedGeneration: d.Generation, Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1}
	})
	mustReconcile(t, key)
	app, c := readyCondition(t, key)
	if c.Status != metav1.ConditionTrue || c.Reason != platform.ReasonAvailable {
		t.Fatalf("after rollout: %s/%s; want True/%s", c.Status, c.Reason, platform.ReasonAvailable)
	}
	if app.Status.ObservedGeneration != app.Generation || c.ObservedGeneration != app.Generation {
		t.Fatalf("observedGeneration status=%d condition=%d; want %d", app.Status.ObservedGeneration, c.ObservedGeneration, app.Generation)
	}
	if app.Status.ReadyReplicas != 1 {
		t.Errorf("readyReplicas = %d; want 1", app.Status.ReadyReplicas)
	}

	// A spec change bumps generation; the Deployment's status is now stale,
	// so the application must not stay Ready.
	app.Spec.Image = "registry.example.com/payments:v2"
	if err := k8s.Update(context.Background(), app); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, key)
	app, c = readyCondition(t, key)
	if app.Generation != 2 {
		t.Fatalf("generation = %d; want 2", app.Generation)
	}
	if c.Status != metav1.ConditionFalse || c.Reason != platform.ReasonProgressing {
		t.Fatalf("after spec change: %s/%s; want False/%s", c.Status, c.Reason, platform.ReasonProgressing)
	}
	if app.Status.ObservedGeneration != 2 || c.ObservedGeneration != 2 {
		t.Fatalf("observedGeneration status=%d condition=%d; want 2", app.Status.ObservedGeneration, c.ObservedGeneration)
	}
}

func TestIntegrationFailureReasons(t *testing.T) {
	t.Run(platform.ReasonInvalidSpec, func(t *testing.T) {
		// Passes the CRD schema but fails the shared Go Validate().
		app := newApp(newNamespace(t))
		app.Spec.Resources = corev1.ResourceRequirements{
			Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2")},
			Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")},
		}
		key := createApp(t, app)
		mustReconcile(t, key) // invalid specs are reported, not retried
		if _, c := readyCondition(t, key); c.Reason != platform.ReasonInvalidSpec || !strings.Contains(c.Message, "request exceeds limit") {
			t.Fatalf("condition = %s: %s; want %s", c.Reason, c.Message, platform.ReasonInvalidSpec)
		}
		if err := k8s.Get(context.Background(), key, &appsv1.Deployment{}); !apierrors.IsNotFound(err) {
			t.Fatalf("deployment created for invalid spec: %v", err)
		}
	})

	t.Run(platform.ReasonReconcileFailed, func(t *testing.T) {
		ns := newNamespace(t)
		foreign := &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "payments", Namespace: ns},
			Spec: appsv1.DeploymentSpec{
				Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "foreign"}},
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "foreign"}},
					Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: "foreign:v1"}}},
				},
			},
		}
		if err := k8s.Create(context.Background(), foreign); err != nil {
			t.Fatal(err)
		}
		key := createApp(t, newApp(ns))
		if err := reconcileOnce(t, key); err == nil {
			t.Fatal("expected ownership conflict error")
		}
		if _, c := readyCondition(t, key); c.Reason != platform.ReasonReconcileFailed {
			t.Fatalf("reason = %s; want %s", c.Reason, platform.ReasonReconcileFailed)
		}
		var dep appsv1.Deployment
		mustGet(t, key, &dep)
		if len(dep.OwnerReferences) != 0 || dep.Spec.Template.Spec.Containers[0].Image != "foreign:v1" {
			t.Fatal("foreign deployment was adopted or modified")
		}
	})

	t.Run(platform.ReasonRolloutFailed, func(t *testing.T) {
		key := createApp(t, newApp(newNamespace(t)))
		mustReconcile(t, key)
		setDeploymentStatus(t, key, func(d *appsv1.Deployment) {
			d.Status = appsv1.DeploymentStatus{
				ObservedGeneration: d.Generation,
				Conditions: []appsv1.DeploymentCondition{{
					Type: appsv1.DeploymentProgressing, Status: corev1.ConditionFalse, Reason: "ProgressDeadlineExceeded",
				}},
			}
		})
		mustReconcile(t, key)
		if _, c := readyCondition(t, key); c.Status != metav1.ConditionFalse || c.Reason != platform.ReasonRolloutFailed {
			t.Fatalf("condition = %s/%s; want False/%s", c.Status, c.Reason, platform.ReasonRolloutFailed)
		}
	})
}

func TestIntegrationFinalizerCleanup(t *testing.T) {
	key := createApp(t, newApp(newNamespace(t)))
	mustReconcile(t, key)
	var app platform.PlatformApplication
	mustGet(t, key, &app)
	if !slices.Contains(app.Finalizers, Finalizer) {
		t.Fatalf("finalizers = %v; want %s", app.Finalizers, Finalizer)
	}

	if err := k8s.Delete(context.Background(), &app); err != nil {
		t.Fatal(err)
	}
	mustGet(t, key, &app)
	if app.DeletionTimestamp.IsZero() {
		t.Fatal("finalizer did not hold the application for cleanup")
	}

	// The first pass deletes children and requeues; a later pass releases
	// the finalizer once they are gone.
	for i := 0; i < 5; i++ {
		mustReconcile(t, key)
		if err := k8s.Get(context.Background(), key, &platform.PlatformApplication{}); apierrors.IsNotFound(err) {
			break
		}
	}
	for _, obj := range []client.Object{&platform.PlatformApplication{}, &appsv1.Deployment{}, &corev1.Service{}} {
		if err := k8s.Get(context.Background(), key, obj); !apierrors.IsNotFound(err) {
			t.Errorf("%T still present after finalization: %v", obj, err)
		}
	}
}
