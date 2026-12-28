// Package controller reconciles PlatformApplications into a hardened
// Deployment and ClusterIP Service in the application's namespace.
package controller

import (
	"context"
	"fmt"
	"time"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
	cnpgv1 "github.com/cloudnative-pg/api/pkg/api/v1"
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
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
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
	// Exposure configures how exposed applications are published through the
	// platform Gateway; without it, exposure is reported as unavailable and
	// HTTPRoutes are not watched.
	Exposure ExposureConfig
	// Secrets configures how applications' secrets are read from the
	// tenant's secret store; without it, secrets are reported as unavailable
	// and ExternalSecrets are not watched.
	Secrets SecretsConfig
	// Databases configures how applications' databases are run and backed
	// up; without it, databases are reported as unavailable and
	// CloudNativePG's kinds are not watched.
	Databases DatabaseConfig
}

// +kubebuilder:rbac:groups=platform.aegishq.dev,resources=platformapplications,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=platform.aegishq.dev,resources=platformapplications/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=platform.aegishq.dev,resources=platformapplications/finalizers,verbs=update
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=services,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=argoproj.io,resources=rollouts,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=autoscaling,resources=horizontalpodautoscalers,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=httproutes,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=serviceaccounts,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=external-secrets.io,resources=externalsecrets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=postgresql.cnpg.io,resources=clusters;scheduledbackups,verbs=get;list;watch;create;update;patch;delete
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
	if desired.Spec.Exposed() && !r.Exposure.Available {
		return ctrl.Result{}, r.setStatus(ctx, &app, notReady(platform.ReasonReconcileFailed,
			"Exposure needs Gateway API (httproutes.gateway.networking.k8s.io) and a platform Gateway configured on the Aegis controller (--exposure-domain, --gateway), which this cluster does not have"), 0)
	}
	if len(desired.Spec.Secrets) > 0 && !r.Secrets.Available {
		return ctrl.Result{}, r.setStatus(ctx, &app, notReady(platform.ReasonReconcileFailed,
			"Secrets need the External Secrets Operator (externalsecrets.external-secrets.io) and a tenant secret store configured on the Aegis controller (--secret-store), which this cluster does not have"), 0)
	}
	if desired.Spec.Database != nil && !r.Databases.Available {
		return ctrl.Result{}, r.setStatus(ctx, &app, notReady(platform.ReasonReconcileFailed,
			"A database needs CloudNativePG (clusters.postgresql.cnpg.io) and a database image and backup store configured on the Aegis controller (--database-image, --database-object-store), which this cluster does not have"), 0)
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
		mutate = func() error { return mutateRollout(ro, desired, desired.Spec.Exposed()) }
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
	// The identity and the secrets come first: the Pods need both to start.
	sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: app.Name, Namespace: app.Namespace}}
	err := r.ensureOwned(ctx, &app, sa, "ServiceAccount", func() error { mutateServiceAccount(sa, desired); return nil })
	var secretsReady readiness
	secretsOK := true
	if err == nil {
		secretsReady, secretsOK, err = r.reconcileSecrets(ctx, &app, desired)
	}
	databaseReady, databaseOK := readiness{}, true
	if err == nil {
		databaseReady, databaseOK, err = r.reconcileDatabase(ctx, &app, desired)
	}
	if err == nil {
		err = r.ensureOwned(ctx, &app, workload, kind, mutate)
	}
	if err == nil {
		err = r.ensureOwned(ctx, &app, svc, "Service", func() error { mutateService(svc, desired); return nil })
	}
	if err == nil {
		err = r.reconcileAutoscaler(ctx, &app, desired)
	}
	var route *gatewayv1.HTTPRoute
	if err == nil {
		route, err = r.reconcileExposure(ctx, &app, desired)
	}
	if err != nil {
		if statusErr := r.setStatus(ctx, &app, notReady(platform.ReasonReconcileFailed, err.Error()), 0); statusErr != nil {
			return ctrl.Result{}, statusErr
		}
		return ctrl.Result{}, err
	}

	ready, available := readyFn()
	if !secretsOK {
		// A secret that is missing or unreadable explains why the Pods do not
		// start better than the workload's replica counts do.
		ready = secretsReady
	} else if !databaseOK {
		// So does a database that is still being created or restored: the
		// Pods wait for its connection files.
		ready = databaseReady
	}
	if route != nil && ready.status == metav1.ConditionTrue {
		// Serving in the cluster is not enough: the Gateway must also route
		// to it.
		if routeReady, ok := routeReadiness(route, r.Exposure, app.Namespace); !ok {
			ready = routeReady
		}
	}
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
		if err := checkOwnership(obj, app, "application"); err != nil {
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

// reconcileExposure keeps the HTTPRoute for an exposed application, and for
// an exposed canary the stable and canary Services its route sends to,
// removing whichever of them the spec no longer needs. It returns the route
// when the application is exposed.
func (r *ApplicationReconciler) reconcileExposure(ctx context.Context, app, desired *platform.PlatformApplication) (*gatewayv1.HTTPRoute, error) {
	routed := desired.Spec.Exposed() && desired.Spec.CanarySpec() != nil
	for _, name := range []string{stableServiceName(app), canaryServiceName(app)} {
		svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: app.Namespace}}
		var err error
		if routed {
			err = r.ensureOwned(ctx, app, svc, "Service", func() error { mutateCanaryService(svc, desired); return nil })
		} else {
			_, err = r.removeOwned(ctx, app, svc, true)
		}
		if err != nil {
			return nil, err
		}
	}
	route := &gatewayv1.HTTPRoute{ObjectMeta: metav1.ObjectMeta{Name: app.Name, Namespace: app.Namespace}}
	if !desired.Spec.Exposed() {
		if r.Exposure.Available {
			_, err := r.removeOwned(ctx, app, route, true)
			return nil, err
		}
		return nil, nil
	}
	return route, r.ensureOwned(ctx, app, route, "HTTPRoute", func() error { mutateHTTPRoute(route, desired, r.Exposure); return nil })
}

