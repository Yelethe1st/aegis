package controller

import (
	"testing"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestDeploymentReadiness(t *testing.T) {
	deadline := appsv1.DeploymentCondition{Type: appsv1.DeploymentProgressing, Status: corev1.ConditionFalse, Reason: "ProgressDeadlineExceeded"}
	for _, tc := range []struct {
		name       string
		generation int64
		status     appsv1.DeploymentStatus
		want       string
	}{
		{"available", 2, appsv1.DeploymentStatus{ObservedGeneration: 2, Replicas: 2, UpdatedReplicas: 2, AvailableReplicas: 2}, platform.ReasonAvailable},
		{"stale generation", 3, appsv1.DeploymentStatus{ObservedGeneration: 2, Replicas: 2, UpdatedReplicas: 2, AvailableReplicas: 2}, platform.ReasonProgressing},
		{"old revision still running", 2, appsv1.DeploymentStatus{ObservedGeneration: 2, Replicas: 3, UpdatedReplicas: 1, AvailableReplicas: 2}, platform.ReasonProgressing},
		{"deadline exceeded", 2, appsv1.DeploymentStatus{ObservedGeneration: 2, Conditions: []appsv1.DeploymentCondition{deadline}}, platform.ReasonRolloutFailed},
		{"deadline wins over counts", 2, appsv1.DeploymentStatus{ObservedGeneration: 2, Replicas: 2, UpdatedReplicas: 2, AvailableReplicas: 2, Conditions: []appsv1.DeploymentCondition{deadline}}, platform.ReasonRolloutFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dep := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Generation: tc.generation}, Status: tc.status}
			got := deploymentReadiness(dep, 2)
			if got.reason != tc.want {
				t.Fatalf("reason = %s; want %s", got.reason, tc.want)
			}
			if wantTrue := tc.want == platform.ReasonAvailable; (got.status == metav1.ConditionTrue) != wantTrue {
				t.Fatalf("status = %s for reason %s", got.status, got.reason)
			}
		})
	}
}
