package controller

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/utils/ptr"
)

// ExternalSecretGVK is the External Secrets Operator kind Aegis generates for
// each of an application's secrets. As with Rollouts, Aegis has no Go
// dependency on the operator: the ExternalSecret is unstructured, and the
// envtest suite checks what Aegis writes against the pinned release's CRD
// (ADR 0016).
var ExternalSecretGVK = schema.GroupVersionKind{Group: "external-secrets.io", Version: "v1", Kind: "ExternalSecret"}

// SecretsConfig is how this cluster delivers secrets to applications
// (ADR 0016).
type SecretsConfig struct {
	// Store is the SecretStore the platform configures in every tenant
	// namespace, with access to that tenant's secrets only. Empty disables
	// secrets.
	Store string
	// RefreshInterval is how often the operator re-reads each secret from the
	// store, so a rotated value reaches the Pods.
	RefreshInterval time.Duration
	// Available is set when the cluster serves ExternalSecret and Store is
	// configured.
	Available bool
}

// ExternalSecretsServed reports whether the cluster serves the
// ExternalSecret kind, i.e. whether the External Secrets Operator's CRDs are
// installed.
func ExternalSecretsServed(mapper meta.RESTMapper) (bool, error) {
	_, err := mapper.RESTMapping(ExternalSecretGVK.GroupKind(), ExternalSecretGVK.Version)
	if meta.IsNoMatchError(err) {
		return false, nil
	}
	return err == nil, err
}

func newExternalSecret(name, namespace string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(ExternalSecretGVK)
	u.SetName(name)
	u.SetNamespace(namespace)
	return u
}

func newExternalSecretList() *unstructured.UnstructuredList {
	l := &unstructured.UnstructuredList{}
	l.SetGroupVersionKind(ExternalSecretGVK.GroupVersion().WithKind(ExternalSecretGVK.Kind + "List"))
	return l
}

// secretObjectName names both the ExternalSecret and the Secret it writes.
// The application and secret names are DNS labels, so the dot keeps two
// applications from ever producing the same name.
func secretObjectName(app *platform.PlatformApplication, secret string) string {
	return app.Name + "." + secret
}

// secretKey is the key Aegis reads from the tenant's store. The store's own
// credentials only reach the tenant's prefix, so the namespace here is a
// convention, not the boundary.
func secretKey(app *platform.PlatformApplication, secret string) string {
	return app.Namespace + "/" + secret
}

// mutateExternalSecret sets the ExternalSecret's spec. Aegis owns the whole
// spec, and writes every field the CRD would default, so a rerun changes
// nothing (the envtest suite checks this).
func mutateExternalSecret(es *unstructured.Unstructured, app *platform.PlatformApplication, secret string, cfg SecretsConfig) error {
	labels := es.GetLabels()
	if labels == nil {
		labels = map[string]string{}
	}
	labels[platform.ApplicationLabel] = app.Name
	es.SetLabels(labels)
	return unstructured.SetNestedMap(es.Object, map[string]any{
		"refreshInterval": cfg.RefreshInterval.String(),
		"secretStoreRef":  map[string]any{"kind": "SecretStore", "name": cfg.Store},
		"target": map[string]any{
			"name": secretObjectName(app, secret),
			// The operator owns the Secret it writes, so deleting the
			// ExternalSecret garbage-collects the Secret.
			"creationPolicy": "Owner",
			"deletionPolicy": "Retain",
		},
		"dataFrom": []any{map[string]any{"extract": map[string]any{"key": secretKey(app, secret)}}},
	}, "spec")
}

// secretVolumeName names the Pod volume for a secret. The secret name is at
// most 56 characters, so this is a DNS label.
func secretVolumeName(secret string) string { return "secret-" + secret }

// secretVolumes are the Pod volumes for app's secrets: read-only to the
// application's user only, through its fsGroup.
func secretVolumes(app *platform.PlatformApplication) []corev1.Volume {
	var volumes []corev1.Volume
	for _, s := range app.Spec.Secrets {
		volumes = append(volumes, corev1.Volume{
			Name: secretVolumeName(s.Name),
			VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{
				SecretName:  secretObjectName(app, s.Name),
				DefaultMode: ptr.To[int32](0o440),
			}},
		})
	}
	return volumes
}

// secretMounts mount each secret as a directory, never with subPath, so the
// kubelet updates the files in place when the secret is rotated.
func secretMounts(app *platform.PlatformApplication) []corev1.VolumeMount {
	var mounts []corev1.VolumeMount
	for _, s := range app.Spec.Secrets {
		mounts = append(mounts, corev1.VolumeMount{Name: secretVolumeName(s.Name), MountPath: platform.SecretMountDir + s.Name, ReadOnly: true})
	}
	return mounts
}

// externalSecretReadiness reports whether the operator has written es's
// Secret for its current generation. ok is true when it has; otherwise r
// says why not. The operator's status carries no observedGeneration: its
// syncedResourceVersion starts with the generation it last synced.
func externalSecretReadiness(es *unstructured.Unstructured, secret string) (r readiness, ok bool) {
	conditions, _, _ := unstructured.NestedSlice(es.Object, "status", "conditions")
	var status, reason, message string
	for _, c := range conditions {
		m, _ := c.(map[string]any)
		if m["type"] == "Ready" {
			status, _ = m["status"].(string)
			reason, _ = m["reason"].(string)
			message, _ = m["message"].(string)
		}
	}
	synced, _, _ := unstructured.NestedString(es.Object, "status", "syncedResourceVersion")
	switch {
	case status == string(metav1.ConditionFalse):
		return notReady(platform.ReasonReconcileFailed, fmt.Sprintf("Secret %s could not be read from the secret store: %s: %s", secret, reason, message)), false
	case status == string(metav1.ConditionTrue) && strings.HasPrefix(synced, strconv.FormatInt(es.GetGeneration(), 10)+"-"):
		return readiness{}, true
	}
	return notReady(platform.ReasonProgressing, fmt.Sprintf("Waiting for secret %s to sync from the secret store", secret)), false
}
