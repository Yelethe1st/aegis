package main

import (
	"crypto/tls"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
	"github.com/Yelethe1st/aegis/internal/controller"
	cnpgv1 "github.com/cloudnative-pg/api/pkg/api/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
	"sigs.k8s.io/controller-runtime/pkg/metrics/filters"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

func main() {
	var metricsAddr, probes, metricsCertPath, metricsCertName, metricsCertKey, exposureDomain, gateway, secretStore, databaseImage, databaseObjectStore, databaseBackupSchedule, modelRuntimeImage string
	var secretRefresh time.Duration
	var leader, secureMetrics, enableHTTP2 bool
	// The metrics flags follow the Kubebuilder v4 scaffold: HTTPS with
	// authentication (TokenReview) and authorization (SubjectAccessReview).
	flag.StringVar(&metricsAddr, "metrics-bind-address", "0", "Metrics listener, e.g. :8443 for HTTPS; 0 disables it")
	flag.BoolVar(&secureMetrics, "metrics-secure", true, "Serve metrics over HTTPS, authenticated and authorized by the API server")
	flag.StringVar(&metricsCertPath, "metrics-cert-path", "", "Directory with the metrics serving certificate; empty uses a self-signed one")
	flag.StringVar(&metricsCertName, "metrics-cert-name", "tls.crt", "Metrics serving certificate file name")
	flag.StringVar(&metricsCertKey, "metrics-cert-key", "tls.key", "Metrics serving key file name")
	flag.BoolVar(&enableHTTP2, "enable-http2", false, "Enable HTTP/2 for the metrics server")
	flag.StringVar(&probes, "health-probe-bind-address", ":8081", "Health listener")
	flag.BoolVar(&leader, "leader-elect", true, "Enable leader election")
	flag.StringVar(&exposureDomain, "exposure-domain", "", "Domain exposed applications are published under, as <name>.<namespace>.<domain>; empty disables exposure")
	flag.StringVar(&gateway, "gateway", "", "Platform Gateway exposed applications attach to, as <namespace>/<name>")
	flag.StringVar(&secretStore, "secret-store", "", "SecretStore, in every tenant namespace, that applications' secrets are read from; empty disables secrets")
	flag.DurationVar(&secretRefresh, "secret-refresh-interval", time.Hour, "How often each secret is re-read from the store, so rotated values reach the Pods")
	flag.StringVar(&databaseImage, "database-image", "", "PostgreSQL image, pinned by digest, that applications' databases run; empty disables databases")
	flag.StringVar(&databaseObjectStore, "database-object-store", "", "Barman Cloud ObjectStore, in every tenant namespace, that databases are backed up to")
	flag.StringVar(&databaseBackupSchedule, "database-backup-schedule", "0 0 2 * * *", "When each database takes a base backup, as a six-field cron with seconds first; WAL is archived continuously")
	flag.StringVar(&modelRuntimeImage, "model-runtime-image", "", "llama.cpp server image, pinned by digest, that ModelDeployments run; empty disables model deployments")
	opts := zap.Options{}
	opts.BindFlags(flag.CommandLine)
	flag.Parse()
	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))

	var tlsOpts []func(*tls.Config)
	if !enableHTTP2 {
		// HTTP/2 Stream Cancellation and Rapid Reset (CVE-2023-44487, CVE-2023-39325).
		tlsOpts = append(tlsOpts, func(c *tls.Config) { c.NextProtos = []string{"http/1.1"} })
	}
	metricsOpts := metricsserver.Options{BindAddress: metricsAddr, SecureServing: secureMetrics, TLSOpts: tlsOpts}
	if secureMetrics {
		metricsOpts.FilterProvider = filters.WithAuthenticationAndAuthorization
	}
	if metricsCertPath != "" {
		metricsOpts.CertDir, metricsOpts.CertName, metricsOpts.KeyName = metricsCertPath, metricsCertName, metricsCertKey
	}

	scheme := runtime.NewScheme()
	must(clientgoscheme.AddToScheme(scheme))
	must(platform.AddToScheme(scheme))
	must(gatewayv1.Install(scheme))
	must(cnpgv1.AddToScheme(scheme))
	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme: scheme, Metrics: metricsOpts, HealthProbeBindAddress: probes,
		LeaderElection: leader, LeaderElectionID: "aegis." + platform.GroupName,
		// Rollouts are unstructured; read them from the cache like the
		// built-in kinds instead of from the API server on every reconcile.
		Client: client.Options{Cache: &client.CacheOptions{Unstructured: true}},
	})
	must(err)
	// Argo Rollouts is optional: without it, Canary applications report that
	// it is missing and everything else works.
	rollouts, err := controller.RolloutsServed(mgr.GetRESTMapper())
	must(err)
	ctrl.Log.Info("checked for Argo Rollouts", "rolloutsAvailable", rollouts)
	// Exposure is optional too: it needs Gateway API and a platform Gateway.
	exposure := controller.ExposureConfig{Domain: exposureDomain}
	if gateway != "" {
		ns, name, ok := strings.Cut(gateway, "/")
		if !ok || ns == "" || name == "" {
			must(fmt.Errorf("--gateway must be <namespace>/<name>, got %q", gateway))
		}
		exposure.Gateway = types.NamespacedName{Namespace: ns, Name: name}
	}
	routes, err := controller.HTTPRoutesServed(mgr.GetRESTMapper())
	must(err)
	exposure.Available = routes && exposure.Domain != "" && exposure.Gateway.Name != ""
	ctrl.Log.Info("checked for Gateway API", "httpRoutesServed", routes, "exposureAvailable", exposure.Available, "domain", exposure.Domain, "gateway", gateway)
	// So are secrets: they need the External Secrets Operator and a store.
	externalSecrets, err := controller.ExternalSecretsServed(mgr.GetRESTMapper())
	must(err)
	if secretRefresh < time.Second {
		must(fmt.Errorf("--secret-refresh-interval must be at least 1s, got %s", secretRefresh))
	}
	secrets := controller.SecretsConfig{Store: secretStore, RefreshInterval: secretRefresh, Available: externalSecrets && secretStore != ""}
	ctrl.Log.Info("checked for the External Secrets Operator", "externalSecretsServed", externalSecrets, "secretsAvailable", secrets.Available, "store", secretStore, "refreshInterval", secretRefresh)
	// And databases: they need CloudNativePG, an image and a backup store.
	cnpg, err := controller.DatabasesServed(mgr.GetRESTMapper())
	must(err)
	if databaseImage != "" && !strings.Contains(databaseImage, "@sha256:") {
		must(fmt.Errorf("--database-image must be pinned by digest, got %q", databaseImage))
	}
	databases := controller.DatabaseConfig{Image: databaseImage, ObjectStore: databaseObjectStore, BackupSchedule: databaseBackupSchedule,
		Available: cnpg && databaseImage != "" && databaseObjectStore != ""}
	ctrl.Log.Info("checked for CloudNativePG", "clustersServed", cnpg, "databasesAvailable", databases.Available, "image", databaseImage, "objectStore", databaseObjectStore, "backupSchedule", databaseBackupSchedule)
	must((&controller.ApplicationReconciler{
		Client:            mgr.GetClient(),
		Scheme:            scheme,
		Recorder:          mgr.GetEventRecorder("aegis-controller"),
		RolloutsAvailable: rollouts,
		Exposure:          exposure,
		Secrets:           secrets,
		Databases:         databases,
	}).SetupWithManager(mgr))
	// Model deployments need only the runtime image the platform pins (ADR 0024).
	if modelRuntimeImage != "" && !strings.Contains(modelRuntimeImage, "@sha256:") {
		must(fmt.Errorf("--model-runtime-image must be pinned by digest, got %q", modelRuntimeImage))
	}
	ctrl.Log.Info("configured the model runtime", "modelRuntimeImage", modelRuntimeImage)
	must((&controller.ModelReconciler{
		Client:   mgr.GetClient(),
		Scheme:   scheme,
		Recorder: mgr.GetEventRecorder("aegis-controller"),
		Runtime:  controller.ModelRuntimeConfig{Image: modelRuntimeImage},
	}).SetupWithManager(mgr))
	// Registered with controller-runtime's registry, next to its reconcile and
	// work queue metrics, and served on the same endpoint.
	must(metrics.Registry.Register(&controller.ReadyCollector{Reader: mgr.GetCache()}))
	must(mgr.AddHealthzCheck("healthz", healthz.Ping))
	must(mgr.AddReadyzCheck("readyz", healthz.Ping))
	must(mgr.Start(ctrl.SetupSignalHandler()))
}
func must(err error) {
	if err != nil {
		ctrl.Log.Error(err, "controller failed")
		os.Exit(1)
	}
}
