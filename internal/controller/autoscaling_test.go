package controller

import (
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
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

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
)

// envtest runs no HPA controller: specs change the workload's replica count
// themselves, as the autoscaler would through the scale subresource.
var _ = Describe("Autoscaling", func() {
	var key types.NamespacedName
	BeforeEach(func() {
		ns := fmt.Sprintf("envtest-autoscaling-%d", nsSeq.Add(1))
		Expect(k8sClient.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}})).To(Succeed())
		key = types.NamespacedName{Name: "orders", Namespace: ns}
	})

	newApp := func(autoscaling *platform.AutoscalingSpec, rollout *platform.RolloutSpec) *platform.PlatformApplication {
		return &platform.PlatformApplication{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
			Spec: platform.PlatformApplicationSpec{
				Image: "registry.example.com/orders:v1", Replicas: ptr.To[int32](1),
				Autoscaling: autoscaling, Rollout: rollout,
			},
		}
	}
	reconcile := func() {
		GinkgoHelper()
		r := &ApplicationReconciler{Client: k8sClient, Scheme: scheme.Scheme, Recorder: events.NewFakeRecorder(100), RolloutsAvailable: true}
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())
	}
	get := func(obj client.Object) {
		GinkgoHelper()
		Expect(k8sClient.Get(ctx, key, obj)).To(Succeed())
	}
	deployment := func() *appsv1.Deployment {
		GinkgoHelper()
		dep := &appsv1.Deployment{}
		get(dep)
		return dep
	}
	hpa := func() *autoscalingv2.HorizontalPodAutoscaler {
		GinkgoHelper()
		h := &autoscalingv2.HorizontalPodAutoscaler{}
		get(h)
		return h
	}
	// scaleDeployment stands in for the HorizontalPodAutoscaler.
	scaleDeployment := func(n int32) {
		GinkgoHelper()
		dep := deployment()
		dep.Spec.Replicas = ptr.To(n)
		Expect(k8sClient.Update(ctx, dep)).To(Succeed())
	}

	DescribeTable("the CRD rejects invalid bounds",
		func(spec *platform.AutoscalingSpec, want string) {
			err := k8sClient.Create(ctx, newApp(spec, nil))
			Expect(apierrors.IsInvalid(err)).To(BeTrue(), "err = %v; want Invalid", err)
			Expect(err.Error()).To(ContainSubstring(want))
		},
		Entry("min above max (CEL)", &platform.AutoscalingSpec{MinReplicas: 5, MaxReplicas: 4}, "minReplicas must not exceed maxReplicas"),
		Entry("max above 100", &platform.AutoscalingSpec{MaxReplicas: 101}, "spec.autoscaling.maxReplicas"),
		Entry("target above 100", &platform.AutoscalingSpec{MaxReplicas: 4, TargetCPUUtilizationPercentage: 101}, "spec.autoscaling.targetCPUUtilizationPercentage"),
	)

	It("applies the CRD defaults", func() {
		Expect(k8sClient.Create(ctx, newApp(&platform.AutoscalingSpec{MaxReplicas: 4}, nil))).To(Succeed())
		app := &platform.PlatformApplication{}
		get(app)
		Expect(*app.Spec.Autoscaling).To(Equal(platform.AutoscalingSpec{MinReplicas: 1, MaxReplicas: 4, TargetCPUUtilizationPercentage: 80}))
	})

	Context("with a Deployment", func() {
		BeforeEach(func() {
			Expect(k8sClient.Create(ctx, newApp(&platform.AutoscalingSpec{MinReplicas: 2, MaxReplicas: 6, TargetCPUUtilizationPercentage: 60}, nil))).To(Succeed())
			reconcile()
		})

		It("creates a controlled HPA for the Deployment, seeded with minReplicas", func() {
			app := &platform.PlatformApplication{}
			get(app)
			h := hpa()
			Expect(metav1.IsControlledBy(h, app)).To(BeTrue())
			Expect(h.Spec.ScaleTargetRef).To(Equal(autoscalingv2.CrossVersionObjectReference{APIVersion: "apps/v1", Kind: "Deployment", Name: key.Name}))
			Expect(h.Spec.MinReplicas).To(HaveValue(Equal(int32(2))))
			Expect(h.Spec.MaxReplicas).To(Equal(int32(6)))
			Expect(h.Spec.Metrics).To(HaveLen(1))
			Expect(h.Spec.Metrics[0].Resource.Name).To(Equal(corev1.ResourceCPU))
			Expect(h.Spec.Metrics[0].Resource.Target.AverageUtilization).To(HaveValue(Equal(int32(60))))
			// spec.replicas (1) is ignored while autoscaling is set.
			Expect(deployment().Spec.Replicas).To(HaveValue(Equal(int32(2))))
		})

		It("leaves the replica count the autoscaler chose, and changes nothing on a rerun", func() {
			scaleDeployment(5)
			objs := []client.Object{&appsv1.Deployment{}, &autoscalingv2.HorizontalPodAutoscaler{}, &corev1.Service{}}
			before := make([]string, len(objs))
			for i, obj := range objs {
				get(obj)
				before[i] = obj.GetResourceVersion()
			}
			reconcile()
			for i, obj := range objs {
				get(obj)
				Expect(obj.GetResourceVersion()).To(Equal(before[i]), "%T changed on rerun", obj)
			}
			Expect(deployment().Spec.Replicas).To(HaveValue(Equal(int32(5))))
		})

		It("is Ready when the autoscaler's replica count is available", func() {
			scaleDeployment(5)
			dep := deployment()
			dep.Status = appsv1.DeploymentStatus{ObservedGeneration: dep.Generation, Replicas: 5, UpdatedReplicas: 5, ReadyReplicas: 5, AvailableReplicas: 5}
			Expect(k8sClient.Status().Update(ctx, dep)).To(Succeed())
			reconcile()
			app := &platform.PlatformApplication{}
			get(app)
			c := meta.FindStatusCondition(app.Status.Conditions, platform.ConditionReady)
			Expect(c.Status).To(Equal(metav1.ConditionTrue), c.Message)
			Expect(app.Status.ReadyReplicas).To(Equal(int32(5)))
		})

		It("removes the HPA and restores spec.replicas when autoscaling is turned off", func() {
			scaleDeployment(5)
			app := &platform.PlatformApplication{}
			get(app)
			app.Spec.Autoscaling = nil
			app.Spec.Replicas = ptr.To[int32](3)
			Expect(k8sClient.Update(ctx, app)).To(Succeed())
			reconcile()
			Expect(apierrors.IsNotFound(k8sClient.Get(ctx, key, &autoscalingv2.HorizontalPodAutoscaler{}))).To(BeTrue())
			Expect(deployment().Spec.Replicas).To(HaveValue(Equal(int32(3))))
		})

		It("deletes the HPA before releasing the finalizer", func() {
			app := &platform.PlatformApplication{}
			get(app)
			Expect(k8sClient.Delete(ctx, app)).To(Succeed())
			Eventually(func() bool {
				reconcile()
				return apierrors.IsNotFound(k8sClient.Get(ctx, key, &platform.PlatformApplication{}))
			}).WithTimeout(5 * time.Second).Should(BeTrue())
			Expect(apierrors.IsNotFound(k8sClient.Get(ctx, key, &autoscalingv2.HorizontalPodAutoscaler{}))).To(BeTrue())
		})
	})

	It("scales a canary's Rollout and keeps the autoscaler's count", func() {
		canary := &platform.RolloutSpec{Strategy: platform.RolloutStrategyCanary, Canary: &platform.CanarySpec{Steps: []platform.CanaryStep{{Weight: 50, PauseSeconds: 30}}}}
		Expect(k8sClient.Create(ctx, newApp(&platform.AutoscalingSpec{MinReplicas: 2, MaxReplicas: 6}, canary))).To(Succeed())
		reconcile()
		Expect(hpa().Spec.ScaleTargetRef).To(Equal(autoscalingv2.CrossVersionObjectReference{APIVersion: "argoproj.io/v1alpha1", Kind: "Rollout", Name: key.Name}))
		ro := newRollout(key.Name, key.Namespace)
		get(ro)
		Expect(field(unstructured.NestedInt64(ro.Object, "spec", "replicas"))).To(Equal(int64(2)))

		Expect(unstructured.SetNestedField(ro.Object, int64(4), "spec", "replicas")).To(Succeed())
		Expect(k8sClient.Update(ctx, ro)).To(Succeed())
		reconcile()
		get(ro)
		Expect(field(unstructured.NestedInt64(ro.Object, "spec", "replicas"))).To(Equal(int64(4)))
	})
})
