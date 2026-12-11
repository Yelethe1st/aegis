package v1alpha1

import (
	"fmt"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/validation"
	"regexp"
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
	defaultResources(&a.Spec.Resources, "100m", "64Mi", "500m", "128Mi")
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
	if d := a.Spec.Database; d != nil {
		if d.Instances == 0 {
			d.Instances = 1
		}
		defaultResources(&d.Resources, "100m", "256Mi", "1", "512Mi")
	}
}

// defaultResources fills in the CPU and memory requests and limits r does
// not set.
func defaultResources(r *corev1.ResourceRequirements, cpuRequest, memoryRequest, cpuLimit, memoryLimit string) {
	if r.Requests == nil {
		r.Requests = corev1.ResourceList{}
	}
	if r.Limits == nil {
		r.Limits = corev1.ResourceList{}
	}
	for k, v := range map[corev1.ResourceName]string{corev1.ResourceCPU: cpuRequest, corev1.ResourceMemory: memoryRequest} {
		if _, ok := r.Requests[k]; !ok {
			r.Requests[k] = resource.MustParse(v)
		}
	}
	for k, v := range map[corev1.ResourceName]string{corev1.ResourceCPU: cpuLimit, corev1.ResourceMemory: memoryLimit} {
		if _, ok := r.Limits[k]; !ok {
			r.Limits[k] = resource.MustParse(v)
		}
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
	if err := validateResources(a.Spec.Resources, ""); err != nil {
		return err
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
	if err := a.validateDatabase(); err != nil {
		return err
	}
	if a.Spec.Rollout != nil {
		return a.Spec.Rollout.validate()
	}
	return nil
}

// validateResources accepts CPU and memory only, positive, with no request
// above its limit. prefix names the field in errors.
func validateResources(r corev1.ResourceRequirements, prefix string) error {
	if len(r.Claims) > 0 {
		return fmt.Errorf("%sresource claims are not supported", prefix)
	}
	for _, values := range []corev1.ResourceList{r.Requests, r.Limits} {
		for k, v := range values {
			if k != corev1.ResourceCPU && k != corev1.ResourceMemory {
				return fmt.Errorf("%sunsupported resource %s", prefix, k)
			}
			if v.Sign() <= 0 {
				return fmt.Errorf("%s%s must be positive", prefix, k)
			}
		}
	}
	for k, req := range r.Requests {
		if limit, ok := r.Limits[k]; ok && req.Cmp(limit) > 0 {
			return fmt.Errorf("%s%s request exceeds limit", prefix, k)
		}
	}
	return nil
}

// DatabaseMountDir is where an application's database connection files are
// mounted. A secret cannot be called "database", so the two never meet.
const DatabaseMountDir = SecretMountDir + "database/"

// maxDatabaseAppName keeps the CloudNativePG Cluster name, <name>-db, within
// CloudNativePG's 50 characters.
const maxDatabaseAppName = 47

// validateDatabase repeats the CRD's database rules, except the ones that
// compare with the previous version, which only the API server can check.
func (a *PlatformApplication) validateDatabase() error {
	d := a.Spec.Database
	if d == nil {
		return nil
	}
	if len(a.Name) > maxDatabaseAppName || a.Name[0] < 'a' || a.Name[0] > 'z' {
		return fmt.Errorf("with a database, the name must start with a letter and be at most %d characters", maxDatabaseAppName)
	}
	for _, s := range a.Spec.Secrets {
		if s.Name == "database" {
			return fmt.Errorf(`a secret cannot be called "database" when the application has a database`)
		}
	}
	size, err := resource.ParseQuantity(d.Storage)
	if err != nil || size.Cmp(resource.MustParse("1Gi")) < 0 || size.Cmp(resource.MustParse("100Gi")) > 0 {
		return fmt.Errorf("database.storage must be a quantity from 1Gi to 100Gi")
	}
	if d.Instances < 1 || d.Instances > 3 {
		return fmt.Errorf("database.instances must be between 1 and 3")
	}
	if err := validateResources(d.Resources, "database.resources: "); err != nil {
		return err
	}
	if m := d.Migrations; m != nil {
		if len(m.Command) < 1 || len(m.Command) > 20 {
			return fmt.Errorf("database.migrations.command must have between 1 and 20 items")
		}
		for _, arg := range m.Command {
			if len(arg) > 1024 {
				return fmt.Errorf("database.migrations.command items must be at most 1024 characters")
			}
		}
	}
	if r := d.Restore; r != nil {
		if len(r.Backup) > 56 || !backupName.MatchString(r.Backup) {
			return fmt.Errorf("database.restore.backup must be a backup name: lower-case letters, digits and hyphens, starting with a letter, at most 56 characters")
		}
	}
	return nil
}

var backupName = regexp.MustCompile(`^[a-z]([-a-z0-9]*[a-z0-9])?$`)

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
