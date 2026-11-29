package cli

import (
	"strings"
	"testing"
)

// The schema layer is exercised directly: a manifest that reaches it has
// already passed layer 1, so through the command it only fails if the Go types
// and the generated CRD drift apart. These cases show it would catch that.
func TestValidateSchemaLayer(t *testing.T) {
	const head = "apiVersion: platform.aegishq.dev/v1alpha1\nkind: PlatformApplication\nmetadata:\n  name: hello\n  namespace: team\n"
	for _, tc := range []struct {
		name, doc, wantErr string
	}{
		{"valid", head + "spec:\n  image: example:v1\n  port: 8080\n", ""},
		{"unknown spec field", head + "spec:\n  image: example:v1\n  rollout: Canary\n", "rollout"},
		{"unknown root field", head + "spec:\n  image: example:v1\nextra: true\n", "extra"},
		{"wrong type", head + "spec:\n  image: example:v1\n  port: \"8080\"\n", "port"},
		{"out of range", head + "spec:\n  image: example:v1\n  replicas: 101\n", "replicas"},
		{"missing image", head + "spec:\n  port: 8080\n", "image"},
		{"no schema for kind", "apiVersion: platform.aegishq.dev/v1alpha1\nkind: Other\nmetadata:\n  name: x\n", "schema"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateSchema("test.yaml", []byte(tc.doc))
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
