package controller

import (
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
)

var nsSeq atomic.Int64

var _ = Describe("PlatformApplication Controller", func() {
	var (
		ns  string
		key types.NamespacedName
	)

	// envtest has no namespace controller, so namespaces are never removed;
	// a fresh one per spec keeps specs independent.
	BeforeEach(func() {
		ns = fmt.Sprintf("envtest-%d", nsSeq.Add(1))
		Expect(k8sClient.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}})).To(Succeed())
		key = types.NamespacedName{Name: "payments", Namespace: ns}
	})

	newApp := func() *platform.PlatformApplication {
		return &platform.PlatformApplication{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
			Spec:       platform.PlatformApplicationSpec{Image: "registry.example.com/payments:v1"},
		}
	}
	reconcileWith := func(rolloutsAvailable bool) error {
		r := &ApplicationReconciler{Client: k8sClient, Scheme: scheme.Scheme, Recorder: events.NewFakeRecorder(100), RolloutsAvailable: rolloutsAvailable}
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		return err
	}
	// The suite installs the Rollout CRD, as the lab does.
	reconcileApp := func() error { return reconcileWith(true) }
	get := func(obj client.Object) {
		GinkgoHelper()
		Expect(k8sClient.Get(ctx, key, obj)).To(Succeed())
	}
	ready := func() (*platform.PlatformApplication, *metav1.Condition) {
		GinkgoHelper()
		app := &platform.PlatformApplication{}
		get(app)
		c := meta.FindStatusCondition(app.Status.Conditions, platform.ConditionReady)
		Expect(c).NotTo(BeNil(), "no %s condition", platform.ConditionReady)
		return app, c
	}
	// Stands in for the Deployment controller, which envtest does not run.
	setDeploymentStatus := func(mutate func(*appsv1.Deployment)) {
		GinkgoHelper()
		dep := &appsv1.Deployment{}
		get(dep)
		mutate(dep)
		Expect(k8sClient.Status().Update(ctx, dep)).To(Succeed())
	}

	Context("API server schema", func() {
		It("applies CRD defaults, leaving resource defaults to the controller", func() {
			Expect(k8sClient.Create(ctx, newApp())).To(Succeed())
			app := &platform.PlatformApplication{}
			get(app)
			Expect(app.Spec.Port).To(Equal(int32(8080)))
			Expect(app.Spec.Replicas).To(HaveValue(Equal(int32(1))))
			// Resource defaults live in Go (Default()), not the CRD schema.
			Expect(app.Spec.Resources.Requests).To(BeEmpty())

			Expect(reconcileApp()).To(Succeed())
			dep := &appsv1.Deployment{}
			get(dep)
			Expect(dep.Spec.Template.Spec.Containers[0].Resources.Requests.Cpu().String()).To(Equal("100m"))
		})

		DescribeTable("rejects invalid specs",
			func(mutate func(*platform.PlatformApplication), want string) {
				app := newApp()
				mutate(app)
				err := k8sClient.Create(ctx, app)
				Expect(apierrors.IsInvalid(err)).To(BeTrue(), "err = %v; want Invalid", err)
				Expect(err.Error()).To(ContainSubstring(want))
			},
			Entry("empty image", func(a *platform.PlatformApplication) { a.Spec.Image = "" }, "spec.image"),
			Entry("port above range", func(a *platform.PlatformApplication) { a.Spec.Port = 65536 }, "spec.port"),
			Entry("negative port", func(a *platform.PlatformApplication) { a.Spec.Port = -1 }, "spec.port"),
			Entry("replicas above range", func(a *platform.PlatformApplication) { a.Spec.Replicas = ptr.To[int32](101) }, "spec.replicas"),
			Entry("negative replicas", func(a *platform.PlatformApplication) { a.Spec.Replicas = ptr.To[int32](-1) }, "spec.replicas"),
			// Valid DNS subdomains that the CEL rule rejects as non-labels.
			Entry("dotted name (CEL)", func(a *platform.PlatformApplication) { a.Name = "pay.ments" }, "name must be a DNS label"),
			Entry("64-character name (CEL)", func(a *platform.PlatformApplication) { a.Name = strings.Repeat("a", 64) }, "name must be a DNS label"),
		)

		It("ignores status written through the main resource", func() {
			app := newApp()
			app.Status.ReadyReplicas = 7
			Expect(k8sClient.Create(ctx, app)).To(Succeed())
			stored := &platform.PlatformApplication{}
			get(stored)
			Expect(stored.Status.ReadyReplicas).To(BeZero())
		})
	})

	Context("reconciliation", func() {
		BeforeEach(func() {
			Expect(k8sClient.Create(ctx, newApp())).To(Succeed())
			Expect(reconcileApp()).To(Succeed())
		})

		It("creates a controlled Deployment and Service", func() {
			app := &platform.PlatformApplication{}
			get(app)
			dep, svc := &appsv1.Deployment{}, &corev1.Service{}
			get(dep)
			get(svc)
			for _, obj := range []client.Object{dep, svc} {
				ref := metav1.GetControllerOf(obj)
				Expect(ref).NotTo(BeNil(), "%T has no controller reference", obj)
				Expect(ref.Kind).To(Equal("PlatformApplication"))
				Expect(ref.UID).To(Equal(app.UID))
				Expect(ref.BlockOwnerDeletion).To(HaveValue(BeTrue()))
			}
			Expect(svc.Spec.Type).To(Equal(corev1.ServiceTypeClusterIP))
			Expect(svc.Spec.Ports[0].Port).To(Equal(int32(8080)))
		})

		It("meets the Pod Security restricted profile", func() {
			dep := &appsv1.Deployment{}
			get(dep)
			pod := dep.Spec.Template.Spec
			Expect(pod.AutomountServiceAccountToken).To(HaveValue(BeFalse()))
			Expect(pod.SecurityContext).NotTo(BeNil())
			Expect(pod.SecurityContext.RunAsNonRoot).To(HaveValue(BeTrue()))
			Expect(pod.SecurityContext.RunAsUser).To(HaveValue(Equal(int64(10001))))
			Expect(pod.SecurityContext.RunAsGroup).To(HaveValue(Equal(int64(10001))))
			Expect(pod.SecurityContext.SeccompProfile).NotTo(BeNil())
			Expect(pod.SecurityContext.SeccompProfile.Type).To(Equal(corev1.SeccompProfileTypeRuntimeDefault))

			Expect(pod.Containers).To(HaveLen(1))
			sc := pod.Containers[0].SecurityContext
			Expect(sc).NotTo(BeNil())
			Expect(sc.ReadOnlyRootFilesystem).To(HaveValue(BeTrue()))
			Expect(sc.AllowPrivilegeEscalation).To(HaveValue(BeFalse()))
			Expect(sc.Capabilities).NotTo(BeNil())
			Expect(sc.Capabilities.Drop).To(ConsistOf(corev1.Capability("ALL")))
			Expect(sc.Capabilities.Add).To(BeEmpty())
		})

		It("delays SIGTERM until endpoints stop routing to a terminating Pod", func() {
			dep := &appsv1.Deployment{}
			get(dep)
			lc := dep.Spec.Template.Spec.Containers[0].Lifecycle
			Expect(lc).NotTo(BeNil())
			Expect(lc.PreStop).NotTo(BeNil())
			Expect(lc.PreStop.Sleep).To(HaveValue(Equal(corev1.SleepAction{Seconds: 5})))
		})

		// With real API-server defaulting in play, a second reconcile must
		// write nothing.
		It("makes no changes on a second reconcile", func() {
			objs := []client.Object{&platform.PlatformApplication{}, &appsv1.Deployment{}, &corev1.Service{}}
			before := make([]string, len(objs))
			for i, obj := range objs {
				get(obj)
				before[i] = obj.GetResourceVersion()
			}
			Expect(reconcileApp()).To(Succeed())
			for i, obj := range objs {
				get(obj)
				Expect(obj.GetResourceVersion()).To(Equal(before[i]), "%T changed on second reconcile", obj)
			}
		})

		It("tracks readiness and observedGeneration across a spec change", func() {
			_, c := ready()
			Expect(c.Status).To(Equal(metav1.ConditionFalse))
			Expect(c.Reason).To(Equal(platform.ReasonProgressing))

			setDeploymentStatus(func(d *appsv1.Deployment) {
				d.Status = appsv1.DeploymentStatus{ObservedGeneration: d.Generation, Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1}
			})
			Expect(reconcileApp()).To(Succeed())
			app, c := ready()
			Expect(c.Status).To(Equal(metav1.ConditionTrue))
			Expect(c.Reason).To(Equal(platform.ReasonAvailable))
			Expect(app.Status.ObservedGeneration).To(Equal(app.Generation))
			Expect(c.ObservedGeneration).To(Equal(app.Generation))
			Expect(app.Status.ReadyReplicas).To(Equal(int32(1)))

			// A spec change bumps generation; the Deployment's status is now
			// stale, so the application must not stay Ready.
			app.Spec.Image = "registry.example.com/payments:v2"
			Expect(k8sClient.Update(ctx, app)).To(Succeed())
			Expect(reconcileApp()).To(Succeed())
			app, c = ready()
			Expect(app.Generation).To(Equal(int64(2)))
			Expect(c.Status).To(Equal(metav1.ConditionFalse))
			Expect(c.Reason).To(Equal(platform.ReasonProgressing))
			Expect(app.Status.ObservedGeneration).To(Equal(int64(2)))
			Expect(c.ObservedGeneration).To(Equal(int64(2)))
		})

		It("reports RolloutFailed when the progress deadline is exceeded", func() {
			setDeploymentStatus(func(d *appsv1.Deployment) {
				d.Status = appsv1.DeploymentStatus{
					ObservedGeneration: d.Generation,
					Conditions: []appsv1.DeploymentCondition{{
						Type: appsv1.DeploymentProgressing, Status: corev1.ConditionFalse, Reason: "ProgressDeadlineExceeded",
					}},
				}
			})
			Expect(reconcileApp()).To(Succeed())
			_, c := ready()
			Expect(c.Status).To(Equal(metav1.ConditionFalse))
			Expect(c.Reason).To(Equal(platform.ReasonRolloutFailed))
		})

		It("holds deletion with a finalizer until owned resources are gone", func() {
			app := &platform.PlatformApplication{}
			get(app)
			Expect(app.Finalizers).To(ContainElement(Finalizer))

			Expect(k8sClient.Delete(ctx, app)).To(Succeed())
			get(app)
			Expect(app.DeletionTimestamp.IsZero()).To(BeFalse(), "finalizer did not hold the application")

			// The first pass deletes children and requeues; a later pass
			// releases the finalizer once they are gone.
			Eventually(func() bool {
				Expect(reconcileApp()).To(Succeed())
				return apierrors.IsNotFound(k8sClient.Get(ctx, key, &platform.PlatformApplication{}))
			}).WithTimeout(5 * time.Second).Should(BeTrue())
			for _, obj := range []client.Object{&appsv1.Deployment{}, &corev1.Service{}} {
				Expect(apierrors.IsNotFound(k8sClient.Get(ctx, key, obj))).To(BeTrue(), "%T still present", obj)
			}
		})
	})

	Context("failure reasons", func() {
		It("reports InvalidSpec for specs the schema admits but Validate() rejects", func() {
			app := newApp()
			app.Spec.Resources = corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2")},
				Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")},
			}
			Expect(k8sClient.Create(ctx, app)).To(Succeed())
			Expect(reconcileApp()).To(Succeed(), "invalid specs are reported, not retried")
			_, c := ready()
			Expect(c.Reason).To(Equal(platform.ReasonInvalidSpec))
			Expect(c.Message).To(ContainSubstring("request exceeds limit"))
			Expect(apierrors.IsNotFound(k8sClient.Get(ctx, key, &appsv1.Deployment{}))).To(BeTrue())
		})

		It("reports ReconcileFailed and leaves a foreign Deployment untouched", func() {
			foreign := &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
				Spec: appsv1.DeploymentSpec{
					Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "foreign"}},
					Template: corev1.PodTemplateSpec{
						ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "foreign"}},
						Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: "foreign:v1"}}},
					},
				},
			}
			Expect(k8sClient.Create(ctx, foreign)).To(Succeed())
			Expect(k8sClient.Create(ctx, newApp())).To(Succeed())
			Expect(reconcileApp()).NotTo(Succeed())

			_, c := ready()
			Expect(c.Reason).To(Equal(platform.ReasonReconcileFailed))
			dep := &appsv1.Deployment{}
			get(dep)
			Expect(dep.OwnerReferences).To(BeEmpty())
			Expect(dep.Spec.Template.Spec.Containers[0].Image).To(Equal("foreign:v1"))
		})
	})
})
