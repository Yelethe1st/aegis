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

// Secret specs run against the pinned External Secrets Operator's
// ExternalSecret CRD (see suite_test.go). envtest runs no operator: specs
// write the ExternalSecret's status themselves, as the operator would.
var _ = Describe("Secrets and identity", func() {
	var (
		ns  string
		key types.NamespacedName
	)
	cfg := SecretsConfig{Store: "aegis", RefreshInterval: time.Hour, Available: true}
	BeforeEach(func() {
		ns = fmt.Sprintf("envtest-secrets-%d", nsSeq.Add(1))
		Expect(k8sClient.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}})).To(Succeed())
		key = types.NamespacedName{Name: "shop", Namespace: ns}
	})

	newApp := func(secrets ...string) *platform.PlatformApplication {
		app := &platform.PlatformApplication{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
			Spec:       platform.PlatformApplicationSpec{Image: "registry.example.com/shop:v1", Replicas: ptr.To[int32](2)},
		}
		for _, s := range secrets {
			app.Spec.Secrets = append(app.Spec.Secrets, platform.SecretSpec{Name: s})
		}
		return app
	}
	reconcileWith := func(c SecretsConfig) {
		GinkgoHelper()
		r := &ApplicationReconciler{Client: k8sClient, Scheme: scheme.Scheme, Recorder: events.NewFakeRecorder(100), RolloutsAvailable: true, Secrets: c}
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
	externalSecret := func(secret string) *unstructured.Unstructured {
		GinkgoHelper()
		es := newExternalSecret("", "")
		get(es, key.Name+"."+secret)
		return es
	}
	application := func() (*platform.PlatformApplication, *metav1.Condition) {
		GinkgoHelper()
		app := &platform.PlatformApplication{}
		get(app, key.Name)
		return app, meta.FindStatusCondition(app.Status.Conditions, platform.ConditionReady)
	}
	deployment := func() *appsv1.Deployment {
		GinkgoHelper()
		dep := &appsv1.Deployment{}
		get(dep, key.Name)
		return dep
	}
	setDeploymentAvailable := func() {
		GinkgoHelper()
		dep := deployment()
		dep.Status = appsv1.DeploymentStatus{ObservedGeneration: dep.Generation, Replicas: 2, UpdatedReplicas: 2, ReadyReplicas: 2, AvailableReplicas: 2}
		Expect(k8sClient.Status().Update(ctx, dep)).To(Succeed())
	}
	// setSynced stands in for the operator's status on an ExternalSecret.
	setSynced := func(secret string, status metav1.ConditionStatus, reason string, generation int64) {
		GinkgoHelper()
		es := externalSecret(secret)
		Expect(unstructured.SetNestedField(es.Object, map[string]any{
			"conditions":            []any{map[string]any{"type": "Ready", "status": string(status), "reason": reason, "message": "set by the test", "lastTransitionTime": time.Now().UTC().Format(time.RFC3339)}},
			"syncedResourceVersion": fmt.Sprintf("%d-0123abcd", generation),
		}, "status")).To(Succeed())
		Expect(k8sClient.Status().Update(ctx, es)).To(Succeed())
	}

	It("gives every application its own ServiceAccount, with no token mounted", func() {
		Expect(k8sClient.Create(ctx, newApp())).To(Succeed())
		reconcile()
		app, _ := application()
		sa := &corev1.ServiceAccount{}
		get(sa, key.Name)
		Expect(metav1.IsControlledBy(sa, app)).To(BeTrue())
		Expect(sa.AutomountServiceAccountToken).To(Equal(ptr.To(false)))
		pod := deployment().Spec.Template.Spec
		Expect(pod.ServiceAccountName).To(Equal(key.Name))
		Expect(pod.AutomountServiceAccountToken).To(Equal(ptr.To(false)))
		Expect(pod.SecurityContext.FSGroup).To(BeNil(), "no fsGroup without secrets")
		Expect(pod.Volumes).To(BeEmpty())

		Expect(k8sClient.Delete(ctx, app)).To(Succeed())
		Eventually(func() bool {
			reconcile()
			return apierrors.IsNotFound(k8sClient.Get(ctx, key, &platform.PlatformApplication{}))
		}).WithTimeout(5 * time.Second).Should(BeTrue())
		absent(&corev1.ServiceAccount{}, key.Name)
	})

	It("refuses to take over a ServiceAccount it does not own", func() {
		Expect(k8sClient.Create(ctx, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: ns}})).To(Succeed())
		Expect(k8sClient.Create(ctx, newApp())).To(Succeed())
		r := &ApplicationReconciler{Client: k8sClient, Scheme: scheme.Scheme, Recorder: events.NewFakeRecorder(100), Secrets: cfg}
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		Expect(err).To(MatchError(ContainSubstring("refusing to adopt")))
		_, c := application()
		Expect(c.Reason).To(Equal(platform.ReasonReconcileFailed))
		absent(&appsv1.Deployment{}, key.Name)
	})

	Context("an application with secrets", func() {
		BeforeEach(func() {
			Expect(k8sClient.Create(ctx, newApp("db", "api-key"))).To(Succeed())
			reconcile()
		})

		It("creates a controlled ExternalSecret per secret, reading the tenant's prefix through the platform store", func() {
			app, _ := application()
			for _, s := range []string{"db", "api-key"} {
				es := externalSecret(s)
				Expect(metav1.IsControlledBy(es, app)).To(BeTrue())
				spec, _, _ := unstructured.NestedMap(es.Object, "spec")
				Expect(spec).To(HaveKeyWithValue("secretStoreRef", map[string]any{"kind": "SecretStore", "name": "aegis"}))
				Expect(spec).To(HaveKeyWithValue("refreshInterval", "1h0m0s"))
				Expect(spec).To(HaveKeyWithValue("dataFrom", []any{map[string]any{"extract": map[string]any{"key": ns + "/" + s}}}))
				Expect(spec["target"]).To(HaveKeyWithValue("name", "shop."+s))
				Expect(spec["target"]).To(HaveKeyWithValue("creationPolicy", "Owner"))
			}
		})

		It("mounts each secret read-only, as files only the application's user can read", func() {
			pod := deployment().Spec.Template.Spec
			Expect(pod.SecurityContext.FSGroup).To(Equal(ptr.To(workloadUID)))
			Expect(pod.Volumes).To(ConsistOf(
				corev1.Volume{Name: "secret-db", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "shop.db", DefaultMode: ptr.To[int32](0o440)}}},
				corev1.Volume{Name: "secret-api-key", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "shop.api-key", DefaultMode: ptr.To[int32](0o440)}}},
			))
			Expect(pod.Containers[0].VolumeMounts).To(ConsistOf(
				corev1.VolumeMount{Name: "secret-db", MountPath: "/var/run/secrets/aegis/db", ReadOnly: true},
				corev1.VolumeMount{Name: "secret-api-key", MountPath: "/var/run/secrets/aegis/api-key", ReadOnly: true},
			))
		})

		It("makes no changes on a second reconcile", func() {
			before := []string{deployment().ResourceVersion, externalSecret("db").GetResourceVersion(), externalSecret("api-key").GetResourceVersion()}
			reconcile()
			Expect([]string{deployment().ResourceVersion, externalSecret("db").GetResourceVersion(), externalSecret("api-key").GetResourceVersion()}).To(Equal(before))
		})

		It("is Ready only once every secret has synced for its current generation", func() {
			setDeploymentAvailable()
			reconcile()
			_, c := application()
			Expect([]string{string(c.Status), c.Reason}).To(Equal([]string{"False", platform.ReasonProgressing}))
			Expect(c.Message).To(ContainSubstring("Waiting for secret db"))

			setSynced("db", metav1.ConditionTrue, "SecretSynced", externalSecret("db").GetGeneration())
			setSynced("api-key", metav1.ConditionTrue, "SecretSynced", externalSecret("api-key").GetGeneration()-1)
			reconcile()
			_, c = application()
			Expect(c.Message).To(ContainSubstring("Waiting for secret api-key"), "a sync of an older generation does not count")

			setSynced("api-key", metav1.ConditionTrue, "SecretSynced", externalSecret("api-key").GetGeneration())
			reconcile()
			_, c = application()
			Expect(c.Status).To(Equal(metav1.ConditionTrue), c.Message)
		})

		It("reports ReconcileFailed when the store refuses a secret", func() {
			setDeploymentAvailable()
			setSynced("db", metav1.ConditionFalse, "SecretSyncedError", 0)
			reconcile()
			_, c := application()
			Expect(c.Reason).To(Equal(platform.ReasonReconcileFailed))
			Expect(c.Message).To(ContainSubstring("Secret db could not be read from the secret store: SecretSyncedError"))
		})

		It("removes the ExternalSecret of a secret no longer listed, and the rest on deletion", func() {
			app, _ := application()
			app.Spec.Secrets = []platform.SecretSpec{{Name: "db"}}
			Expect(k8sClient.Update(ctx, app)).To(Succeed())
			reconcile()
			absent(newExternalSecret("", ""), "shop.api-key")
			externalSecret("db")
			Expect(deployment().Spec.Template.Spec.Volumes).To(HaveLen(1))

			app, _ = application()
			Expect(k8sClient.Delete(ctx, app)).To(Succeed())
			Eventually(func() bool {
				reconcile()
				return apierrors.IsNotFound(k8sClient.Get(ctx, key, &platform.PlatformApplication{}))
			}).WithTimeout(5 * time.Second).Should(BeTrue())
			absent(newExternalSecret("", ""), "shop.db")
		})
	})

	It("mounts secrets into a canary's Rollout as into a Deployment", func() {
		app := newApp("db")
		app.Spec.Rollout = &platform.RolloutSpec{Strategy: platform.RolloutStrategyCanary, Canary: &platform.CanarySpec{Steps: []platform.CanaryStep{{Weight: 10, PauseSeconds: 60}}}}
		Expect(k8sClient.Create(ctx, app)).To(Succeed())
		reconcile()
		ro := newRollout(key.Name, ns)
		get(ro, key.Name)
		raw, _, _ := unstructured.NestedMap(ro.Object, "spec", "template", "spec")
		pod := corev1.PodSpec{}
		Expect(runtime.DefaultUnstructuredConverter.FromUnstructured(raw, &pod)).To(Succeed())
		Expect(pod.ServiceAccountName).To(Equal(key.Name))
		Expect(pod.Volumes).To(HaveLen(1))
		Expect(pod.Containers[0].VolumeMounts).To(HaveLen(1))
		Expect(pod.SecurityContext.FSGroup).To(Equal(ptr.To(workloadUID)))
	})

	It("reports that secrets are unavailable instead of starting Pods without them", func() {
		Expect(k8sClient.Create(ctx, newApp("db"))).To(Succeed())
		reconcileWith(SecretsConfig{})
		_, c := application()
		Expect(c.Reason).To(Equal(platform.ReasonReconcileFailed))
		Expect(c.Message).To(ContainSubstring("Secrets need the External Secrets Operator"))
		absent(&appsv1.Deployment{}, key.Name)
	})
})
