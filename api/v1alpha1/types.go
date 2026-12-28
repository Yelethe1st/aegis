// Package v1alpha1 defines Aegis's namespaced application contract.
// +kubebuilder:object:generate=true
// +groupName=platform.aegishq.dev
package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// GroupName is the API group. It also prefixes Aegis's labels and finalizer.
// The +groupName marker above and the +kubebuilder:rbac markers in
// internal/controller must repeat it literally: controller-gen markers cannot
// reference Go constants. TestGroupNameMarkers keeps them in step.
const GroupName = "platform.aegishq.dev"

var GroupVersion = schema.GroupVersion{Group: GroupName, Version: "v1alpha1"}
var SchemeBuilder = runtime.NewSchemeBuilder(func(s *runtime.Scheme) error {
	s.AddKnownTypes(GroupVersion, &PlatformApplication{}, &PlatformApplicationList{}, &ModelDeployment{}, &ModelDeploymentList{})
	metav1.AddToGroupVersion(s, GroupVersion)
	return nil
})
var AddToScheme = SchemeBuilder.AddToScheme

// +kubebuilder:validation:XValidation:rule="!has(self.database) || !has(self.secrets) || !self.secrets.exists(s, s.name == 'database')",message="a secret cannot be called \"database\" when the application has a database"
type PlatformApplicationSpec struct {
	// +kubebuilder:validation:MinLength=1
	Image string `json:"image"`
	// +kubebuilder:default=8080
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	Port int32 `json:"port,omitempty"`
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=100
	Replicas  *int32                      `json:"replicas,omitempty"`
	Resources corev1.ResourceRequirements `json:"resources,omitempty"`
	// Rollout selects how a new image or spec reaches the Pods. Omitted, it
	// is a native Deployment rolling update. See docs/progressive-delivery.md.
	// +optional
	Rollout *RolloutSpec `json:"rollout,omitempty"`
	// Autoscaling hands the replica count to a HorizontalPodAutoscaler that
	// scales on CPU utilization. While it is set, replicas is ignored: the
	// autoscaler owns the workload's replica count. See docs/autoscaling.md.
	// +optional
	Autoscaling *AutoscalingSpec `json:"autoscaling,omitempty"`
	// Exposure publishes the application over HTTPS through the platform
	// Gateway. See docs/exposure.md.
	// +optional
	Exposure *ExposureSpec `json:"exposure,omitempty"`
	// Secrets mounts secrets from the tenant's secret store as read-only
	// files. See docs/secrets.md.
	// +kubebuilder:validation:MaxItems=10
	// +listType=map
	// +listMapKey=name
	// +optional
	Secrets []SecretSpec `json:"secrets,omitempty"`
	// Database gives the application its own PostgreSQL database, run by
	// CloudNativePG, backed up continuously and restorable from Git. It
	// cannot be removed once set: deleting the application deletes it. See
	// docs/databases.md.
	// +optional
	Database *DatabaseSpec `json:"database,omitempty"`
}

// Removing restore later is allowed; adding or changing it is not, because
// it would not restore anything.
// +kubebuilder:validation:XValidation:rule="!has(self.restore) || (has(oldSelf.restore) && self.restore == oldSelf.restore)",message="restore can only be set when the database is created"
type DatabaseSpec struct {
	// Size of each instance's volume, such as 1Gi: from 1Gi to 100Gi. It can
	// grow, where the storage class allows it, but not shrink.
	// +kubebuilder:validation:MaxLength=16
	// +kubebuilder:validation:XValidation:rule="isQuantity(self) && quantity(self).compareTo(quantity('1Gi')) >= 0 && quantity(self).compareTo(quantity('100Gi')) <= 0",message="storage must be a quantity from 1Gi to 100Gi"
	// +kubebuilder:validation:XValidation:rule="!isQuantity(self) || !isQuantity(oldSelf) || quantity(self).compareTo(quantity(oldSelf)) >= 0",message="storage can grow but not shrink"
	Storage string `json:"storage"`
	// Number of PostgreSQL instances: one primary and, above 1, streaming
	// replicas that CloudNativePG fails over to.
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=3
	// +optional
	Instances int32 `json:"instances,omitempty"`
	// CPU and memory for each instance. Defaults to requests of 100m and
	// 256Mi and limits of 1 CPU and 512Mi.
	// +optional
	Resources corev1.ResourceRequirements `json:"resources,omitempty"`
	// Migrations run before the application starts.
	// +optional
	Migrations *MigrationsSpec `json:"migrations,omitempty"`
	// Restore creates the database from a backup instead of empty. It is
	// read only when the database is created.
	// +optional
	Restore *RestoreSpec `json:"restore,omitempty"`
}

type MigrationsSpec struct {
	// Command runs in the application's image, with the database's
	// connection files mounted, before the application container starts in
	// every Pod. It must be idempotent and take a lock, as migration tools
	// do, and keep the schema compatible with the previous version, which
	// still runs during a rollout.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=20
	// +kubebuilder:validation:items:MaxLength=1024
	// +listType=atomic
	Command []string `json:"command"`
}

type RestoreSpec struct {
	// Backup names the archive to restore: the status.database.backupName
	// an application in this namespace reported, possibly one since
	// deleted.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=56
	// +kubebuilder:validation:Pattern=`^[a-z]([-a-z0-9]*[a-z0-9])?$`
	Backup string `json:"backup"`
	// Restores up to this time (RFC 3339) instead of the end of the archive.
	// +optional
	TargetTime *metav1.Time `json:"targetTime,omitempty"`
}

