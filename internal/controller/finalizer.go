package controller

import (
	"context"
	"time"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
	cnpgv1 "github.com/cloudnative-pg/api/pkg/api/v1"
	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

// Finalizer is the API's cleanup finalizer, re-exported for the reconciler.
const Finalizer = platform.CleanupFinalizer

func (r *ApplicationReconciler) ensureFinalizer(ctx context.Context, app *platform.PlatformApplication) error {
	if controllerutil.ContainsFinalizer(app, Finalizer) {
		return nil
	}
	before := app.DeepCopy()
	controllerutil.AddFinalizer(app, Finalizer)
	return r.Patch(ctx, app, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
}

// finalize deletes the resources this application controls, leaving foreign
// objects with the same name untouched, and removes the finalizer once they
// are gone.
func (r *ApplicationReconciler) finalize(ctx context.Context, app *platform.PlatformApplication) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(app, Finalizer) {
		return ctrl.Result{}, nil
	}
	owned := []client.Object{&appsv1.Deployment{}, &corev1.Service{}, &corev1.ServiceAccount{}, &autoscalingv2.HorizontalPodAutoscaler{},
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: stableServiceName(app)}},
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: canaryServiceName(app)}}}
	if r.RolloutsAvailable {
		owned = append(owned, newRollout(app.Name, app.Namespace))
	}
	if r.Exposure.Available {
		owned = append(owned, &gatewayv1.HTTPRoute{})
	}
	if r.Databases.Available {
		// Deleting the Cluster deletes its volumes. The backups stay in the
		// tenant's store for its retention period (ADR 0021).
		owned = append(owned,
			&cnpgv1.ScheduledBackup{ObjectMeta: metav1.ObjectMeta{Name: databaseClusterName(app)}},
			&cnpgv1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: databaseClusterName(app)}})
	}
	pending := false
	if r.Secrets.Available {
		remaining, err := r.removeExternalSecrets(ctx, app, nil)
		if err != nil {
			return ctrl.Result{}, err
		}
		pending = remaining
	}
	for _, obj := range owned {
		remaining, err := r.removeOwned(ctx, app, obj, true)
		if err != nil {
			return ctrl.Result{}, err
		}
		pending = pending || remaining
	}
	if pending {
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}
	before := app.DeepCopy()
	controllerutil.RemoveFinalizer(app, Finalizer)
	return ctrl.Result{}, r.Patch(ctx, app, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
}

// removeOwned looks up obj (by its name, or app's when it has none) and,
// when remove is true and app controls it, deletes it. It reports whether an object app controls still
// exists. Foreign objects with the same name are never touched.
func (r *ApplicationReconciler) removeOwned(ctx context.Context, app *platform.PlatformApplication, obj client.Object, remove bool) (bool, error) {
	name := obj.GetName()
	if name == "" {
		name = app.Name
	}
	err := r.Get(ctx, types.NamespacedName{Name: name, Namespace: app.Namespace}, obj)
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !metav1.IsControlledBy(obj, app) {
		return false, nil
	}
	if remove && obj.GetDeletionTimestamp().IsZero() {
		uid := obj.GetUID()
		err := r.Delete(ctx, obj, &client.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}})
		if apierrors.IsNotFound(err) {
			return true, nil
		}
		if err != nil {
			return true, err
		}
		r.Recorder.Eventf(app, obj, corev1.EventTypeNormal, platform.EventReasonDeleted, platform.EventActionDelete, "Deleted %s %s", kindOf(obj), obj.GetName())
	}
	return true, nil
}

func kindOf(obj client.Object) string {
	switch obj.(type) {
	case *appsv1.Deployment:
		return "Deployment"
	case *corev1.Service:
		return "Service"
	case *corev1.ServiceAccount:
		return "ServiceAccount"
	case *autoscalingv2.HorizontalPodAutoscaler:
		return "HorizontalPodAutoscaler"
	case *gatewayv1.HTTPRoute:
		return "HTTPRoute"
	case *cnpgv1.Cluster:
		return "Cluster"
	case *cnpgv1.ScheduledBackup:
		return "ScheduledBackup"
	}
	return obj.GetObjectKind().GroupVersionKind().Kind
}
