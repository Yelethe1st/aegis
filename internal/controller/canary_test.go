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
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
)

// Canary specs run against the pinned Argo Rollouts Rollout CRD (see
// suite_test.go), so every Rollout Aegis writes passes its real schema.
var _ = Describe("Canary strategy", func() {
	var (
		ns  string
		key types.NamespacedName
	)
	BeforeEach(func() {
		ns = fmt.Sprintf("envtest-canary-%d", nsSeq.Add(1))
		Expect(k8sClient.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}})).To(Succeed())
		key = types.NamespacedName{Name: "payments", Namespace: ns}
	})

	canaryRollout := func() *platform.RolloutSpec {
		return &platform.RolloutSpec{
			Strategy: platform.RolloutStrategyCanary,
			Canary: &platform.CanarySpec{
				Steps:    []platform.CanaryStep{{Weight: 25, PauseSeconds: 60}, {Weight: 50, PauseSeconds: 30}},
				Analysis: &platform.CanaryAnalysis{MinSuccessPercent: 95},
			},
		}
	}
	newApp := func(rollout *platform.RolloutSpec) *platform.PlatformApplication {
		return &platform.PlatformApplication{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
			Spec:       platform.PlatformApplicationSpec{Image: "registry.example.com/payments:v1", Replicas: ptr.To[int32](4), Rollout: rollout},
		}
	}
	recorder := events.NewFakeRecorder(100)
	reconcileWith := func(rolloutsAvailable bool) {
		GinkgoHelper()
		r := &ApplicationReconciler{Client: k8sClient, Scheme: scheme.Scheme, Recorder: recorder, RolloutsAvailable: rolloutsAvailable}
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())
	}
	reconcile := func() { GinkgoHelper(); reconcileWith(true) }
	get := func(obj client.Object) {
		GinkgoHelper()
		Expect(k8sClient.Get(ctx, key, obj)).To(Succeed())
	}
	absent := func(obj client.Object) {
		GinkgoHelper()
		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, key, obj))).To(BeTrue(), "%T still present", obj)
	}
	rollout := func() *unstructured.Unstructured {
		GinkgoHelper()
		ro := newRollout(key.Name, key.Namespace)
		get(ro)
		return ro
	}
	ready := func() *metav1.Condition {
		GinkgoHelper()
		app := &platform.PlatformApplication{}
		get(app)
		c := meta.FindStatusCondition(app.Status.Conditions, platform.ConditionReady)
		Expect(c).NotTo(BeNil())
		Expect(c.ObservedGeneration).To(Equal(app.Generation))
		return c
	}
	// Stands in for the Argo Rollouts controller, which envtest does not run.
	setRolloutStatus := func(phase, message string, observedCurrent bool) {
		GinkgoHelper()
		ro := rollout()
		observed := fmt.Sprint(ro.GetGeneration())
		if !observedCurrent {
			observed = fmt.Sprint(ro.GetGeneration() - 1)
		}
		Expect(unstructured.SetNestedMap(ro.Object, map[string]any{
			"observedGeneration": observed, "phase": phase, "message": message, "availableReplicas": int64(4),
		}, "status")).To(Succeed())
		Expect(k8sClient.Status().Update(ctx, ro)).To(Succeed())
	}
	setDeploymentAvailable := func() {
		GinkgoHelper()
		dep := &appsv1.Deployment{}
		get(dep)
		dep.Status = appsv1.DeploymentStatus{ObservedGeneration: dep.Generation, Replicas: 4, UpdatedReplicas: 4, ReadyReplicas: 4, AvailableReplicas: 4}
		Expect(k8sClient.Status().Update(ctx, dep)).To(Succeed())
	}

	DescribeTable("the CRD rejects invalid canary settings",
		func(mutate func(*platform.RolloutSpec), want string) {
			r := canaryRollout()
			mutate(r)
			err := k8sClient.Create(ctx, newApp(r))
			Expect(apierrors.IsInvalid(err)).To(BeTrue(), "err = %v; want Invalid", err)
			Expect(err.Error()).To(ContainSubstring(want))
		},
		Entry("Canary without settings", func(r *platform.RolloutSpec) { r.Canary = nil }, "canary is required with strategy Canary"),
		Entry("settings without Canary", func(r *platform.RolloutSpec) { r.Strategy = platform.RolloutStrategyRollingUpdate }, "canary is required with strategy Canary and allowed only with it"),
		Entry("unknown strategy", func(r *platform.RolloutSpec) { r.Strategy = "BlueGreen" }, "spec.rollout.strategy"),
		Entry("weight 100", func(r *platform.RolloutSpec) { r.Canary.Steps[0].Weight = 100 }, "weight"),
		Entry("short pause", func(r *platform.RolloutSpec) { r.Canary.Steps[0].PauseSeconds = 10 }, "pauseSeconds"),
		Entry("no steps", func(r *platform.RolloutSpec) { r.Canary.Steps = nil }, "steps"),
		Entry("success above 100%", func(r *platform.RolloutSpec) { r.Canary.Analysis.MinSuccessPercent = 101 }, "minSuccessPercent"),
	)

	It("defaults the strategy to RollingUpdate", func() {
		Expect(k8sClient.Create(ctx, newApp(&platform.RolloutSpec{}))).To(Succeed())
		app := &platform.PlatformApplication{}
		get(app)
		Expect(app.Spec.Rollout.Strategy).To(Equal(platform.RolloutStrategyRollingUpdate))
	})

	It("reports InvalidSpec for weights that do not increase", func() {
		r := canaryRollout()
		r.Canary.Steps[1].Weight = 25
		Expect(k8sClient.Create(ctx, newApp(r))).To(Succeed())
		reconcile()
		c := ready()
		Expect(c.Reason).To(Equal(platform.ReasonInvalidSpec))
		Expect(c.Message).To(ContainSubstring("greater than the previous step"))
		absent(newRollout(key.Name, key.Namespace))
	})

	Context("an application created with the Canary strategy", func() {
		BeforeEach(func() {
			Expect(k8sClient.Create(ctx, newApp(canaryRollout()))).To(Succeed())
			reconcile()
		})

		It("creates a controlled Rollout and Service and no Deployment", func() {
			app := &platform.PlatformApplication{}
			get(app)
			ro, svc := rollout(), &corev1.Service{}
			get(svc)
			for _, obj := range []client.Object{ro, svc} {
				ref := metav1.GetControllerOf(obj)
				Expect(ref).NotTo(BeNil(), "%T has no controller reference", obj)
				Expect(ref.UID).To(Equal(app.UID))
			}
			absent(&appsv1.Deployment{})
			Expect(svc.Spec.Selector).To(Equal(map[string]string{platform.ApplicationLabel: key.Name}))
		})

		It("renders the steps, analysis and abort-on-deadline", func() {
			ro := rollout()
			Expect(field(unstructured.NestedInt64(ro.Object, "spec", "replicas"))).To(Equal(int64(4)))
			Expect(field(unstructured.NestedBool(ro.Object, "spec", "progressDeadlineAbort"))).To(BeTrue())
			gate := map[string]any{"analysis": map[string]any{
				"templates": []any{map[string]any{"templateName": AnalysisTemplateName, "clusterScope": true}},
				"args": []any{
					map[string]any{"name": "namespace", "value": ns},
					map[string]any{"name": "application", "value": key.Name},
					map[string]any{"name": "canary-hash", "valueFrom": map[string]any{"podTemplateHashValue": "Latest"}},
					map[string]any{"name": "min-success-ratio", "value": "0.95"},
				},
			}}
			steps, _, _ := unstructured.NestedSlice(ro.Object, "spec", "strategy", "canary", "steps")
			Expect(steps).To(Equal([]any{
				map[string]any{"setWeight": int64(25)}, map[string]any{"pause": map[string]any{"duration": "60s"}}, gate,
				map[string]any{"setWeight": int64(50)}, map[string]any{"pause": map[string]any{"duration": "30s"}}, gate,
			}))
			_, found, _ := unstructured.NestedMap(ro.Object, "spec", "strategy", "canary", "analysis")
			Expect(found).To(BeFalse(), "no background analysis")
		})

		It("renders pauses only when the canary has no analysis", func() {
			app := &platform.PlatformApplication{}
			get(app)
			app.Spec.Rollout.Canary.Analysis = nil
			Expect(k8sClient.Update(ctx, app)).To(Succeed())
			reconcile()
			ro := rollout()
			steps, _, _ := unstructured.NestedSlice(ro.Object, "spec", "strategy", "canary", "steps")
			Expect(steps).To(HaveLen(4))
			Expect(field(unstructured.NestedStringMap(ro.Object, "spec", "template", "metadata", "labels"))).
				NotTo(HaveKey(platform.MetricsLabel), "no metrics scrape without analysis")
		})

		It("runs the same restricted Pod as a Deployment, opted into the metrics scrape", func() {
			ro := rollout()
			tmpl, _, _ := unstructured.NestedMap(ro.Object, "spec", "template")
			var pod corev1.PodTemplateSpec
			Expect(runtime.DefaultUnstructuredConverter.FromUnstructured(tmpl, &pod)).To(Succeed())
			Expect(pod.Labels).To(Equal(map[string]string{platform.ApplicationLabel: key.Name, platform.MetricsLabel: platform.MetricsLabelEnabled}))
			Expect(pod.Spec.AutomountServiceAccountToken).To(HaveValue(BeFalse()))
			Expect(pod.Spec.SecurityContext.RunAsNonRoot).To(HaveValue(BeTrue()))
			Expect(pod.Spec.SecurityContext.RunAsUser).To(HaveValue(Equal(int64(10001))))
			Expect(pod.Spec.SecurityContext.RunAsGroup).To(HaveValue(Equal(int64(10001))))
			Expect(pod.Spec.SecurityContext.SeccompProfile.Type).To(Equal(corev1.SeccompProfileTypeRuntimeDefault))
			sc := pod.Spec.Containers[0].SecurityContext
			Expect(sc.ReadOnlyRootFilesystem).To(HaveValue(BeTrue()))
			Expect(sc.AllowPrivilegeEscalation).To(HaveValue(BeFalse()))
			Expect(sc.Capabilities.Drop).To(ConsistOf(corev1.Capability("ALL")))
			Expect(pod.Spec.Containers[0].Resources.Requests.Cpu().String()).To(Equal("100m"))
			Expect(pod.Spec.Containers[0].Lifecycle.PreStop.Sleep).To(HaveValue(Equal(corev1.SleepAction{Seconds: 5})))
		})

		It("makes no changes on a second reconcile", func() {
			objs := []client.Object{&platform.PlatformApplication{}, newRollout(key.Name, key.Namespace), &corev1.Service{}}
			before := make([]string, len(objs))
			for i, obj := range objs {
				get(obj)
				before[i] = obj.GetResourceVersion()
			}
			reconcile()
			for i, obj := range objs {
				get(obj)
				Expect(obj.GetResourceVersion()).To(Equal(before[i]), "%T changed on second reconcile", obj)
			}
		})

		DescribeTable("maps the Rollout's phase to Ready",
			func(phase string, observedCurrent bool, status metav1.ConditionStatus, reason, message string) {
				setRolloutStatus(phase, "RolloutAborted: metric \"success-rate\" assessed Failed", observedCurrent)
				reconcile()
				c := ready()
				Expect(c.Status).To(Equal(status))
				Expect(c.Reason).To(Equal(reason))
				Expect(c.Message).To(ContainSubstring(message))
			},
			Entry("Healthy", "Healthy", true, metav1.ConditionTrue, platform.ReasonAvailable, "Desired replicas are available"),
			Entry("Healthy for an older generation", "Healthy", false, metav1.ConditionFalse, platform.ReasonProgressing, "observe the current Rollout"),
			Entry("Progressing", "Progressing", true, metav1.ConditionFalse, platform.ReasonProgressing, "Canary rollout in progress"),
			Entry("Paused", "Paused", true, metav1.ConditionFalse, platform.ReasonProgressing, "Canary paused"),
			Entry("Degraded (aborted)", "Degraded", true, metav1.ConditionFalse, platform.ReasonRolloutFailed, `Canary rollout failed: RolloutAborted: metric "success-rate" assessed Failed`),
		)

		It("reports ready replicas from the Rollout", func() {
			setRolloutStatus("Healthy", "", true)
			reconcile()
			app := &platform.PlatformApplication{}
			get(app)
			Expect(app.Status.ReadyReplicas).To(Equal(int32(4)))
		})

		It("switches to a Deployment, keeping the Rollout until the Deployment is ready", func() {
			setRolloutStatus("Healthy", "", true)
			reconcile()
			app := &platform.PlatformApplication{}
			get(app)
			app.Spec.Rollout = nil
			Expect(k8sClient.Update(ctx, app)).To(Succeed())

			reconcile()
			get(&appsv1.Deployment{})
			rollout() // still serving
			c := ready()
			Expect(c.Reason).To(Equal(platform.ReasonProgressing))
			Expect(c.Message).To(ContainSubstring("the previous Rollout keeps serving"))

			setDeploymentAvailable()
			reconcile()
			absent(newRollout(key.Name, key.Namespace))
			reconcile()
			Expect(ready().Status).To(Equal(metav1.ConditionTrue))
		})

		It("deletes the Rollout before releasing the finalizer", func() {
			app := &platform.PlatformApplication{}
			get(app)
			Expect(k8sClient.Delete(ctx, app)).To(Succeed())
			Eventually(func() bool {
				reconcile()
				return apierrors.IsNotFound(k8sClient.Get(ctx, key, &platform.PlatformApplication{}))
			}).WithTimeout(5 * time.Second).Should(BeTrue())
			absent(newRollout(key.Name, key.Namespace))
			absent(&corev1.Service{})
		})
	})

	It("switches a rolling update to a canary, keeping the Deployment until the Rollout is ready", func() {
		Expect(k8sClient.Create(ctx, newApp(nil))).To(Succeed())
		reconcile()
		setDeploymentAvailable()
		reconcile()
		Expect(ready().Status).To(Equal(metav1.ConditionTrue))

		app := &platform.PlatformApplication{}
		get(app)
		app.Spec.Rollout = canaryRollout()
		Expect(k8sClient.Update(ctx, app)).To(Succeed())
		reconcile()
		rollout()
		get(&appsv1.Deployment{}) // still serving
		Expect(ready().Message).To(ContainSubstring("the previous Deployment keeps serving"))

		setRolloutStatus("Healthy", "", true)
		reconcile()
		c := ready()
		Expect(c.Status).To(Equal(metav1.ConditionFalse), "not ready until the old workload is gone")
		Expect(c.Message).To(ContainSubstring("Removing the previous Deployment"))
		absent(&appsv1.Deployment{})
		reconcile()
		Expect(ready().Status).To(Equal(metav1.ConditionTrue))
	})

	It("leaves a foreign Rollout with the application's name untouched", func() {
		foreign := newRollout(key.Name, key.Namespace)
		Expect(unstructured.SetNestedField(foreign.Object, map[string]any{
			"selector": map[string]any{"matchLabels": map[string]any{"app": "foreign"}},
			"template": map[string]any{
				"metadata": map[string]any{"labels": map[string]any{"app": "foreign"}},
				"spec":     map[string]any{"containers": []any{map[string]any{"name": "c", "image": "foreign:v1"}}},
			},
		}, "spec")).To(Succeed())
		Expect(k8sClient.Create(ctx, foreign)).To(Succeed())
		Expect(k8sClient.Create(ctx, newApp(canaryRollout()))).To(Succeed())

		r := &ApplicationReconciler{Client: k8sClient, Scheme: scheme.Scheme, Recorder: recorder, RolloutsAvailable: true}
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		Expect(err).To(MatchError(ContainSubstring("refusing to adopt")))
		Expect(ready().Reason).To(Equal(platform.ReasonReconcileFailed))
		ro := rollout()
		Expect(ro.GetOwnerReferences()).To(BeEmpty())
		Expect(field(unstructured.NestedString(ro.Object, "spec", "template", "metadata", "labels", "app"))).To(Equal("foreign"))
	})

	It("reports that Argo Rollouts is missing instead of falling back to a Deployment", func() {
		Expect(k8sClient.Create(ctx, newApp(canaryRollout()))).To(Succeed())
		reconcileWith(false)
		c := ready()
		Expect(c.Reason).To(Equal(platform.ReasonReconcileFailed))
		Expect(c.Message).To(ContainSubstring("needs Argo Rollouts"))
		absent(&appsv1.Deployment{})
		absent(newRollout(key.Name, key.Namespace))
	})
})

// field unwraps an unstructured.Nested* lookup that must find its field.
func field[T any](v T, found bool, err error) T {
	GinkgoHelper()
	Expect(err).NotTo(HaveOccurred())
	Expect(found).To(BeTrue(), "field not found")
	return v
}
