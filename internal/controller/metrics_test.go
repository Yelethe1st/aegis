package controller

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
)

func application(ns, name string, generation int64, conditions ...metav1.Condition) *platform.PlatformApplication {
	return &platform.PlatformApplication{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, Generation: generation},
		Status:     platform.PlatformApplicationStatus{Conditions: conditions},
	}
}

func readyCondition(status metav1.ConditionStatus, observed int64) metav1.Condition {
	return metav1.Condition{Type: platform.ConditionReady, Status: status, ObservedGeneration: observed, Reason: "Test"}
}

func metricsClient(t *testing.T, funcs interceptor.Funcs, objects ...client.Object) client.Client {
	t.Helper()
	s := runtime.NewScheme()
	if err := platform.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	return fake.NewClientBuilder().WithScheme(s).WithObjects(objects...).WithInterceptorFuncs(funcs).Build()
}

func TestReadyCollector(t *testing.T) {
	c := metricsClient(t, interceptor.Funcs{},
		application("team-payments", "ready", 2, readyCondition(metav1.ConditionTrue, 2)),
		application("team-payments", "rolling-out", 1, readyCondition(metav1.ConditionFalse, 1)),
		// Ready for an older spec is not ready for the current one.
		application("team-orders", "stale", 3, readyCondition(metav1.ConditionTrue, 2)),
		application("team-orders", "new", 1),
		&platform.ModelDeployment{
			ObjectMeta: metav1.ObjectMeta{Namespace: "team-payments", Name: "assistant", Generation: 1},
			Status:     platform.ModelDeploymentStatus{Conditions: []metav1.Condition{readyCondition(metav1.ConditionTrue, 1)}},
		},
		&platform.ModelDeployment{
			ObjectMeta: metav1.ObjectMeta{Namespace: "team-orders", Name: "loading", Generation: 2},
			Status:     platform.ModelDeploymentStatus{Conditions: []metav1.Condition{readyCondition(metav1.ConditionFalse, 2)}},
		},
	)
	want := `
# HELP aegis_modeldeployment_ready 1 if the ModelDeployment's Ready condition is True for its current generation, otherwise 0.
# TYPE aegis_modeldeployment_ready gauge
aegis_modeldeployment_ready{name="loading",namespace="team-orders"} 0
aegis_modeldeployment_ready{name="assistant",namespace="team-payments"} 1
# HELP aegis_platformapplication_ready 1 if the PlatformApplication's Ready condition is True for its current generation, otherwise 0.
# TYPE aegis_platformapplication_ready gauge
aegis_platformapplication_ready{name="new",namespace="team-orders"} 0
aegis_platformapplication_ready{name="stale",namespace="team-orders"} 0
aegis_platformapplication_ready{name="ready",namespace="team-payments"} 1
aegis_platformapplication_ready{name="rolling-out",namespace="team-payments"} 0
`
	if err := testutil.CollectAndCompare(&ReadyCollector{Reader: c}, strings.NewReader(want)); err != nil {
		t.Fatal(err)
	}
}

func TestReadyCollectorReportsListFailureAsScrapeError(t *testing.T) {
	c := metricsClient(t, interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
			return errors.New("cache not synced")
		},
	}, application("team-payments", "ready", 1, readyCondition(metav1.ConditionTrue, 1)))
	reg := prometheus.NewPedanticRegistry()
	reg.MustRegister(&ReadyCollector{Reader: c})
	// A gathering error, not a series of zeros that would page every tenant.
	if _, err := reg.Gather(); err == nil || !strings.Contains(err.Error(), "cache not synced") {
		t.Fatalf("Gather() error = %v, want the list failure", err)
	}
}
