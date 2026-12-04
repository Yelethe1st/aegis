package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"testing"
)

func TestResourceValidation(t *testing.T) {
	for _, tc := range []struct {
		name      string
		resources corev1.ResourceRequirements
		valid     bool
	}{
		{"defaults", corev1.ResourceRequirements{}, true},
		{"request above default limit", corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")}}, false},
		{"negative", corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("-1Mi")}}, false},
		{"unsupported", corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceEphemeralStorage: resource.MustParse("1Gi")}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := PlatformApplication{ObjectMeta: metav1.ObjectMeta{Name: "app"}, Spec: PlatformApplicationSpec{Image: "image:v1", Resources: tc.resources}}
			a.Default()
			if err := a.Validate(); (err == nil) != tc.valid {
				t.Fatalf("unexpected validation: %v", err)
			}
		})
	}
}

func TestRolloutValidation(t *testing.T) {
	canary := func(c *CanarySpec) *RolloutSpec { return &RolloutSpec{Strategy: RolloutStrategyCanary, Canary: c} }
	steps := func(s ...CanaryStep) *CanarySpec { return &CanarySpec{Steps: s} }
	for _, tc := range []struct {
		name    string
		rollout *RolloutSpec
		valid   bool
	}{
		{"omitted", nil, true},
		{"rolling update defaulted", &RolloutSpec{}, true},
		{"canary", canary(steps(CanaryStep{25, 60}, CanaryStep{50, 30})), true},
		{"canary with analysis", canary(&CanarySpec{Steps: []CanaryStep{{10, 30}}, Analysis: &CanaryAnalysis{MinSuccessPercent: 95}}), true},
		{"canary settings without canary strategy", &RolloutSpec{Strategy: RolloutStrategyRollingUpdate, Canary: steps(CanaryStep{25, 60})}, false},
		{"canary strategy without settings", &RolloutSpec{Strategy: RolloutStrategyCanary}, false},
		{"unknown strategy", &RolloutSpec{Strategy: "BlueGreen"}, false},
		{"no steps", canary(steps()), false},
		{"eleven steps", canary(steps(CanaryStep{1, 30}, CanaryStep{2, 30}, CanaryStep{3, 30}, CanaryStep{4, 30}, CanaryStep{5, 30}, CanaryStep{6, 30}, CanaryStep{7, 30}, CanaryStep{8, 30}, CanaryStep{9, 30}, CanaryStep{10, 30}, CanaryStep{11, 30})), false},
		{"weight 100", canary(steps(CanaryStep{100, 30})), false},
		{"weight 0", canary(steps(CanaryStep{0, 30})), false},
		{"weights not increasing", canary(steps(CanaryStep{50, 30}, CanaryStep{50, 30})), false},
		{"pause too short", canary(steps(CanaryStep{25, 29})), false},
		{"pause too long", canary(steps(CanaryStep{25, 3601})), false},
		{"success percent 0", canary(&CanarySpec{Steps: []CanaryStep{{10, 30}}, Analysis: &CanaryAnalysis{}}), false},
		{"success percent 101", canary(&CanarySpec{Steps: []CanaryStep{{10, 30}}, Analysis: &CanaryAnalysis{MinSuccessPercent: 101}}), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := PlatformApplication{ObjectMeta: metav1.ObjectMeta{Name: "app"}, Spec: PlatformApplicationSpec{Image: "image:v1", Rollout: tc.rollout}}
			a.Default()
			if err := a.Validate(); (err == nil) != tc.valid {
				t.Fatalf("Validate() = %v, want valid %v", err, tc.valid)
			}
		})
	}
}
