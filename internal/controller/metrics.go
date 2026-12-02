package controller

import (
	"context"
	"time"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ReadyMetricName is the gauge the alert rules in config/prometheus use.
const ReadyMetricName = "aegis_platformapplication_ready"

var readyDesc = prometheus.NewDesc(
	ReadyMetricName,
	"1 if the PlatformApplication's Ready condition is True for its current generation, otherwise 0.",
	[]string{"namespace", "name"}, nil,
)

// ReadyCollector reports each PlatformApplication's readiness when Prometheus
// scrapes, read from the manager's cache, like kube-state-metrics does for
// built-in kinds. Reading at scrape time means a deleted application's series
// disappears with it, and every replica (not only the leader) reports the
// same values.
type ReadyCollector struct {
	Reader  client.Reader
	Timeout time.Duration
}

func (c *ReadyCollector) Describe(ch chan<- *prometheus.Desc) { ch <- readyDesc }

func (c *ReadyCollector) Collect(ch chan<- prometheus.Metric) {
	timeout := c.Timeout
	if timeout == 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var apps platform.PlatformApplicationList
	if err := c.Reader.List(ctx, &apps); err != nil {
		// Report the failure as a scrape error rather than as "not ready".
		ch <- prometheus.NewInvalidMetric(readyDesc, err)
		ctrl.Log.WithName("metrics").Error(err, "listing PlatformApplications for metrics")
		return
	}
	for i := range apps.Items {
		app := &apps.Items[i]
		ch <- prometheus.MustNewConstMetric(readyDesc, prometheus.GaugeValue, readyValue(app), app.Namespace, app.Name)
	}
}

// readyValue is 1 only when Ready is True and was computed for the current
// spec, the same rule aegisctl status applies.
func readyValue(app *platform.PlatformApplication) float64 {
	c := meta.FindStatusCondition(app.Status.Conditions, platform.ConditionReady)
	if c != nil && c.Status == metav1.ConditionTrue && c.ObservedGeneration >= app.Generation {
		return 1
	}
	return 0
}
