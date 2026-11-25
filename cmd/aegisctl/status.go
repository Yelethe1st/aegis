package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"time"

	platform "aegis.dev/aegis/api/v1alpha1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/tools/clientcmd"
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
}

func summarize(a *platform.PlatformApplication) applicationStatus {
	desired := int32(1)
	if a.Spec.Replicas != nil {
		desired = *a.Spec.Replicas
	}
	s := applicationStatus{Namespace: a.Namespace, Name: a.Name, State: "Unknown", Generation: a.Generation, ObservedGeneration: a.Status.ObservedGeneration, DesiredReplicas: desired, ReadyReplicas: a.Status.ReadyReplicas, Conditions: a.Status.Conditions}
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

func runStatus(args []string, out io.Writer) error {
	f := flag.NewFlagSet("status", flag.ContinueOnError)
	name := f.String("name", "", "application name (required)")
	namespace := f.String("namespace", "", "tenant namespace (required)")
	kubeconfig := f.String("kubeconfig", "", "kubeconfig file; defaults to normal Kubernetes loading rules")
	kubecontext := f.String("context", "", "kubeconfig context")
	output := f.String("output", "text", "text or json")
	timeout := f.Duration("timeout", 10*time.Second, "API request timeout")
	requireReady := f.Bool("require-ready", false, "return an error unless current generation is Ready")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || len(validation.IsDNS1123Label(*name)) != 0 || len(validation.IsDNS1123Label(*namespace)) != 0 {
		return fmt.Errorf("status requires valid --name and --namespace, with no positional arguments")
	}
	if *output != "text" && *output != "json" {
		return fmt.Errorf("--output must be text or json")
	}
	if *timeout <= 0 {
		return fmt.Errorf("--timeout must be positive")
	}
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	rules.ExplicitPath = *kubeconfig
	config, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, &clientcmd.ConfigOverrides{CurrentContext: *kubecontext}).ClientConfig()
	if err != nil {
		return fmt.Errorf("load Kubernetes configuration: %w", err)
	}
	config.Timeout = *timeout
	client, err := dynamic.NewForConfig(config)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	obj, err := client.Resource(platform.GroupVersion.WithResource("platformapplications")).Namespace(*namespace).Get(ctx, *name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("get application %s/%s: %w", *namespace, *name, err)
	}
	var app platform.PlatformApplication
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &app); err != nil {
		return fmt.Errorf("decode application: %w", err)
	}
	s := summarize(&app)
	if *output == "json" {
		err = json.NewEncoder(out).Encode(s)
	} else {
		_, err = fmt.Fprintf(out, "%s/%s\nState: %s\nGeneration: %d (observed %d)\nReplicas: %d ready / %d desired\n", s.Namespace, s.Name, s.State, s.Generation, s.ObservedGeneration, s.ReadyReplicas, s.DesiredReplicas)
		for _, c := range s.Conditions {
			if err != nil {
				break
			}
			_, err = fmt.Fprintf(out, "Condition %s: %s (%s, generation %d): %s\n", c.Type, c.Status, c.Reason, c.ObservedGeneration, c.Message)
		}
	}
	if err != nil {
		return err
	}
	if *requireReady && s.State != "Ready" {
		return fmt.Errorf("application %s/%s is %s", s.Namespace, s.Name, s.State)
	}
	return nil
}
