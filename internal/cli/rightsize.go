package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
)

// podUsage is one Pod's current use of the application container.
type podUsage struct {
	Pod         string
	CPUMilli    int64
	MemoryBytes int64
}

// usageReader reads current use; metrics-server in a cluster.
type usageReader interface {
	current(ctx context.Context, ns, app string) ([]podUsage, error)
}

// usageHistory is usage over a window: the 95th percentile of the
// application's total CPU, and the highest per-Pod 95th percentile of memory.
type usageHistory struct {
	Window         string
	TotalCPUMilli  int64
	PodMemoryBytes int64
}

type historyReader interface {
	history(ctx context.Context, ns, app, window string) (*usageHistory, error)
}

// metricsAPIUsage reads the resource metrics API (metrics.k8s.io), which
// metrics-server serves. A GET through the read-only client.
type metricsAPIUsage struct{ cs kubernetes.Interface }

func (m *metricsAPIUsage) current(ctx context.Context, ns, app string) ([]podUsage, error) {
	selector := labels.SelectorFromSet(labels.Set{platform.ApplicationLabel: app}).String()
	raw, err := m.cs.CoreV1().RESTClient().Get().AbsPath("/apis/metrics.k8s.io/v1beta1/namespaces", ns, "pods").
		Param("labelSelector", selector).DoRaw(ctx)
	if err != nil {
		return nil, fmt.Errorf("read Pod metrics in %s (is metrics-server installed?): %w", ns, err)
	}
	var list struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Containers []struct {
				Name  string              `json:"name"`
				Usage corev1.ResourceList `json:"usage"`
			} `json:"containers"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("decode Pod metrics: %w", err)
	}
	out := []podUsage{}
	for _, item := range list.Items {
		for _, c := range item.Containers {
			if c.Name == "app" {
				out = append(out, podUsage{Pod: item.Metadata.Name, CPUMilli: c.Usage.Cpu().MilliValue(), MemoryBytes: c.Usage.Memory().Value()})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Pod < out[j].Pod })
	return out, nil
}

// prometheusHistory queries a Prometheus HTTP API with cAdvisor metrics.
// It must be a tenant-scoped endpoint, such as the platform's
// kube-rbac-proxy and prom-label-proxy (ADR 0020): a shared Prometheus would
// show the assistant every tenant's usage. Only GET requests are made, each
// naming its namespace in the namespace parameter that endpoint authorizes.
type prometheusHistory struct {
	base    *url.URL
	timeout time.Duration
	client  *http.Client
}

var promWindow = regexp.MustCompile(`^[1-9][0-9]*[mhdw]$`)

func (p *prometheusHistory) history(ctx context.Context, ns, app, window string) (*usageHistory, error) {
	// Pods of a Deployment or Rollout are named <app>-<template hash>-<suffix>,
	// with no dashes in either part, so another application's Pods never match.
	sel := fmt.Sprintf(`namespace=%q,pod=~%q,container="app"`, ns, app+"-[a-z0-9]+-[a-z0-9]+")
	cpu, err := p.scalar(ctx, ns, fmt.Sprintf(`quantile_over_time(0.95, sum(rate(container_cpu_usage_seconds_total{%s}[5m]))[%s:1m])`, sel, window))
	if err != nil {
		return nil, err
	}
	mem, err := p.scalar(ctx, ns, fmt.Sprintf(`max(quantile_over_time(0.95, container_memory_working_set_bytes{%s}[%s]))`, sel, window))
	if err != nil {
		return nil, err
	}
	return &usageHistory{Window: window, TotalCPUMilli: int64(math.Ceil(cpu * 1000)), PodMemoryBytes: int64(math.Ceil(mem))}, nil
}

func (p *prometheusHistory) scalar(ctx context.Context, ns, query string) (float64, error) {
	u := p.base.JoinPath("api/v1/query")
	// Prometheus itself ignores the namespace parameter.
	u.RawQuery = url.Values{"query": {query}, "namespace": {ns}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return 0, err
	}
	client := p.client
	if client == nil {
		client = &http.Client{Timeout: p.timeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("query Prometheus: %w", err)
	}
	defer resp.Body.Close()
	var body struct {
		Status string `json:"status"`
		Error  string `json:"error"`
		Data   struct {
			Result []struct {
				Value [2]any `json:"value"`
			} `json:"result"`
		} `json:"data"`
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return 0, errors.New("Prometheus refused the credentials (HTTP 401): it needs a token, such as the assistant's, over HTTPS")
	case http.StatusForbidden:
		return 0, fmt.Errorf("Prometheus refused access to namespace %s (HTTP 403)", ns)
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 1<<20)).Decode(&body); err != nil {
		return 0, fmt.Errorf("decode Prometheus response (HTTP %d): %w", resp.StatusCode, err)
	}
	if body.Status != "success" {
		return 0, fmt.Errorf("Prometheus: %s", body.Error)
	}
	if len(body.Data.Result) == 0 {
		return 0, errors.New("Prometheus has no usage history for this application in the window")
	}
	s, _ := body.Data.Result[0].Value[1].(string)
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("Prometheus returned %q", s)
	}
	return v, nil
}

// requests returns the application container's defaulted requests and limits.
func requests(app *platform.PlatformApplication) (cpuReq, memReq, cpuLim, memLim resource.Quantity) {
	a := app.DeepCopy()
	a.Default()
	r := a.Spec.Resources
	return r.Requests[corev1.ResourceCPU], r.Requests[corev1.ResourceMemory], r.Limits[corev1.ResourceCPU], r.Limits[corev1.ResourceMemory]
}

type podUsageOutput struct {
	Pod                    string `json:"pod"`
	CPU                    string `json:"cpu"`
	Memory                 string `json:"memory"`
	CPUPercentOfRequest    int64  `json:"cpuPercentOfRequest"`
	MemoryPercentOfRequest int64  `json:"memoryPercentOfRequest"`
}

type usageOutput struct {
	Source string `json:"source"`
	// Per Pod, from the declaration (with Aegis's defaults).
	CPURequest    string `json:"cpuRequest"`
	MemoryRequest string `json:"memoryRequest"`
	CPULimit      string `json:"cpuLimit"`
	MemoryLimit   string `json:"memoryLimit"`
	Autoscaled    bool   `json:"autoscaled"`
	// Across the running Pods.
	ReservedCPU    string           `json:"reservedCPU"`
	ReservedMemory string           `json:"reservedMemory"`
	UsedCPU        string           `json:"usedCPU"`
	UsedMemory     string           `json:"usedMemory"`
	Pods           []podUsageOutput `json:"pods"`
}

func milli(m int64) string  { return resource.NewMilliQuantity(m, resource.DecimalSI).String() }
func bytesQ(b int64) string { return resource.NewQuantity(b, resource.BinarySI).String() }

func percent(used, of int64) int64 {
	if of <= 0 {
		return 0
	}
	return int64(math.Round(float64(used) * 100 / float64(of)))
}

func (t *tools) getUsage(parent context.Context, _ *mcp.CallToolRequest, in applicationInput) (*mcp.CallToolResult, usageOutput, error) {
	out := usageOutput{Source: "metrics-server: current use, one sample", Pods: []podUsageOutput{}}
	ctx, cancel := t.ctx(parent)
	defer cancel()
	app, err := t.application(ctx, in.Namespace, in.Name)
	if err != nil {
		return nil, out, err
	}
	pods, err := t.usage.current(ctx, in.Namespace, in.Name)
	if err != nil {
		return nil, out, err
	}
	cpuReq, memReq, cpuLim, memLim := requests(app)
	out.CPURequest, out.MemoryRequest, out.CPULimit, out.MemoryLimit = cpuReq.String(), memReq.String(), cpuLim.String(), memLim.String()
	out.Autoscaled = app.Spec.Autoscaling != nil
	var usedCPU, usedMem int64
	for _, p := range pods {
		usedCPU += p.CPUMilli
		usedMem += p.MemoryBytes
		out.Pods = append(out.Pods, podUsageOutput{Pod: p.Pod, CPU: milli(p.CPUMilli), Memory: bytesQ(p.MemoryBytes),
			CPUPercentOfRequest: percent(p.CPUMilli, cpuReq.MilliValue()), MemoryPercentOfRequest: percent(p.MemoryBytes, memReq.Value())})
	}
	n := int64(len(pods))
	out.ReservedCPU, out.ReservedMemory = milli(n*cpuReq.MilliValue()), bytesQ(n*memReq.Value())
	out.UsedCPU, out.UsedMemory = milli(usedCPU), bytesQ(usedMem)
	return nil, out, nil
}

// Right-sizing rules (ADR 0017).
const (
	targetCPUPercent = 70 // a fixed-size application's CPU request is sized for 70% use at the 95th percentile
	memoryHeadroom   = 1.3
	cpuStepMilli     = 10
	minCPUMilli      = 10
	memoryStep       = 16 << 20
	minMemory        = 32 << 20
)

type rightsizingInput struct {
	Namespace string `json:"namespace" jsonschema:"tenant namespace"`
	Name      string `json:"name" jsonschema:"PlatformApplication name"`
	Window    string `json:"window,omitempty" jsonschema:"history window when Prometheus is configured, such as 7d (default) or 24h"`
}

type recommendation struct {
	Source     string `json:"source"`
	Confidence string `json:"confidence"`
	// Usage the recommendation is based on.
	TotalCPU  string `json:"totalCPU"`
	PodMemory string `json:"podMemory"`
	// Requests reserved across the Pods, before and after.
	ReservedCPUBefore    string        `json:"reservedCPUBefore"`
	ReservedCPUAfter     string        `json:"reservedCPUAfter"`
	ReservedMemoryBefore string        `json:"reservedMemoryBefore"`
	ReservedMemoryAfter  string        `json:"reservedMemoryAfter"`
	Change               changeRequest `json:"change"`
	Unchanged            bool          `json:"unchanged"`
	// Cost is set when the server was given prices (--cpu-price, --memory-price).
	Cost  *costEstimate `json:"cost,omitempty"`
	Notes []string      `json:"notes"`

	// The reserved totals above as numbers, for the cost estimate.
	cpuMilliBefore, cpuMilliAfter, memBytesBefore, memBytesAfter int64
}

// hoursPerMonth is the month OpenCost uses for monthly rates (365 * 24 / 12).
const hoursPerMonth = 730

// prices are hourly prices in US dollars, per vCPU and per GiB of memory
// requested: the same two numbers OpenCost prices requests with (ADR 0018).
type prices struct {
	CPUHour, GiBHour float64
}

// costEstimate prices the reserved requests before and after a change. It
// prices requests, as OpenCost does for allocated resources, not use.
type costEstimate struct {
	Currency      string  `json:"currency"`
	Basis         string  `json:"basis"`
	MonthlyBefore float64 `json:"monthlyBefore"`
	MonthlyAfter  float64 `json:"monthlyAfter"`
	MonthlySaving float64 `json:"monthlySaving"`
}

// estimate returns the monthly cost of a recommendation's reserved requests
// before and after, rounded to cents.
func (p prices) estimate(r recommendation) *costEstimate {
	monthly := func(cpuMilli, memBytes int64) float64 {
		perHour := float64(cpuMilli)/1000*p.CPUHour + float64(memBytes)/(1<<30)*p.GiBHour
		return perHour * hoursPerMonth
	}
	cents := func(v float64) float64 { return math.Round(v*100) / 100 }
	before, after := monthly(r.cpuMilliBefore, r.memBytesBefore), monthly(r.cpuMilliAfter, r.memBytesAfter)
	return &costEstimate{
		Currency: "USD",
		Basis: fmt.Sprintf("requests priced at %g per vCPU-hour and %g per GiB-hour, %d hours a month",
			p.CPUHour, p.GiBHour, hoursPerMonth),
		MonthlyBefore: cents(before),
		MonthlyAfter:  cents(after),
		MonthlySaving: cents(before - after),
	}
}

func (t *tools) recommendRightsizing(parent context.Context, _ *mcp.CallToolRequest, in rightsizingInput) (*mcp.CallToolResult, recommendation, error) {
	var out recommendation
	if in.Window == "" {
		in.Window = "7d"
	}
	if !promWindow.MatchString(in.Window) {
		return nil, out, fmt.Errorf("window %q must be a number and a unit of m, h, d or w, such as 7d", in.Window)
	}
	ctx, cancel := t.ctx(parent)
	defer cancel()
	app, err := t.application(ctx, in.Namespace, in.Name)
	if err != nil {
		return nil, out, err
	}
	pods, err := t.usage.current(ctx, in.Namespace, in.Name)
	if err != nil {
		return nil, out, err
	}
	u := usageHistory{}
	if t.history != nil {
		h, err := t.history.history(ctx, in.Namespace, in.Name, in.Window)
		if err != nil {
			return nil, out, err
		}
		u = *h
		out.Source, out.Confidence = "Prometheus: 95th percentile over "+in.Window, "normal"
	} else {
		for _, p := range pods {
			u.TotalCPUMilli += p.CPUMilli
			u.PodMemoryBytes = max(u.PodMemoryBytes, p.MemoryBytes)
		}
		out.Source, out.Confidence = "metrics-server: current use, one sample", "low"
		out.Notes = append(out.Notes, "Based on a single sample of current use, which may miss peaks. Configure --prometheus-url for a percentile over a window.")
	}
	out = recommend(app, u, len(pods), t.limits, out)
	if t.prices != nil {
		out.Cost = t.prices.estimate(out)
	}
	return nil, out, nil
}

// recommend is the pure right-sizing calculation.
func recommend(app *platform.PlatformApplication, u usageHistory, runningPods int, limits changeLimits, out recommendation) recommendation {
	cpuReq, memReq, cpuLim, memLim := requests(app)
	out.TotalCPU, out.PodMemory = milli(u.TotalCPUMilli), bytesQ(u.PodMemoryBytes)
	out.Change = changeRequest{Namespace: app.Namespace, Name: app.Name}
	maxCPU, maxMem := limits.MaxCPU.MilliValue(), limits.MaxMemory.Value()

	var pods int32
	var cpuMilli int64
	if as := app.Spec.Autoscaling; as != nil {
		// The autoscaler owns the replica count (ADR 0014): size each Pod so
		// that the current load sits at its CPU target.
		target := as.TargetCPUUtilizationPercentage
		if target == 0 {
			target = 80
		}
		pods = int32(max(runningPods, 1))
		cpuMilli = int64(math.Ceil(float64(u.TotalCPUMilli) / float64(pods) * 100 / float64(target)))
		out.Notes = append(out.Notes, fmt.Sprintf("Autoscaled: replicas stay with the autoscaler (%d to %d); the CPU request is sized for its %d%% target at %d Pods.",
			as.MinReplicas, as.MaxReplicas, target, pods))
	} else {
		current := int32(1)
		if app.Spec.Replicas != nil {
			current = *app.Spec.Replicas
		}
		if current == 0 {
			out.Unchanged = true
			out.Notes = append(out.Notes, "The application is scaled to zero; there is no use to size it from.")
			out.ReservedCPUBefore, out.ReservedCPUAfter, out.ReservedMemoryBefore, out.ReservedMemoryAfter = "0", "0", "0", "0"
			return out
		}
		// Keep two replicas for an application that has two or more, for
		// availability; never fewer than one.
		floor := int32(1)
		if current >= 2 {
			floor = 2
		}
		need := int32(math.Ceil(float64(u.TotalCPUMilli) * 100 / targetCPUPercent / float64(max(cpuReq.MilliValue(), 1))))
		pods = min(max(need, floor), limits.MaxReplicas)
		if pods != current {
			out.Change.Replicas = &pods
		}
		cpuMilli = int64(math.Ceil(float64(u.TotalCPUMilli) / float64(pods) * 100 / targetCPUPercent))
	}
	cpuMilli = max(roundUp(cpuMilli, cpuStepMilli), minCPUMilli)
	if cpuMilli > maxCPU {
		cpuMilli = maxCPU
		out.Notes = append(out.Notes, "The CPU request is held at the server's --max-cpu cap; the application may need more replicas.")
	}
	memBytes := max(roundUp(int64(math.Ceil(float64(u.PodMemoryBytes)*memoryHeadroom)), memoryStep), minMemory)
	if memBytes > maxMem {
		memBytes = maxMem
		out.Notes = append(out.Notes, "The memory request is held at the server's --max-memory cap.")
	}
	if cpuMilli != cpuReq.MilliValue() {
		out.Change.CPURequest = milli(cpuMilli)
	}
	if memBytes != memReq.Value() {
		out.Change.MemoryRequest = bytesQ(memBytes)
	}
	// Limits only rise, to stay at or above the new requests.
	if cpuMilli > cpuLim.MilliValue() {
		out.Change.CPULimit = milli(cpuMilli)
	}
	if memBytes > memLim.Value() {
		out.Change.MemoryLimit = bytesQ(memBytes)
	}
	before := int32(max(runningPods, 1))
	if app.Spec.Autoscaling == nil && app.Spec.Replicas != nil {
		before = *app.Spec.Replicas
	} else if app.Spec.Autoscaling == nil {
		before = 1
	}
	out.cpuMilliBefore, out.memBytesBefore = int64(before)*cpuReq.MilliValue(), int64(before)*memReq.Value()
	out.cpuMilliAfter, out.memBytesAfter = int64(pods)*cpuMilli, int64(pods)*memBytes
	out.ReservedCPUBefore, out.ReservedMemoryBefore = milli(out.cpuMilliBefore), bytesQ(out.memBytesBefore)
	out.ReservedCPUAfter, out.ReservedMemoryAfter = milli(out.cpuMilliAfter), bytesQ(out.memBytesAfter)
	out.Unchanged = out.Change.Replicas == nil && out.Change.CPURequest == "" && out.Change.MemoryRequest == "" &&
		out.Change.CPULimit == "" && out.Change.MemoryLimit == ""
	if out.Notes == nil {
		out.Notes = []string{}
	}
	out.Notes = append(out.Notes, "The tenant's ResourceQuota is not checked here; a change past it is refused when Argo CD applies it.")
	return out
}

func roundUp(v, step int64) int64 { return (v + step - 1) / step * step }
