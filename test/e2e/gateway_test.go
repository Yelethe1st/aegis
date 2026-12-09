//go:build e2e

package e2e

import (
	"fmt"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Yelethe1st/aegis/test/utils"
)

// Needs make gateway-up, after make delivery-up for the canary spec. Clients
// run in a namespace of their own, outside the tenants, and reach the
// platform Gateway's Envoy proxy by its ClusterIP under the applications'
// public names (hostAliases), as a client resolving them through DNS would.
var _ = Describe("Gateway", Ordered, Label("gateway"), func() {
	const (
		ns         = "team-payments"
		app        = "web"
		clients    = "aegis-gateway-e2e"
		probeImage = "aegis.local/probe:dev"
		v1         = "aegis.local/hello:gw-v1"
		v2         = "aegis.local/hello:gw-v2"
		host       = app + "." + ns + ".apps.aegis.internal"
		url        = "https://" + host + "/"
	)
	var gatewayIP string

	apply := func(manifest []byte) {
		GinkgoHelper()
		res, err := utils.KubectlStdin(manifest, "apply", "--validate=strict", "-f", "-")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Err()).NotTo(HaveOccurred())
	}
	declaration := func(image string, exposed, canary bool) []byte {
		spec := map[string]any{
			"image": image, "port": 8080, "replicas": 2,
			"resources": map[string]any{
				"requests": map[string]string{"cpu": "50m", "memory": "32Mi"},
				"limits":   map[string]string{"cpu": "200m", "memory": "64Mi"},
			},
		}
		if exposed {
			spec["exposure"] = map[string]bool{"enabled": true}
		}
		if canary {
			spec["rollout"] = map[string]any{"strategy": "Canary", "canary": map[string]any{
				"steps": []map[string]int{{"weight": 10, "pauseSeconds": 180}},
			}}
		}
		return toJSON(map[string]any{
			"apiVersion": "platform.aegishq.dev/v1alpha1", "kind": "PlatformApplication",
			"metadata": map[string]any{"name": app, "namespace": ns}, "spec": spec,
		})
	}
	ready := func(timeout time.Duration) {
		GinkgoHelper()
		Eventually(func(g Gomega) {
			out, err := utils.MustKubectl("-n", ns, "get", "platformapplication", app, "-o",
				`jsonpath={.metadata.generation}/{.status.conditions[?(@.type=="Ready")].observedGeneration}/{.status.conditions[?(@.type=="Ready")].status}/{.status.conditions[?(@.type=="Ready")].message}`)
			g.Expect(err).NotTo(HaveOccurred())
			parts := strings.SplitN(out, "/", 4)
			g.Expect(parts).To(HaveLen(4))
			g.Expect(parts[1]).To(Equal(parts[0]), "Ready is for an older generation")
			g.Expect(parts[2]).To(Equal("True"), parts[3])
		}).WithTimeout(timeout).WithPolling(2 * time.Second).Should(Succeed())
	}
	// client is a restricted probe Pod that resolves the tenants' public
	// names to the Gateway. withCA mounts the lab CA as its trust store.
	client := func(name string, withCA bool, args ...string) {
		GinkgoHelper()
		container := map[string]any{
			"name": "probe", "image": probeImage, "imagePullPolicy": "Never", "args": args,
			"resources": map[string]any{
				"requests": map[string]string{"cpu": "100m", "memory": "16Mi"},
				"limits":   map[string]string{"cpu": "200m", "memory": "32Mi"},
			},
			"securityContext": map[string]any{"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true, "capabilities": map[string]any{"drop": []string{"ALL"}}},
		}
		spec := map[string]any{
			"automountServiceAccountToken": false,
			"securityContext":              map[string]any{"runAsNonRoot": true, "runAsUser": 10001, "seccompProfile": map[string]string{"type": "RuntimeDefault"}},
			"hostAliases": []map[string]any{{"ip": gatewayIP, "hostnames": []string{
				host, "stolen." + ns + ".apps.aegis.internal",
			}}},
			"containers": []map[string]any{container},
		}
		if withCA {
			// Go reads SSL_CERT_FILE as its trust store on Linux.
			container["env"] = []map[string]string{{"name": "SSL_CERT_FILE", "value": "/ca/ca.crt"}}
			container["volumeMounts"] = []map[string]any{{"name": "ca", "mountPath": "/ca", "readOnly": true}}
			spec["volumes"] = []map[string]any{{"name": "ca", "configMap": map[string]string{"name": "aegis-lab-ca"}}}
		}
		res, err := utils.KubectlStdin(toJSON(map[string]any{"apiVersion": "v1", "kind": "Pod",
			"metadata": map[string]any{"name": name, "namespace": clients}, "spec": spec}), "create", "-f", "-")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Err()).NotTo(HaveOccurred())
		kubectl("-n", clients, "wait", "--for=condition=Ready", "pod/"+name, "--timeout=120s")
	}
	probe := func(pod string, args ...string) utils.Result {
		GinkgoHelper()
		res, err := utils.Kubectl(append([]string{"-n", clients, "exec", pod, "--", "/probe"}, args...)...)
		Expect(err).NotTo(HaveOccurred())
		return res
	}

	BeforeAll(func() {
		kubectl("-n", "aegis-gateway", "wait", "--for=condition=Programmed", "gateway/aegis", "--timeout=120s")
		kubectl("-n", "aegis-system", "rollout", "status", "deployment/aegis-controller", "--timeout=120s")
		gatewayIP = kubectl("-n", "envoy-gateway-system", "get", "service",
			"-l", "gateway.envoyproxy.io/owning-gateway-namespace=aegis-gateway,gateway.envoyproxy.io/owning-gateway-name=aegis",
			"-o", "jsonpath={.items[0].spec.clusterIP}")
		Expect(gatewayIP).NotTo(BeEmpty())

		By("building two versions of the sample and the client")
		for _, build := range [][]string{
			{"build", "--build-arg", "VERSION=v1", "-t", v1, "-f", "examples/hello/Dockerfile", "."},
			{"build", "--build-arg", "VERSION=v2", "-t", v2, "-f", "examples/hello/Dockerfile", "."},
			{"build", "-t", probeImage, "-f", "examples/probe/Dockerfile", "."},
		} {
			res, err := utils.Run(nil, "docker", build...)
			Expect(err).NotTo(HaveOccurred())
			Expect(res.Err()).NotTo(HaveOccurred())
		}
		for _, image := range []string{v1, v2, probeImage} {
			Expect(utils.LoadImageToKind(image)).To(Succeed())
		}

		By("giving the clients the lab CA, and nothing else")
		apply(toJSON(map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{
			"name": clients, "labels": map[string]string{"pod-security.kubernetes.io/enforce": "restricted"},
		}}))
		DeferCleanup(func() {
			kubectl("-n", ns, "delete", "platformapplication", app, "--ignore-not-found", "--timeout=120s")
			kubectl("delete", "namespace", clients, "--ignore-not-found", "--timeout=3m")
		})
		ca := kubectl("-n", "cert-manager", "get", "secret", "aegis-lab-ca", "-o", `jsonpath={.data.ca\.crt}`)
		Expect(ca).NotTo(BeEmpty())
		apply(toJSON(map[string]any{"apiVersion": "v1", "kind": "ConfigMap",
			"metadata":   map[string]any{"name": "aegis-lab-ca", "namespace": clients},
			"binaryData": map[string]string{"ca.crt": ca}}))
		client("client", true, "hold")
		client("untrusting-client", false, "hold")
	})

	It("publishes an exposed application over HTTPS, at the URL in its status", func() {
		apply(declaration(v1, true, false))
		ready(3 * time.Minute)
		Expect(jsonpath(ns, "platformapplication", app, "{.status.url}")()).To(Equal(url))
		Expect(jsonpath(ns, "httproute", app, "{.metadata.ownerReferences[0].kind}")()).To(Equal("PlatformApplication"))
		Eventually(func() error { return probe("client", "allow", url).Err() }).
			WithTimeout(time.Minute).WithPolling(2 * time.Second).Should(Succeed())

		By("refusing a client that does not trust the platform CA")
		res := probe("untrusting-client", "allow", url)
		Expect(res.ExitCode).NotTo(BeZero())
		Expect(res.Stderr).To(ContainSubstring("certificate signed by unknown authority"))
	})

	It("keeps each tenant's routes on its own listener and names", func() {
		// An administrator-made route in team-orders that tries to take a
		// team-payments name, on either listener. Tenants cannot create
		// routes at all; this checks the Gateway's own boundary.
		route := func(name, section string) []byte {
			return toJSON(map[string]any{
				"apiVersion": "gateway.networking.k8s.io/v1", "kind": "HTTPRoute",
				"metadata": map[string]any{"name": name, "namespace": "team-orders"},
				"spec": map[string]any{
					"parentRefs": []map[string]any{{"name": "aegis", "namespace": "aegis-gateway", "sectionName": section}},
					"hostnames":  []string{"stolen." + ns + ".apps.aegis.internal"},
					"rules":      []map[string]any{{"backendRefs": []map[string]any{{"name": "hello", "port": 8080}}}},
				},
			})
		}
		for _, section := range []string{ns, "team-orders"} {
			name := "stolen-via-" + section
			apply(route(name, section))
			DeferCleanup(func() { kubectl("-n", "team-orders", "delete", "httproute", name, "--ignore-not-found") })
			Eventually(jsonpath("team-orders", "httproute", name, `{.status.parents[0].conditions[?(@.type=="Accepted")].status}/{.status.parents[0].conditions[?(@.type=="Accepted")].reason}`)).
				WithTimeout(time.Minute).Should(HavePrefix("False/"), section)
			reason, _ := jsonpath("team-orders", "httproute", name, `{.status.parents[0].conditions[?(@.type=="Accepted")].reason}`)()
			AddReportEntry("gateway: route in team-orders for a team-payments name, on listener "+section, "Accepted=False, "+reason)
		}
		res := probe("client", "allow", "https://stolen."+ns+".apps.aegis.internal/")
		Expect(res.ExitCode).NotTo(BeZero(), "the Gateway served a name no listener granted")
	})

	It("admits only the platform Gateway's proxies to tenant application ports", func() {
		const intruder = "gateway-intruder"
		pod := map[string]any{"apiVersion": "v1", "kind": "Pod", "metadata": map[string]any{"name": intruder, "namespace": "envoy-gateway-system"},
			"spec": map[string]any{
				"automountServiceAccountToken": false,
				"securityContext":              map[string]any{"runAsNonRoot": true, "runAsUser": 10001, "seccompProfile": map[string]string{"type": "RuntimeDefault"}},
				"containers": []map[string]any{{
					"name": "probe", "image": probeImage, "imagePullPolicy": "Never",
					"resources":       map[string]any{"requests": map[string]string{"cpu": "10m", "memory": "16Mi"}, "limits": map[string]string{"cpu": "100m", "memory": "32Mi"}},
					"securityContext": map[string]any{"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true, "capabilities": map[string]any{"drop": []string{"ALL"}}},
				}},
			}}
		res, err := utils.KubectlStdin(toJSON(pod), "create", "-f", "-")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Err()).NotTo(HaveOccurred())
		DeferCleanup(func() {
			kubectl("-n", "envoy-gateway-system", "delete", "pod", intruder, "--ignore-not-found", "--timeout=90s")
		})
		kubectl("-n", "envoy-gateway-system", "wait", "--for=condition=Ready", "pod/"+intruder, "--timeout=120s")
		for _, tenant := range []string{ns, "team-orders"} {
			ip := kubectl("-n", tenant, "get", "pods", "-l", "platform.aegishq.dev/application", "-o", "jsonpath={.items[0].status.podIP}")
			Eventually(func() error {
				r, err := utils.Kubectl("-n", "envoy-gateway-system", "exec", intruder, "--", "/probe", "deny", "http://"+ip+":8080/")
				if err != nil {
					return err
				}
				return r.Err()
			}).WithTimeout(35*time.Second).WithPolling(time.Second).Should(Succeed(), tenant)
		}
	})

	It("splits an exposed canary's requests by weight at the Gateway", func() {
		By("switching to an exposed canary: 10% for 3 minutes, then promotion")
		apply(declaration(v1, true, true))
		ready(4 * time.Minute)
		Eventually(notFound(ns, "deployment", app)).WithTimeout(time.Minute).Should(BeTrue())

		const load = "gateway-load"
		client(load, true, "load", url, "50")
		type tally struct{ ok, failed, v1, v2 int }
		read := func() tally {
			GinkgoHelper()
			var t tally
			Eventually(func() error {
				out, err := utils.MustKubectl("-n", clients, "logs", load, "--tail=1")
				if err != nil {
					return err
				}
				var versions string
				if _, err := fmt.Sscanf(strings.TrimSpace(out), "ok=%d failed=%d versions=%s", &t.ok, &t.failed, &versions); err != nil {
					return err
				}
				for _, kv := range strings.Split(versions, ",") {
					name, n, _ := strings.Cut(kv, ":")
					var count int
					_, _ = fmt.Sscanf(n, "%d", &count)
					switch name {
					case "v1":
						t.v1 = count
					case "v2":
						t.v2 = count
					}
				}
				return nil
			}).WithTimeout(30 * time.Second).Should(Succeed())
			return t
		}
		Eventually(func() int { return read().v1 }).WithTimeout(time.Minute).Should(BeNumerically(">", 0))
		start := read()

		By("releasing v2")
		apply(declaration(v2, true, true))
		weights := jsonpath(ns, "httproute", app, `{range .spec.rules[0].backendRefs[*]}{.name}={.weight} {end}`)
		Eventually(weights).WithTimeout(2*time.Minute).Should(Equal(app+"-stable=90 "+app+"-canary=10 "), "the plugin set the step's weight")
		// One canary Pod beside two stable ones: a third of the Pods.
		Eventually(func() (int, error) {
			out, err := utils.MustKubectl("-n", ns, "get", "pods", "-l", "platform.aegishq.dev/application="+app,
				"-o", `jsonpath={range .items[*]}{.spec.containers[0].image}{"\n"}{end}`)
			return strings.Count(out, v2+"\n"), err
		}).WithTimeout(2 * time.Minute).Should(Equal(1))
		time.Sleep(15 * time.Second) // let the new weights reach Envoy
		from := read()
		time.Sleep(90 * time.Second)
		to := read()
		canaryShare := float64(to.v2-from.v2) / float64((to.v1-from.v1)+(to.v2-from.v2))
		report := fmt.Sprintf("v2 served %.1f%% of %d requests at the 10%% step (a third of the Pods ran v2)",
			100*canaryShare, (to.v1-from.v1)+(to.v2-from.v2))
		AddReportEntry("gateway: canary request share", report)
		_, _ = fmt.Fprintln(GinkgoWriter, "gateway: "+report)
		Expect(canaryShare).To(BeNumerically("~", 0.10, 0.05), "requests followed the weight, not the Pod count")

		By("promoting v2 after the pause")
		ready(5 * time.Minute)
		Eventually(weights).WithTimeout(time.Minute).Should(Equal(app + "-stable=100 " + app + "-canary=0 "))
		time.Sleep(15 * time.Second) // let the new weights reach Envoy, as at the 10% step
		after := read()
		time.Sleep(15 * time.Second)
		final := read()
		Expect(final.v1-after.v1).To(BeZero(), "v1 still served after promotion")
		Expect(final.v2 - after.v2).To(BeNumerically(">", 0))
		Expect(final.failed-start.failed).To(BeZero(), "requests failed during the canary")
	})

	It("unpublishes the application when exposure is turned off", func() {
		apply(declaration(v2, false, true))
		ready(3 * time.Minute)
		Eventually(notFound(ns, "httproute", app)).WithTimeout(time.Minute).Should(BeTrue())
		Expect(jsonpath(ns, "platformapplication", app, "{.status.url}")()).To(BeEmpty())
		for _, svc := range []string{app + "-stable", app + "-canary"} {
			Eventually(notFound(ns, "service", svc)).WithTimeout(time.Minute).Should(BeTrue())
		}
	})
})
