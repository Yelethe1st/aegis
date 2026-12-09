//go:build e2e

package e2e

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Yelethe1st/aegis/test/utils"
)

// Needs make secrets-up. Secret values are random, written to Vault over
// stdin and checked in the Pods by their SHA-256 digest: no value appears in
// a command line, the output or a failure message.
var _ = Describe("Secrets", Ordered, Label("secrets"), func() {
	const (
		ns     = "team-payments"
		other  = "team-orders"
		app    = "vault-reader"
		image  = "aegis.local/hello:secrets"
		secret = "e2e-db"
		file   = "/var/run/secrets/aegis/" + secret + "/password"
		// The ExternalSecret and the Secret it writes.
		object = app + "." + secret
	)
	var value string

	random := func() string {
		GinkgoHelper()
		b := make([]byte, 24)
		_, err := rand.Read(b)
		Expect(err).NotTo(HaveOccurred())
		return hex.EncodeToString(b)
	}
	digest := func(v string) string {
		sum := sha256.Sum256([]byte(v))
		return hex.EncodeToString(sum[:])
	}
	// vault runs the Vault CLI in the lab server as its root token, with
	// stdin, and keeps its output out of the report.
	vault := func(stdin []byte, script string) {
		GinkgoHelper()
		res, err := utils.KubectlStdin(stdin, "-n", "vault", "exec", "-i", "vault-0", "--", "sh", "-c",
			`VAULT_TOKEN="$VAULT_DEV_ROOT_TOKEN_ID" `+script+` >/dev/null`)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.ExitCode).To(BeZero(), "vault %s failed", strings.Fields(script)[1])
	}
	put := func(tenant, name, v string) {
		GinkgoHelper()
		// "password=-" reads the value from stdin.
		vault([]byte(v), fmt.Sprintf("vault kv put -mount=secret %s/%s password=-", tenant, name))
	}
	apply := func(manifest []byte) {
		GinkgoHelper()
		res, err := utils.KubectlStdin(manifest, "apply", "--validate=strict", "-f", "-")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Err()).NotTo(HaveOccurred())
	}
	declaration := func(namespace string, secrets ...string) []byte {
		spec := map[string]any{
			"image": image, "port": 8080, "replicas": 1,
			"resources": map[string]any{
				"requests": map[string]string{"cpu": "20m", "memory": "16Mi"},
				"limits":   map[string]string{"cpu": "100m", "memory": "32Mi"},
			},
		}
		if len(secrets) > 0 {
			var list []map[string]string
			for _, s := range secrets {
				list = append(list, map[string]string{"name": s})
			}
			spec["secrets"] = list
		}
		return toJSON(map[string]any{
			"apiVersion": "platform.aegishq.dev/v1alpha1", "kind": "PlatformApplication",
			"metadata": map[string]any{"name": app, "namespace": namespace}, "spec": spec,
		})
	}
	condition := func(namespace string) func() (string, error) {
		return jsonpath(namespace, "platformapplication", app,
			`{.metadata.generation}/{.status.conditions[?(@.type=="Ready")].observedGeneration}/{.status.conditions[?(@.type=="Ready")].status}/{.status.conditions[?(@.type=="Ready")].message}`)
	}
	ready := func(namespace string) {
		GinkgoHelper()
		Eventually(func(g Gomega) {
			out, err := condition(namespace)()
			g.Expect(err).NotTo(HaveOccurred())
			parts := strings.SplitN(out, "/", 4)
			g.Expect(parts).To(HaveLen(4))
			g.Expect(parts[1]).To(Equal(parts[0]), "Ready is for an older generation")
			g.Expect(parts[2]).To(Equal("True"), parts[3])
		}).WithTimeout(3 * time.Minute).WithPolling(2 * time.Second).Should(Succeed())
	}
	pods := func() []string {
		GinkgoHelper()
		return strings.Fields(kubectl("-n", ns, "get", "pods", "-l", "platform.aegishq.dev/application="+app,
			"--field-selector=status.phase=Running", "-o", `jsonpath={range .items[*]}{.metadata.uid}/{.status.containerStatuses[0].restartCount} {end}`))
	}
	// fileDigest is the digest of the mounted secret in the application's
	// Pod, computed in the container by the sample's digest mode.
	fileDigest := func() (string, error) {
		pod, err := utils.MustKubectl("-n", ns, "get", "pods", "-l", "platform.aegishq.dev/application="+app,
			"--field-selector=status.phase=Running", "-o", "jsonpath={.items[0].metadata.name}")
		if err != nil {
			return "", err
		}
		out, err := utils.MustKubectl("-n", ns, "exec", pod, "--", "/hello", "digest", file)
		return strings.TrimSpace(out), err
	}
	externalSecret := func(namespace, name, key string) []byte {
		return toJSON(map[string]any{
			"apiVersion": "external-secrets.io/v1", "kind": "ExternalSecret",
			"metadata": map[string]any{"name": name, "namespace": namespace},
			"spec": map[string]any{
				"refreshInterval": "15s",
				"secretStoreRef":  map[string]string{"kind": "SecretStore", "name": "aegis"},
				"target":          map[string]string{"name": name},
				"dataFrom":        []map[string]any{{"extract": map[string]string{"key": key}}},
			},
		})
	}

	BeforeAll(func() {
		kubectl("-n", "external-secrets", "rollout", "status", "deployment/external-secrets", "--timeout=120s")
		for _, t := range []string{ns, other} {
			kubectl("-n", t, "wait", "--for=condition=Ready", "secretstore/aegis", "--timeout=120s")
		}
		kubectl("-n", "aegis-system", "rollout", "status", "deployment/aegis-controller", "--timeout=120s")

		By("building the sample with its digest mode")
		res, err := utils.Run(nil, "docker", "build", "-t", image, "-f", "examples/hello/Dockerfile", ".")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Err()).NotTo(HaveOccurred())
		Expect(utils.LoadImageToKind(image)).To(Succeed())

		value = random()
		put(ns, secret, value)
		DeferCleanup(func() {
			for _, t := range []string{ns, other} {
				kubectl("-n", t, "delete", "platformapplication", app, "--ignore-not-found", "--timeout=120s")
			}
			vault(nil, fmt.Sprintf("vault kv metadata delete -mount=secret %s/%s", ns, secret))
		})
	})

	It("mounts a tenant's secret as a file, under the application's own identity", func() {
		apply(declaration(ns, secret))
		ready(ns)
		// The kubelet writes a Secret volume's files after the Pod starts, so
		// the first read can find the file still empty.
		Eventually(fileDigest).WithTimeout(time.Minute).Should(Equal(digest(value)))
		Expect(kubectl("-n", ns, "get", "pods", "-l", "platform.aegishq.dev/application="+app, "-o", "jsonpath={.items[0].spec.serviceAccountName}")).To(Equal(app))
		Expect(kubectl("-n", ns, "get", "secret", object, "-o", "jsonpath={.metadata.ownerReferences[0].kind}/{.metadata.ownerReferences[0].name}")).
			To(Equal("ExternalSecret/"+object), "the operator owns the Secret it writes")
		Expect(kubectl("-n", ns, "get", "externalsecret", object, "-o", "jsonpath={.metadata.ownerReferences[0].kind}")).To(Equal("PlatformApplication"))
	})

	It("delivers a rotated value to the running Pod without restarting it", func() {
		before := pods()
		Expect(before).To(HaveLen(1))
		hash := func() (string, error) {
			return utils.MustKubectl("-n", ns, "get", "secret", object, "-o", `jsonpath={.metadata.annotations.reconcile\.external-secrets\.io/data-hash}`)
		}
		oldHash, err := hash()
		Expect(err).NotTo(HaveOccurred())

		rotated := random()
		start := time.Now()
		put(ns, secret, rotated)
		Eventually(hash).WithTimeout(2*time.Minute).WithPolling(time.Second).ShouldNot(Equal(oldHash), "the Secret was not updated")
		synced := time.Since(start)
		Eventually(fileDigest).WithTimeout(4*time.Minute).WithPolling(2*time.Second).Should(Equal(digest(rotated)), "the file in the Pod was not updated")
		delivered := time.Since(start)
		value = rotated

		Expect(pods()).To(Equal(before), "the same Pod, with no restart")
		report := fmt.Sprintf("Secret updated after %s, file in the running Pod after %s, no restart (refresh interval 15s)",
			synced.Round(time.Second), delivered.Round(time.Second))
		AddReportEntry("secrets: rotation", report)
		_, _ = fmt.Fprintln(GinkgoWriter, "secrets: "+report)
	})

	It("keeps each tenant's store to the tenant's own secrets", func() {
		By("refusing another tenant's key through this tenant's store")
		const stolen = "e2e-stolen"
		apply(externalSecret(other, stolen, ns+"/"+secret))
		DeferCleanup(func() { kubectl("-n", other, "delete", "externalsecret", stolen, "--ignore-not-found") })
		Eventually(jsonpath(other, "externalsecret", stolen, `{.status.conditions[?(@.type=="Ready")].status}`)).
			WithTimeout(time.Minute).Should(Equal("False"))
		Consistently(func() bool { return tryKubectl("-n", other, "get", "secret", stolen).ExitCode != 0 }).
			WithTimeout(20*time.Second).Should(BeTrue(), "a Secret was written from another tenant's key")
		reason := kubectl("-n", other, "get", "externalsecret", stolen, "-o", `jsonpath={.status.conditions[?(@.type=="Ready")].reason}`)
		AddReportEntry("secrets: team-orders' store reading a team-payments key", "Ready=False, "+reason)

		By("reading the same key through its own tenant's store, as a control")
		const control = "e2e-control"
		apply(externalSecret(ns, control, ns+"/"+secret))
		DeferCleanup(func() { kubectl("-n", ns, "delete", "externalsecret", control, "--ignore-not-found") })
		Eventually(jsonpath(ns, "externalsecret", control, `{.status.conditions[?(@.type=="Ready")].status}`)).
			WithTimeout(time.Minute).Should(Equal("True"))

		By("reporting a secret the tenant's own prefix does not have")
		apply(declaration(other, secret))
		Eventually(func(g Gomega) {
			out, err := condition(other)()
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(out).To(ContainSubstring("/False/Secret " + secret + " could not be read from the secret store"))
		}).WithTimeout(2 * time.Minute).WithPolling(2 * time.Second).Should(Succeed())
		kubectl("-n", other, "delete", "platformapplication", app, "--timeout=120s")
	})

	It("lets the operator log in as each tenant's store identity and no other", func() {
		named := func(namespace, name string) bool {
			review := map[string]any{
				"apiVersion": "authorization.k8s.io/v1", "kind": "SubjectAccessReview",
				"spec": map[string]any{"user": "system:serviceaccount:external-secrets:external-secrets", "resourceAttributes": map[string]string{
					"namespace": namespace, "verb": "create", "resource": "serviceaccounts", "subresource": "token", "name": name,
				}},
			}
			res, err := utils.KubectlStdin(toJSON(review), "create", "-f", "-", "-o", "jsonpath={.status.allowed}")
			Expect(err).NotTo(HaveOccurred())
			Expect(res.Err()).NotTo(HaveOccurred())
			return strings.TrimSpace(res.Stdout) == "true"
		}
		for _, t := range []string{ns, other} {
			Expect(named(t, "aegis-secrets")).To(BeTrue(), t)
			for _, sa := range []string{"default", "developer", "hello"} {
				Expect(named(t, sa)).To(BeFalse(), "%s/%s", t, sa)
			}
		}
		Expect(named("aegis-system", "aegis-controller")).To(BeFalse())
	})

	It("removes the secret when the application no longer lists it", func() {
		apply(declaration(ns))
		ready(ns)
		Eventually(func() int { return tryKubectl("-n", ns, "get", "externalsecret", object).ExitCode }).
			WithTimeout(time.Minute).ShouldNot(BeZero())
		// The operator owns the Secret, so the garbage collector removes it.
		Eventually(func() int { return tryKubectl("-n", ns, "get", "secret", object).ExitCode }).
			WithTimeout(time.Minute).ShouldNot(BeZero())
	})
})
