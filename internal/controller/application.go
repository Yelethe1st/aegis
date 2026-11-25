package controller

import (
	"context"
	"fmt"
	"reflect"
	"time"

	platform "aegis.dev/aegis/api/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const Finalizer = "platform.aegis.dev/cleanup"
const AppLabel = "platform.aegis.dev/application"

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
	if !controllerutil.ContainsFinalizer(&app, Finalizer) {
		before := app.DeepCopy()
		controllerutil.AddFinalizer(&app, Finalizer)
		if err := r.Patch(ctx, &app, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
			return ctrl.Result{}, err
		}
	}
	desired := app.DeepCopy()
	desired.Default()
	if err := desired.Validate(); err != nil {
		return ctrl.Result{}, r.status(ctx, &app, metav1.ConditionFalse, "InvalidSpec", err.Error(), 0)
	}
	dep := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: app.Name, Namespace: app.Namespace}}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, dep, func() error {
		if err := checkOwnership(dep, &app); err != nil {
			return err
		}
		if err := controllerutil.SetControllerReference(&app, dep, r.Scheme); err != nil {
			return err
		}
		labels := map[string]string{AppLabel: app.Name}
		if dep.Labels == nil {
			dep.Labels = map[string]string{}
		}
		dep.Labels[AppLabel] = app.Name
		dep.Spec.Replicas = desired.Spec.Replicas
		dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: labels}
		no, yes, uid := false, true, int64(10001)
		// Preserve API-defaulted Pod fields to avoid an endless update loop.
		dep.Spec.Template.Labels = labels
		pod := &dep.Spec.Template.Spec
		pod.AutomountServiceAccountToken = &no
		pod.SecurityContext = &corev1.PodSecurityContext{RunAsNonRoot: &yes, RunAsUser: &uid, SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}}
		pod.Containers = []corev1.Container{{Name: "app", Image: desired.Spec.Image, ImagePullPolicy: corev1.PullIfNotPresent,
			TerminationMessagePath:   corev1.TerminationMessagePathDefault,
			TerminationMessagePolicy: corev1.TerminationMessageReadFile,
			Ports:                    []corev1.ContainerPort{{Name: "http", ContainerPort: desired.Spec.Port, Protocol: corev1.ProtocolTCP}}, Resources: desired.Spec.Resources,
			SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: &no, ReadOnlyRootFilesystem: &yes, Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}},
			ReadinessProbe:  tcpProbe(desired.Spec.Port), LivenessProbe: tcpProbe(desired.Spec.Port),
		}}
		return nil
	})
	if err == nil {
		svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: app.Name, Namespace: app.Namespace}}
		_, err = controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
			if err := checkOwnership(svc, &app); err != nil {
				return err
			}
			if err := controllerutil.SetControllerReference(&app, svc, r.Scheme); err != nil {
				return err
			}
			svc.Spec.Type = corev1.ServiceTypeClusterIP
			svc.Spec.Selector = map[string]string{AppLabel: app.Name}
			svc.Spec.Ports = []corev1.ServicePort{{Name: "http", Port: desired.Spec.Port, TargetPort: intstr.FromString("http"), Protocol: corev1.ProtocolTCP}}
			return nil
		})
	}
	if err != nil {
		if statusErr := r.status(ctx, &app, metav1.ConditionFalse, "ReconcileFailed", err.Error(), 0); statusErr != nil {
			return ctrl.Result{}, statusErr
		}
		return ctrl.Result{}, err
	}
	ready, reason, message := metav1.ConditionFalse, "Progressing", "Waiting for the current Deployment revision to become available"
	if dep.Status.ObservedGeneration >= dep.Generation && dep.Status.UpdatedReplicas == *desired.Spec.Replicas && dep.Status.AvailableReplicas == *desired.Spec.Replicas && dep.Status.Replicas == *desired.Spec.Replicas {
		ready, reason, message = metav1.ConditionTrue, "Available", "Desired replicas are available"
	}
	for _, condition := range dep.Status.Conditions {
		if condition.Type == appsv1.DeploymentProgressing && condition.Status == corev1.ConditionFalse && condition.Reason == "ProgressDeadlineExceeded" {
			ready, reason, message = metav1.ConditionFalse, "RolloutFailed", "Deployment exceeded its progress deadline"
		}
	}
	return ctrl.Result{RequeueAfter: 30 * time.Second}, r.status(ctx, &app, ready, reason, message, dep.Status.AvailableReplicas)
}

func tcpProbe(port int32) *corev1.Probe {
	return &corev1.Probe{ProbeHandler: corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt32(port)}}, InitialDelaySeconds: 5, PeriodSeconds: 10, TimeoutSeconds: 2, FailureThreshold: 3, SuccessThreshold: 1}
}

func checkOwnership(obj client.Object, app *platform.PlatformApplication) error {
	if obj.GetResourceVersion() != "" && !metav1.IsControlledBy(obj, app) {
		return fmt.Errorf("refusing to adopt %T %s/%s: not owned by this application", obj, obj.GetNamespace(), obj.GetName())
	}
	return nil
}

func (r *ApplicationReconciler) status(ctx context.Context, app *platform.PlatformApplication, state metav1.ConditionStatus, reason, message string, replicas int32) error {
	before := app.DeepCopy()
	app.Status.ObservedGeneration = app.Generation
	app.Status.ReadyReplicas = replicas
	meta.SetStatusCondition(&app.Status.Conditions, metav1.Condition{Type: "Ready", Status: state, Reason: reason, Message: message, ObservedGeneration: app.Generation})
	if reflect.DeepEqual(before.Status, app.Status) {
		return nil
	}
	return r.Status().Patch(ctx, app, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
}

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

func (r *ApplicationReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).For(&platform.PlatformApplication{}).Owns(&appsv1.Deployment{}).Owns(&corev1.Service{}).Complete(r)
}
