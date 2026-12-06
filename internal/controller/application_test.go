package controller

import (
	"context"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
)

var unitCtx = context.Background()
var key = types.NamespacedName{Name: "payments", Namespace: "team-payments"}

func setup(t *testing.T, objects ...client.Object) (*ApplicationReconciler, client.Client) {
	t.Helper()
	return setupIntercepted(t, interceptor.Funcs{}, objects...)
}

// setupIntercepted builds the reconciler over a fake client whose calls pass
// through funcs, so tests can inject API errors.
func setupIntercepted(t *testing.T, funcs interceptor.Funcs, objects ...client.Object) (*ApplicationReconciler, client.Client) {
	t.Helper()
	s := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{platform.AddToScheme, appsv1.AddToScheme, corev1.AddToScheme, autoscalingv2.AddToScheme, gatewayv1.Install} {
		if err := add(s); err != nil {
			t.Fatal(err)
		}
	}
	n := int32(2)
	a := &platform.PlatformApplication{ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace, UID: "app-uid", Generation: 1}, Spec: platform.PlatformApplicationSpec{Image: "example/payments:v1", Replicas: &n}}
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(&platform.PlatformApplication{}, &appsv1.Deployment{}).WithObjects(append([]client.Object{a}, objects...)...).WithInterceptorFuncs(funcs).Build()
	return &ApplicationReconciler{Client: c, Scheme: s, Recorder: events.NewFakeRecorder(100)}, c
}
func reconcile(t *testing.T, r *ApplicationReconciler) {
	t.Helper()
	if _, err := r.Reconcile(unitCtx, ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
}
func get(t *testing.T, c client.Client, o client.Object) {
	t.Helper()
	if err := c.Get(unitCtx, key, o); err != nil {
		t.Fatal(err)
	}
}

func TestConvergesAndCorrectsDrift(t *testing.T) {
	r, c := setup(t)
	reconcile(t, r)
	var d appsv1.Deployment
	get(t, c, &d)
	if *d.Spec.Replicas != 2 || d.Spec.Template.Spec.Containers[0].Image != "example/payments:v1" {
		t.Fatal("wrong workload")
	}
	if len(d.OwnerReferences) != 1 || d.OwnerReferences[0].UID != "app-uid" {
		t.Fatal("missing ownership")
	}
	version := d.ResourceVersion
	reconcile(t, r)
	get(t, c, &d)
	if d.ResourceVersion != version {
		t.Fatal("second reconcile mutated deployment")
	}
	d.Spec.Template.Spec.Containers[0].Image = "unexpected:v2"
	if err := c.Update(unitCtx, &d); err != nil {
		t.Fatal(err)
	}
	reconcile(t, r)
	get(t, c, &d)
	if d.Spec.Template.Spec.Containers[0].Image != "example/payments:v1" {
		t.Fatal("drift not corrected")
	}
	var a platform.PlatformApplication
	get(t, c, &a)
	a.Spec.Image = "example/payments:v2"
	a.Generation++
	if err := c.Update(unitCtx, &a); err != nil {
		t.Fatal(err)
	}
	reconcile(t, r)
	get(t, c, &d)
	if d.Spec.Template.Spec.Containers[0].Image != a.Spec.Image {
		t.Fatal("update not propagated")
	}
	var svc corev1.Service
	get(t, c, &svc)
	if svc.Spec.Ports[0].Port != 8080 {
		t.Fatal("incorrect service port")
	}
}

func TestDoesNotAdoptOrDeleteForeignResources(t *testing.T) {
	foreign := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace}, Spec: appsv1.DeploymentSpec{}}
	r, c := setup(t, foreign)
	if _, err := r.Reconcile(unitCtx, ctrl.Request{NamespacedName: key}); err == nil {
		t.Fatal("expected ownership error")
	}
	var a platform.PlatformApplication
	get(t, c, &a)
	condition := meta.FindStatusCondition(a.Status.Conditions, platform.ConditionReady)
	if condition == nil || condition.Reason != platform.ReasonReconcileFailed {
		t.Fatal("missing failure condition")
	}
	if err := c.Delete(unitCtx, &a); err != nil {
		t.Fatal(err)
	}
	reconcile(t, r)
	var d appsv1.Deployment
	get(t, c, &d)
	if len(d.OwnerReferences) != 0 {
		t.Fatal("foreign resource adopted")
	}
}

