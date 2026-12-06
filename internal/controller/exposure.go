package controller

import (
	"fmt"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

// ExposureConfig is how this cluster publishes applications (ADR 0015).
type ExposureConfig struct {
	// Domain under which an application is published, as
	// <name>.<namespace>.<Domain>. Empty disables exposure.
	Domain string
	// Gateway is the platform Gateway every route attaches to. It has one
	// HTTPS listener per tenant, named after the tenant's namespace, that
	// accepts routes from that namespace only.
	Gateway types.NamespacedName
	// Available is set when the cluster serves HTTPRoute and Domain and
	// Gateway are configured.
	Available bool
}

// Hostname is the application's public hostname.
func (c ExposureConfig) Hostname(app *platform.PlatformApplication) string {
	return app.Name + "." + app.Namespace + "." + c.Domain
}

// URL is what status.url reports for an exposed application.
func (c ExposureConfig) URL(app *platform.PlatformApplication) string {
	return "https://" + c.Hostname(app) + "/"
}

// HTTPRoutesServed reports whether the cluster serves Gateway API's
// HTTPRoute kind.
func HTTPRoutesServed(mapper meta.RESTMapper) (bool, error) {
	_, err := mapper.RESTMapping(gatewayv1.SchemeGroupVersion.WithKind("HTTPRoute").GroupKind(), gatewayv1.SchemeGroupVersion.Version)
	if meta.IsNoMatchError(err) {
		return false, nil
	}
	return err == nil, err
}

// RolloutsGatewayPlugin is the Argo Rollouts traffic router plugin that sets
// the stable and canary weights on an exposed canary's HTTPRoute.
const RolloutsGatewayPlugin = "argoproj-labs/gatewayAPI"

// The Services an exposed canary's route sends to. Argo Rollouts adds the
// stable and canary ReplicaSets' pod-template hashes to their selectors.
func stableServiceName(app *platform.PlatformApplication) string { return app.Name + "-stable" }
func canaryServiceName(app *platform.PlatformApplication) string { return app.Name + "-canary" }

// mutateHTTPRoute sets the fields Aegis owns on route. Every field the API
// server would default is set explicitly, so a rerun changes nothing. For a
// canary, the route sends to the stable and canary Services and Aegis keeps
// whatever weights Argo Rollouts' plugin last set (stable 100, canary 0 on a
// new route): during a canary the plugin owns the weights, as the HPA owns
// the replica count.
func mutateHTTPRoute(route *gatewayv1.HTTPRoute, app *platform.PlatformApplication, cfg ExposureConfig) {
	if route.Labels == nil {
		route.Labels = map[string]string{}
	}
	route.Labels[platform.ApplicationLabel] = app.Name
	route.Spec.ParentRefs = []gatewayv1.ParentReference{{
		Group:       ptr.To(gatewayv1.Group(gatewayv1.GroupName)),
		Kind:        ptr.To(gatewayv1.Kind("Gateway")),
		Namespace:   ptr.To(gatewayv1.Namespace(cfg.Gateway.Namespace)),
		Name:        gatewayv1.ObjectName(cfg.Gateway.Name),
		SectionName: ptr.To(gatewayv1.SectionName(app.Namespace)),
	}}
	route.Spec.Hostnames = []gatewayv1.Hostname{gatewayv1.Hostname(cfg.Hostname(app))}

	previous := map[string]*int32{}
	for _, rule := range route.Spec.Rules {
		for _, b := range rule.BackendRefs {
			previous[string(b.Name)] = b.Weight
		}
	}
	backend := func(name string, weight int32) gatewayv1.HTTPBackendRef {
		if w, ok := previous[name]; ok && w != nil {
			weight = *w
		}
		return gatewayv1.HTTPBackendRef{BackendRef: gatewayv1.BackendRef{
			BackendObjectReference: gatewayv1.BackendObjectReference{
				Group: ptr.To(gatewayv1.Group("")),
				Kind:  ptr.To(gatewayv1.Kind("Service")),
				Name:  gatewayv1.ObjectName(name),
				Port:  ptr.To(gatewayv1.PortNumber(app.Spec.Port)),
			},
			Weight: ptr.To(weight),
		}}
	}
	backends := []gatewayv1.HTTPBackendRef{backend(app.Name, 1)}
	if app.Spec.CanarySpec() != nil {
		backends = []gatewayv1.HTTPBackendRef{backend(stableServiceName(app), 100), backend(canaryServiceName(app), 0)}
	}
	route.Spec.Rules = []gatewayv1.HTTPRouteRule{{
		Matches: []gatewayv1.HTTPRouteMatch{{Path: &gatewayv1.HTTPPathMatch{
			Type:  ptr.To(gatewayv1.PathMatchPathPrefix),
			Value: ptr.To("/"),
		}}},
		BackendRefs: backends,
	}}
}

// mutateCanaryService sets the fields Aegis owns on an exposed canary's
// stable or canary Service. Argo Rollouts adds the pod-template hash to the
// selector, so Aegis only makes sure its own key is there.
func mutateCanaryService(svc *corev1.Service, app *platform.PlatformApplication) {
	svc.Spec.Type = corev1.ServiceTypeClusterIP
	if svc.Spec.Selector == nil {
		svc.Spec.Selector = map[string]string{}
	}
	for k, v := range selectorLabels(app) {
		svc.Spec.Selector[k] = v
	}
	svc.Spec.Ports = []corev1.ServicePort{{
		Name:       portName,
		Port:       app.Spec.Port,
		TargetPort: intstr.FromString(portName),
		Protocol:   corev1.ProtocolTCP,
	}}
}

// routeReadiness reports whether the platform Gateway has accepted route for
// its current generation, with every backend resolved. ok is true when it
// has; otherwise r says why not.
func routeReadiness(route *gatewayv1.HTTPRoute, cfg ExposureConfig, section string) (r readiness, ok bool) {
	for _, parent := range route.Status.Parents {
		ref := parent.ParentRef
		if string(ref.Name) != cfg.Gateway.Name || ref.Namespace == nil || string(*ref.Namespace) != cfg.Gateway.Namespace ||
			ref.SectionName == nil || string(*ref.SectionName) != section {
			continue
		}
		accepted := meta.FindStatusCondition(parent.Conditions, string(gatewayv1.RouteConditionAccepted))
		resolved := meta.FindStatusCondition(parent.Conditions, string(gatewayv1.RouteConditionResolvedRefs))
		switch {
		case accepted == nil || accepted.ObservedGeneration < route.Generation:
		case accepted.Status == metav1.ConditionFalse:
			return notReady(platform.ReasonReconcileFailed, fmt.Sprintf("The Gateway did not accept the route: %s: %s", accepted.Reason, accepted.Message)), false
		case resolved != nil && resolved.ObservedGeneration >= route.Generation && resolved.Status == metav1.ConditionFalse:
			return notReady(platform.ReasonReconcileFailed, fmt.Sprintf("The Gateway cannot resolve the route's backends: %s: %s", resolved.Reason, resolved.Message)), false
		case accepted.Status == metav1.ConditionTrue:
			return readiness{}, true
		}
	}
	return notReady(platform.ReasonProgressing, "Waiting for the Gateway to accept the route"), false
}
