package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const modelHead = "apiVersion: platform.aegishq.dev/v1alpha1\nkind: ModelDeployment\nmetadata:\n  name: assistant\n  namespace: team-payments\n"

// aegisctl validate runs both layers on a ModelDeployment, and names the
// layer that rejected it.
func TestValidateModelDeployment(t *testing.T) {
	for _, tc := range []struct {
		name, spec, wantErr string
	}{
		{"valid", "spec:\n  model:\n    image: ghcr.io/example/model@sha256:2e8040ceae7815abe0dcb3540b9995eaa1fa0d2ca9e797d0a635ae4433c68c2d\n    file: model.gguf\n", ""},
		{"escaping file", "spec:\n  model:\n    image: ghcr.io/example/model:v1\n    file: ../model.gguf\n", "shared validation"},
		{"unknown runtime", "spec:\n  runtime: Triton\n  model:\n    image: ghcr.io/example/model:v1\n    file: model.gguf\n", "shared validation"},
		{"unknown field", "spec:\n  gpu: 1\n  model:\n    image: ghcr.io/example/model:v1\n    file: model.gguf\n", "shared validation"},
		{"no model", "spec:\n  replicas: 1\n", "shared validation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "model.yaml")
			if err := os.WriteFile(p, []byte(modelHead+tc.spec), 0o600); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			err := run([]string{"validate", p}, &out)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if out.String() != "team-payments/assistant is valid\n" {
					t.Fatalf("got %q", out.String())
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v; want it to mention %q", err, tc.wantErr)
			}
		})
	}
}

// The generated schema rejects what the Go types would let through if the
// two drifted apart.
func TestValidateModelSchemaLayer(t *testing.T) {
	for _, tc := range []struct {
		name, spec, wantErr string
	}{
		{"valid", "spec:\n  model:\n    image: example/model:v1\n    file: model.gguf\n", ""},
		{"file pattern", "spec:\n  model:\n    image: example/model:v1\n    file: /model.gguf\n", "file"},
		{"runtime enum", "spec:\n  runtime: Triton\n  model:\n    image: example/model:v1\n    file: model.gguf\n", "runtime"},
		{"replicas range", "spec:\n  replicas: 11\n  model:\n    image: example/model:v1\n    file: model.gguf\n", "replicas"},
		{"missing file", "spec:\n  model:\n    image: example/model:v1\n", "file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateSchema("model.yaml", []byte(modelHead+tc.spec))
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v; want it to mention %q", err, tc.wantErr)
			}
		})
	}
}
