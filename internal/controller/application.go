// Package controller reconciles PlatformApplications into a hardened
// Deployment and ClusterIP Service in the application's namespace.
package controller

import (
	"context"
	"fmt"
	"time"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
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
	// RolloutsAvailable is whether the cluster serves Argo Rollouts' Rollout
	// kind, checked once at startup (RolloutsServed). Without it the Canary
	// strategy is reported as unavailable and Rollouts are not watched.
	RolloutsAvailable bool
}

// +kubebuilder:rbac:groups=platform.aegishq.dev,resources=platformapplications,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=platform.aegishq.dev,resources=platformapplications/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=platform.aegishq.dev,resources=platformapplications/finalizers,verbs=update
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=services,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=argoproj.io,resources=rollouts,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=autoscaling,resources=horizontalpodautoscalers,verbs=get;list;watch;create;update;patch;delete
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

	canary := desired.Spec.CanarySpec() != nil
	if canary && !r.RolloutsAvailable {
		// Not retried: the Rollout watch is set up at startup, so installing
		// Argo Rollouts needs a controller restart either way.
		return ctrl.Result{}, r.setStatus(ctx, &app, notReady(platform.ReasonReconcileFailed,
			"Strategy Canary needs Argo Rollouts (rollouts.argoproj.io), which this cluster does not serve; install it and restart the Aegis controller"), 0)
	}

	// One workload runs the application: a Deployment for a rolling update,
	// an Argo Rollouts Rollout for a canary. When the strategy changes, the
	// new workload starts next to the old one (the Service selects both) and
	// the old one is removed once the new one is ready.
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: app.Name, Namespace: app.Namespace}}
	var (
		workload, previous client.Object
		kind, previousKind string
		mutate             func() error
		readyFn            func() (readiness, int32)
	)
	if canary {
		ro := newRollout(app.Name, app.Namespace)
		workload, kind = ro, "Rollout"
		previous, previousKind = &appsv1.Deployment{}, "Deployment"
		mutate = func() error { return mutateRollout(ro, desired) }
		readyFn = func() (readiness, int32) { return rolloutReadiness(ro) }
	} else {
		dep := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: app.Name, Namespace: app.Namespace}}
		workload, kind = dep, "Deployment"
		if r.RolloutsAvailable {
			previous, previousKind = newRollout(app.Name, app.Namespace), "Rollout"
		}
		mutate = func() error { mutateDeployment(dep, desired); return nil }
		readyFn = func() (readiness, int32) {
			// The Deployment's own count: with autoscaling, the HPA's choice.
			return deploymentReadiness(dep, ptr.Deref(dep.Spec.Replicas, 1)), dep.Status.AvailableReplicas
		}
	}
	err := r.ensureOwned(ctx, &app, workload, kind, mutate)
	if err == nil {
		err = r.ensureOwned(ctx, &app, svc, "Service", func() error { mutateService(svc, desired); return nil })
	}
	if err == nil {
		err = r.reconcileAutoscaler(ctx, &app, desired)
	}
	if err != nil {
		if statusErr := r.setStatus(ctx, &app, notReady(platform.ReasonReconcileFailed, err.Error()), 0); statusErr != nil {
			return ctrl.Result{}, statusErr
		}
		return ctrl.Result{}, err
	}

	ready, available := readyFn()
	if previous != nil {
		// Keep the old workload serving until the new one is ready.
		remaining, err := r.removeOwned(ctx, &app, previous, ready.status == metav1.ConditionTrue)
		if err != nil {
			return ctrl.Result{}, err
		}
		if remaining && ready.status == metav1.ConditionTrue {
			ready = notReady(platform.ReasonProgressing, fmt.Sprintf("Removing the previous %s now that the %s is ready", previousKind, kind))
		} else if remaining {
			ready.message += fmt.Sprintf("; the previous %s keeps serving until then", previousKind)
		}
	}
	return ctrl.Result{RequeueAfter: resyncInterval}, r.setStatus(ctx, &app, ready, available)
}

// ensureOwned creates or updates obj with mutate applied, after confirming
// that app controls it (or that it does not exist yet), and records an Event
// when the object actually changed.
func (r *ApplicationReconciler) ensureOwned(ctx context.Context, app *platform.PlatformApplication, obj client.Object, kind string, mutate func() error) error {
	op, err := controllerutil.CreateOrUpdate(ctx, r.Client, obj, func() error {
		if err := checkOwnership(obj, app); err != nil {
			return err
		}
		if err := controllerutil.SetControllerReference(app, obj, r.Scheme); err != nil {
			return err
		}
		return mutate()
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

// reconcileAutoscaler keeps a HorizontalPodAutoscaler for an application
// with autoscaling, and removes the one Aegis created once autoscaling is
// turned off.
func (r *ApplicationReconciler) reconcileAutoscaler(ctx context.Context, app, desired *platform.PlatformApplication) error {
	hpa := &autoscalingv2.HorizontalPodAutoscaler{ObjectMeta: metav1.ObjectMeta{Name: app.Name, Namespace: app.Namespace}}
	if desired.Spec.Autoscaling == nil {
		_, err := r.removeOwned(ctx, app, hpa, true)
		return err
	}
	return r.ensureOwned(ctx, app, hpa, "HorizontalPodAutoscaler", func() error { mutateHPA(hpa, desired); return nil })
}

func (r *ApplicationReconciler) SetupWithManager(mgr ctrl.Manager) error {
	b := ctrl.NewControllerManagedBy(mgr).
		For(&platform.PlatformApplication{}).
		Owns(&appsv1.Deployment{}).
		Owns(&corev1.Service{}).
		Owns(&autoscalingv2.HorizontalPodAutoscaler{})
	if r.RolloutsAvailable {
		b = b.Owns(newRollout("", ""))
	}
	return b.Complete(r)
}