// reconcileDatabase keeps the application's CloudNativePG Cluster and its
// backup schedule. ok is false while the database does not serve; r then
// says why. There is nothing to remove: the API refuses to drop a database
// from an application, and deleting the application deletes it.
func (r *ApplicationReconciler) reconcileDatabase(ctx context.Context, app, desired *platform.PlatformApplication) (ready readiness, ok bool, err error) {
	if desired.Spec.Database == nil {
		return readiness{}, true, nil
	}
	name := databaseClusterName(app)
	cluster := &cnpgv1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: app.Namespace}}
	if err := r.ensureOwned(ctx, app, cluster, "Cluster", func() error { mutateCluster(cluster, desired, r.Databases); return nil }); err != nil {
		return readiness{}, false, err
	}
	sb := &cnpgv1.ScheduledBackup{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: app.Namespace}}
	if err := r.ensureOwned(ctx, app, sb, "ScheduledBackup", func() error { mutateScheduledBackup(sb, desired, r.Databases); return nil }); err != nil {
		return readiness{}, false, err
	}
	ready, ok = clusterReadiness(cluster)
	return ready, ok, nil
}

// reconcileSecrets keeps an ExternalSecret for each of the application's
// secrets and removes the ones Aegis created for secrets no longer listed.
// ok is false while any secret is not yet synced; r then says why.
func (r *ApplicationReconciler) reconcileSecrets(ctx context.Context, app, desired *platform.PlatformApplication) (ready readiness, ok bool, err error) {
	if !r.Secrets.Available {
		return readiness{}, true, nil
	}
	wanted := map[string]bool{}
	ok = true
	for _, s := range desired.Spec.Secrets {
		name := secretObjectName(app, s.Name)
		wanted[name] = true
		es := newExternalSecret(name, app.Namespace)
		if err := r.ensureOwned(ctx, app, es, "ExternalSecret", func() error { return mutateExternalSecret(es, desired, s.Name, r.Secrets) }); err != nil {
			return readiness{}, false, err
		}
		if ok {
			ready, ok = externalSecretReadiness(es, s.Name)
		}
	}
	_, err = r.removeExternalSecrets(ctx, app, wanted)
	return ready, ok, err
}

// removeExternalSecrets deletes the ExternalSecrets app controls that are
// not in keep, and reports whether any it controls still exist.
func (r *ApplicationReconciler) removeExternalSecrets(ctx context.Context, app *platform.PlatformApplication, keep map[string]bool) (bool, error) {
	list := newExternalSecretList()
	if err := r.List(ctx, list, client.InNamespace(app.Namespace), client.MatchingLabels{platform.ApplicationLabel: app.Name}); err != nil {
		return false, err
	}
	remaining := false
	for i := range list.Items {
		es := &list.Items[i]
		if keep[es.GetName()] {
			continue
		}
		left, err := r.removeOwned(ctx, app, es, true)
		if err != nil {
			return true, err
		}
		remaining = remaining || left
	}
	return remaining, nil
}

func (r *ApplicationReconciler) SetupWithManager(mgr ctrl.Manager) error {
	b := ctrl.NewControllerManagedBy(mgr).
		For(&platform.PlatformApplication{}).
		Owns(&appsv1.Deployment{}).
		Owns(&corev1.Service{}).
		Owns(&corev1.ServiceAccount{}).
		Owns(&autoscalingv2.HorizontalPodAutoscaler{})
	if r.RolloutsAvailable {
		b = b.Owns(newRollout("", ""))
	}
	if r.Exposure.Available {
		b = b.Owns(&gatewayv1.HTTPRoute{})
	}
	if r.Secrets.Available {
		b = b.Owns(newExternalSecret("", ""))
	}
	if r.Databases.Available {
		b = b.Owns(&cnpgv1.Cluster{}).Owns(&cnpgv1.ScheduledBackup{})
	}
	return b.Complete(r)
}
