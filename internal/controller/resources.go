package controller

import (
	"fmt"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	containerName = "app"
	portName      = "http"
	// workloadUID is the non-root user and group every application container
	// runs as.
	workloadUID int64 = 10001
	// preStopSleepSeconds is well inside the default 30s termination grace
	// period, leaving the application time to drain after SIGTERM.
	preStopSleepSeconds int64 = 5
)

// mutateDeployment sets the fields Aegis owns on dep. It edits dep in place
// rather than replacing its spec, so API-server defaults on fields Aegis does
// not manage are preserved and reconciliation does not loop on updates.
// app must already be defaulted and validated.
func mutateDeployment(dep *appsv1.Deployment, app *platform.PlatformApplication) {
	labels := selectorLabels(app)
	if dep.Labels == nil {
		dep.Labels = map[string]string{}
	}
	dep.Labels[platform.ApplicationLabel] = app.Name
	dep.Spec.Replicas = workloadReplicas(app, dep.Spec.Replicas)
	dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: labels}
	dep.Spec.Template.Labels = podLabels(app)

	configurePod(&dep.Spec.Template.Spec, app)
}

// podTemplate is the Pod template a Rollout runs: the same hardened Pod as
// the Deployment's, built from scratch because a Rollout is unstructured.
func podTemplate(app *platform.PlatformApplication) corev1.PodTemplateSpec {
	t := corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: podLabels(app)}}
	configurePod(&t.Spec, app)
	return t
}

// configurePod sets the fields Aegis owns on the Pod spec of either
// workload kind.
func configurePod(pod *corev1.PodSpec, app *platform.PlatformApplication) {
	hardenPod(pod, len(app.Spec.Secrets) > 0 || app.Spec.Database != nil)
	// The application's own identity (ADR 0016). Its token is not mounted:
	// nothing in the Pod calls the Kubernetes API.
	pod.ServiceAccountName = app.Name
	pod.InitContainers = migrationContainers(app)
	pod.Containers = []corev1.Container{appContainer(app)}
	pod.Volumes = append(secretVolumes(app), databaseVolumes(app)...)
}

// hardenPod sets the Pod-level fields of the Pod Security "restricted"
// profile Aegis enforces on every workload. With secrets, the fsGroup lets
// the application's user, and only it, read the mounted files (secrets and
// database connection files).
func hardenPod(pod *corev1.PodSpec, secrets bool) {
	pod.AutomountServiceAccountToken = ptr.To(false)
	pod.SecurityContext = &corev1.PodSecurityContext{
		RunAsNonRoot:   ptr.To(true),
		RunAsUser:      ptr.To(workloadUID),
		RunAsGroup:     ptr.To(workloadUID),
		SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
	}
	if secrets {
		pod.SecurityContext.FSGroup = ptr.To(workloadUID)
	}
}

// podLabels are the selector labels plus, for an application whose canary
// is analysed, the label that opts its Pods into the platform's metrics
// scrape (config/delivery).
func podLabels(app *platform.PlatformApplication) map[string]string {
	labels := selectorLabels(app)
	if c := app.Spec.CanarySpec(); c != nil && c.Analysis != nil {
		labels[platform.MetricsLabel] = platform.MetricsLabelEnabled
	}
	return labels
}

func appContainer(app *platform.PlatformApplication) corev1.Container {
	return corev1.Container{
		Name:            containerName,
		Image:           app.Spec.Image,
		ImagePullPolicy: corev1.PullIfNotPresent,
		// Set explicitly to match API defaults and avoid spurious diffs.
		TerminationMessagePath:   corev1.TerminationMessagePathDefault,
		TerminationMessagePolicy: corev1.TerminationMessageReadFile,
		Ports: []corev1.ContainerPort{{
			Name:          portName,
			ContainerPort: app.Spec.Port,
			Protocol:      corev1.ProtocolTCP,
		}},
		Resources: app.Spec.Resources,
		SecurityContext: &corev1.SecurityContext{
			AllowPrivilegeEscalation: ptr.To(false),
			ReadOnlyRootFilesystem:   ptr.To(true),
			Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
		},
		ReadinessProbe: tcpProbe(app.Spec.Port),
		LivenessProbe:  tcpProbe(app.Spec.Port),
		// Keep serving for a few seconds after the Pod starts terminating, so
		// Service endpoints stop routing to it before the container gets
		// SIGTERM. The kubelet's sleep action needs no binary in the image.
		Lifecycle:    &corev1.Lifecycle{PreStop: &corev1.LifecycleHandler{Sleep: &corev1.SleepAction{Seconds: preStopSleepSeconds}}},
		VolumeMounts: append(secretMounts(app), databaseMounts(app)...),
	}
}

// mutateServiceAccount sets the fields Aegis owns on the application's
// ServiceAccount.
func mutateServiceAccount(sa *corev1.ServiceAccount, app *platform.PlatformApplication) {
	if sa.Labels == nil {
		sa.Labels = map[string]string{}
	}
	sa.Labels[platform.ApplicationLabel] = app.Name
	sa.AutomountServiceAccountToken = ptr.To(false)
}

// mutateService sets the fields Aegis owns on svc. app must already be defaulted.
func mutateService(svc *corev1.Service, app *platform.PlatformApplication) {
	svc.Spec.Type = corev1.ServiceTypeClusterIP
	svc.Spec.Selector = selectorLabels(app)
	svc.Spec.Ports = []corev1.ServicePort{{
		Name:       portName,
		Port:       app.Spec.Port,
		TargetPort: intstr.FromString(portName),
		Protocol:   corev1.ProtocolTCP,
	}}
}

func selectorLabels(app *platform.PlatformApplication) map[string]string {
	return map[string]string{platform.ApplicationLabel: app.Name}
}

func tcpProbe(port int32) *corev1.Probe {
	return &corev1.Probe{
		ProbeHandler:        corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt32(port)}},
		InitialDelaySeconds: 5,
		PeriodSeconds:       10,
		TimeoutSeconds:      2,
		FailureThreshold:    3,
		SuccessThreshold:    1,
	}
}

// checkOwnership refuses to take over an existing object that owner (an
// application or a model deployment) does not control.
func checkOwnership(obj client.Object, owner metav1.Object, ownerKind string) error {
	if obj.GetResourceVersion() != "" && !metav1.IsControlledBy(obj, owner) {
		return fmt.Errorf("refusing to adopt %T %s/%s: not owned by this %s", obj, obj.GetNamespace(), obj.GetName(), ownerKind)
	}
	return nil
}
