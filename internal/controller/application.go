// Package controller reconciles PlatformApplications into a hardened
// Deployment and ClusterIP Service in the application's namespace.
package controller

import (
	"context"
	"time"

	platform "aegis.dev/aegis/api/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// resyncInterval re-checks rollout progress even without watch events.
const resyncInterval = 30 * time.Second

type ApplicationReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

func (r *ApplicationReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var app platform.PlatformApplication
	if err := r.Get(ctx, req.NamespacedName, &app); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !app.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, &app)
	}
	if err := r.ensureFinalizer(ctx, &app); err != nil {
		return ctrl.Result{}, err
	}

	desired := app.DeepCopy()
	desired.Default()
	if err := desired.Validate(); err != nil {
		// Retrying cannot fix an invalid spec; wait for the next edit.
		return ctrl.Result{}, r.setStatus(ctx, &app, notReady(platform.ReasonInvalidSpec, err.Error()), 0)
	}

	dep := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: app.Name, Namespace: app.Namespace}}
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: app.Name, Namespace: app.Namespace}}
	err := r.ensureOwned(ctx, &app, dep, func() { mutateDeployment(dep, desired) })
	if err == nil {
		err = r.ensureOwned(ctx, &app, svc, func() { mutateService(svc, desired) })
	}
	if err != nil {
		if statusErr := r.setStatus(ctx, &app, notReady(platform.ReasonReconcileFailed, err.Error()), 0); statusErr != nil {
			return ctrl.Result{}, statusErr
		}
		return ctrl.Result{}, err
	}

	ready := deploymentReadiness(dep, *desired.Spec.Replicas)
	return ctrl.Result{RequeueAfter: resyncInterval}, r.setStatus(ctx, &app, ready, dep.Status.AvailableReplicas)
}

// ensureOwned creates or updates obj with mutate applied, after confirming
// that app controls it (or that it does not exist yet).
func (r *ApplicationReconciler) ensureOwned(ctx context.Context, app *platform.PlatformApplication, obj client.Object, mutate func()) error {
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, obj, func() error {
		if err := checkOwnership(obj, app); err != nil {
			return err
		}
		if err := controllerutil.SetControllerReference(app, obj, r.Scheme); err != nil {
			return err
		}
		mutate()
		return nil
	})
	return err
}

func (r *ApplicationReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&platform.PlatformApplication{}).
		Owns(&appsv1.Deployment{}).
		Owns(&corev1.Service{}).
		Complete(r)
}
