package v1alpha1

import (
	"fmt"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/validation"
	"strings"
)

func (a *PlatformApplication) Default() {
	if a.Spec.Port == 0 {
		a.Spec.Port = 8080
	}
	if a.Spec.Replicas == nil {
		n := int32(1)
		a.Spec.Replicas = &n
	}
	if a.Spec.Resources.Requests == nil {
		a.Spec.Resources.Requests = corev1.ResourceList{}
	}
	if a.Spec.Resources.Limits == nil {
		a.Spec.Resources.Limits = corev1.ResourceList{}
	}
	for k, v := range map[corev1.ResourceName]string{corev1.ResourceCPU: "100m", corev1.ResourceMemory: "64Mi"} {
		if _, ok := a.Spec.Resources.Requests[k]; !ok {
			a.Spec.Resources.Requests[k] = resource.MustParse(v)
		}
	}
	for k, v := range map[corev1.ResourceName]string{corev1.ResourceCPU: "500m", corev1.ResourceMemory: "128Mi"} {
		if _, ok := a.Spec.Resources.Limits[k]; !ok {
			a.Spec.Resources.Limits[k] = resource.MustParse(v)
		}
	}
}

func (a *PlatformApplication) Validate() error {
	if errs := validation.IsDNS1123Label(a.Name); len(errs) > 0 {
		return fmt.Errorf("name must be a DNS label of at most 63 characters: %v", errs)
	}
	if a.Spec.Image == "" || strings.ContainsAny(a.Spec.Image, " \t\n") {
		return fmt.Errorf("image must be a nonempty container image reference")
	}
	if a.Spec.Port < 1 || a.Spec.Port > 65535 {
		return fmt.Errorf("port must be between 1 and 65535")
	}
	if a.Spec.Replicas == nil || *a.Spec.Replicas < 0 || *a.Spec.Replicas > 100 {
		return fmt.Errorf("replicas must be between 0 and 100")
	}
	if len(a.Spec.Resources.Claims) > 0 {
		return fmt.Errorf("resource claims are not supported")
	}
	for _, values := range []corev1.ResourceList{a.Spec.Resources.Requests, a.Spec.Resources.Limits} {
		for k, v := range values {
			if k != corev1.ResourceCPU && k != corev1.ResourceMemory {
				return fmt.Errorf("unsupported resource %s", k)
			}
			if v.Sign() <= 0 {
				return fmt.Errorf("%s must be positive", k)
			}
		}
	}
	for k, req := range a.Spec.Resources.Requests {
		if limit, ok := a.Spec.Resources.Limits[k]; ok && req.Cmp(limit) > 0 {
			return fmt.Errorf("%s request exceeds limit", k)
		}
	}
	return nil
}
