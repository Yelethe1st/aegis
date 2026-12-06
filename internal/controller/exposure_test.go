package controller

import (
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
)

// Exposure specs run against Gateway API's standard-channel HTTPRoute CRD
// (see suite_test.go). envtest runs no Gateway controller: specs write the
// route's status themselves, as Envoy Gateway would.
var _ = Describe("Exposure", func() {
	var (
		ns  string
		key types.NamespacedName
	)
	cfg := ExposureConfig{Domain: "apps.example.test", Gateway: types.NamespacedName{Namespace: "aegis-gateway", Name: "aegis"}, Available: true}
	BeforeEach(func() {
		ns = fmt.Sprintf("envtest-exposure-%d", nsSeq.Add(1))
		Expect(k8sClient.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}})).To(Succeed())
		key = types.NamespacedName{Name: "shop", Namespace: ns}
	})

	canary := func() *platform.RolloutSpec {
		return &platform.RolloutSpec{Strategy: platform.RolloutStrategyCanary, Canary: &platform.CanarySpec{Steps: []platform.CanaryStep{{Weight: 10, PauseSeconds: 60}}}}
	}
	newApp := func(rollout *platform.RolloutSpec) *platform.PlatformApplication {
		return &platform.PlatformApplication{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
			Spec: platform.PlatformApplicationSpec{
				Image: "registry.example.com/shop:v1", Replicas: ptr.To[int32](2),
				Exposure: &platform.ExposureSpec{Enabled: true}, Rollout: rollout,
			},
		}
	}
	reconcileWith := func(c ExposureConfig) {
		GinkgoHelper()
		r := &ApplicationReconciler{Client: k8sClient, Scheme: scheme.Scheme, Recorder: events.NewFakeRecorder(100), RolloutsAvailable: true, Exposure: c}
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())
	}
	reconcile := func() { GinkgoHelper(); reconcileWith(cfg) }
	get := func(obj client.Object, name string) {
		GinkgoHelper()
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, obj)).To(Succeed())
	}
	absent := func(obj client.Object, name string) {
		GinkgoHelper()
		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, obj))).To(BeTrue(), "%T %s still present", obj, name)
	}
	route := func() *gatewayv1.HTTPRoute {
		GinkgoHelper()
		r := &gatewayv1.HTTPRoute{}
		get(r, key.Name)
		return r
	}
	application := func() (*platform.PlatformApplication, *metav1.Condition) {
		GinkgoHelper()
		app := &platform.PlatformApplication{}
		get(app, key.Name)
		return app, meta.FindStatusCondition(app.Status.Conditions, platform.ConditionReady)
	}
	weights := func() map[string]int32 {
		GinkgoHelper()
		w := map[string]int32{}
		for _, b := range route().Spec.Rules[0].BackendRefs {
			w[string(b.Name)] = *b.Weight
		}
		return w
	}
	// setAccepted stands in for Envoy Gateway's status on the route.
	setAccepted := func(status metav1.ConditionStatus, reason string) {
		GinkgoHelper()
		r := route()
		cond := func(t string, s metav1.ConditionStatus, why string) metav1.Condition {
			return metav1.Condition{Type: t, Status: s, Reason: why, Message: "set by the test", ObservedGeneration: r.Generation, LastTransitionTime: metav1.Now()}
		}
		r.Status.Parents = []gatewayv1.RouteParentStatus{{
			ParentRef:      r.Spec.ParentRefs[0],
			ControllerName: "gateway.envoyproxy.io/gatewayclass-controller",
			Conditions: []metav1.Condition{
				cond(string(gatewayv1.RouteConditionAccepted), status, reason),
				cond(string(gatewayv1.RouteConditionResolvedRefs), metav1.ConditionTrue, string(gatewayv1.RouteReasonResolvedRefs)),
			},
		}}
		Expect(k8sClient.Status().Update(ctx, r)).To(Succeed())
	}
	setDeploymentAvailable := func() {
		GinkgoHelper()
		dep := &appsv1.Deployment{}
		get(dep, key.Name)
		dep.Status = appsv1.DeploymentStatus{ObservedGeneration: dep.Generation, Replicas: 2, UpdatedReplicas: 2, ReadyReplicas: 2, AvailableReplicas: 2}
		Expect(k8sClient.Status().Update(ctx, dep)).To(Succeed())
	}

	Context("a rolling-update application", func() {
		BeforeEach(func() {
			Expect(k8sClient.Create(ctx, newApp(nil))).To(Succeed())
			reconcile()
		})

		It("creates a controlled HTTPRoute on its tenant's listener and reports the URL", func() {
			app, _ := application()
			r := route()
			Expect(metav1.IsControlledBy(r, app)).To(BeTrue())
			Expect(r.Spec.ParentRefs).To(HaveLen(1))
			p := r.Spec.ParentRefs[0]
			Expect([]string{string(*p.Namespace), string(p.Name), string(*p.SectionName)}).To(Equal([]string{"aegis-gateway", "aegis", ns}))
			Expect(r.Spec.Hostnames).To(Equal([]gatewayv1.Hostname{gatewayv1.Hostname("shop." + ns + ".apps.example.test")}))
			Expect(weights()).To(Equal(map[string]int32{"shop": 1}))
			Expect(*r.Spec.Rules[0].BackendRefs[0].Port).To(Equal(gatewayv1.PortNumber(8080)))
			Expect(app.Status.URL).To(Equal("https://shop." + ns + ".apps.example.test/"))
		})

		It("makes no changes on a second reconcile", func() {
			before := route().ResourceVersion
			reconcile()
			Expect(route().ResourceVersion).To(Equal(before))
		})

		It("is Ready only once the Gateway has accepted the route", func() {
			setDeploymentAvailable()
			reconcile()
			_, c := application()
			Expect([]string{string(c.Status), c.Reason}).To(Equal([]string{"False", platform.ReasonProgressing}))
			Expect(c.Message).To(ContainSubstring("Waiting for the Gateway to accept the route"))

			setAccepted(metav1.ConditionTrue, string(gatewayv1.RouteReasonAccepted))
			reconcile()
			_, c = application()
			Expect(c.Status).To(Equal(metav1.ConditionTrue), c.Message)
		})

		It("reports ReconcileFailed when the Gateway rejects the route", func() {
			setDeploymentAvailable()
			setAccepted(metav1.ConditionFalse, string(gatewayv1.RouteReasonNotAllowedByListeners))
			reconcile()
			_, c := application()
			Expect(c.Reason).To(Equal(platform.ReasonReconcileFailed))
			Expect(c.Message).To(ContainSubstring("NotAllowedByListeners"))
		})

		It("removes the route and clears the URL when exposure is turned off", func() {
			app, _ := application()
			app.Spec.Exposure = nil
			Expect(k8sClient.Update(ctx, app)).To(Succeed())
			reconcile()
			absent(&gatewayv1.HTTPRoute{}, key.Name)
			app, _ = application()
			Expect(app.Status.URL).To(BeEmpty())
		})

		It("deletes the route before releasing the finalizer", func() {
			app, _ := application()
			Expect(k8sClient.Delete(ctx, app)).To(Succeed())
			Eventually(func() bool {
				reconcile()
				return apierrors.IsNotFound(k8sClient.Get(ctx, key, &platform.PlatformApplication{}))
			}).WithTimeout(5 * time.Second).Should(BeTrue())
			absent(&gatewayv1.HTTPRoute{}, key.Name)
		})
	})

	Context("a canary", func() {
		BeforeEach(func() {
			Expect(k8sClient.Create(ctx, newApp(canary()))).To(Succeed())
			reconcile()
		})

		It("routes to stable and canary Services, all traffic to stable at first", func() {
			Expect(weights()).To(Equal(map[string]int32{"shop-stable": 100, "shop-canary": 0}))
			for _, name := range []string{"shop-stable", "shop-canary"} {
				svc := &corev1.Service{}
				get(svc, name)
				Expect(svc.Spec.Selector).To(Equal(map[string]string{platform.ApplicationLabel: "shop"}))
			}
		})

		It("hands the weights to Argo Rollouts' Gateway API plugin", func() {
			ro := newRollout(key.Name, ns)
			get(ro, key.Name)
			c, _, _ := unstructured.NestedMap(ro.Object, "spec", "strategy", "canary")
			Expect(c).To(HaveKeyWithValue("stableService", "shop-stable"))
			Expect(c).To(HaveKeyWithValue("canaryService", "shop-canary"))
			Expect(c).To(HaveKeyWithValue("trafficRouting", map[string]any{"plugins": map[string]any{
				RolloutsGatewayPlugin: map[string]any{"httpRoute": "shop", "namespace": ns},
			}}))
		})

		It("keeps the weights and selectors Argo Rollouts set", func() {
			r := route()
			r.Spec.Rules[0].BackendRefs[0].Weight = ptr.To[int32](90)
			r.Spec.Rules[0].BackendRefs[1].Weight = ptr.To[int32](10)
			Expect(k8sClient.Update(ctx, r)).To(Succeed())
			stable := &corev1.Service{}
			get(stable, "shop-stable")
			stable.Spec.Selector["rollouts-pod-template-hash"] = "abc123"
			Expect(k8sClient.Update(ctx, stable)).To(Succeed())

			reconcile()
			Expect(weights()).To(Equal(map[string]int32{"shop-stable": 90, "shop-canary": 10}))
			get(stable, "shop-stable")
			Expect(stable.Spec.Selector).To(HaveKeyWithValue("rollouts-pod-template-hash", "abc123"))
		})

		It("removes the stable and canary Services when the canary is no longer exposed", func() {
			app, _ := application()
			app.Spec.Exposure = nil
			Expect(k8sClient.Update(ctx, app)).To(Succeed())
			reconcile()
			absent(&corev1.Service{}, "shop-stable")
			absent(&corev1.Service{}, "shop-canary")
			ro := newRollout(key.Name, ns)
			get(ro, key.Name)
			_, found, _ := unstructured.NestedFieldNoCopy(ro.Object, "spec", "strategy", "canary", "trafficRouting")
			Expect(found).To(BeFalse(), "an unexposed canary has no traffic routing")
		})
	})

	It("reports that exposure is unavailable instead of creating a route", func() {
		Expect(k8sClient.Create(ctx, newApp(nil))).To(Succeed())
		reconcileWith(ExposureConfig{})
		_, c := application()
		Expect(c.Reason).To(Equal(platform.ReasonReconcileFailed))
		Expect(c.Message).To(ContainSubstring("Exposure needs Gateway API"))
		absent(&gatewayv1.HTTPRoute{}, key.Name)
		absent(&appsv1.Deployment{}, key.Name)
	})
})
