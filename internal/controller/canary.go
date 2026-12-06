package controller

import (
	"fmt"
	"strconv"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/utils/ptr"
)

// RolloutGVK is the Argo Rollouts kind Aegis generates for the Canary
// strategy. Aegis has no Go dependency on Argo Rollouts: the Rollout is
// handled as unstructured content, and the envtest suite checks what Aegis
// writes against the pinned release's CRD (ADR 0013).
var RolloutGVK = schema.GroupVersionKind{Group: "argoproj.io", Version: "v1alpha1", Kind: "Rollout"}

// AnalysisTemplateName is the platform's ClusterAnalysisTemplate
// (config/delivery) that gates each step of a canary with analysis.
const AnalysisTemplateName = "aegis-success-rate"

// Rollout phases, from Argo Rollouts' RolloutPhase.
const (
	rolloutPhaseHealthy  = "Healthy"
	rolloutPhaseDegraded = "Degraded"
	rolloutPhasePaused   = "Paused"
)

func newRollout(name, namespace string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(RolloutGVK)
	u.SetName(name)
	u.SetNamespace(namespace)
	return u
}

// RolloutsServed reports whether the cluster serves the Rollout kind, i.e.
// whether Argo Rollouts' CRD is installed.
func RolloutsServed(mapper meta.RESTMapper) (bool, error) {
	_, err := mapper.RESTMapping(RolloutGVK.GroupKind(), RolloutGVK.Version)
	if meta.IsNoMatchError(err) {
		return false, nil
	}
	return err == nil, err
}

// mutateRollout sets the Rollout's spec from app, with Gateway traffic
// routing when routed, which must already be
// defaulted, validated and use the Canary strategy. Aegis owns the whole
// spec: the Rollout CRD sets no defaults Aegis would overwrite, so writing it
// whole is stable across reconciles (the envtest suite checks this).
func mutateRollout(ro *unstructured.Unstructured, app *platform.PlatformApplication, routed bool) error {
	labels := ro.GetLabels()
	if labels == nil {
		labels = map[string]string{}
	}
	labels[platform.ApplicationLabel] = app.Name
	ro.SetLabels(labels)

	template := podTemplate(app)
	tmpl, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&template)
	if err != nil {
		return err
	}
	// A zero metav1.Time converts to null, which the API server drops.
	unstructured.RemoveNestedField(tmpl, "metadata", "creationTimestamp")

	c := app.Spec.CanarySpec()
	var analysis map[string]any
	if c.Analysis != nil {
		analysis = map[string]any{"analysis": map[string]any{
			"templates": []any{map[string]any{"templateName": AnalysisTemplateName, "clusterScope": true}},
			"args": []any{
				// Literal values: tenants cannot edit the Rollout (they have
				// read access only), so the query stays in their namespace.
				map[string]any{"name": "namespace", "value": app.Namespace},
				map[string]any{"name": "application", "value": app.Name},
				map[string]any{"name": "canary-hash", "valueFrom": map[string]any{"podTemplateHashValue": "Latest"}},
				map[string]any{"name": "min-success-ratio", "value": successRatio(c.Analysis.MinSuccessPercent)},
			},
		}}
	}
	// Each step sets its weight and holds it for the pause. With analysis,
	// an inline analysis step then measures what the canary served during
	// the pause and blocks the next weight until it passes, or aborts the
	// rollout. A gate per step, rather than background analysis, means no
	// weight increase or promotion happens without a passing measurement.
	steps := make([]any, 0, 3*len(c.Steps))
	for _, s := range c.Steps {
		steps = append(steps,
			map[string]any{"setWeight": int64(s.Weight)},
			map[string]any{"pause": map[string]any{"duration": fmt.Sprintf("%ds", s.PauseSeconds)}},
		)
		if analysis != nil {
			steps = append(steps, analysis)
		}
	}
	canary := map[string]any{"steps": steps}
	if routed {
		// An exposed canary splits requests at the Gateway: Argo Rollouts'
		// Gateway API plugin sets the stable and canary weights on the
		// application's HTTPRoute, and points the two Services at the
		// stable and canary Pods.
		canary["stableService"] = stableServiceName(app)
		canary["canaryService"] = canaryServiceName(app)
		canary["trafficRouting"] = map[string]any{"plugins": map[string]any{
			RolloutsGatewayPlugin: map[string]any{"httpRoute": app.Name, "namespace": app.Namespace},
		}}
	}
	selector := map[string]any{}
	for k, v := range selectorLabels(app) {
		selector[k] = v
	}
	var current *int32
	if n, found, err := unstructured.NestedInt64(ro.Object, "spec", "replicas"); err == nil && found {
		current = ptr.To(int32(n))
	}
	spec := map[string]any{
		"replicas": int64(*workloadReplicas(app, current)),
		"selector": map[string]any{"matchLabels": selector},
		"template": tmpl,
		// A canary whose Pods never become available is aborted back to the
		// stable version at the deadline instead of hanging half rolled out.
		"progressDeadlineAbort": true,
		"strategy":              map[string]any{"canary": canary},
	}
	return unstructured.SetNestedField(ro.Object, spec, "spec")
}

// successRatio formats a percentage as the ratio the analysis query compares
// against, e.g. 95 as "0.95".
func successRatio(percent int32) string {
	return strconv.FormatFloat(float64(percent)/100, 'f', -1, 64)
}

// rolloutReadiness maps the Rollout's phase to Aegis's Ready condition and
// returns its available replicas. As with a Deployment, a status that lags
// the spec is never ready; Argo Rollouts records observedGeneration as a
// string.
func rolloutReadiness(ro *unstructured.Unstructured) (readiness, int32) {
	observed, _, _ := unstructured.NestedString(ro.Object, "status", "observedGeneration")
	phase, _, _ := unstructured.NestedString(ro.Object, "status", "phase")
	message, _, _ := unstructured.NestedString(ro.Object, "status", "message")
	available, _, _ := unstructured.NestedInt64(ro.Object, "status", "availableReplicas")
	if observed != strconv.FormatInt(ro.GetGeneration(), 10) {
		return notReady(platform.ReasonProgressing, "Waiting for Argo Rollouts to observe the current Rollout"), int32(available)
	}
	detail := ""
	if message != "" {
		detail = ": " + message
	}
	switch phase {
	case rolloutPhaseHealthy:
		return readiness{status: metav1.ConditionTrue, reason: platform.ReasonAvailable, message: "Desired replicas are available"}, int32(available)
	case rolloutPhaseDegraded:
		// Aborted (failed analysis or progress deadline) or misconfigured:
		// the stable version keeps serving, but the spec is not running.
		return notReady(platform.ReasonRolloutFailed, "Canary rollout failed"+detail), int32(available)
	case rolloutPhasePaused:
		return notReady(platform.ReasonProgressing, "Canary paused at a step"+detail), int32(available)
	default:
		return notReady(platform.ReasonProgressing, "Canary rollout in progress"+detail), int32(available)
	}
}
