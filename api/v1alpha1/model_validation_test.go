package v1alpha1

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestModelDeploymentValidation(t *testing.T) {
	valid := func() ModelDeployment {
		return ModelDeployment{
			ObjectMeta: metav1.ObjectMeta{Name: "assistant"},
			Spec:       ModelDeploymentSpec{Model: ModelSource{Image: "ghcr.io/example/model@sha256:" + sha, File: "model.gguf"}},
		}
	}
	for _, tc := range []struct {
		name   string
		change func(*ModelDeployment)
		valid  bool
	}{
		{"defaults", func(*ModelDeployment) {}, true},
		{"file in a directory", func(m *ModelDeployment) { m.Spec.Model.File = "models/smol-135m.Q4_K_M.gguf" }, true},
		{"name starting with a digit", func(m *ModelDeployment) { m.Name = "1model" }, false},
		{"name with upper case", func(m *ModelDeployment) { m.Name = "Model" }, false},
		{"no image", func(m *ModelDeployment) { m.Spec.Model.Image = "" }, false},
		{"image with a space", func(m *ModelDeployment) { m.Spec.Model.Image = "ghcr.io/example/model :v1" }, false},
		{"no file", func(m *ModelDeployment) { m.Spec.Model.File = "" }, false},
		{"absolute file", func(m *ModelDeployment) { m.Spec.Model.File = "/model.gguf" }, false},
		{"file escaping the image", func(m *ModelDeployment) { m.Spec.Model.File = "../model.gguf" }, false},
		{"file with a dot segment", func(m *ModelDeployment) { m.Spec.Model.File = "models/./model.gguf" }, false},
		{"file with an empty segment", func(m *ModelDeployment) { m.Spec.Model.File = "models//model.gguf" }, false},
		{"unknown runtime", func(m *ModelDeployment) { m.Spec.Runtime = "Triton" }, false},
		{"zero replicas", func(m *ModelDeployment) { n := int32(0); m.Spec.Replicas = &n }, false},
		{"eleven replicas", func(m *ModelDeployment) { n := int32(11); m.Spec.Replicas = &n }, false},
		{"GPU", func(m *ModelDeployment) {
			m.Spec.Resources.Limits = corev1.ResourceList{"nvidia.com/gpu": resource.MustParse("1")}
		}, false},
		{"memory request above limit", func(m *ModelDeployment) {
			m.Spec.Resources.Requests = corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("2Gi")}
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := valid()
			tc.change(&m)
			m.Default()
			if err := m.Validate(); (err == nil) != tc.valid {
				t.Fatalf("unexpected validation result: %v", err)
			}
		})
	}
}

func TestModelDeploymentDefaults(t *testing.T) {
	m := ModelDeployment{}
	m.Default()
	if m.Spec.Runtime != ModelRuntimeLlamaCpp || *m.Spec.Replicas != 1 {
		t.Fatalf("got runtime %q, replicas %d", m.Spec.Runtime, *m.Spec.Replicas)
	}
	if m.Spec.Resources.Requests.Memory().String() != "256Mi" || m.Spec.Resources.Limits.Memory().String() != "1Gi" {
		t.Fatalf("got resources %v", m.Spec.Resources)
	}
}

const sha = "2e8040ceae7815abe0dcb3540b9995eaa1fa0d2ca9e797d0a635ae4433c68c2d"