type DatabaseStatus struct {
	// BackupName is the archive this database's backups are written to,
	// which restore.backup names to restore from it.
	BackupName string `json:"backupName,omitempty"`
}

// SecretSpec names one secret in the tenant's secret store.
type SecretSpec struct {
	// Name of the secret in the store, under the tenant's own prefix: the
	// platform reads <namespace>/<name>. Each of its keys becomes a file in
	// /var/run/secrets/aegis/<name>/.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=56
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	Name string `json:"name"`
}

type ExposureSpec struct {
	// Enabled publishes the application at
	// https://<name>.<namespace>.<platform domain>/, reported in status.url.
	// The platform owns the hostname and the TLS certificate.
	Enabled bool `json:"enabled"`
}

// +kubebuilder:validation:XValidation:rule="self.minReplicas <= self.maxReplicas",message="minReplicas must not exceed maxReplicas"
type AutoscalingSpec struct {
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100
	// +optional
	MinReplicas int32 `json:"minReplicas,omitempty"`
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100
	MaxReplicas int32 `json:"maxReplicas"`
	// Average CPU use across the Pods, as a percentage of their CPU request,
	// that the autoscaler keeps the application at.
	// +kubebuilder:default=80
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100
	// +optional
	TargetCPUUtilizationPercentage int32 `json:"targetCPUUtilizationPercentage,omitempty"`
}

// RolloutStrategy names how Aegis rolls out a change to an application.
// +kubebuilder:validation:Enum=RollingUpdate;Canary
type RolloutStrategy string

const (
	// RolloutStrategyRollingUpdate is a native Deployment rolling update.
	RolloutStrategyRollingUpdate RolloutStrategy = "RollingUpdate"
	// RolloutStrategyCanary is an Argo Rollouts canary: the new version takes
	// a growing share of the Pods, step by step, and is aborted if analysis
	// fails. It needs Argo Rollouts in the cluster (ADR 0013).
	RolloutStrategyCanary RolloutStrategy = "Canary"
)

// +kubebuilder:validation:XValidation:rule="self.strategy == 'Canary' ? has(self.canary) : !has(self.canary)",message="canary is required with strategy Canary and allowed only with it"
type RolloutSpec struct {
	// +kubebuilder:default=RollingUpdate
	// +optional
	Strategy RolloutStrategy `json:"strategy,omitempty"`
	// +optional
	Canary *CanarySpec `json:"canary,omitempty"`
}

type CanarySpec struct {
	// Steps the canary through increasing weights, each held for its pause
	// before the next. After the last step the new version is promoted to
	// every Pod. Without traffic routing, a weight is a share of the Pods,
	// rounded to whole replicas.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=10
	// +listType=atomic
	Steps []CanaryStep `json:"steps"`
	// Analysis checks the canary Pods' request success rate throughout the
	// steps and aborts the rollout when it falls below the threshold.
	// +optional
	Analysis *CanaryAnalysis `json:"analysis,omitempty"`
}

type CanaryStep struct {
	// Percentage of the Pods running the new version during this step.
	// Weights must increase from step to step; 100 is implicit at the end.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=99
	Weight int32 `json:"weight"`
	// How long to hold this step. Timed pauses only: a canary never waits
	// for a manual promotion, because Git is the only way to change it.
	// +kubebuilder:validation:Minimum=30
	// +kubebuilder:validation:Maximum=3600
	PauseSeconds int32 `json:"pauseSeconds"`
}

type CanaryAnalysis struct {
	// Minimum percentage of the canary's requests answered without a 5xx
	// status. The application must serve the http_requests_total counter,
	// with a code label, on /metrics at its port.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100
	MinSuccessPercent int32 `json:"minSuccessPercent"`
}

type PlatformApplicationStatus struct {
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	ReadyReplicas      int32 `json:"readyReplicas,omitempty"`
	// URL is where the platform Gateway serves an exposed application.
	URL string `json:"url,omitempty"`
	// +optional
	Database *DatabaseStatus `json:"database,omitempty"`
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:validation:XValidation:rule="size(self.metadata.name) <= 63 && self.metadata.name.matches('^[a-z0-9]([-a-z0-9]*[a-z0-9])?$')",message="name must be a DNS label of at most 63 characters"
// +kubebuilder:validation:XValidation:rule="!has(self.spec.database) || (size(self.metadata.name) <= 47 && self.metadata.name.matches('^[a-z]'))",message="with a database, the name must start with a letter and be at most 47 characters"
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.spec.database) || has(self.spec.database)",message="database cannot be removed; delete the application to delete its database"
// +kubebuilder:resource:shortName=papp
// +kubebuilder:printcolumn:name="Ready",type=integer,JSONPath=`.status.readyReplicas`
// +kubebuilder:printcolumn:name="Image",type=string,JSONPath=`.spec.image`
// +kubebuilder:printcolumn:name="URL",type=string,JSONPath=`.status.url`,priority=1
type PlatformApplication struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              PlatformApplicationSpec   `json:"spec"`
	Status            PlatformApplicationStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type PlatformApplicationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []PlatformApplication `json:"items"`
}
