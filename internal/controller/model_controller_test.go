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

const testRuntimeImage = "ghcr.io/ggml-org/llama.cpp:server@sha256:a43fd2e2f8bb0caf7cf5ba80cbd017e4ba350ee72cfa91dcde8777b6950b444b"

var _ = Describe("ModelDeployment Controller", func() {
	var (
		ns  string
		key types.NamespacedName
	)

	BeforeEach(func() {
		ns = fmt.Sprintf("envtest-model-%d", nsSeq.Add(1))
		Expect(k8sClient.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}})).To(Succeed())
		key = types.NamespacedName{Name: "assistant", Namespace: ns}
	})

	newModel := func() *platform.ModelDeployment {
		return &platform.ModelDeployment{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
			Spec: platform.ModelDeploymentSpec{Model: platform.ModelSource{
				Image: "registry.example.com/models/smollm2@sha256:2e8040ceae7815abe0dcb3540b9995eaa1fa0d2ca9e797d0a635ae4433c68c2d",
				File:  "model.gguf",
			}},
		}
	}
	reconcileWith := func(rt ModelRuntimeConfig) error {
		r := &ModelReconciler{Client: k8sClient, Scheme: scheme.Scheme, Recorder: events.NewFakeRecorder(100), Runtime: rt}
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		return err
	}
	reconcileModel := func() error { return reconcileWith(ModelRuntimeConfig{Image: testRuntimeImage}) }
	get := func(obj client.Object) {
		GinkgoHelper()
		Expect(k8sClient.Get(ctx, key, obj)).To(Succeed())
	}
	ready := func() (*platform.ModelDeployment, *metav1.Condition) {
		GinkgoHelper()
		m := &platform.ModelDeployment{}
		get(m)
		c := meta.FindStatusCondition(m.Status.Conditions, platform.ConditionReady)
		Expect(c).NotTo(BeNil(), "no %s condition", platform.ConditionReady)
		return m, c
	}
	setDeploymentStatus := func(status func(*appsv1.Deployment) appsv1.DeploymentStatus) {
		GinkgoHelper()
		dep := &appsv1.Deployment{}
		get(dep)
		dep.Status = status(dep)
		Expect(k8sClient.Status().Update(ctx, dep)).To(Succeed())
	}
	available := func(d *appsv1.Deployment) appsv1.DeploymentStatus {
		return appsv1.DeploymentStatus{ObservedGeneration: d.Generation, Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1}
	}

	Context("API server schema", func() {
		It("applies CRD defaults", func() {
			Expect(k8sClient.Create(ctx, newModel())).To(Succeed())
			m := &platform.ModelDeployment{}
			get(m)
			Expect(m.Spec.Runtime).To(Equal(platform.ModelRuntimeLlamaCpp))
			Expect(m.Spec.Replicas).To(HaveValue(Equal(int32(1))))
		})

		DescribeTable("rejects invalid specs",
			func(mutate func(*platform.ModelDeployment), want string) {
				m := newModel()
				mutate(m)
				err := k8sClient.Create(ctx, m)
				Expect(apierrors.IsInvalid(err)).To(BeTrue(), "err = %v; want Invalid", err)
				Expect(err.Error()).To(ContainSubstring(want))
			},
			Entry("empty image", func(m *platform.ModelDeployment) { m.Spec.Model.Image = "" }, "spec.model.image"),
			Entry("file escaping the image", func(m *platform.ModelDeployment) { m.Spec.Model.File = "../etc/passwd" }, "spec.model.file"),
			Entry("absolute file", func(m *platform.ModelDeployment) { m.Spec.Model.File = "/model.gguf" }, "spec.model.file"),
			Entry("unknown runtime", func(m *platform.ModelDeployment) { m.Spec.Runtime = "vLLM" }, "spec.runtime"),
			Entry("replicas above range", func(m *platform.ModelDeployment) { m.Spec.Replicas = ptr.To[int32](11) }, "spec.replicas"),
			Entry("dotted name (CEL)", func(m *platform.ModelDeployment) { m.Name = "small.model" }, "name must be a DNS label"),
		)

		It("ignores status written through the main resource", func() {
			m := newModel()
			m.Status.Model = "forged"
			Expect(k8sClient.Create(ctx, m)).To(Succeed())
			stored := &platform.ModelDeployment{}
			get(stored)
			Expect(stored.Status.Model).To(BeEmpty())
		})
	})

	Context("reconciliation", func() {
		BeforeEach(func() {
			Expect(k8sClient.Create(ctx, newModel())).To(Succeed())
			Expect(reconcileModel()).To(Succeed())
		})

		It("creates a controlled ServiceAccount, Deployment and Service", func() {
			m := &platform.ModelDeployment{}
			get(m)
			sa, dep, svc := &corev1.ServiceAccount{}, &appsv1.Deployment{}, &corev1.Service{}
			for _, obj := range []client.Object{sa, dep, svc} {
				get(obj)
				ref := metav1.GetControllerOf(obj)
				Expect(ref).NotTo(BeNil(), "%T has no controller reference", obj)
				Expect(ref.Kind).To(Equal("ModelDeployment"))
				Expect(ref.UID).To(Equal(m.UID))
			}
			Expect(sa.AutomountServiceAccountToken).To(HaveValue(BeFalse()))
			Expect(svc.Spec.Type).To(Equal(corev1.ServiceTypeClusterIP))
			Expect(svc.Spec.Selector).To(Equal(map[string]string{platform.ModelLabel: key.Name}))
			Expect(svc.Spec.Ports[0].Port).To(Equal(int32(8080)))
			Expect(svc.Spec.Ports[0].Name).To(Equal("http"))
		})

		It("mounts the model read-only from its image and serves it with the pinned runtime", func() {
			dep := &appsv1.Deployment{}
			get(dep)
			pod := dep.Spec.Template.Spec
			Expect(pod.Volumes).To(ContainElement(corev1.Volume{Name: "model", VolumeSource: corev1.VolumeSource{
				Image: &corev1.ImageVolumeSource{Reference: newModel().Spec.Model.Image, PullPolicy: corev1.PullIfNotPresent},
			}}))
			c := pod.Containers[0]
			Expect(c.Image).To(Equal(testRuntimeImage))
			Expect(c.VolumeMounts).To(ContainElement(corev1.VolumeMount{Name: "model", MountPath: "/models", ReadOnly: true}))
			Expect(c.Args).To(ContainElements("--model", "/models/model.gguf", "--metrics", "--no-webui"))
			// The default CPU limit of 1 is one thread.
			Expect(c.Args).To(ContainElements("--threads", "1"))
			// Ready only once the model is loaded: /health answers 503 until then.
			for _, p := range []*corev1.Probe{c.StartupProbe, c.ReadinessProbe} {
				Expect(p).NotTo(BeNil())
				Expect(p.HTTPGet).NotTo(BeNil())
				Expect(p.HTTPGet.Path).To(Equal("/health"))
			}
			// The previous model keeps serving during a rollout.
			Expect(dep.Spec.Strategy.RollingUpdate.MaxUnavailable.IntValue()).To(BeZero())
		})

		It("meets the Pod Security restricted profile", func() {
			dep := &appsv1.Deployment{}
			get(dep)
			pod := dep.Spec.Template.Spec
			Expect(pod.AutomountServiceAccountToken).To(HaveValue(BeFalse()))
			Expect(pod.ServiceAccountName).To(Equal(key.Name))
			Expect(pod.SecurityContext.RunAsNonRoot).To(HaveValue(BeTrue()))
			Expect(pod.SecurityContext.RunAsUser).To(HaveValue(Equal(int64(10001))))
			Expect(pod.SecurityContext.RunAsGroup).To(HaveValue(Equal(int64(10001))))
			Expect(pod.SecurityContext.SeccompProfile.Type).To(Equal(corev1.SeccompProfileTypeRuntimeDefault))
			Expect(pod.Containers).To(HaveLen(1))
			sc := pod.Containers[0].SecurityContext
			Expect(sc.ReadOnlyRootFilesystem).To(HaveValue(BeTrue()))
			Expect(sc.AllowPrivilegeEscalation).To(HaveValue(BeFalse()))
			Expect(sc.Capabilities.Drop).To(ConsistOf(corev1.Capability("ALL")))
		})

		It("makes no changes on a second reconcile", func() {
			objs := []client.Object{&platform.ModelDeployment{}, &corev1.ServiceAccount{}, &appsv1.Deployment{}, &corev1.Service{}}
			before := make([]string, len(objs))
			for i, obj := range objs {
				get(obj)
				before[i] = obj.GetResourceVersion()
			}
			Expect(reconcileModel()).To(Succeed())
			for i, obj := range objs {
				get(obj)
				Expect(obj.GetResourceVersion()).To(Equal(before[i]), "%T changed on second reconcile", obj)
			}
		})

		It("reports the model being served through a rollout", func() {
			m, c := ready()
			Expect(c.Reason).To(Equal(platform.ReasonProgressing))
			Expect(m.Status.Model).To(BeEmpty())
			Expect(m.Status.URL).To(Equal(fmt.Sprintf("http://assistant.%s.svc:8080", ns)))

			setDeploymentStatus(available)
			Expect(reconcileModel()).To(Succeed())
			m, c = ready()
			Expect(c.Status).To(Equal(metav1.ConditionTrue))
			Expect(m.Status.ReadyReplicas).To(Equal(int32(1)))
			first := m.Spec.Model.Image
			Expect(m.Status.Model).To(Equal(first))

			// A new model that never loads: the old replica keeps serving,
			// and the status says which model it serves.
			m.Spec.Model.Image = "registry.example.com/models/broken@sha256:0000000000000000000000000000000000000000000000000000000000000000"
			Expect(k8sClient.Update(ctx, m)).To(Succeed())
			Expect(reconcileModel()).To(Succeed())
			setDeploymentStatus(func(d *appsv1.Deployment) appsv1.DeploymentStatus {
				return appsv1.DeploymentStatus{
					ObservedGeneration: d.Generation, Replicas: 2, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1,
					Conditions: []appsv1.DeploymentCondition{{
						Type: appsv1.DeploymentProgressing, Status: corev1.ConditionFalse, Reason: "ProgressDeadlineExceeded",
					}},
				}
			})
			Expect(reconcileModel()).To(Succeed())
			m, c = ready()
			Expect(c.Status).To(Equal(metav1.ConditionFalse))
			Expect(c.Reason).To(Equal(platform.ReasonRolloutFailed))
			Expect(c.Message).To(ContainSubstring("previous model keep serving"))
			Expect(c.ObservedGeneration).To(Equal(m.Generation))
			Expect(m.Status.Model).To(Equal(first))
		})

		It("holds deletion with a finalizer until owned resources are gone", func() {
			m := &platform.ModelDeployment{}
			get(m)
			Expect(m.Finalizers).To(ContainElement(Finalizer))
			Expect(k8sClient.Delete(ctx, m)).To(Succeed())
			Eventually(func() bool {
				Expect(reconcileModel()).To(Succeed())
				return apierrors.IsNotFound(k8sClient.Get(ctx, key, &platform.ModelDeployment{}))
			}).WithTimeout(5 * time.Second).Should(BeTrue())
			for _, obj := range []client.Object{&appsv1.Deployment{}, &corev1.Service{}, &corev1.ServiceAccount{}} {
				Expect(apierrors.IsNotFound(k8sClient.Get(ctx, key, obj))).To(BeTrue(), "%T still present", obj)
			}
		})
	})

	Context("failure reasons", func() {
		It("reports InvalidSpec for specs the schema admits but Validate() rejects", func() {
			m := newModel()
			m.Spec.Resources = corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("2Gi")},
				Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("1Gi")},
			}
			Expect(k8sClient.Create(ctx, m)).To(Succeed())
			Expect(reconcileModel()).To(Succeed())
			_, c := ready()
			Expect(c.Reason).To(Equal(platform.ReasonInvalidSpec))
			Expect(apierrors.IsNotFound(k8sClient.Get(ctx, key, &appsv1.Deployment{}))).To(BeTrue())
		})

		It("reports ReconcileFailed without a runtime and creates nothing", func() {
			Expect(k8sClient.Create(ctx, newModel())).To(Succeed())
			Expect(reconcileWith(ModelRuntimeConfig{})).To(Succeed(), "a missing runtime is reported, not retried")
			_, c := ready()
			Expect(c.Reason).To(Equal(platform.ReasonReconcileFailed))
			Expect(c.Message).To(ContainSubstring("--model-runtime-image"))
			Expect(apierrors.IsNotFound(k8sClient.Get(ctx, key, &appsv1.Deployment{}))).To(BeTrue())
		})

		It("leaves an application's Deployment with the same name untouched", func() {
			app := &platform.PlatformApplication{
				ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
				Spec:       platform.PlatformApplicationSpec{Image: "registry.example.com/assistant:v1"},
			}
			Expect(k8sClient.Create(ctx, app)).To(Succeed())
			ar := &ApplicationReconciler{Client: k8sClient, Scheme: scheme.Scheme, Recorder: events.NewFakeRecorder(100)}
			_, err := ar.Reconcile(ctx, ctrl.Request{NamespacedName: key})
			Expect(err).To(Succeed())

			Expect(k8sClient.Create(ctx, newModel())).To(Succeed())
			Expect(reconcileModel()).NotTo(Succeed())
			_, c := ready()
			Expect(c.Reason).To(Equal(platform.ReasonReconcileFailed))
			Expect(c.Message).To(ContainSubstring("not owned by this model deployment"))
			dep := &appsv1.Deployment{}
			get(dep)
			Expect(metav1.GetControllerOf(dep).Kind).To(Equal("PlatformApplication"))
			Expect(dep.Spec.Template.Spec.Containers[0].Image).To(Equal("registry.example.com/assistant:v1"))
		})
	})
})
