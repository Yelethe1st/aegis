package controller

import (
	"fmt"
	"time"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
	cnpgv1 "github.com/cloudnative-pg/api/pkg/api/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

// DatabaseConfig is how this cluster runs applications' databases through
// CloudNativePG and its Barman Cloud plugin (ADR 0021).
type DatabaseConfig struct {
	// Image is the PostgreSQL operand image, pinned by digest. The tenant
	// image policy admits exactly this digest. Empty disables databases.
	Image string
	// ObjectStore is the Barman Cloud ObjectStore the platform configures
	// in every tenant namespace, writing to that tenant's bucket only.
	ObjectStore string
	// BackupSchedule is when each database takes a base backup, as
	// CloudNativePG's six-field cron (seconds first).
	BackupSchedule string
	// Available is set when the cluster serves CloudNativePG's Cluster and
	// Image and ObjectStore are configured.
	Available bool
}

// BarmanCloudPlugin is the Barman Cloud plugin's name in CloudNativePG.
const BarmanCloudPlugin = "barman-cloud.cloudnative-pg.io"

const (
	// databaseName and databaseOwner are the database CloudNativePG creates
	// for the application, and the role that owns it.
	databaseName  = "app"
	databaseOwner = "app"
	// restoreSource names the archive a restored database is read from.
	restoreSource = "origin"
	// archiveTimeout bounds how much committed data a restore can lose on
	// a quiet database: PostgreSQL archives a WAL segment at least this
	// often when anything was written.
	archiveTimeout = "60s"
	databaseVolume = "database"
	migrationName  = "migrate"
)

var clusterGVK = cnpgv1.SchemeGroupVersion.WithKind("Cluster")

// DatabasesServed reports whether the cluster serves CloudNativePG's
// Cluster kind, i.e. whether the operator's CRDs are installed.
func DatabasesServed(mapper meta.RESTMapper) (bool, error) {
	_, err := mapper.RESTMapping(clusterGVK.GroupKind(), clusterGVK.Version)
	if meta.IsNoMatchError(err) {
		return false, nil
	}
	return err == nil, err
}

// databaseClusterName names the application's CloudNativePG Cluster and,
// through it, the Services and Secrets CloudNativePG creates.
func databaseClusterName(app *platform.PlatformApplication) string {
	return app.Name + "-db"
}

// backupName is the archive an application's database writes to: its name
// plus the start of its UID, so an application deleted and created again
// never writes into the archive of the one before.
func backupName(app *platform.PlatformApplication) string {
	return app.Name + "-" + string(app.UID)[:8]
}

// mutateCluster sets the fields Aegis owns on the Cluster, leaving the ones
// CloudNativePG's webhook defaults, so a rerun changes nothing. The
// bootstrap is written only when the Cluster is created: CloudNativePG
// reads it once.
func mutateCluster(c *cnpgv1.Cluster, app *platform.PlatformApplication, cfg DatabaseConfig) {
	d := app.Spec.Database
	if c.Labels == nil {
		c.Labels = map[string]string{}
	}
	c.Labels[platform.ApplicationLabel] = app.Name
	s := &c.Spec
	// CloudNativePG copies these labels to the instance Pods and their
	// volumes, and patches them onto running Pods without a restart. The
	// platform's database PodMonitor selects on the label and turns it into
	// each series' application (config/data/monitoring). Not
	// ApplicationLabel: the application's Service selects on that.
	if s.InheritedMetadata == nil {
		s.InheritedMetadata = &cnpgv1.EmbeddedObjectMetadata{}
	}
	if s.InheritedMetadata.Labels == nil {
		s.InheritedMetadata.Labels = map[string]string{}
	}
	s.InheritedMetadata.Labels[platform.DatabaseLabel] = app.Name
	s.Instances = int(d.Instances)
	s.ImageName = cfg.Image
	s.StorageConfiguration.Size = d.Storage
	s.Resources = d.Resources
	s.EnableSuperuserAccess = ptr.To(false)
	if s.PostgresConfiguration.Parameters == nil {
		s.PostgresConfiguration.Parameters = map[string]string{}
	}
	s.PostgresConfiguration.Parameters["archive_timeout"] = archiveTimeout
	// Enabled is written although the CRD defaults it, so the stored
	// Cluster matches what Aegis writes and a rerun changes nothing.
	plugin := cnpgv1.PluginConfiguration{
		Name:          BarmanCloudPlugin,
		Enabled:       ptr.To(true),
		IsWALArchiver: ptr.To(true),
		Parameters:    map[string]string{"barmanObjectName": cfg.ObjectStore, "serverName": backupName(app)},
	}
	found := false
	for i := range s.Plugins {
		if s.Plugins[i].Name == BarmanCloudPlugin {
			s.Plugins[i] = plugin
			found = true
		}
	}
	if !found {
		s.Plugins = append(s.Plugins, plugin)
	}
	if !c.CreationTimestamp.IsZero() {
		return
	}
	r := d.Restore
	if r == nil {
		s.Bootstrap = &cnpgv1.BootstrapConfiguration{InitDB: &cnpgv1.BootstrapInitDB{Database: databaseName, Owner: databaseOwner}}
		return
	}
	recovery := &cnpgv1.BootstrapRecovery{Source: restoreSource, Database: databaseName, Owner: databaseOwner}
	if r.TargetTime != nil {
		recovery.RecoveryTarget = &cnpgv1.RecoveryTarget{TargetTime: r.TargetTime.UTC().Format(time.RFC3339)}
	}
	s.Bootstrap = &cnpgv1.BootstrapConfiguration{Recovery: recovery}
	s.ExternalClusters = []cnpgv1.ExternalCluster{{
		Name: restoreSource,
		PluginConfiguration: &cnpgv1.PluginConfiguration{
			Name:          BarmanCloudPlugin,
			Enabled:       ptr.To(true),
			IsWALArchiver: ptr.To(false),
			Parameters:    map[string]string{"barmanObjectName": cfg.ObjectStore, "serverName": r.Backup},
		},
	}}
}

// mutateScheduledBackup sets the daily base backup, plus one as soon as the
// database exists. The Backup objects it creates belong to it, so they go
// when the application does; the backups themselves stay in the store for
// its retention period.
func mutateScheduledBackup(sb *cnpgv1.ScheduledBackup, app *platform.PlatformApplication, cfg DatabaseConfig) {
	if sb.Labels == nil {
		sb.Labels = map[string]string{}
	}
	sb.Labels[platform.ApplicationLabel] = app.Name
	s := &sb.Spec
	s.Schedule = cfg.BackupSchedule
	s.Immediate = ptr.To(true)
	s.Cluster = cnpgv1.LocalObjectReference{Name: databaseClusterName(app)}
	s.Method = cnpgv1.BackupMethodPlugin
	s.PluginConfiguration = &cnpgv1.BackupPluginConfiguration{Name: BarmanCloudPlugin}
	s.BackupOwnerReference = "self"
}

// clusterReadiness reports whether the database serves. CloudNativePG's
// status has no observedGeneration, so right after a change the Ready
// condition can still describe the previous spec; the phase changes as soon
// as the operator starts acting on it.
func clusterReadiness(c *cnpgv1.Cluster) (readiness, bool) {
	ready := meta.FindStatusCondition(c.Status.Conditions, string(cnpgv1.ConditionClusterReady))
	if ready != nil && ready.Status == metav1.ConditionTrue && c.Status.Phase == cnpgv1.PhaseHealthy {
		return readiness{}, true
	}
	phase := c.Status.Phase
	if phase == "" {
		phase = "not started"
	}
	return notReady(platform.ReasonDatabaseNotReady, fmt.Sprintf("Waiting for database %s: %s", c.Name, phase)), false
}

// databaseVolumes is the application's connection files: every key of the
// Secret CloudNativePG writes for the app role, and the server's CA
// certificate, never its key.
func databaseVolumes(app *platform.PlatformApplication) []corev1.Volume {
	if app.Spec.Database == nil {
		return nil
	}
	cluster := databaseClusterName(app)
	return []corev1.Volume{{
		Name: databaseVolume,
		VolumeSource: corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{
			DefaultMode: ptr.To[int32](0o440),
			Sources: []corev1.VolumeProjection{
				{Secret: &corev1.SecretProjection{LocalObjectReference: corev1.LocalObjectReference{Name: cluster + "-app"}}},
				{Secret: &corev1.SecretProjection{
					LocalObjectReference: corev1.LocalObjectReference{Name: cluster + "-ca"},
					Items:                []corev1.KeyToPath{{Key: "ca.crt", Path: "ca.crt"}},
				}},
			},
		}},
	}}
}

func databaseMounts(app *platform.PlatformApplication) []corev1.VolumeMount {
	if app.Spec.Database == nil {
		return nil
	}
	return []corev1.VolumeMount{{Name: databaseVolume, MountPath: platform.DatabaseMountDir, ReadOnly: true}}
}

// migrationContainers is the init container that runs the application's
// migrations, hardened like the application's own container.
func migrationContainers(app *platform.PlatformApplication) []corev1.Container {
	d := app.Spec.Database
	if d == nil || d.Migrations == nil {
		return nil
	}
	c := appContainer(app)
	return []corev1.Container{{
		Name:                     migrationName,
		Image:                    c.Image,
		ImagePullPolicy:          c.ImagePullPolicy,
		Command:                  d.Migrations.Command,
		TerminationMessagePath:   c.TerminationMessagePath,
		TerminationMessagePolicy: c.TerminationMessagePolicy,
		Resources:                c.Resources,
		SecurityContext:          c.SecurityContext,
		VolumeMounts:             databaseMounts(app),
	}}
}
