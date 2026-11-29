package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func readyApplication() platform.PlatformApplication {
	return platform.PlatformApplication{TypeMeta: metav1.TypeMeta{APIVersion: platform.GroupVersion.String(), Kind: "PlatformApplication"}, ObjectMeta: metav1.ObjectMeta{Name: "hello", Namespace: "team-payments", Generation: 2}, Status: platform.PlatformApplicationStatus{ObservedGeneration: 2, ReadyReplicas: 1, Conditions: []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue, ObservedGeneration: 2, Reason: "Available"}}}}
}

func TestStatusStates(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		change     func(*platform.PlatformApplication)
	}{
		{"ready", "Ready", func(a *platform.PlatformApplication) {}},
		{"stale status", "Pending", func(a *platform.PlatformApplication) { a.Status.ObservedGeneration = 1 }},
		{"stale condition", "Pending", func(a *platform.PlatformApplication) { a.Status.Conditions[0].ObservedGeneration = 1 }},
		{"failed", "NotReady", func(a *platform.PlatformApplication) { a.Status.Conditions[0].Status = metav1.ConditionFalse }},
		{"unknown", "Unknown", func(a *platform.PlatformApplication) { a.Status.Conditions[0].Status = metav1.ConditionUnknown }},
		{"no condition", "Unknown", func(a *platform.PlatformApplication) { a.Status.Conditions = nil }},
		{"deleting", "Terminating", func(a *platform.PlatformApplication) { now := metav1.Now(); a.DeletionTimestamp = &now }},
		{"scaled zero", "Ready", func(a *platform.PlatformApplication) {
			zero := int32(0)
			a.Spec.Replicas = &zero
			a.Status.ReadyReplicas = 0
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := readyApplication()
			tc.change(&a)
			if got := summarize(&a); got.State != tc.want {
				t.Fatalf("got %s, want %s", got.State, tc.want)
			}
		})
	}
}

func TestStatusHTTP(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		code                      int
		stale, require, wantError bool
	}{
		{"ready", 200, false, true, false}, {"stale snapshot", 200, true, false, false}, {"stale gate", 200, true, true, true}, {"forbidden", 403, false, false, true}, {"missing", 404, false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != "GET" || r.URL.Path != "/apis/platform.aegishq.dev/v1alpha1/namespaces/team-payments/platformapplications/hello" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.code)
				if tc.code != 200 {
					fmt.Fprintf(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","message":"denied or missing","code":%d}`, tc.code)
					return
				}
				a := readyApplication()
				if tc.stale {
					a.Generation = 3
				}
				json.NewEncoder(w).Encode(a)
			}))
			defer server.Close()
			config := filepath.Join(t.TempDir(), "config")
			content := fmt.Sprintf("apiVersion: v1\nkind: Config\ncurrent-context: unused\nclusters:\n- name: test\n  cluster:\n    server: %s\ncontexts:\n- name: selected\n  context:\n    cluster: test\n    user: test\nusers:\n- name: test\n  user: {}\n", server.URL)
			if err := os.WriteFile(config, []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
			args := []string{"status", "--name", "hello", "--namespace", "team-payments", "--kubeconfig", config, "--context", "selected", "--output", "json"}
			if tc.require {
				args = append(args, "--require-ready")
			}
			var out bytes.Buffer
			err := run(args, &out)
			if (err != nil) != tc.wantError {
				t.Fatalf("error=%v", err)
			}
			if calls.Load() != 1 {
				t.Fatalf("expected one GET, got %d", calls.Load())
			}
			if tc.code == 200 {
				var s applicationStatus
				if err := json.Unmarshal(out.Bytes(), &s); err != nil {
					t.Fatal(err)
				}
				if tc.stale && s.State != "Pending" {
					t.Fatalf("stale state %s", s.State)
				}
			} else if out.Len() != 0 {
				t.Fatal("API failure emitted status")
			}
		})
	}
}

func TestStatusInvalidArguments(t *testing.T) {
	for _, args := range [][]string{{}, {"--name", "hello"}, {"--name", "hello", "--namespace", "team", "--output", "yaml"}, {"--name", "hello", "--namespace", "team", "--timeout", "0s"}} {
		err := runStatus(args, &bytes.Buffer{})
		if err == nil || strings.Contains(err.Error(), "configuration") {
			t.Fatalf("expected validation before kubeconfig loading, got %v", err)
		}
	}
}

func TestStatusTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()
	config := filepath.Join(t.TempDir(), "config")
	content := fmt.Sprintf("apiVersion: v1\nkind: Config\ncurrent-context: test\nclusters:\n- name: test\n  cluster:\n    server: %s\ncontexts:\n- name: test\n  context:\n    cluster: test\n    user: test\nusers:\n- name: test\n  user: {}\n", server.URL)
	if err := os.WriteFile(config, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := runStatus([]string{"--name", "hello", "--namespace", "team-payments", "--kubeconfig", config, "--timeout", "100ms"}, &out)
	var timeoutError net.Error
	if !errors.As(err, &timeoutError) || !timeoutError.Timeout() {
		t.Fatalf("expected timeout error, got %v", err)
	}
	if out.Len() != 0 {
		t.Fatal("timeout emitted a status snapshot")
	}
}