func TestReadinessAndDeletion(t *testing.T) {
	r, c := setup(t)
	reconcile(t, r)
	var d appsv1.Deployment
	get(t, c, &d)
	d.Status = appsv1.DeploymentStatus{ObservedGeneration: d.Generation, UpdatedReplicas: 2, AvailableReplicas: 2, Replicas: 2}
	if err := c.Status().Update(unitCtx, &d); err != nil {
		t.Fatal(err)
	}
	reconcile(t, r)
	var a platform.PlatformApplication
	get(t, c, &a)
	if !meta.IsStatusConditionTrue(a.Status.Conditions, platform.ConditionReady) {
		t.Fatal("expected ready")
	}
	if err := c.Delete(unitCtx, &a); err != nil {
		t.Fatal(err)
	}
	reconcile(t, r)
	reconcile(t, r)
	for _, o := range []client.Object{&platform.PlatformApplication{}, &appsv1.Deployment{}, &corev1.Service{}} {
		if err := c.Get(unitCtx, key, o); !apierrors.IsNotFound(err) {
			t.Fatalf("expected deleted %T: %v", o, err)
		}
	}
}

func TestRecoversFromPartialFailureAndRestart(t *testing.T) {
	failed := false
	r, c := setupIntercepted(t, interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if _, ok := obj.(*corev1.Service); ok && !failed {
				failed = true
				return apierrors.NewInternalError(errInjected)
			}
			return c.Create(ctx, obj, opts...)
		},
	})
	if _, err := r.Reconcile(unitCtx, ctrl.Request{NamespacedName: key}); err == nil {
		t.Fatal("expected injected failure")
	}
	var d appsv1.Deployment
	get(t, c, &d)
	restarted := &ApplicationReconciler{Client: c, Scheme: r.Scheme, Recorder: events.NewFakeRecorder(100)}
	reconcile(t, restarted)
	var svc corev1.Service
	get(t, c, &svc)
	var deployments appsv1.DeploymentList
	if err := c.List(unitCtx, &deployments); err != nil {
		t.Fatal(err)
	}
	if len(deployments.Items) != 1 {
		t.Fatal("duplicate workloads")
	}
}
func TestInvalidSpecDoesNotCreateWorkload(t *testing.T) {
	r, c := setup(t)
	var a platform.PlatformApplication
	get(t, c, &a)
	a.Spec.Port = -1
	if err := c.Update(unitCtx, &a); err != nil {
		t.Fatal(err)
	}
	reconcile(t, r)
	get(t, c, &a)
	condition := meta.FindStatusCondition(a.Status.Conditions, platform.ConditionReady)
	if condition == nil || condition.Reason != platform.ReasonInvalidSpec {
		t.Fatal("invalid spec not reported")
	}
	if err := c.Get(unitCtx, key, &appsv1.Deployment{}); !apierrors.IsNotFound(err) {
		t.Fatal("created invalid workload")
	}
}

func TestPreservesServerDefaults(t *testing.T) {
	r, c := setup(t)
	reconcile(t, r)
	var d appsv1.Deployment
	get(t, c, &d)
	grace := int64(30)
	d.Spec.Template.Spec.TerminationGracePeriodSeconds = &grace
	d.Spec.Template.Spec.RestartPolicy = corev1.RestartPolicyAlways
	d.Spec.Template.Spec.DNSPolicy = corev1.DNSClusterFirst
	d.Spec.Template.Spec.SchedulerName = corev1.DefaultSchedulerName
	if err := c.Update(unitCtx, &d); err != nil {
		t.Fatal(err)
	}
	version := d.ResourceVersion
	reconcile(t, r)
	get(t, c, &d)
	if d.ResourceVersion != version {
		t.Fatal("server-defaulted fields caused an update")
	}
}
func TestStaleDeploymentCannotReportReady(t *testing.T) {
	r, c := setup(t)
	reconcile(t, r)
	var d appsv1.Deployment
	get(t, c, &d)
	d.Generation = 3
	if err := c.Update(unitCtx, &d); err != nil {
		t.Fatal(err)
	}
	d.Status = appsv1.DeploymentStatus{ObservedGeneration: 2, UpdatedReplicas: 2, AvailableReplicas: 2, Replicas: 2}
	if err := c.Status().Update(unitCtx, &d); err != nil {
		t.Fatal(err)
	}
	reconcile(t, r)
	var a platform.PlatformApplication
	get(t, c, &a)
	if meta.IsStatusConditionTrue(a.Status.Conditions, platform.ConditionReady) {
		t.Fatal("stale Deployment reported ready")
	}
}
