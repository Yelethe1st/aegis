// Package cli implements aegisctl. It renders and validates
// PlatformApplication manifests and reads application status. It never
// writes to a cluster: all changes go through Git and Argo CD.
package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
	"k8s.io/apimachinery/pkg/util/validation"
)

// version is set at build time:
//
//	go build -ldflags "-X github.com/Yelethe1st/aegis/internal/cli.version=v1.2.3" ./cmd/aegisctl
var version = "dev"

// NewRootCommand returns the aegisctl command tree.
func NewRootCommand() *cobra.Command {
	root := &cobra.Command{
		Use:     "aegisctl",
		Short:   "Render, validate and inspect Aegis PlatformApplications, and serve them to AI assistants",
		Long:    "aegisctl renders and validates PlatformApplication manifests for review in Git, and reads\napplication status. It never writes to a cluster: submit changes through GitOps.",
		Version: version,
		// main prints errors itself, so output matches the pre-Cobra CLI
		// and failures are not followed by usage text.
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.AddCommand(newRenderCommand(), newValidateCommand(), newStatusCommand(), newCatalogCommand(), newMCPCommand())
	return root
}

// validateApplication applies defaults and the shared API validation, so the
// CLI accepts exactly what the controller would.
func validateApplication(a *platform.PlatformApplication) error {
	if a.APIVersion != platform.GroupVersion.String() || a.Kind != "PlatformApplication" {
		return fmt.Errorf("expected %s PlatformApplication", platform.GroupVersion)
	}
	if errs := validation.IsDNS1123Label(a.Name); len(errs) > 0 {
		return fmt.Errorf("invalid name: %v", errs)
	}
	if errs := validation.IsDNS1123Label(a.Namespace); len(errs) > 0 {
		return fmt.Errorf("invalid namespace: %v", errs)
	}
	a.Default()
	return a.Validate()
}

// exactArgs is cobra.ExactArgs with a fixed error message.
func exactArgs(n int, message string) cobra.PositionalArgs {
	return func(_ *cobra.Command, args []string) error {
		if len(args) != n {
			return fmt.Errorf("%s", message)
		}
		return nil
	}
}
