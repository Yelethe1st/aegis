package cli

import (
	"fmt"

	"github.com/spf13/cobra"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
)

func newRenderCommand() *cobra.Command {
	var (
		name, namespace, image string
		port, replicas         int
	)
	cmd := &cobra.Command{
		Use:   "render --name NAME --namespace TENANT --image IMAGE",
		Short: "Print a validated PlatformApplication manifest for review",
		Long:  "Render prints a defaulted, validated PlatformApplication to stdout. Commit the output to\nthe GitOps repository; aegisctl does not apply it.",
		Example: `  aegisctl render --name payments --namespace team-payments \
    --image registry.example.com/payments:v1 > payments.yaml`,
		Args: exactArgs(0, "unexpected positional arguments"),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if port < 1 || port > 65535 || replicas < 0 || replicas > 100 {
				return fmt.Errorf("invalid port or replica count")
			}
			n := int32(replicas)
			a := platform.PlatformApplication{
				TypeMeta:   metav1.TypeMeta{APIVersion: platform.GroupVersion.String(), Kind: "PlatformApplication"},
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
				Spec:       platform.PlatformApplicationSpec{Image: image, Port: int32(port), Replicas: &n},
			}
			if err := validateApplication(&a); err != nil {
				return err
			}
			b, err := yaml.Marshal(a)
			if err != nil {
				return err
			}
			_, err = cmd.OutOrStdout().Write(b)
			return err
		},
	}
	f := cmd.Flags()
	f.StringVar(&name, "name", "", "application name")
	f.StringVar(&namespace, "namespace", "", "tenant namespace")
	f.StringVar(&image, "image", "", "image reference")
	f.IntVar(&port, "port", 8080, "TCP port")
	f.IntVar(&replicas, "replicas", 1, "replica count")
	return cmd
}
