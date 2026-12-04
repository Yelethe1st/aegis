package main

// Golden tests run the compiled aegisctl binary and compare its stdout,
// stderr and exit code with testdata/golden/*.golden. They pin the
// user-visible contract of render, validate and status independently of how
// the CLI is implemented. Regenerate with:
//
//	go test ./cmd/aegisctl -run TestGolden -update

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
)

var update = flag.Bool("update", false, "rewrite golden files")

func buildBinary(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "aegisctl")
	cmd := exec.Command("go", "build", "-o", bin, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build aegisctl: %v\n%s", err, out)
	}
	return bin
}

// fakeAPIServer serves one PlatformApplication GET with the given status code;
// stale bumps metadata.generation past the observed status. It also serves
// the Pod and Event lists that --diagnose reads.
func fakeAPIServer(t *testing.T, code int, stale bool) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		if code != http.StatusOK {
			fmt.Fprintf(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","message":"denied or missing","code":%d}`, code)
			return
		}
		switch r.URL.Path {
		case "/api/v1/namespaces/team-payments/pods":
			_ = json.NewEncoder(w).Encode(corev1.PodList{Items: []corev1.Pod{{
				ObjectMeta: metav1.ObjectMeta{Name: "hello-5d8c7-q2x9z"},
				Status: corev1.PodStatus{Phase: corev1.PodPending, ContainerStatuses: []corev1.ContainerStatus{{State: corev1.ContainerState{
					Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff", Message: `Back-off pulling image "registry.example.com/hello:v2"`},
				}}}},
			}}})
			return
		case "/api/v1/namespaces/team-payments/events":
			_ = json.NewEncoder(w).Encode(corev1.EventList{Items: []corev1.Event{
				{InvolvedObject: corev1.ObjectReference{Kind: "PlatformApplication", Name: "hello"}, Type: "Normal", Reason: "Updated",
					Message: "Updated Deployment hello to match the spec", EventTime: metav1.NewMicroTime(metav1.Unix(1700000000, 0).Time)},
				{InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "hello-5d8c7-q2x9z"}, Type: "Warning", Reason: "Failed", Count: 3,
					Message: `Failed to pull image "registry.example.com/hello:v2"`, LastTimestamp: metav1.Unix(1700000060, 0)},
				{InvolvedObject: corev1.ObjectReference{Kind: "PlatformApplication", Name: "other"}, Type: "Normal", Reason: "Created", Message: "not this application"},
			}})
			return
		}
		a := platform.PlatformApplication{
			TypeMeta:   metav1.TypeMeta{APIVersion: platform.GroupVersion.String(), Kind: "PlatformApplication"},
			ObjectMeta: metav1.ObjectMeta{Name: "hello", Namespace: "team-payments", Generation: 2},
			Spec:       platform.PlatformApplicationSpec{Replicas: ptrTo[int32](1)},
			Status: platform.PlatformApplicationStatus{ObservedGeneration: 2, ReadyReplicas: 1, Conditions: []metav1.Condition{{
				Type: "Ready", Status: metav1.ConditionTrue, ObservedGeneration: 2, Reason: "Available",
				Message: "Desired replicas are available", LastTransitionTime: metav1.Unix(1700000000, 0).Rfc3339Copy(),
			}}},
		}
		if stale {
			a.Generation = 3
		}
		_ = json.NewEncoder(w).Encode(a)
	}))
	t.Cleanup(server.Close)
	config := filepath.Join(t.TempDir(), "kubeconfig")
	content := fmt.Sprintf("apiVersion: v1\nkind: Config\ncurrent-context: test\nclusters:\n- name: test\n  cluster:\n    server: %s\ncontexts:\n- name: test\n  context:\n    cluster: test\n    user: test\nusers:\n- name: test\n  user: {}\n", server.URL)
	if err := os.WriteFile(config, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return config
}

func ptrTo[T any](v T) *T { return &v }

