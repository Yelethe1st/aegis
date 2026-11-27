package cli

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"
	k8syaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"

	platform "aegis.dev/aegis/api/v1alpha1"
)

func newValidateCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "validate FILE",
		Short: "Check a PlatformApplication manifest before committing it",
		Long: "Validate decodes exactly one PlatformApplication strictly (unknown fields are errors) and\n" +
			"applies the same defaults and validation as the controller.",
		Args:              exactArgs(1, "usage: aegisctl validate FILE"),
		ValidArgsFunction: cobra.FixedCompletions([]string{"yaml", "yml"}, cobra.ShellCompDirectiveFilterFileExt),
		RunE: func(cmd *cobra.Command, args []string) error {
			b, err := os.ReadFile(args[0])
			if err != nil {
				return err
			}
			reader := k8syaml.NewYAMLReader(bufio.NewReader(bytes.NewReader(b)))
			document, err := reader.Read()
			if err != nil {
				return fmt.Errorf("read manifest: %w", err)
			}
			if _, err := reader.Read(); err != io.EOF {
				return fmt.Errorf("expected exactly one YAML document")
			}
			var a platform.PlatformApplication
			if err := yaml.UnmarshalStrict(document, &a); err != nil {
				return err
			}
			if err := validateApplication(&a); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s/%s is valid\n", a.Namespace, a.Name)
			return err
		},
	}
}
