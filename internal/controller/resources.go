package controller

import (
	"fmt"

	platform "aegis.dev/aegis/api/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// AppLabel selects the Pods and Service belonging to an application.
	AppLabel = "platform.aegis.dev/application"

	containerName = "app"
	portName      = "http"
	// workloadUID is the non-root user every application container runs as.
	workloadUID int64 = 10001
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
	dep.Labels[AppLabel] = app.Name
	dep.Spec.Replicas = app.Spec.Replicas
	dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: labels}
	dep.Spec.Template.Labels = labels

	pod := &dep.Spec.Template.Spec
	pod.AutomountServiceAccountToken = ptr(false)
	pod.SecurityContext = &corev1.PodSecurityContext{
		RunAsNonRoot:   ptr(true),
		RunAsUser:      ptr(workloadUID),
		SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
	}
	pod.Containers = []corev1.Container{appContainer(app)}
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
			AllowPrivilegeEscalation: ptr(false),
			ReadOnlyRootFilesystem:   ptr(true),
			Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
		},
		ReadinessProbe: tcpProbe(app.Spec.Port),
		LivenessProbe:  tcpProbe(app.Spec.Port),
	}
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
	return map[string]string{AppLabel: app.Name}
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

// checkOwnership refuses to take over an existing object that this
// application does not control.
func checkOwnership(obj client.Object, app *platform.PlatformApplication) error {
	if obj.GetResourceVersion() != "" && !metav1.IsControlledBy(obj, app) {
		return fmt.Errorf("refusing to adopt %T %s/%s: not owned by this application", obj, obj.GetNamespace(), obj.GetName())
	}
	return nil
}

func ptr[T any](v T) *T { return &v }
