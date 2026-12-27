package cli

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
)

// maxEvents bounds the Events shown; the newest are kept.
const maxEvents = 10

// diagnostics explains why an application is not Ready from what a tenant
// developer may read: the application's Pods and the Events about it, its
// Deployment or Rollout, ReplicaSets and Pods.
type diagnostics struct {
	Pods   []podDiagnosis `json:"pods"`
	Events []eventSummary `json:"events"`
}

type podDiagnosis struct {
	Name     string `json:"name"`
	Phase    string `json:"phase"`
	Ready    bool   `json:"ready"`
	Restarts int32  `json:"restarts"`
	// Reason and Message come from the first container that is waiting or
	// has terminated (ImagePullBackOff, CrashLoopBackOff, OOMKilled, ...).
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
	// LastRestart is the most recent container termination, kept even when
	// the Pod has recovered, so restarts on a healthy Pod are explained.
	LastRestart *lastTermination `json:"lastRestart,omitempty"`
}

type lastTermination struct {
	Container  string    `json:"container"`
	Reason     string    `json:"reason,omitempty"`
	ExitCode   int32     `json:"exitCode"`
	FinishedAt time.Time `json:"finishedAt,omitzero"`
}

type eventSummary struct {
	Type     string    `json:"type"`
	Reason   string    `json:"reason"`
	Object   string    `json:"object"`
	Count    int32     `json:"count"`
	LastSeen time.Time `json:"lastSeen"`
	Message  string    `json:"message"`
}

// fetchDiagnostics issues two namespaced LISTs: Pods by the application
// label, and Events.
func fetchDiagnostics(ctx context.Context, cs kubernetes.Interface, namespace, name string) (*diagnostics, error) {
	selector := labels.SelectorFromSet(labels.Set{platform.ApplicationLabel: name}).String()
	pods, err := cs.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		return nil, fmt.Errorf("list pods of %s/%s: %w", namespace, name, err)
	}
	events, err := cs.CoreV1().Events(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list events in %s: %w", namespace, err)
	}
	return diagnose(name, pods.Items, events.Items), nil
}

func diagnose(name string, pods []corev1.Pod, events []corev1.Event) *diagnostics {
	d := &diagnostics{Pods: []podDiagnosis{}, Events: []eventSummary{}}
	podNames := map[string]bool{}
	sort.Slice(pods, func(i, j int) bool { return pods[i].Name < pods[j].Name })
	for _, p := range pods {
		podNames[p.Name] = true
		d.Pods = append(d.Pods, diagnosePod(p))
	}
	for _, e := range events {
		if related(name, podNames, e.InvolvedObject) {
			d.Events = append(d.Events, summarizeEvent(e))
		}
	}
	sort.SliceStable(d.Events, func(i, j int) bool { return d.Events[i].LastSeen.Before(d.Events[j].LastSeen) })
	if len(d.Events) > maxEvents {
		d.Events = d.Events[len(d.Events)-maxEvents:]
	}
	return d
}

// related reports whether an Event concerns the application, its Deployment
// or Rollout (Argo Rollouts records canary steps, failed analysis and aborts
// on the Rollout), its HorizontalPodAutoscaler (rescales, missing metrics), one of its ReplicaSets, or one of its current Pods.
// ReplicaSets are matched by the Deployment and Rollout controllers' naming,
// "<workload>-<pod-template-hash>",
// where the hash has no dashes; tenants cannot list ReplicaSets, and a
// ReplicaSet that cannot create Pods (quota) has no Pods to follow.
func related(name string, pods map[string]bool, o corev1.ObjectReference) bool {
	switch o.Kind {
	case "PlatformApplication", "Deployment", "Rollout", "HorizontalPodAutoscaler":
		return o.Name == name
	case "ReplicaSet":
		hash, ok := strings.CutPrefix(o.Name, name+"-")
		return ok && hash != "" && !strings.Contains(hash, "-")
	case "Pod":
		return pods[o.Name]
	}
	return false
}

