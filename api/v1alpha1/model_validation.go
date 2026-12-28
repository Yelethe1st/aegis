package v1alpha1

import (
	"fmt"
	"regexp"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"
)

// ModelLabel is set to the model's name on its Deployment and Pods, and
// selects them for its Service. A separate key from ApplicationLabel, so an
// application and a model with the same name never select each other's Pods.
const ModelLabel = GroupName + "/model"

// modelFile matches the CRD's pattern for model.file: a relative path with no
// empty, "." or ".." segments.
var modelFile = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*(/[A-Za-z0-9_][A-Za-z0-9._-]*)*$`)

// Default fills in what the CRD defaults, for clients that validate before
// the API server does.
func (m *ModelDeployment) Default() {
	if m.Spec.Runtime == "" {
		m.Spec.Runtime = ModelRuntimeLlamaCpp
	}
	if m.Spec.Replicas == nil {
		n := int32(1)
		m.Spec.Replicas = &n
	}
	defaultResources(&m.Spec.Resources, "250m", "256Mi", "1", "1Gi")
}

// Validate repeats the CRD's rules, so aegisctl and the controller reject
// the same specs as the API server.
func (m *ModelDeployment) Validate() error {
	if errs := validation.IsDNS1123Label(m.Name); len(errs) > 0 || !strings.ContainsAny(m.Name[:1], "abcdefghijklmnopqrstuvwxyz") {
		return fmt.Errorf("name must be a DNS label of at most 63 characters, starting with a letter")
	}
	src := m.Spec.Model
	if src.Image == "" || len(src.Image) > 512 || strings.ContainsAny(src.Image, " \t\n") {
		return fmt.Errorf("model.image must be a nonempty image reference of at most 512 characters")
	}
	if len(src.File) > 253 || !modelFile.MatchString(src.File) {
		return fmt.Errorf("model.file must be a relative path inside the image, without empty, \".\" or \"..\" segments")
	}
	if m.Spec.Runtime != ModelRuntimeLlamaCpp {
		return fmt.Errorf("runtime must be %s", ModelRuntimeLlamaCpp)
	}
	if m.Spec.Replicas == nil || *m.Spec.Replicas < 1 || *m.Spec.Replicas > 10 {
		return fmt.Errorf("replicas must be between 1 and 10")
	}
	return validateResources(m.Spec.Resources, "")
}
