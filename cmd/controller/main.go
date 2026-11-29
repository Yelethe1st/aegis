package main

import (
	"flag"
	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
	"github.com/Yelethe1st/aegis/internal/controller"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"os"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

func main() {
	var metrics, probes string
	var leader bool
	flag.StringVar(&metrics, "metrics-bind-address", "127.0.0.1:8080", "Metrics listener; use 0 to disable")
	flag.StringVar(&probes, "health-probe-bind-address", ":8081", "Health listener")
	flag.BoolVar(&leader, "leader-elect", true, "Enable leader election")
	opts := zap.Options{}
	opts.BindFlags(flag.CommandLine)
	flag.Parse()
	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))
	scheme := runtime.NewScheme()
	must(clientgoscheme.AddToScheme(scheme))
	must(platform.AddToScheme(scheme))
	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{Scheme: scheme, Metrics: metricsserver.Options{BindAddress: metrics}, HealthProbeBindAddress: probes, LeaderElection: leader, LeaderElectionID: "aegis." + platform.GroupName})
	must(err)
	must((&controller.ApplicationReconciler{
		Client:   mgr.GetClient(),
		Scheme:   scheme,
		Recorder: mgr.GetEventRecorder("aegis-controller"),
	}).SetupWithManager(mgr))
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