func diagnosePod(p corev1.Pod) podDiagnosis {
	d := podDiagnosis{Name: p.Name, Phase: string(p.Status.Phase)}
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			d.Ready = c.Status == corev1.ConditionTrue
		}
	}
	statuses := append(append([]corev1.ContainerStatus{}, p.Status.InitContainerStatuses...), p.Status.ContainerStatuses...)
	for _, s := range statuses {
		d.Restarts += s.RestartCount
		if t := s.LastTerminationState.Terminated; t != nil && (d.LastRestart == nil || t.FinishedAt.After(d.LastRestart.FinishedAt)) {
			d.LastRestart = &lastTermination{Container: s.Name, Reason: t.Reason, ExitCode: t.ExitCode, FinishedAt: t.FinishedAt.UTC()}
		}
		if d.Reason != "" {
			continue
		}
		switch {
		case s.State.Waiting != nil && s.State.Waiting.Reason != "":
			d.Reason, d.Message = s.State.Waiting.Reason, s.State.Waiting.Message
		case s.State.Terminated != nil && s.State.Terminated.Reason != "":
			d.Reason, d.Message = s.State.Terminated.Reason, s.State.Terminated.Message
		case !s.Ready && s.LastTerminationState.Terminated != nil:
			t := s.LastTerminationState.Terminated
			d.Reason, d.Message = "Last"+t.Reason, fmt.Sprintf("exit code %d", t.ExitCode)
		}
	}
	if d.Reason == "" && p.Status.Reason != "" {
		d.Reason, d.Message = p.Status.Reason, p.Status.Message
	}
	return d
}

// summarizeEvent folds the core/v1 and events.k8s.io/v1 timing and series
// fields into one count and last-seen time.
func summarizeEvent(e corev1.Event) eventSummary {
	s := eventSummary{
		Type: e.Type, Reason: e.Reason, Message: e.Message, Count: e.Count,
		Object: e.InvolvedObject.Kind + "/" + e.InvolvedObject.Name,
	}
	switch {
	case e.Series != nil:
		s.Count, s.LastSeen = e.Series.Count, e.Series.LastObservedTime.Time
	case !e.LastTimestamp.IsZero():
		s.LastSeen = e.LastTimestamp.Time
	case !e.EventTime.IsZero():
		s.LastSeen = e.EventTime.Time
	default:
		s.LastSeen = e.FirstTimestamp.Time
	}
	if s.Count == 0 {
		s.Count = 1
	}
	s.LastSeen = s.LastSeen.UTC()
	return s
}

func writeDiagnostics(out io.Writer, d *diagnostics) error {
	var b strings.Builder
	if len(d.Pods) == 0 {
		b.WriteString("Pods: none\n")
	} else {
		b.WriteString("Pods:\n")
	}
	for _, p := range d.Pods {
		ready := "not ready"
		if p.Ready {
			ready = "ready"
		}
		fmt.Fprintf(&b, "  %s: %s, %s, %d restarts", p.Name, p.Phase, ready, p.Restarts)
		if p.Reason != "" {
			fmt.Fprintf(&b, ": %s", p.Reason)
			if p.Message != "" {
				fmt.Fprintf(&b, ": %s", p.Message)
			}
		}
		if r := p.LastRestart; r != nil {
			fmt.Fprintf(&b, " (last restart: %s", r.Container)
			if r.Reason != "" {
				fmt.Fprintf(&b, " %s", r.Reason)
			}
			fmt.Fprintf(&b, ", exit code %d", r.ExitCode)
			if !r.FinishedAt.IsZero() {
				fmt.Fprintf(&b, ", %s", r.FinishedAt.Format(time.RFC3339))
			}
			b.WriteString(")")
		}
		b.WriteString("\n")
	}
	if len(d.Events) == 0 {
		b.WriteString("Events: none\n")
	} else {
		b.WriteString("Events (oldest first):\n")
	}
	for _, e := range d.Events {
		fmt.Fprintf(&b, "  %s %s %s %s", e.LastSeen.Format(time.RFC3339), e.Type, e.Reason, e.Object)
		if e.Count > 1 {
			fmt.Fprintf(&b, " (x%d)", e.Count)
		}
		fmt.Fprintf(&b, ": %s\n", e.Message)
	}
	_, err := io.WriteString(out, b.String())
	return err
}
