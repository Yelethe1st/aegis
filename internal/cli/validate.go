package cli

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/yannh/kubeconform/pkg/resource"
	"github.com/yannh/kubeconform/pkg/validator"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	k8syaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
	"github.com/Yelethe1st/aegis/config/schemas"
)

func newValidateCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "validate FILE",
		Short: "Check a PlatformApplication or ModelDeployment manifest before committing it",
		Long: "Validate runs two layers, and both must pass:\n" +
			"  1. strict decoding (unknown fields are errors) plus the defaults and validation the\n" +
			"     controller uses, so CLI and controller rules cannot drift;\n" +
			"  2. kubeconform against the JSON schema generated from the CRD.\n" +
			"Errors name the layer that rejected the manifest.",
		Args:              exactArgs(1, "usage: aegisctl validate FILE"),
		ValidArgsFunction: cobra.FixedCompletions([]string{"yaml", "yml"}, cobra.ShellCompDirectiveFilterFileExt),
		RunE: func(cmd *cobra.Command, args []string) error {
			b, err := os.ReadFile(args[0])
			if err != nil {
				return err
			}
			document, obj, err := validateRules(b)
			if err != nil {
				return fmt.Errorf("rejected by shared validation: %w", err)
			}
			if err := validateSchema(args[0], document); err != nil {
				return fmt.Errorf("rejected by CRD schema (kubeconform): %w", err)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s/%s is valid\n", obj.GetNamespace(), obj.GetName())
			return err
		},
	}
}

// validateRules is layer 1: exactly one document, decoded strictly, passing
// the API's shared defaults and validation for its kind. It returns the
// document for layer 2.
func validateRules(manifest []byte) ([]byte, metav1.Object, error) {
	reader := k8syaml.NewYAMLReader(bufio.NewReader(bytes.NewReader(manifest)))
	document, err := reader.Read()
	if err != nil {
		return nil, nil, fmt.Errorf("read manifest: %w", err)
	}
	if _, err := reader.Read(); err != io.EOF {
		return nil, nil, fmt.Errorf("expected exactly one YAML document")
	}
	var meta metav1.TypeMeta
	if err := yaml.Unmarshal(document, &meta); err != nil {
		return nil, nil, err
	}
	if meta.Kind == "ModelDeployment" {
		var m platform.ModelDeployment
		if err := yaml.UnmarshalStrict(document, &m); err != nil {
			return nil, nil, err
		}
		if err := validateModel(&m); err != nil {
			return nil, nil, err
		}
		return document, &m, nil
	}
	var a platform.PlatformApplication
	if err := yaml.UnmarshalStrict(document, &a); err != nil {
		return nil, nil, err
	}
	if err := validateApplication(&a); err != nil {
		return nil, nil, err
	}
	return document, &a, nil
}

// validateModel checks a ModelDeployment's identity, then applies the API's
// defaults and validation, as validateApplication does for applications.
func validateModel(m *platform.ModelDeployment) error {
	if m.APIVersion != platform.GroupVersion.String() {
		return fmt.Errorf("expected %s ModelDeployment", platform.GroupVersion)
	}
	if errs := validation.IsDNS1123Label(m.Namespace); len(errs) > 0 {
		return fmt.Errorf("invalid namespace: %v", errs)
	}
	m.Default()
	return m.Validate()
}

// validateSchema is layer 2: kubeconform in strict mode against the embedded
// schemas. It never downloads schemas.
func validateSchema(path string, document []byte) error {
	dir, err := os.MkdirTemp("", "aegisctl-schemas-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err := os.CopyFS(dir, schemas.FS); err != nil {
		return err
	}
	v, err := validator.New([]string{filepath.Join(dir, schemas.LocationTemplate)}, validator.Opts{Strict: true})
	if err != nil {
		return err
	}
	res := v.ValidateResource(resource.Resource{Path: path, Bytes: document})
	switch res.Status {
	case validator.Valid:
		return nil
	case validator.Invalid:
		msgs := make([]string, 0, len(res.ValidationErrors))
		for _, e := range res.ValidationErrors {
			msgs = append(msgs, e.Path+": "+e.Msg)
		}
		if len(msgs) == 0 && res.Err != nil {
			return res.Err
		}
		return errors.New(strings.Join(msgs, "; "))
	default:
		if res.Err != nil {
			return res.Err
		}
		return fmt.Errorf("unexpected kubeconform status %d", res.Status)
	}
}
