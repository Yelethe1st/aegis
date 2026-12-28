package controller

import (
	"context"
	"fmt"
	"reflect"
	"time"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const (
	modelContainerName = "server"
	modelVolumeName    = "model"
	// modelMountPath is where the model image's files appear in the runtime
	// container.
	modelMountPath = "/models"
	// modelPort is llama-server's port inside the Pod and the Service's.
	modelPort int32 = 8080
	// modelContextSize is the prompt and reply window, in tokens, each
	// replica allocates memory for. Fixed by the platform for now (ADR 0024).
	modelContextSize = 2048
	// modelProgressDeadline is how long a new model has to load on every
	// replica before the rollout is reported as failed. Loading a model
	// takes longer than starting a service, so it is longer than the startup
	// probe's budget.
	modelProgressDeadline int32 = 600
)

// ModelRuntimeConfig is the platform's pin for the LlamaCpp runtime profile.
type ModelRuntimeConfig struct {
	// Image is llama.cpp's server image, pinned by digest
	// (--model-runtime-image). Empty means no runtime is configured.
	Image string
}

// Available reports whether ModelDeployments can be served.
func (c ModelRuntimeConfig) Available() bool { return c.Image != "" }

// ModelReconciler serves each ModelDeployment with a Deployment of the
// platform's runtime, the model mounted read-only from its image, behind a
// ClusterIP Service (ADR 0024).
type ModelReconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Recorder events.EventRecorder
	Runtime  ModelRuntimeConfig
}

// +kubebuilder:rbac:groups=platform.aegishq.dev,resources=modeldeployments,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=platform.aegishq.dev,resources=modeldeployments/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=platform.aegishq.dev,resources=modeldeployments/finalizers,verbs=update

func (r *ModelReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var model platform.ModelDeployment
	if err := r.Get(ctx, req.NamespacedName, &model); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !model.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, &model)
	}
	if !controllerutil.ContainsFinalizer(&model, Finalizer) {
		before := model.DeepCopy()
		controllerutil.AddFinalizer(&model, Finalizer)
		if err := r.Patch(ctx, &model, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
			return ctrl.Result{}, err
		}
	}

	desired := model.DeepCopy()
	desired.Default()
	if err := desired.Validate(); err != nil {
		return ctrl.Result{}, r.setStatus(ctx, &model, notReady(platform.ReasonInvalidSpec, err.Error()), nil)
	}
	if !r.Runtime.Available() {
		// Not retried: the flag is read at startup.
		return ctrl.Result{}, r.setStatus(ctx, &model, notReady(platform.ReasonReconcileFailed,
			"No model runtime is configured on the Aegis controller (--model-runtime-image)"), nil)
	}

	sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: model.Name, Namespace: model.Namespace}}
	dep := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: model.Name, Namespace: model.Namespace}}
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: model.Name, Namespace: model.Namespace}}
	err := r.ensureOwned(ctx, &model, sa, "ServiceAccount", func() { mutateModelServiceAccount(sa, desired) })
	if err == nil {
		err = r.ensureOwned(ctx, &model, dep, "Deployment", func() { mutateModelDeployment(dep, desired, r.Runtime) })
	}
	if err == nil {
		err = r.ensureOwned(ctx, &model, svc, "Service", func() { mutateModelService(svc, desired) })
	}
	if err != nil {
		if statusErr := r.setStatus(ctx, &model, notReady(platform.ReasonReconcileFailed, err.Error()), nil); statusErr != nil {
			return ctrl.Result{}, statusErr
		}
		return ctrl.Result{}, err
	}
	ready := deploymentReadiness(dep, ptr.Deref(dep.Spec.Replicas, 1))
	if ready.reason == platform.ReasonRolloutFailed {
		ready.message = "The model did not load on every replica within the progress deadline; replicas on the previous model keep serving. Check the Pods' logs, or revert the change in Git"
	}
	return ctrl.Result{RequeueAfter: resyncInterval}, r.setStatus(ctx, &model, ready, dep)
}

// ensureOwned creates or updates obj after confirming that model controls it
// (or that it does not exist yet), and records an Event when it changed.
func (r *ModelReconciler) ensureOwned(ctx context.Context, model *platform.ModelDeployment, obj client.Object, kind string, mutate func()) error {
	op, err := controllerutil.CreateOrUpdate(ctx, r.Client, obj, func() error {
		if err := checkOwnership(obj, model, "model deployment"); err != nil {
			return err
		}
		if err := controllerutil.SetControllerReference(model, obj, r.Scheme); err != nil {
			return err
		}
		mutate()
		return nil
	})
	switch {
	case err != nil:
	case op == controllerutil.OperationResultCreated:
		r.Recorder.Eventf(model, obj, corev1.EventTypeNormal, platform.EventReasonCreated, platform.EventActionCreate, "Created %s %s", kind, obj.GetName())
	case op == controllerutil.OperationResultUpdated:
		r.Recorder.Eventf(model, obj, corev1.EventTypeNormal, platform.EventReasonUpdated, platform.EventActionUpdate, "Updated %s %s to match the spec", kind, obj.GetName())
	}
	return err
}

