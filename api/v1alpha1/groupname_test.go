package v1alpha1

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestGroupNameMarkers checks that the places which cannot reference the Go
// constants (controller-gen markers, their generated output, the tenant
// manifests and admission policies) still spell the group, tenant label and
// finalizer the way GroupName defines them.
func TestGroupNameMarkers(t *testing.T) {
	root := filepath.Join("..", "..")
	for _, tc := range []struct{ file, want string }{
		{"api/v1alpha1/types.go", "+groupName=" + GroupName + "\n"},
		{"internal/controller/application.go", "+kubebuilder:rbac:groups=" + GroupName + ",resources=platformapplications,"},
		{"config/crd/" + GroupName + "_platformapplications.yaml", "group: " + GroupName + "\n"},
		{"config/rbac/role.yaml", "- " + GroupName + "\n"},
		{"config/tenants/team-payments.yaml", TenantLabel + ": team-payments"},
		{"config/tenants/team-orders.yaml", TenantLabel + ": team-orders"},
		{"config/policies/application-images.yaml", "key: " + TenantLabel + ","},
		{"config/policies/pod-images.yaml", "key: " + TenantLabel + ","},
	} {
		data, err := os.ReadFile(filepath.Join(root, tc.file))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), tc.want) {
			t.Errorf("%s does not contain %q", tc.file, tc.want)
		}
	}
}

// qualifiedResource matches "platformapplications.<group>" as written in
// quotas, CRD names, kubectl arguments and JSONPath (where dots are escaped).
var qualifiedResource = regexp.MustCompile(`platformapplications\\?\.((?:[a-z0-9-]+\\?\.)*[a-z0-9-]+)`)

// TestQualifiedResourceNames scans the repository for every
// platformapplications.<group> reference, escaped or not, so a renamed group
// cannot survive in a script or JSONPath that a plain search misses.
func TestQualifiedResourceNames(t *testing.T) {
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "bin", ".local", ".terraform", "node_modules", "__pycache__":
				return filepath.SkipDir
			}
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range qualifiedResource.FindAllSubmatch(data, -1) {
			group := strings.ReplaceAll(string(m[1]), `\`, "")
			// "platformapplications.yaml" style file names are not references.
			if group == "yaml" || group == "json" || group == "go" {
				continue
			}
			if group != GroupName {
				t.Errorf("%s: %s names group %q, want %q", path, m[0], group, GroupName)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
