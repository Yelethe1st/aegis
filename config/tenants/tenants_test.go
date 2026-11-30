// Package tenants holds no code; its test checks the tenant manifests.
package tenants

import (
	"bytes"
	"os"
	"reflect"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// TestSignedAdmissionPoliciesAgree checks that each tenant's two signed-image
// policies (Pods and PlatformApplications, ADR 0009) require the same
// signing identity, and that the identity is the tenant's own release
// workflow. The two copies cannot share one definition, so this keeps them
// from drifting apart.
func TestSignedAdmissionPoliciesAgree(t *testing.T) {
	for _, ns := range []string{"team-payments", "team-orders"} {
		t.Run(ns, func(t *testing.T) {
			data, err := os.ReadFile(ns + ".yaml")
			if err != nil {
				t.Fatal(err)
			}
			specs := map[string]map[string]any{}
			for _, doc := range bytes.Split(data, []byte("\n---\n")) {
				var obj struct {
					Kind     string `json:"kind"`
					Metadata struct {
						Name      string `json:"name"`
						Namespace string `json:"namespace"`
					} `json:"metadata"`
					Spec map[string]any `json:"spec"`
				}
				if err := yaml.Unmarshal(doc, &obj); err != nil {
					t.Fatal(err)
				}
				if obj.Kind == "NamespacedImageValidatingPolicy" {
					if obj.Metadata.Namespace != ns {
						t.Errorf("%s is in namespace %q", obj.Metadata.Name, obj.Metadata.Namespace)
					}
					specs[obj.Metadata.Name] = obj.Spec
				}
			}
			pods, apps := specs["aegis-signed-images"], specs["aegis-signed-applications"]
			if pods == nil || apps == nil {
				t.Fatalf("want aegis-signed-images and aegis-signed-applications, got %d policies", len(specs))
			}
			for _, field := range []string{"attestors", "matchImageReferences", "validationConfigurations", "validationActions", "failurePolicy"} {
				if !reflect.DeepEqual(pods[field], apps[field]) {
					t.Errorf("spec.%s differs between the two policies", field)
				}
			}
			want := strings.TrimPrefix(ns, "team-") + "-release"
			got := apps["attestors"].([]any)[0].(map[string]any)["cosign"].(map[string]any)["keyless"].(map[string]any)["additionalExtensions"].(map[string]any)["githubWorkflowName"]
			if got != want {
				t.Errorf("githubWorkflowName = %v, want %s", got, want)
			}
			if bg := apps["evaluation"].(map[string]any)["background"].(map[string]any)["enabled"]; bg != false {
				t.Errorf("aegis-signed-applications background = %v; it must stay admission-only", bg)
			}
		})
	}
}
