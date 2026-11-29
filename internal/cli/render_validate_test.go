package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestRenderValidate(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"render", "--name", "payments", "--namespace", "team-payments", "--image", "example/payments:v1"}, &out); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "app.yaml")
	if err := os.WriteFile(p, out.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"validate", p}, &out); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, append(out.Bytes(), []byte("\nspec:\n  rollout: Canary\n")...), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"validate", p}, &out); err == nil {
		t.Fatal("expected invalid manifest to fail")
	}
}
func TestRejectInvalidRender(t *testing.T) {
	for _, args := range [][]string{
		{"render", "--name", "bad/name", "--namespace", "team", "--image", "x:v1"},
		{"render", "--name", "app", "--namespace", "team", "--image", "x:v1", "--replicas", "-1"},
		{"render", "--name", "app", "--namespace", "team", "--image", "x:v1", "--port", "4294967297"},
		{"deploy"},
	} {
		if err := run(args, &bytes.Buffer{}); err == nil {
			t.Fatalf("expected failure: %v", args)
		}
	}
}

func TestRejectsUnknownFieldsAndMultipleDocuments(t *testing.T) {
	const valid = "apiVersion: platform.aegishq.dev/v1alpha1\nkind: PlatformApplication\nmetadata:\n  name: hello\n  namespace: team\nspec:\n  image: example:v1\n"
	for _, content := range []string{valid + "  rollout: Canary\n", valid + "---\n" + valid} {
		p := filepath.Join(t.TempDir(), "app.yaml")
		if err := os.WriteFile(p, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if err := run([]string{"validate", p}, &bytes.Buffer{}); err == nil {
			t.Fatal("expected invalid input to fail")
		}
	}
}
