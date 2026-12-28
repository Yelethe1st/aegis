// Package models holds no code; its test checks that the model runtime's
// image pins agree with each other and with the tenant image policy (ADR 0024).
package models

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestRuntimePinAgrees checks that the Kind lab's controller runs model
// deployments on the llama.cpp digest the tenant pod image policy admits. A
// bump that changes one and not the other would leave model Pods denied.
func TestRuntimePinAgrees(t *testing.T) {
	overlay, err := os.ReadFile("../overlays/kind/controller-models.yaml")
	if err != nil {
		t.Fatal(err)
	}
	flag := regexp.MustCompile(`--model-runtime-image=(ghcr\.io/ggml-org/llama\.cpp):[^@\s]+@(sha256:[0-9a-f]{64})\n`).FindSubmatch(overlay)
	if flag == nil {
		t.Fatal("the Kind overlay does not pass a digest-pinned llama.cpp --model-runtime-image")
	}
	policy, err := os.ReadFile("../policies/pod-images.yaml")
	if err != nil {
		t.Fatal(err)
	}
	want := "'" + string(flag[1]) + "': '" + string(flag[2]) + "'"
	if !strings.Contains(string(policy), want) {
		t.Errorf("pod-images.yaml does not admit %s", want)
	}
	release, err := os.ReadFile("../../deploy/models/release.env")
	if err != nil {
		t.Fatal(err)
	}
	pinned := strings.TrimPrefix(regexp.MustCompile(`--model-runtime-image=\S+`).FindString(string(overlay)), "--model-runtime-image=")
	if !strings.Contains(string(release), "\nLLAMACPP_IMAGE="+pinned+"\n") {
		t.Errorf("deploy/models/release.env does not pin LLAMACPP_IMAGE=%s", pinned)
	}
}
