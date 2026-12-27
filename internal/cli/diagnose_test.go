package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
)

func event(kind, name, reason string, at int64) corev1.Event {
	return corev1.Event{
		InvolvedObject: corev1.ObjectReference{Kind: kind, Name: name},
		Type:           corev1.EventTypeWarning, Reason: reason, Message: reason + " message",
		LastTimestamp: metav1.Unix(at, 0),
	}
}

func TestDiagnoseFiltersEventsToTheApplication(t *testing.T) {
	pods := []corev1.Pod{{ObjectMeta: metav1.ObjectMeta{Name: "hello-7d9f8-abcde"}}}
	events := []corev1.Event{
		event("PlatformApplication", "hello", "ReconcileFailed", 1),
		event("Deployment", "hello", "ScalingReplicaSet", 2),
		event("ReplicaSet", "hello-7d9f8", "FailedCreate", 3),
		event("Pod", "hello-7d9f8-abcde", "BackOff", 4),
		event("Rollout", "hello", "RolloutAborted", 4),
		event("HorizontalPodAutoscaler", "hello", "SuccessfulRescale", 4),
		// Another application whose name starts with "hello-".
		event("PlatformApplication", "hello-world", "Other", 5),
		event("Deployment", "hello-world", "Other", 5),
		event("Rollout", "hello-world", "Other", 5),
		event("ReplicaSet", "hello-world-5c6b7", "Other", 5),
		event("Pod", "hello-world-5c6b7-xyz12", "Other", 5),
		event("Service", "hello", "Other", 5),
	}
	d := diagnose("hello", pods, events)
	var got []string
	for _, e := range d.Events {
		got = append(got, e.Object+" "+e.Reason)
	}
	want := []string{"PlatformApplication/hello ReconcileFailed", "Deployment/hello ScalingReplicaSet", "ReplicaSet/hello-7d9f8 FailedCreate", "Pod/hello-7d9f8-abcde BackOff", "Rollout/hello RolloutAborted", "HorizontalPodAutoscaler/hello SuccessfulRescale"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("events = %q; want %q", got, want)
	}
}

func TestDiagnoseKeepsNewestEvents(t *testing.T) {
	var events []corev1.Event
	for i := range maxEvents + 5 {
		events = append(events, event("PlatformApplication", "hello", fmt.Sprintf("R%02d", i), int64(100-i)))
	}
	d := diagnose("hello", nil, events)
	if len(d.Events) != maxEvents || d.Events[0].Reason != fmt.Sprintf("R%02d", maxEvents-1) || d.Events[maxEvents-1].Reason != "R00" {
		t.Fatalf("got %d events, first %s, last %s", len(d.Events), d.Events[0].Reason, d.Events[len(d.Events)-1].Reason)
	}
}

func TestDiagnoseEventSeries(t *testing.T) {
	e := corev1.Event{
		InvolvedObject: corev1.ObjectReference{Kind: "PlatformApplication", Name: "hello"},
		EventTime:      metav1.NewMicroTime(time.Unix(10, 0)),
		Series:         &corev1.EventSeries{Count: 4, LastObservedTime: metav1.NewMicroTime(time.Unix(20, 0))},
	}
	s := summarizeEvent(e)
	if s.Count != 4 || !s.LastSeen.Equal(time.Unix(20, 0)) {
		t.Fatalf("got count %d at %s", s.Count, s.LastSeen)
	}
	if s := summarizeEvent(event("Pod", "p", "X", 30)); s.Count != 1 {
		t.Fatalf("count = %d; want 1 for a single occurrence", s.Count)
	}
}

func TestDiagnosePodReasons(t *testing.T) {
	waiting := func(reason string) corev1.ContainerState {
		return corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason, Message: reason + " detail"}}
	}
	for _, tc := range []struct {
		name, wantReason string
		status           corev1.PodStatus
		wantReady        bool
		wantRestarts     int32
	}{
		{"image pull", "ImagePullBackOff", corev1.PodStatus{Phase: corev1.PodPending, ContainerStatuses: []corev1.ContainerStatus{{State: waiting("ImagePullBackOff")}}}, false, 0},
		{"crash loop", "CrashLoopBackOff", corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{RestartCount: 5, State: waiting("CrashLoopBackOff")}}}, false, 5},
		{"init container first", "ErrImagePull", corev1.PodStatus{
			InitContainerStatuses: []corev1.ContainerStatus{{State: waiting("ErrImagePull")}},
			ContainerStatuses:     []corev1.ContainerStatus{{State: waiting("PodInitializing")}},
		}, false, 0},
		{"restarted, now running but not ready", "LastOOMKilled", corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
			RestartCount: 1, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
			LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled", ExitCode: 137}},
		}}}, false, 1},
		{"evicted", "Evicted", corev1.PodStatus{Phase: corev1.PodFailed, Reason: "Evicted", Message: "low on memory"}, false, 0},
		{"healthy", "", corev1.PodStatus{
			Phase:             corev1.PodRunning,
			Conditions:        []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			ContainerStatuses: []corev1.ContainerStatus{{Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}},
		}, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := diagnosePod(corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p"}, Status: tc.status})
			if d.Reason != tc.wantReason || d.Ready != tc.wantReady || d.Restarts != tc.wantRestarts {
				t.Fatalf("got %+v", d)
			}
		})
	}
}

