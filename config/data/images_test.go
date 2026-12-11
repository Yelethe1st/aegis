// Package data holds no code; its test checks that the data stage's image
// pins agree (ADR 0021).
package data

import (
	"bufio"
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestImagePinsAgree checks that the CloudNativePG images deploy/data/release.env
// pins are the ones the tenant image policy admits, at the same digests, and
// that the Kind lab's controller runs databases on the pinned PostgreSQL
// image. A bump that changes one and not the others would leave database
// Pods denied at admission.
func TestImagePinsAgree(t *testing.T) {
	release := map[string]string{}
	f, err := os.Open("../../deploy/data/release.env")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for s := bufio.NewScanner(f); s.Scan(); {
		if k, v, ok := strings.Cut(s.Text(), "="); ok && !strings.HasPrefix(k, "#") {
			release[k] = v
		}
	}
	policy, err := os.ReadFile("../policies/pod-images.yaml")
	if err != nil {
		t.Fatal(err)
	}
	admitted := map[string]string{}
	for _, m := range regexp.MustCompile(`'(ghcr\.io/cloudnative-pg/[a-z-]+)': '(sha256:[0-9a-f]{64})'`).FindAllStringSubmatch(string(policy), -1) {
		admitted[m[1]] = m[2]
	}
	pinned := map[string]string{}
	for _, key := range []string{"CNPG_IMAGE", "POSTGRES_IMAGE", "BARMAN_CLOUD_SIDECAR_IMAGE"} {
		name, digest, ok := strings.Cut(release[key], "@")
		if !ok {
			t.Fatalf("%s = %q is not pinned by digest", key, release[key])
		}
		pinned[name[:strings.LastIndex(name, ":")]] = digest
	}
	if len(admitted) != len(pinned) {
		t.Errorf("the policy admits %d CloudNativePG images, release.env pins %d", len(admitted), len(pinned))
	}
	for repo, digest := range pinned {
		if admitted[repo] != digest {
			t.Errorf("%s: release.env pins %s, the policy admits %q", repo, digest, admitted[repo])
		}
	}
	overlay, err := os.ReadFile("../overlays/kind/controller-databases.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if want := "--database-image=" + release["POSTGRES_IMAGE"] + "\n"; !strings.Contains(string(overlay), want) {
		t.Errorf("the Kind overlay does not pass %s", strings.TrimSpace(want))
	}
}
