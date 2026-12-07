package controller

import (
	"context"
	"errors"
	"reflect"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
)

var errInjected = errors.New("injected API failure")

// drain returns the events recorded since the last call. FakeRecorder
// formats each as "<type> <reason> <note>".
func drain(r *ApplicationReconciler) []string {
	rec := r.Recorder.(*events.FakeRecorder)
	var got []string
	for {
		select {
		case e := <-rec.Events:
			got = append(got, e)
		default:
			return got
		}
	}
}

func expectEvents(t *testing.T, r *ApplicationReconciler, want ...string) {
	t.Helper()
	if got := drain(r); !reflect.DeepEqual(got, want) && (len(got) != 0 || len(want) != 0) {
		t.Fatalf("events = %q; want %q", got, want)
	}
}

func TestEventsRecordChangesOnly(t *testing.T) {
	r, c := setup(t)
	reconcile(t, r)
	expectEvents(t, r,
		"Normal Created Created ServiceAccount payments",
		"Normal Created Created Deployment payments",
		"Normal Created Created Service payments",
		"Normal Progressing Waiting for the current Deployment revision to become available",
	)

	reconcile(t, r)
	expectEvents(t, r) // an unchanged rerun records nothing

	var d appsv1.Deployment
	get(t, c, &d)
	d.Spec.Template.Spec.Containers[0].Image = "unexpected:v2"
	if err := c.Update(unitCtx, &d); err != nil {
		t.Fatal(err)
	}
	reconcile(t, r)
	expectEvents(t, r, "Normal Updated Updated Deployment payments to match the spec")

	get(t, c, &d)
	d.Status = appsv1.DeploymentStatus{ObservedGeneration: d.Generation, UpdatedReplicas: 2, AvailableReplicas: 2, Replicas: 2}
	if err := c.Status().Update(unitCtx, &d); err != nil {
		t.Fatal(err)
	}
	reconcile(t, r)
	expectEvents(t, r, "Normal Available Desired replicas are available")
	reconcile(t, r)
	expectEvents(t, r)
}

func TestEventsWarnOnFailure(t *testing.T) {
	r, c := setup(t)
	var a platform.PlatformApplication
	get(t, c, &a)
	a.Spec.Port = -1
	if err := c.Update(unitCtx, &a); err != nil {
		t.Fatal(err)
	}
	reconcile(t, r)
	reconcile(t, r)
	expectEvents(t, r, "Warning InvalidSpec port must be between 1 and 65535")
}

// A failing write must surface as a Reconcile error so controller-runtime
// requeues with rate-limited backoff, report ReconcileFailed once rather than
// on every retry, and converge once the API recovers.
func TestTransientWriteFailureRetriesAndRecovers(t *testing.T) {
	failing := true
	r, c := setupIntercepted(t, interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if _, ok := obj.(*appsv1.Deployment); ok && failing {
				return apierrors.NewServiceUnavailable(errInjected.Error())
			}
			return c.Create(ctx, obj, opts...)
		},
	})
	for range 2 {
		if _, err := r.Reconcile(unitCtx, ctrl.Request{NamespacedName: key}); !apierrors.IsServiceUnavailable(err) {
			t.Fatalf("err = %v; want the injected ServiceUnavailable", err)
		}
	}
	var a platform.PlatformApplication
	get(t, c, &a)
	if cond := meta.FindStatusCondition(a.Status.Conditions, platform.ConditionReady); cond == nil || cond.Reason != platform.ReasonReconcileFailed {
		t.Fatalf("Ready = %+v; want ReconcileFailed", cond)
	}
	expectEvents(t, r, "Normal Created Created ServiceAccount payments", "Warning ReconcileFailed "+apierrors.NewServiceUnavailable(errInjected.Error()).Error())

	failing = false
	reconcile(t, r)
	get(t, c, &a)
	if cond := meta.FindStatusCondition(a.Status.Conditions, platform.ConditionReady); cond == nil || cond.Reason != platform.ReasonProgressing {
		t.Fatalf("Ready = %+v; want Progressing after recovery", cond)
	}
}

// A status write that loses an optimistic-lock race returns the Conflict so
// the request is retried against fresh state, and records no event for the
// transition that was not persisted.
func TestStatusConflictIsRetried(t *testing.T) {
	conflicts := 1
	r, _ := setupIntercepted(t, interceptor.Funcs{
		SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
			if sub == "status" && conflicts > 0 {
				conflicts--
				return apierrors.NewConflict(schema.GroupResource{Group: platform.GroupVersion.Group, Resource: "platformapplications"}, obj.GetName(), errInjected)
			}
			return c.SubResource(sub).Patch(ctx, obj, patch, opts...)
		},
	})
	if _, err := r.Reconcile(unitCtx, ctrl.Request{NamespacedName: key}); !apierrors.IsConflict(err) {
		t.Fatalf("err = %v; want Conflict", err)
	}
	expectEvents(t, r,
		"Normal Created Created ServiceAccount payments",
		"Normal Created Created Deployment payments",
		"Normal Created Created Service payments",
	)
	reconcile(t, r)
	expectEvents(t, r, "Normal Progressing Waiting for the current Deployment revision to become available")
}

// A failed read of the application is returned for retry; nothing is written.
func TestReadFailureWritesNothing(t *testing.T) {
	r, c := setupIntercepted(t, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, k client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*platform.PlatformApplication); ok {
				return apierrors.NewTooManyRequests(errInjected.Error(), 1)
			}
			return c.Get(ctx, k, obj, opts...)
		},
	})
	if _, err := r.Reconcile(unitCtx, ctrl.Request{NamespacedName: key}); !apierrors.IsTooManyRequests(err) {
		t.Fatalf("err = %v; want TooManyRequests", err)
	}
	var deployments appsv1.DeploymentList
	if err := c.List(unitCtx, &deployments); err != nil {
		t.Fatal(err)
	}
	if len(deployments.Items) != 0 {
		t.Fatal("wrote a Deployment without reading the application")
	}
	expectEvents(t, r)
}
