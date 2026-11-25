package controller

import (
	"context"
	"time"

	platform "aegis.dev/aegis/api/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// Finalizer blocks deletion of a PlatformApplication until its owned
// resources are gone.
const Finalizer = "platform.aegis.dev/cleanup"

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
	pending := false
	for _, obj := range []client.Object{&appsv1.Deployment{}, &corev1.Service{}} {
		err := r.Get(ctx, types.NamespacedName{Name: app.Name, Namespace: app.Namespace}, obj)
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return ctrl.Result{}, err
		}
		if !metav1.IsControlledBy(obj, app) {
			continue
		}
		pending = true
		if obj.GetDeletionTimestamp().IsZero() {
			uid := obj.GetUID()
			if err := r.Delete(ctx, obj, &client.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}}); client.IgnoreNotFound(err) != nil {
				return ctrl.Result{}, err
			}
		}
	}
	if pending {
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}
	before := app.DeepCopy()
	controllerutil.RemoveFinalizer(app, Finalizer)
	return ctrl.Result{}, r.Patch(ctx, app, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
}
