package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
)

type applicationStatus struct {
	Namespace          string             `json:"namespace"`
	Name               string             `json:"name"`
	State              string             `json:"state"`
	Generation         int64              `json:"generation"`
	ObservedGeneration int64              `json:"observedGeneration"`
	DesiredReplicas    int32              `json:"desiredReplicas"`
	ReadyReplicas      int32              `json:"readyReplicas"`
	Conditions         []metav1.Condition `json:"conditions"`
	Diagnostics        *diagnostics       `json:"diagnostics,omitempty"`
}

// summarize derives a generation-aware state: status from an older
// generation is Pending, never Ready.
func summarize(a *platform.PlatformApplication) applicationStatus {
	desired := int32(1)
	if a.Spec.Replicas != nil {
		desired = *a.Spec.Replicas
	}
	s := applicationStatus{
		Namespace: a.Namespace, Name: a.Name, State: "Unknown",
		Generation: a.Generation, ObservedGeneration: a.Status.ObservedGeneration,
		DesiredReplicas: desired, ReadyReplicas: a.Status.ReadyReplicas, Conditions: a.Status.Conditions,
	}
	c := meta.FindStatusCondition(a.Status.Conditions, platform.ConditionReady)
	switch {
	case a.DeletionTimestamp != nil:
		s.State = "Terminating"
	case a.Status.ObservedGeneration != a.Generation || (c != nil && c.ObservedGeneration != a.Generation):
		s.State = "Pending"
	case c == nil:
		s.State = "Unknown"
	case c.Status == metav1.ConditionTrue:
		s.State = "Ready"
	case c.Status == metav1.ConditionFalse:
		s.State = "NotReady"
	}
	return s
}

type statusOptions struct {
	name, namespace, kubeconfig, context, output string
	timeout                                      time.Duration
	requireReady, diagnose                       bool
}

func newStatusCommand() *cobra.Command {
	o := &statusOptions{}
	cmd := &cobra.Command{
		Use:   "status --name NAME --namespace TENANT",
		Short: "Show an application's generation-aware readiness (read-only)",
		Long: "Status reads one PlatformApplication and reports Ready only when its status reflects the\n" +
			"current generation. It performs a single GET and never modifies the cluster.\n\n" +
			"--diagnose also lists the application's Pods (with any waiting or terminated container\n" +
			"reason) and the recent Events about the application, its Deployment or Rollout,\n" +
			"autoscaler, ReplicaSets and Pods: two more namespaced, read-only LIST requests.",
		Example: `  aegisctl status --name hello --namespace team-payments --context kind-aegis
  aegisctl status --name hello --namespace team-payments --output json --require-ready
  aegisctl status --name hello --namespace team-payments --diagnose`,
		Args: func(*cobra.Command, []string) error { return nil }, // checked with the flags below
		RunE: func(cmd *cobra.Command, args []string) error { return o.run(cmd.OutOrStdout(), args) },
	}
	f := cmd.Flags()
	f.StringVar(&o.name, "name", "", "application name (required)")
	f.StringVar(&o.namespace, "namespace", "", "tenant namespace (required)")
	f.StringVar(&o.kubeconfig, "kubeconfig", "", "kubeconfig file; defaults to normal Kubernetes loading rules")
	f.StringVar(&o.context, "context", "", "kubeconfig context")
	f.StringVar(&o.output, "output", "text", "text or json")
	f.DurationVar(&o.timeout, "timeout", 10*time.Second, "API request timeout")
	f.BoolVar(&o.requireReady, "require-ready", false, "return an error unless current generation is Ready")
	f.BoolVar(&o.diagnose, "diagnose", false, "also list the application's Pods and recent Events")
	_ = cmd.RegisterFlagCompletionFunc("output", cobra.FixedCompletions([]string{"text", "json"}, cobra.ShellCompDirectiveNoFileComp))
	_ = cmd.MarkFlagFilename("kubeconfig")
	return cmd
}

func (o *statusOptions) run(out io.Writer, args []string) error {
	// Validate before touching kubeconfig so bad input fails fast and offline.
	if len(args) != 0 || len(validation.IsDNS1123Label(o.name)) != 0 || len(validation.IsDNS1123Label(o.namespace)) != 0 {
		return fmt.Errorf("status requires valid --name and --namespace, with no positional arguments")
	}
	if o.output != "text" && o.output != "json" {
		return fmt.Errorf("--output must be text or json")
	}
	if o.timeout <= 0 {
		return fmt.Errorf("--timeout must be positive")
	}
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	rules.ExplicitPath = o.kubeconfig
	config, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, &clientcmd.ConfigOverrides{CurrentContext: o.context}).ClientConfig()
	if err != nil {
		return fmt.Errorf("load Kubernetes configuration: %w", err)
	}
	config.Timeout = o.timeout
	config.Wrap(readOnly)
	client, err := dynamic.NewForConfig(config)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), o.timeout)
	defer cancel()
	obj, err := client.Resource(platform.GroupVersion.WithResource("platformapplications")).Namespace(o.namespace).Get(ctx, o.name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("get application %s/%s: %w", o.namespace, o.name, err)
	}
	var app platform.PlatformApplication
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &app); err != nil {
		return fmt.Errorf("decode application: %w", err)
	}
	s := summarize(&app)
	if o.diagnose {
		cs, err := kubernetes.NewForConfig(config)
		if err != nil {
			return err
		}
		if s.Diagnostics, err = fetchDiagnostics(ctx, cs, o.namespace, o.name); err != nil {
			return err
		}
	}
	if o.output == "json" {
		err = json.NewEncoder(out).Encode(s)
	} else {
		_, err = fmt.Fprintf(out, "%s/%s\nState: %s\nGeneration: %d (observed %d)\nReplicas: %d ready / %d desired\n",
			s.Namespace, s.Name, s.State, s.Generation, s.ObservedGeneration, s.ReadyReplicas, s.DesiredReplicas)
		for _, c := range s.Conditions {
			if err != nil {
				break
			}
			_, err = fmt.Fprintf(out, "Condition %s: %s (%s, generation %d): %s\n", c.Type, c.Status, c.Reason, c.ObservedGeneration, c.Message)
		}
		if err == nil && s.Diagnostics != nil {
			err = writeDiagnostics(out, s.Diagnostics)
		}
	}
	if err != nil {
		return err
	}
	if o.requireReady && s.State != "Ready" {
		return fmt.Errorf("application %s/%s is %s", s.Namespace, s.Name, s.State)
	}
	return nil
}

// readOnly refuses any request that could change cluster state, enforcing
// the rule that aegisctl never writes even if a future change tries to.
func readOnly(next http.RoundTripper) http.RoundTripper {
	return roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			return next.RoundTrip(r)
		}
		return nil, fmt.Errorf("aegisctl is read-only: refusing %s %s", r.Method, r.URL.Path)
	})
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
