package v1alpha1

// Condition types and reasons reported on PlatformApplication status. These
// strings are part of the API contract: the Argo CD health check
// (deploy/argocd/health.lua) and `aegisctl status` depend on them.
const (
	ConditionReady = "Ready"

	ReasonAvailable       = "Available"
	ReasonProgressing     = "Progressing"
	ReasonInvalidSpec     = "InvalidSpec"
	ReasonReconcileFailed = "ReconcileFailed"
	ReasonRolloutFailed   = "RolloutFailed"
)

// Event reasons and actions the controller records in events.k8s.io/v1
// Events. Ready-condition transitions reuse the condition reasons above.
const (
	EventReasonCreated = "Created"
	EventReasonUpdated = "Updated"

	EventActionCreate    = "Create"
	EventActionUpdate    = "Update"
	EventActionReconcile = "Reconcile"
)

// ApplicationLabel is set to the application's name on the Deployment and its
// Pods, and selects them for the Service; `aegisctl status --diagnose` uses it
// to find the Pods.
const ApplicationLabel = GroupName + "/application"

// TenantLabel marks a namespace as an Aegis tenant; its value is the team.
// The admission policies in config/policies select namespaces by it.
const TenantLabel = GroupName + "/tenant"

// CleanupFinalizer blocks deletion of a PlatformApplication until its owned
// resources are gone.
const CleanupFinalizer = GroupName + "/cleanup"
