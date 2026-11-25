// aegisctl renders manifests and reads application status; it never writes to a cluster.
package main

import (
	platform "aegis.dev/aegis/api/v1alpha1"
	"bufio"
	"bytes"
	"flag"
	"fmt"
	"io"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	k8syaml "k8s.io/apimachinery/pkg/util/yaml"
	"os"
	"sigs.k8s.io/yaml"
)

func run(args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: aegisctl render --name NAME --namespace TENANT --image IMAGE | validate FILE | status --name NAME --namespace TENANT")
	}
	switch args[0] {
	case "status":
		return runStatus(args[1:], out)
	case "render":
		f := flag.NewFlagSet("render", flag.ContinueOnError)
		name := f.String("name", "", "application name")
		ns := f.String("namespace", "", "tenant namespace")
		image := f.String("image", "", "image reference")
		port := f.Int("port", 8080, "TCP port")
		replicas := f.Int("replicas", 1, "replica count")
		if err := f.Parse(args[1:]); err != nil {
			return err
		}
		if f.NArg() != 0 {
			return fmt.Errorf("unexpected positional arguments")
		}
		if *port < 1 || *port > 65535 || *replicas < 0 || *replicas > 100 {
			return fmt.Errorf("invalid port or replica count")
		}
		n := int32(*replicas)
		a := platform.PlatformApplication{TypeMeta: metav1.TypeMeta{APIVersion: platform.GroupVersion.String(), Kind: "PlatformApplication"}, ObjectMeta: metav1.ObjectMeta{Name: *name, Namespace: *ns}, Spec: platform.PlatformApplicationSpec{Image: *image, Port: int32(*port), Replicas: &n}}
		if err := validate(&a); err != nil {
			return err
		}
		b, err := yaml.Marshal(a)
		if err != nil {
			return err
		}
		_, err = out.Write(b)
		return err
	case "validate":
		if len(args) != 2 {
			return fmt.Errorf("usage: aegisctl validate FILE")
		}
		b, err := os.ReadFile(args[1])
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
		if err = yaml.UnmarshalStrict(document, &a); err != nil {
			return err
		}
		if err = validate(&a); err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "%s/%s is valid\n", a.Namespace, a.Name)
		return err
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}
func validate(a *platform.PlatformApplication) error {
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
func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
