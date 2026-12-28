package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ModelRuntime names a platform runtime profile: the serving image and how
// it is started. The platform pins each runtime's image (ADR 0024).
// +kubebuilder:validation:Enum=LlamaCpp
type ModelRuntime string

// ModelRuntimeLlamaCpp serves a GGUF model on CPU with llama.cpp's
// llama-server, which has an OpenAI-compatible HTTP API.
const ModelRuntimeLlamaCpp ModelRuntime = "LlamaCpp"

// ModelSource is an immutable model artifact.
type ModelSource struct {
	// Image is the OCI image or artifact holding the model, mounted
	// read-only into the runtime. Admission requires a digest outside the
	// lab, so a deployment always serves the model it was reviewed with.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=512
	Image string `json:"image"`
	// File is the model file's path inside the image, such as
	// model.gguf or models/model.gguf.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9_][A-Za-z0-9._-]*(/[A-Za-z0-9_][A-Za-z0-9._-]*)*$`
	File string `json:"file"`
}

// ModelDeploymentSpec serves one model over HTTP inside the tenant's
// namespace. See docs/models.md.
type ModelDeploymentSpec struct {
	Model ModelSource `json:"model"`
	// Runtime is the platform runtime profile that serves the model.
	// +kubebuilder:default=LlamaCpp
	Runtime ModelRuntime `json:"runtime,omitempty"`
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=10
	Replicas *int32 `json:"replicas,omitempty"`
	// Resources for the runtime container: CPU and memory only. The model
	// must fit in the memory limit.
	Resources corev1.ResourceRequirements `json:"resources,omitempty"`
}

type ModelDeploymentStatus struct {
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	ReadyReplicas      int32 `json:"readyReplicas,omitempty"`
	// Model is the model image the ready replicas serve: the current spec's
	// once its rollout completes, and the previous one while a rollout is in
	// progress or has failed. Empty when no replica is ready.
	Model string `json:"model,omitempty"`
	// URL is the in-cluster address of the model's HTTP API.
	URL string `json:"url,omitempty"`
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// ModelDeployment serves an immutable model with a platform runtime
// (ADR 0024). Experimental.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:validation:XValidation:rule="size(self.metadata.name) <= 63 && self.metadata.name.matches('^[a-z]([-a-z0-9]*[a-z0-9])?$')",message="name must be a DNS label of at most 63 characters, starting with a letter"
// +kubebuilder:resource:shortName=model
// +kubebuilder:printcolumn:name="Ready",type=integer,JSONPath=`.status.readyReplicas`
// +kubebuilder:printcolumn:name="Model",type=string,JSONPath=`.status.model`
// +kubebuilder:printcolumn:name="URL",type=string,JSONPath=`.status.url`,priority=1
type ModelDeployment struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              ModelDeploymentSpec   `json:"spec"`
	Status            ModelDeploymentStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type ModelDeploymentList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ModelDeployment `json:"items"`
}