// finalize deletes the objects this model controls, leaving foreign objects
// with the same name alone, then removes the finalizer.
func (r *ModelReconciler) finalize(ctx context.Context, model *platform.ModelDeployment) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(model, Finalizer) {
		return ctrl.Result{}, nil
	}
	pending := false
	for _, obj := range []client.Object{&appsv1.Deployment{}, &corev1.Service{}, &corev1.ServiceAccount{}} {
		err := r.Get(ctx, types.NamespacedName{Name: model.Name, Namespace: model.Namespace}, obj)
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return ctrl.Result{}, err
		}
		if !metav1.IsControlledBy(obj, model) {
			continue
		}
		pending = true
		if !obj.GetDeletionTimestamp().IsZero() {
			continue
		}
		uid := obj.GetUID()
		err = r.Delete(ctx, obj, &client.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}})
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return ctrl.Result{}, err
		}
		r.Recorder.Eventf(model, obj, corev1.EventTypeNormal, platform.EventReasonDeleted, platform.EventActionDelete, "Deleted %s %s", kindOf(obj), obj.GetName())
	}
	if pending {
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}
	before := model.DeepCopy()
	controllerutil.RemoveFinalizer(model, Finalizer)
	return ctrl.Result{}, r.Patch(ctx, model, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
}

// setStatus patches the model's status, skipping the call when nothing
// changed, and records an Event when Ready's status or reason changes. dep
// is nil when no Deployment was reconciled.
func (r *ModelReconciler) setStatus(ctx context.Context, model *platform.ModelDeployment, ready readiness, dep *appsv1.Deployment) error {
	before := model.DeepCopy()
	previous := meta.FindStatusCondition(before.Status.Conditions, platform.ConditionReady)
	model.Status.ObservedGeneration = model.Generation
	model.Status.ReadyReplicas = 0
	model.Status.URL = ""
	if dep != nil {
		model.Status.ReadyReplicas = dep.Status.AvailableReplicas
		model.Status.URL = fmt.Sprintf("http://%s.%s.svc:%d", model.Name, model.Namespace, modelPort)
	}
	switch {
	case model.Status.ReadyReplicas == 0:
		model.Status.Model = ""
	case ready.status == metav1.ConditionTrue:
		model.Status.Model = model.Spec.Model.Image
	default:
		// A rollout is in progress or failed: the replicas still serving
		// run the model recorded when the last rollout completed.
	}
	meta.SetStatusCondition(&model.Status.Conditions, metav1.Condition{
		Type:               platform.ConditionReady,
		Status:             ready.status,
		Reason:             ready.reason,
		Message:            ready.message,
		ObservedGeneration: model.Generation,
	})
	if reflect.DeepEqual(before.Status, model.Status) {
		return nil
	}
	if err := r.Status().Patch(ctx, model, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
		return err
	}
	if previous == nil || previous.Status != ready.status || previous.Reason != ready.reason {
		eventType := corev1.EventTypeNormal
		if ready.status == metav1.ConditionFalse && ready.reason != platform.ReasonProgressing {
			eventType = corev1.EventTypeWarning
		}
		r.Recorder.Eventf(model, nil, eventType, ready.reason, platform.EventActionReconcile, "%s", ready.message)
	}
	return nil
}

func modelSelector(model *platform.ModelDeployment) map[string]string {
	return map[string]string{platform.ModelLabel: model.Name}
}

func mutateModelServiceAccount(sa *corev1.ServiceAccount, model *platform.ModelDeployment) {
	if sa.Labels == nil {
		sa.Labels = map[string]string{}
	}
	sa.Labels[platform.ModelLabel] = model.Name
	sa.AutomountServiceAccountToken = ptr.To(false)
}

