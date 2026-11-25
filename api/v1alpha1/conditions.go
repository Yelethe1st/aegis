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