func TestGolden(t *testing.T) {
	bin := buildBinary(t)
	const fixtures = "testdata/manifests/"
	status := func(code int, stale bool, extra ...string) func(t *testing.T) []string {
		return func(t *testing.T) []string {
			return append([]string{"status", "--name", "hello", "--namespace", "team-payments", "--kubeconfig", fakeAPIServer(t, code, stale)}, extra...)
		}
	}
	static := func(args ...string) func(*testing.T) []string {
		return func(*testing.T) []string { return args }
	}
	render := []string{"render", "--name", "payments", "--namespace", "team-payments", "--image", "registry.example.com/payments:v1"}

	for _, tc := range []struct {
		name string
		args func(*testing.T) []string
	}{
		{"render-defaults", static(render...)},
		{"render-port-replicas", static(append(render, "--port", "9090", "--replicas", "3")...)},
		{"render-invalid-name", static("render", "--name", "bad/name", "--namespace", "team", "--image", "x:v1")},
		{"render-invalid-replicas", static("render", "--name", "app", "--namespace", "team", "--image", "x:v1", "--replicas", "-1")},
		{"render-invalid-port", static("render", "--name", "app", "--namespace", "team", "--image", "x:v1", "--port", "70000")},
		{"render-missing-image", static("render", "--name", "app", "--namespace", "team")},
		{"render-positional", static("render", "--name", "app", "--namespace", "team", "--image", "x:v1", "extra")},
		{"validate-valid", static("validate", fixtures+"valid.yaml")},
		{"validate-unknown-field", static("validate", fixtures+"unknown-field.yaml")},
		{"validate-multiple-documents", static("validate", fixtures+"multiple-documents.yaml")},
		{"validate-wrong-kind", static("validate", fixtures+"wrong-kind.yaml")},
		{"validate-invalid-spec", static("validate", fixtures+"invalid-spec.yaml")},
		{"validate-canary", static("validate", fixtures+"valid-canary.yaml")},
		{"validate-canary-decreasing-weights", static("validate", fixtures+"canary-decreasing-weights.yaml")},
		{"validate-canary-short-pause", static("validate", fixtures+"canary-short-pause.yaml")},
		{"validate-missing-file", static("validate", fixtures+"does-not-exist.yaml")},
		{"validate-no-file", static("validate")},
		{"status-text", status(http.StatusOK, false)},
		{"status-json", status(http.StatusOK, false, "--output", "json")},
		{"status-diagnose", status(http.StatusOK, false, "--diagnose")},
		{"status-diagnose-json", status(http.StatusOK, false, "--diagnose", "--output", "json")},
		{"status-require-ready-stale", status(http.StatusOK, true, "--require-ready")},
		{"status-forbidden", status(http.StatusForbidden, false)},
		{"status-not-found", status(http.StatusNotFound, false)},
		{"status-missing-name", static("status", "--namespace", "team-payments")},
		{"status-bad-output", static("status", "--name", "hello", "--namespace", "team-payments", "--output", "yaml")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			cmd := exec.Command(bin, tc.args(t)...)
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			// Keep any ambient kubeconfig out of the tests.
			cmd.Env = append(os.Environ(), "KUBECONFIG="+filepath.Join(t.TempDir(), "absent"))
			exit := 0
			if err := cmd.Run(); err != nil {
				var exitErr *exec.ExitError
				if !errors.As(err, &exitErr) {
					t.Fatal(err)
				}
				exit = exitErr.ExitCode()
			}
			got := fmt.Sprintf("exit: %d\n--- stdout\n%s--- stderr\n%s", exit, stdout.String(), stderr.String())
			path := filepath.Join("testdata", "golden", tc.name+".golden")
			if *update {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (run with -update to create it)", err)
			}
			if got != string(want) {
				t.Errorf("output differs from %s\n--- got\n%s\n--- want\n%s", path, got, want)
			}
		})
	}
}
