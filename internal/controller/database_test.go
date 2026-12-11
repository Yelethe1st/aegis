package controller

import (
	"fmt"
	"time"

	cnpgv1 "github.com/cloudnative-pg/api/pkg/api/v1"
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

// Database specs run against the pinned CloudNativePG release's Cluster and
// ScheduledBackup CRDs (see suite_test.go). envtest runs neither the operator
// nor its webhook: specs write the Cluster's status themselves.
var _ = Describe("Databases", func() {
	const image = "ghcr.io/cloudnative-pg/postgresql:18.7@sha256:c8caac9817d2b5e5e66297a3ccf86d9fcbd68f097aa6cc00161d83f9635e88cc"
	var (
		ns  string
		key types.NamespacedName
	)
	cfg := DatabaseConfig{Image: image, ObjectStore: "backups", BackupSchedule: "0 0 2 * * *", Available: true}
	BeforeEach(func() {
		ns = fmt.Sprintf("envtest-database-%d", nsSeq.Add(1))
		Expect(k8sClient.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}})).To(Succeed())
		key = types.NamespacedName{Name: "orders", Namespace: ns}
	})

	newApp := func(d *platform.DatabaseSpec) *platform.PlatformApplication {
		return &platform.PlatformApplication{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
			Spec:       platform.PlatformApplicationSpec{Image: "registry.example.com/orders:v1", Database: d},
		}
	}
	reconcilerWith := func(c DatabaseConfig) (*ApplicationReconciler, *events.FakeRecorder) {
		rec := events.NewFakeRecorder(100)
		return &ApplicationReconciler{Client: k8sClient, Scheme: scheme.Scheme, Recorder: rec, Databases: c}, rec
	}
	reconcile := func() {
		GinkgoHelper()
		r, _ := reconcilerWith(cfg)
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())
	}
	get := func(obj client.Object, name string) {
		GinkgoHelper()
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, obj)).To(Succeed())
	}
	application := func() (*platform.PlatformApplication, *metav1.Condition) {
		GinkgoHelper()
		app := &platform.PlatformApplication{}
		get(app, key.Name)
		return app, meta.FindStatusCondition(app.Status.Conditions, platform.ConditionReady)
	}
	cluster := func() *cnpgv1.Cluster {
		GinkgoHelper()
		c := &cnpgv1.Cluster{}
		get(c, key.Name+"-db")
		return c
	}
	// setClusterStatus stands in for CloudNativePG's status on the Cluster.
	setClusterStatus := func(phase string, ready metav1.ConditionStatus) {
		GinkgoHelper()
		c := cluster()
		c.Status.Phase = phase
		meta.SetStatusCondition(&c.Status.Conditions, metav1.Condition{Type: string(cnpgv1.ConditionClusterReady), Status: ready, Reason: "Test", Message: "set by the test"})
		Expect(k8sClient.Status().Update(ctx, c)).To(Succeed())
	}
	setDeploymentAvailable := func() {
		GinkgoHelper()
		dep := &appsv1.Deployment{}
		get(dep, key.Name)
		dep.Status = appsv1.DeploymentStatus{ObservedGeneration: dep.Generation, Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1}
		Expect(k8sClient.Status().Update(ctx, dep)).To(Succeed())
	}

	Context("an application with a database", func() {
		BeforeEach(func() {
			Expect(k8sClient.Create(ctx, newApp(&platform.DatabaseSpec{
				Storage:    "2Gi",
				Migrations: &platform.MigrationsSpec{Command: []string{"/app/migrate", "up"}},
			}))).To(Succeed())
			reconcile()
		})

		It("creates a controlled Cluster that archives to the tenant's store under the application's own name", func() {
			app, _ := application()
			c := cluster()
			Expect(metav1.IsControlledBy(c, app)).To(BeTrue())
			Expect(c.Labels).To(HaveKeyWithValue(platform.ApplicationLabel, key.Name))
			// The instance Pods are labelled for the database PodMonitor,
			// never with the label the application's Service selects on.
			Expect(c.Spec.InheritedMetadata).NotTo(BeNil())
			Expect(c.Spec.InheritedMetadata.Labels).To(HaveKeyWithValue(platform.DatabaseLabel, key.Name))
			Expect(c.Spec.InheritedMetadata.Labels).NotTo(HaveKey(platform.ApplicationLabel))
			Expect(c.Spec.Instances).To(Equal(1), "defaulted by the CRD")
			Expect(c.Spec.ImageName).To(Equal(image))
			Expect(c.Spec.StorageConfiguration.Size).To(Equal("2Gi"))
			Expect(c.Spec.Resources.Requests).To(HaveKeyWithValue(corev1.ResourceMemory, resource.MustParse("256Mi")))
			Expect(c.Spec.Resources.Limits).To(HaveKeyWithValue(corev1.ResourceCPU, resource.MustParse("1")))
			Expect(c.Spec.EnableSuperuserAccess).To(Equal(ptr.To(false)))
			Expect(c.Spec.PostgresConfiguration.Parameters).To(HaveKeyWithValue("archive_timeout", "60s"))
			Expect(c.Spec.Bootstrap.InitDB).To(Equal(&cnpgv1.BootstrapInitDB{Database: "app", Owner: "app"}))
			Expect(c.Spec.Bootstrap.Recovery).To(BeNil())
			backup := key.Name + "-" + string(app.UID)[:8]
			Expect(c.Spec.Plugins).To(ConsistOf(cnpgv1.PluginConfiguration{
				Name: BarmanCloudPlugin, Enabled: ptr.To(true), IsWALArchiver: ptr.To(true),
				Parameters: map[string]string{"barmanObjectName": "backups", "serverName": backup},
			}))
			Expect(app.Status.Database).To(Equal(&platform.DatabaseStatus{BackupName: backup}))
		})

		It("backs it up daily and once at creation, with the Backups owned by the schedule", func() {
			app, _ := application()
			sb := &cnpgv1.ScheduledBackup{}
			get(sb, key.Name+"-db")
			Expect(metav1.IsControlledBy(sb, app)).To(BeTrue())
			Expect(sb.Spec.Schedule).To(Equal("0 0 2 * * *"))
			Expect(sb.Spec.Immediate).To(Equal(ptr.To(true)))
			Expect(sb.Spec.Cluster.Name).To(Equal(key.Name + "-db"))
			Expect(sb.Spec.Method).To(Equal(cnpgv1.BackupMethodPlugin))
			Expect(sb.Spec.PluginConfiguration).To(Equal(&cnpgv1.BackupPluginConfiguration{Name: BarmanCloudPlugin}))
			Expect(sb.Spec.BackupOwnerReference).To(Equal("self"))
		})

		It("mounts the connection files and the CA certificate only, and migrates before the application starts", func() {
			dep := &appsv1.Deployment{}
			get(dep, key.Name)
			pod := dep.Spec.Template.Spec
			Expect(pod.SecurityContext.FSGroup).To(Equal(ptr.To(int64(10001))))
			Expect(pod.Volumes).To(HaveLen(1))
			projected := pod.Volumes[0].Projected
			Expect(projected.DefaultMode).To(Equal(ptr.To[int32](0o440)))
			Expect(projected.Sources).To(HaveLen(2))
			Expect(projected.Sources[0].Secret.Name).To(Equal(key.Name + "-db-app"))
			Expect(projected.Sources[1].Secret.Name).To(Equal(key.Name + "-db-ca"))
			Expect(projected.Sources[1].Secret.Items).To(Equal([]corev1.KeyToPath{{Key: "ca.crt", Path: "ca.crt"}}), "never the CA's private key")
			mount := corev1.VolumeMount{Name: "database", MountPath: "/var/run/secrets/aegis/database/", ReadOnly: true}
			Expect(pod.Containers[0].VolumeMounts).To(ConsistOf(mount))
			Expect(pod.InitContainers).To(HaveLen(1))
			migrate := pod.InitContainers[0]
			Expect(migrate.Name).To(Equal("migrate"))
			Expect(migrate.Image).To(Equal("registry.example.com/orders:v1"))
			Expect(migrate.Command).To(Equal([]string{"/app/migrate", "up"}))
			Expect(migrate.VolumeMounts).To(ConsistOf(mount))
			Expect(migrate.SecurityContext).To(Equal(pod.Containers[0].SecurityContext))
			Expect(migrate.Resources).To(Equal(pod.Containers[0].Resources))
		})

		It("is ready only once the database is, and a rerun then changes nothing", func() {
			setDeploymentAvailable()
			reconcile()
			_, c := application()
			Expect(c.Status).To(Equal(metav1.ConditionFalse))
			Expect(c.Reason).To(Equal(platform.ReasonDatabaseNotReady))
			Expect(c.Message).To(ContainSubstring("not started"))

			setClusterStatus("Setting up primary", metav1.ConditionFalse)
			reconcile()
			_, c = application()
			Expect(c.Reason).To(Equal(platform.ReasonDatabaseNotReady))
			Expect(c.Message).To(ContainSubstring("Setting up primary"))

			setClusterStatus(cnpgv1.PhaseHealthy, metav1.ConditionTrue)
			reconcile()
			_, c = application()
			Expect(c.Status).To(Equal(metav1.ConditionTrue))

			before := cluster().ResourceVersion
			r, rec := reconcilerWith(cfg)
			_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
			Expect(err).NotTo(HaveOccurred())
			Expect(cluster().ResourceVersion).To(Equal(before))
			Expect(rec.Events).To(BeEmpty())
		})

		It("applies a larger volume and more instances, keeping the bootstrap", func() {
			app, _ := application()
			app.Spec.Database.Storage = "5Gi"
			app.Spec.Database.Instances = 3
			Expect(k8sClient.Update(ctx, app)).To(Succeed())
			reconcile()
			c := cluster()
			Expect(c.Spec.StorageConfiguration.Size).To(Equal("5Gi"))
			Expect(c.Spec.Instances).To(Equal(3))
			Expect(c.Spec.Bootstrap.InitDB).NotTo(BeNil())
		})

		It("deletes the Cluster and the schedule with the application", func() {
			app, _ := application()
			Expect(k8sClient.Delete(ctx, app)).To(Succeed())
			Eventually(func() bool {
				reconcile()
				return apierrors.IsNotFound(k8sClient.Get(ctx, key, &platform.PlatformApplication{}))
			}).WithTimeout(5 * time.Second).Should(BeTrue())
			for _, obj := range []client.Object{&cnpgv1.Cluster{}, &cnpgv1.ScheduledBackup{}} {
				Expect(apierrors.IsNotFound(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: key.Name + "-db"}, obj))).To(BeTrue(), "%T still present", obj)
			}
		})

		It("refuses to remove the database, shrink it or add a restore", func() {
			app, _ := application()
			for _, change := range []struct {
				edit    func(*platform.PlatformApplication)
				message string
			}{
				{func(a *platform.PlatformApplication) { a.Spec.Database = nil }, "database cannot be removed"},
				{func(a *platform.PlatformApplication) { a.Spec.Database.Storage = "1Gi" }, "storage can grow but not shrink"},
				{func(a *platform.PlatformApplication) {
					a.Spec.Database.Restore = &platform.RestoreSpec{Backup: "orders-0123abcd"}
				}, "restore can only be set when the database is created"},
			} {
				edited := app.DeepCopy()
				change.edit(edited)
				Expect(k8sClient.Update(ctx, edited)).To(MatchError(ContainSubstring(change.message)))
			}
		})
	})

	It("restores from the named archive, up to the target time, in the tenant's store", func() {
		target := metav1.NewTime(time.Date(2026, 12, 11, 9, 30, 0, 0, time.FixedZone("CET", 3600)))
		Expect(k8sClient.Create(ctx, newApp(&platform.DatabaseSpec{
			Storage: "1Gi",
			Restore: &platform.RestoreSpec{Backup: "orders-0123abcd", TargetTime: &target},
		}))).To(Succeed())
		reconcile()
		c := cluster()
		Expect(c.Spec.Bootstrap.InitDB).To(BeNil())
		Expect(c.Spec.Bootstrap.Recovery).To(Equal(&cnpgv1.BootstrapRecovery{
			Source: "origin", Database: "app", Owner: "app",
			RecoveryTarget: &cnpgv1.RecoveryTarget{TargetTime: "2026-12-11T08:30:00Z"},
		}))
		Expect(c.Spec.ExternalClusters).To(ConsistOf(cnpgv1.ExternalCluster{
			Name: "origin",
			PluginConfiguration: &cnpgv1.PluginConfiguration{
				Name: BarmanCloudPlugin, Enabled: ptr.To(true), IsWALArchiver: ptr.To(false),
				Parameters: map[string]string{"barmanObjectName": "backups", "serverName": "orders-0123abcd"},
			},
		}))
		app, _ := application()
		Expect(c.Spec.Plugins[0].Parameters["serverName"]).To(Equal(key.Name+"-"+string(app.UID)[:8]), "writes to its own archive, not the one it restored")

		By("allowing the restore to be removed from the spec afterwards")
		app.Spec.Database.Restore = nil
		Expect(k8sClient.Update(ctx, app)).To(Succeed())
	})

	It("rejects database specs the API cannot serve", func() {
		for _, tc := range []struct {
			name    string
			app     func() *platform.PlatformApplication
			message string
		}{
			{"name too long", func() *platform.PlatformApplication {
				a := newApp(&platform.DatabaseSpec{Storage: "1Gi"})
				a.Name = "a23456789012345678901234567890123456789012345678"
				return a
			}, "at most 47 characters"},
			{"name starting with a digit", func() *platform.PlatformApplication {
				a := newApp(&platform.DatabaseSpec{Storage: "1Gi"})
				a.Name = "1orders"
				return a
			}, "must start with a letter"},
			{"storage too small", func() *platform.PlatformApplication { return newApp(&platform.DatabaseSpec{Storage: "512Mi"}) }, "from 1Gi to 100Gi"},
			{"storage not a quantity", func() *platform.PlatformApplication { return newApp(&platform.DatabaseSpec{Storage: "lots"}) }, "from 1Gi to 100Gi"},
			{"too many instances", func() *platform.PlatformApplication {
				return newApp(&platform.DatabaseSpec{Storage: "1Gi", Instances: 4})
			}, "spec.database.instances"},
			{"a secret called database", func() *platform.PlatformApplication {
				a := newApp(&platform.DatabaseSpec{Storage: "1Gi"})
				a.Spec.Secrets = []platform.SecretSpec{{Name: "database"}}
				return a
			}, `a secret cannot be called "database"`},
			{"a backup name that is not one", func() *platform.PlatformApplication {
				return newApp(&platform.DatabaseSpec{Storage: "1Gi", Restore: &platform.RestoreSpec{Backup: "../team-orders"}})
			}, "spec.database.restore.backup"},
		} {
			err := k8sClient.Create(ctx, tc.app())
			Expect(err).To(MatchError(ContainSubstring(tc.message)), tc.name)
			Expect(tc.app().Validate()).To(HaveOccurred(), "Validate() agrees: %s", tc.name)
		}
	})

	It("reports a missing CloudNativePG instead of creating anything", func() {
		Expect(k8sClient.Create(ctx, newApp(&platform.DatabaseSpec{Storage: "1Gi"}))).To(Succeed())
		r, _ := reconcilerWith(DatabaseConfig{})
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())
		_, c := application()
		Expect(c.Reason).To(Equal(platform.ReasonReconcileFailed))
		Expect(c.Message).To(ContainSubstring("CloudNativePG"))
		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: key.Name + "-db"}, &cnpgv1.Cluster{}))).To(BeTrue())
		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, key, &appsv1.Deployment{}))).To(BeTrue())
	})

	It("refuses to take over a Cluster it does not own", func() {
		foreign := &cnpgv1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: key.Name + "-db", Namespace: ns}, Spec: cnpgv1.ClusterSpec{Instances: 1, StorageConfiguration: cnpgv1.StorageConfiguration{Size: "1Gi"}}}
		Expect(k8sClient.Create(ctx, foreign)).To(Succeed())
		Expect(k8sClient.Create(ctx, newApp(&platform.DatabaseSpec{Storage: "1Gi"}))).To(Succeed())
		r, _ := reconcilerWith(cfg)
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		Expect(err).To(MatchError(ContainSubstring("refusing to adopt")))
		Expect(cluster().Spec.ImageName).To(BeEmpty(), "the foreign Cluster is untouched")
	})
})
