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
	if s := a.Spec.Autoscaling; s != nil {
		if s.MinReplicas == 0 {
			s.MinReplicas = 1
		}
		if s.TargetCPUUtilizationPercentage == 0 {
			s.TargetCPUUtilizationPercentage = 80
		}
	}
	if a.Spec.Rollout != nil && a.Spec.Rollout.Strategy == "" {
		a.Spec.Rollout.Strategy = RolloutStrategyRollingUpdate
	}
}

// Exposed reports whether the application asks to be published through the
// platform Gateway.
func (s *PlatformApplicationSpec) Exposed() bool {
	return s.Exposure != nil && s.Exposure.Enabled
}

// CanarySpec returns the canary settings when the application uses the Canary
// strategy, and nil for a rolling update.
func (s *PlatformApplicationSpec) CanarySpec() *CanarySpec {
	if s.Rollout == nil || s.Rollout.Strategy != RolloutStrategyCanary {
		return nil
	}
	return s.Rollout.Canary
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
	if s := a.Spec.Autoscaling; s != nil {
		if s.MinReplicas < 1 || s.MinReplicas > 100 || s.MaxReplicas < 1 || s.MaxReplicas > 100 {
			return fmt.Errorf("autoscaling.minReplicas and maxReplicas must be between 1 and 100")
		}
		if s.MinReplicas > s.MaxReplicas {
			return fmt.Errorf("autoscaling.minReplicas must not exceed maxReplicas")
		}
		if s.TargetCPUUtilizationPercentage < 1 || s.TargetCPUUtilizationPercentage > 100 {
			return fmt.Errorf("autoscaling.targetCPUUtilizationPercentage must be between 1 and 100")
		}
	}
	if err := validateSecrets(a.Spec.Secrets); err != nil {
		return err
	}
	if a.Spec.Rollout != nil {
		return a.Spec.Rollout.validate()
	}
	return nil
}

// SecretMountDir is where an application's secret is mounted.
const SecretMountDir = "/var/run/secrets/aegis/"

// maxSecretNameLength keeps the Pod volume name, secret-<name>, a DNS label.
const maxSecretNameLength = 56

// validateSecrets repeats the CRD's rules for secrets: at most 10, each a
// unique DNS label short enough for its volume name.
func validateSecrets(secrets []SecretSpec) error {
	if len(secrets) > 10 {
		return fmt.Errorf("at most 10 secrets are allowed")
	}
	seen := map[string]bool{}
	for _, s := range secrets {
		if errs := validation.IsDNS1123Label(s.Name); len(errs) > 0 || len(s.Name) > maxSecretNameLength {
			return fmt.Errorf("secret name %q must be a DNS label of at most %d characters", s.Name, maxSecretNameLength)
		}
		if seen[s.Name] {
			return fmt.Errorf("secret %q is listed twice", s.Name)
		}
		seen[s.Name] = true
	}
	return nil
}

// validate repeats the CRD's rollout rules, for aegisctl validate and for
// clients that skip the schema, and adds the one CEL cannot express simply:
// weights that increase from step to step.
func (r *RolloutSpec) validate() error {
	switch r.Strategy {
	case "", RolloutStrategyRollingUpdate:
		if r.Canary != nil {
			return fmt.Errorf("rollout.canary is allowed only with strategy Canary")
		}
		return nil
	case RolloutStrategyCanary:
	default:
		return fmt.Errorf("rollout.strategy must be RollingUpdate or Canary")
	}
	c := r.Canary
	if c == nil {
		return fmt.Errorf("rollout.canary is required with strategy Canary")
	}
	if len(c.Steps) < 1 || len(c.Steps) > 10 {
		return fmt.Errorf("rollout.canary.steps must have between 1 and 10 steps")
	}
	previous := int32(0)
	for i, step := range c.Steps {
		if step.Weight < 1 || step.Weight > 99 {
			return fmt.Errorf("rollout.canary.steps[%d].weight must be between 1 and 99", i)
		}
		if step.Weight <= previous {
			return fmt.Errorf("rollout.canary.steps[%d].weight must be greater than the previous step's", i)
		}
		previous = step.Weight
		if step.PauseSeconds < 30 || step.PauseSeconds > 3600 {
			return fmt.Errorf("rollout.canary.steps[%d].pauseSeconds must be between 30 and 3600", i)
		}
	}
	if a := c.Analysis; a != nil && (a.MinSuccessPercent < 1 || a.MinSuccessPercent > 100) {
		return fmt.Errorf("rollout.canary.analysis.minSuccessPercent must be between 1 and 100")
	}
	return nil
}
