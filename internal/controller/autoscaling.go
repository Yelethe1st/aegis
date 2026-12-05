package controller

import (
	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"
)

// mutateHPA sets the fields Aegis owns on hpa: the workload it scales, the
// replica bounds and the CPU target. Behavior is left to the API server's
// defaults and to administrators. app must be defaulted, validated and have
// autoscaling set.
func mutateHPA(hpa *autoscalingv2.HorizontalPodAutoscaler, app *platform.PlatformApplication) {
	a := app.Spec.Autoscaling
	target := autoscalingv2.CrossVersionObjectReference{APIVersion: "apps/v1", Kind: "Deployment", Name: app.Name}
	if app.Spec.CanarySpec() != nil {
		target = autoscalingv2.CrossVersionObjectReference{APIVersion: RolloutGVK.GroupVersion().String(), Kind: RolloutGVK.Kind, Name: app.Name}
	}
	if hpa.Labels == nil {
		hpa.Labels = map[string]string{}
	}
	hpa.Labels[platform.ApplicationLabel] = app.Name
	hpa.Spec.ScaleTargetRef = target
	hpa.Spec.MinReplicas = ptr.To(a.MinReplicas)
	hpa.Spec.MaxReplicas = a.MaxReplicas
	hpa.Spec.Metrics = []autoscalingv2.MetricSpec{{
		Type: autoscalingv2.ResourceMetricSourceType,
		Resource: &autoscalingv2.ResourceMetricSource{
			Name: corev1.ResourceCPU,
			Target: autoscalingv2.MetricTarget{
				Type:               autoscalingv2.UtilizationMetricType,
				AverageUtilization: ptr.To(a.TargetCPUUtilizationPercentage),
			},
		},
	}}
}

// workloadReplicas is the replica count Aegis writes to a workload whose
// current count is current (nil for a new workload). Without autoscaling it
// is spec.replicas. With autoscaling the HorizontalPodAutoscaler owns the
// count, so Aegis keeps the current value and only seeds a new workload with
// minReplicas: the two controllers never write the same field.
func workloadReplicas(app *platform.PlatformApplication, current *int32) *int32 {
	a := app.Spec.Autoscaling
	switch {
	case a == nil:
		return app.Spec.Replicas
	case current != nil:
		return current
	default:
		return ptr.To(a.MinReplicas)
	}
}
