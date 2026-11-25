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