// mutateModelDeployment sets the fields Aegis owns on the model's
// Deployment, in place, like mutateDeployment. model must be defaulted and
// validated.
func mutateModelDeployment(dep *appsv1.Deployment, model *platform.ModelDeployment, rt ModelRuntimeConfig) {
	labels := modelSelector(model)
	if dep.Labels == nil {
		dep.Labels = map[string]string{}
	}
	dep.Labels[platform.ModelLabel] = model.Name
	dep.Spec.Replicas = ptr.To(*model.Spec.Replicas)
	dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: labels}
	dep.Spec.ProgressDeadlineSeconds = ptr.To(modelProgressDeadline)
	// Replicas on the previous model keep serving until one on the new model
	// has loaded it: a bad model never takes the service down.
	dep.Spec.Strategy = appsv1.DeploymentStrategy{
		Type: appsv1.RollingUpdateDeploymentStrategyType,
		RollingUpdate: &appsv1.RollingUpdateDeployment{
			MaxUnavailable: ptr.To(intstr.FromInt32(0)),
			MaxSurge:       ptr.To(intstr.FromInt32(1)),
		},
	}
	dep.Spec.Template.Labels = labels

	pod := &dep.Spec.Template.Spec
	hardenPod(pod, false)
	pod.ServiceAccountName = model.Name
	pod.InitContainers = nil
	pod.Containers = []corev1.Container{modelContainer(model, rt)}
	pod.Volumes = []corev1.Volume{
		{Name: modelVolumeName, VolumeSource: corev1.VolumeSource{Image: &corev1.ImageVolumeSource{
			Reference:  model.Spec.Model.Image,
			PullPolicy: corev1.PullIfNotPresent,
		}}},
		{Name: "tmp", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{SizeLimit: ptr.To(resource.MustParse("64Mi"))}}},
	}
}

func modelContainer(model *platform.ModelDeployment, rt ModelRuntimeConfig) corev1.Container {
	health := func(period, failures int32) *corev1.Probe {
		return &corev1.Probe{
			ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{
				Path: "/health", Port: intstr.FromString(portName), Scheme: corev1.URISchemeHTTP,
			}},
			PeriodSeconds:    period,
			TimeoutSeconds:   2,
			FailureThreshold: failures,
			SuccessThreshold: 1,
		}
	}
	return corev1.Container{
		Name:            modelContainerName,
		Image:           rt.Image,
		ImagePullPolicy: corev1.PullIfNotPresent,
		Args: []string{
			"--model", modelMountPath + "/" + model.Spec.Model.File,
			"--host", "0.0.0.0",
			"--port", fmt.Sprint(modelPort),
			"--ctx-size", fmt.Sprint(modelContextSize),
			"--threads", fmt.Sprint(modelThreads(model.Spec.Resources)),
			"--metrics",
			"--no-webui",
		},
		TerminationMessagePath:   corev1.TerminationMessagePathDefault,
		TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
		Ports:                    []corev1.ContainerPort{{Name: portName, ContainerPort: modelPort, Protocol: corev1.ProtocolTCP}},
		Resources:                model.Spec.Resources,
		SecurityContext: &corev1.SecurityContext{
			AllowPrivilegeEscalation: ptr.To(false),
			ReadOnlyRootFilesystem:   ptr.To(true),
			Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
		},
		// /health answers 503 until the model is loaded: up to five minutes
		// to start, then Ready only while it answers 200.
		StartupProbe:   health(5, 60),
		ReadinessProbe: health(10, 3),
		LivenessProbe:  health(20, 3),
		Lifecycle:      &corev1.Lifecycle{PreStop: &corev1.LifecycleHandler{Sleep: &corev1.SleepAction{Seconds: preStopSleepSeconds}}},
		VolumeMounts: []corev1.VolumeMount{
			{Name: modelVolumeName, MountPath: modelMountPath, ReadOnly: true},
			{Name: "tmp", MountPath: "/tmp"},
		},
	}
}

// modelThreads is the CPU limit rounded up, at least 1. llama.cpp otherwise
// starts a thread per node CPU and is throttled by the limit.
func modelThreads(res corev1.ResourceRequirements) int64 {
	if cpu, ok := res.Limits[corev1.ResourceCPU]; ok {
		if n := (cpu.MilliValue() + 999) / 1000; n > 0 {
			return n
		}
	}
	return 1
}

func mutateModelService(svc *corev1.Service, model *platform.ModelDeployment) {
	if svc.Labels == nil {
		svc.Labels = map[string]string{}
	}
	svc.Labels[platform.ModelLabel] = model.Name
	svc.Spec.Type = corev1.ServiceTypeClusterIP
	svc.Spec.Selector = modelSelector(model)
	svc.Spec.Ports = []corev1.ServicePort{{
		Name:       portName,
		Port:       modelPort,
		TargetPort: intstr.FromString(portName),
		Protocol:   corev1.ProtocolTCP,
	}}
}

func (r *ModelReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&platform.ModelDeployment{}).
		Owns(&appsv1.Deployment{}).
		Owns(&corev1.Service{}).
		Owns(&corev1.ServiceAccount{}).
		Complete(r)
}