// A Pod that restarted and recovered keeps its last termination, from the
// container that ended most recently, without reporting it as current.
func TestDiagnoseLastRestart(t *testing.T) {
	ended := func(reason string, code int32, at time.Time) corev1.ContainerState {
		return corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: reason, ExitCode: code, FinishedAt: metav1.NewTime(at)}}
	}
	day := time.Date(2026, 12, 25, 8, 31, 45, 0, time.UTC)
	running := corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
	d := diagnosePod(corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p"}, Status: corev1.PodStatus{
		Phase:      corev1.PodRunning,
		Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
		ContainerStatuses: []corev1.ContainerStatus{
			{Name: "app", Ready: true, RestartCount: 3, State: running, LastTerminationState: ended("OOMKilled", 137, day.Add(-time.Hour))},
			{Name: "sidecar", Ready: true, RestartCount: 1, State: running, LastTerminationState: ended("Unknown", 255, day)},
		},
	}})
	want := &lastTermination{Container: "sidecar", Reason: "Unknown", ExitCode: 255, FinishedAt: day}
	if d.Reason != "" || d.Restarts != 4 || d.LastRestart == nil || *d.LastRestart != *want {
		t.Fatalf("got %+v, last restart %+v", d, d.LastRestart)
	}
	var out strings.Builder
	if err := writeDiagnostics(&out, &diagnostics{Pods: []podDiagnosis{d}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "p: Running, ready, 4 restarts (last restart: sidecar Unknown, exit code 255, 2026-12-25T08:31:45Z)") {
		t.Fatalf("got %q", out.String())
	}
	if healthy := diagnosePod(corev1.Pod{Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "app", State: running}}}}); healthy.LastRestart != nil {
		t.Fatalf("a Pod that never restarted reports %+v", healthy.LastRestart)
	}
}

// --diagnose adds exactly two namespaced, read-only LISTs to the single GET,
// and never reads outside the tenant namespace.
func TestStatusDiagnoseRequests(t *testing.T) {
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/apis/platform.aegishq.dev/v1alpha1/namespaces/team-payments/platformapplications/hello":
			_ = json.NewEncoder(w).Encode(readyApplication())
		case "/api/v1/namespaces/team-payments/pods":
			_ = json.NewEncoder(w).Encode(corev1.PodList{Items: []corev1.Pod{{
				ObjectMeta: metav1.ObjectMeta{Name: "hello-abc12-xyz34"},
				Status:     corev1.PodStatus{Phase: corev1.PodPending, ContainerStatuses: []corev1.ContainerStatus{{State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}}}}},
			}}})
		case "/api/v1/namespaces/team-payments/events":
			_ = json.NewEncoder(w).Encode(corev1.EventList{Items: []corev1.Event{event("Pod", "hello-abc12-xyz34", "Failed", 1)}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	config := filepath.Join(t.TempDir(), "config")
	content := fmt.Sprintf("apiVersion: v1\nkind: Config\ncurrent-context: test\nclusters:\n- name: test\n  cluster:\n    server: %s\ncontexts:\n- name: test\n  context:\n    cluster: test\n    user: test\nusers:\n- name: test\n  user: {}\n", server.URL)
	if err := os.WriteFile(config, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runStatus([]string{"--name", "hello", "--namespace", "team-payments", "--kubeconfig", config, "--output", "json", "--diagnose"}, &out); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"GET /apis/platform.aegishq.dev/v1alpha1/namespaces/team-payments/platformapplications/hello?timeout=10s",
		"GET /api/v1/namespaces/team-payments/pods?labelSelector=" + strings.ReplaceAll(platform.ApplicationLabel, "/", "%2F") + "%3Dhello",
		"GET /api/v1/namespaces/team-payments/events?",
	}
	if strings.Join(requests, "\n") != strings.Join(want, "\n") {
		t.Fatalf("requests:\n%s\nwant:\n%s", strings.Join(requests, "\n"), strings.Join(want, "\n"))
	}
	var s applicationStatus
	if err := json.Unmarshal(out.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	if s.Diagnostics == nil || len(s.Diagnostics.Pods) != 1 || s.Diagnostics.Pods[0].Reason != "ImagePullBackOff" || len(s.Diagnostics.Events) != 1 {
		t.Fatalf("diagnostics = %+v", s.Diagnostics)
	}
}
