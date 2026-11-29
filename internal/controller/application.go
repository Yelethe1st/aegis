// Package controller reconciles PlatformApplications into a hardened
// Deployment and ClusterIP Service in the application's namespace.
package controller

import (
	"context"
	"time"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// resyncInterval re-checks rollout progress even without watch events.
const resyncInterval = 30 * time.Second

type ApplicationReconciler struct {
	client.Client
	Scheme *runtime.Scheme
	// Recorder emits events.k8s.io/v1 Events about each application. Events
	// are only emitted for changes (a resource created or updated, the Ready
	// condition transitioning), so an unchanged rerun emits nothing.
	Recorder events.EventRecorder
}

// +kubebuilder:rbac:groups=platform.aegishq.dev,resources=platformapplications,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=platform.aegishq.dev,resources=platformapplications/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=platform.aegishq.dev,resources=platformapplications/finalizers,verbs=update
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=services,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;update;patch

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
	err := r.ensureOwned(ctx, &app, dep, "Deployment", func() { mutateDeployment(dep, desired) })
	if err == nil {
		err = r.ensureOwned(ctx, &app, svc, "Service", func() { mutateService(svc, desired) })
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
// that app controls it (or that it does not exist yet), and records an Event
// when the object actually changed.
func (r *ApplicationReconciler) ensureOwned(ctx context.Context, app *platform.PlatformApplication, obj client.Object, kind string, mutate func()) error {
	op, err := controllerutil.CreateOrUpdate(ctx, r.Client, obj, func() error {
		if err := checkOwnership(obj, app); err != nil {
			return err
		}
		if err := controllerutil.SetControllerReference(app, obj, r.Scheme); err != nil {
			return err
		}
		mutate()
		return nil
	})
	switch {
	case err != nil:
	case op == controllerutil.OperationResultCreated:
		r.Recorder.Eventf(app, obj, corev1.EventTypeNormal, platform.EventReasonCreated, platform.EventActionCreate, "Created %s %s", kind, obj.GetName())
	case op == controllerutil.OperationResultUpdated:
		r.Recorder.Eventf(app, obj, corev1.EventTypeNormal, platform.EventReasonUpdated, platform.EventActionUpdate, "Updated %s %s to match the spec", kind, obj.GetName())
	}
	return err
}

func (r *ApplicationReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&platform.PlatformApplication{}).
		Owns(&appsv1.Deployment{}).
		Owns(&corev1.Service{}).
		Complete(r)
}
