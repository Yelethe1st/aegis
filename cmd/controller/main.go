package main

import (
	"crypto/tls"
	"flag"
	"os"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
	"github.com/Yelethe1st/aegis/internal/controller"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
	"sigs.k8s.io/controller-runtime/pkg/metrics/filters"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

func main() {
	var metricsAddr, probes, metricsCertPath, metricsCertName, metricsCertKey string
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
	must((&controller.ApplicationReconciler{
		Client:            mgr.GetClient(),
		Scheme:            scheme,
		Recorder:          mgr.GetEventRecorder("aegis-controller"),
		RolloutsAvailable: rollouts,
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
