//go:build e2e

package e2e

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Yelethe1st/aegis/test/utils"
)

// Destructive only to uniquely labelled fixtures in the disposable lab. Runs
// as administrator: impersonation exercises developer privileges, while the
// network and quota fixtures need permissions denied to developers.
var _ = Describe("Tenant isolation", Ordered, Label("isolation"), func() {
	const probeImage = "aegis.local/probe:dev"
	run := "isolation-" + randomSuffix()
	// Per tenant: the hello Service URL and the backing Pod IP URL.
	targets := map[string][2]string{}

	meta := func(name, ns string) map[string]any {
		return map[string]any{"name": name, "namespace": ns, "labels": map[string]string{"aegis-test-run": run}}
	}
	applicationWithImage := func(name, ns, image string) map[string]any {
		return map[string]any{
			"apiVersion": "platform.aegishq.dev/v1alpha1", "kind": "PlatformApplication",
			"metadata": meta(name, ns), "spec": map[string]any{"image": image, "replicas": 0},
		}
	}
	application := func(name, ns string) map[string]any {
		return applicationWithImage(name, ns, "aegis.local/hello:dev")
	}
	// A model deployment (ADR 0024). The model image is never loaded into
	// Kind: these specs check authorization, admission and quota, not serving.
	modelWithImage := func(name, ns, image string) map[string]any {
		return map[string]any{
			"apiVersion": "platform.aegishq.dev/v1alpha1", "kind": "ModelDeployment",
			"metadata": meta(name, ns), "spec": map[string]any{"model": map[string]any{"image": image, "file": "model.gguf"}},
		}
	}
	model := func(name, ns string) map[string]any { return modelWithImage(name, ns, "aegis.local/models/absent:dev") }
	probePod := func(name, ns, cpu string) map[string]any {
		return map[string]any{"apiVersion": "v1", "kind": "Pod", "metadata": meta(name, ns), "spec": map[string]any{
			"automountServiceAccountToken": false,
			// The probe runs on the control-plane node so traffic to the
			// worker-hosted server crosses nodes.
			"nodeSelector":    map[string]string{"kubernetes.io/hostname": "aegis-control-plane"},
			"tolerations":     []map[string]string{{"key": "node-role.kubernetes.io/control-plane", "operator": "Exists", "effect": "NoSchedule"}},
			"securityContext": map[string]any{"runAsNonRoot": true, "runAsUser": 10001, "seccompProfile": map[string]string{"type": "RuntimeDefault"}},
			"containers": []map[string]any{{
				"name": "probe", "image": probeImage, "imagePullPolicy": "Never",
				"resources": map[string]any{
					"requests": map[string]string{"cpu": cpu, "memory": "16Mi"},
					"limits":   map[string]string{"cpu": cpu, "memory": "32Mi"},
				},
				"securityContext": map[string]any{"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true, "capabilities": map[string]any{"drop": []string{"ALL"}}},
			}},
		}}
	}
	networkPolicy := func(name, ns, direction, other string) map[string]any {
		peer := map[string]any{"namespaceSelector": map[string]any{"matchLabels": map[string]string{"kubernetes.io/metadata.name": other}}}
		ports := []map[string]any{{"protocol": "TCP", "port": 8080}}
		var selector map[string]any
		var rule map[string]any
		if direction == "Egress" {
			peer["podSelector"] = map[string]any{"matchLabels": map[string]string{"platform.aegishq.dev/application": "hello"}}
			selector = map[string]any{"matchLabels": map[string]string{"aegis-test-run": run}}
			rule = map[string]any{"to": []any{peer}, "ports": ports}
		} else {
			peer["podSelector"] = map[string]any{"matchLabels": map[string]string{"aegis-test-run": run}}
			selector = map[string]any{"matchLabels": map[string]string{"platform.aegishq.dev/application": "hello"}}
			rule = map[string]any{"from": []any{peer}, "ports": ports}
		}
		return map[string]any{"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicy", "metadata": meta(name, ns),
			"spec": map[string]any{"podSelector": selector, "policyTypes": []string{direction}, strings.ToLower(direction): []any{rule}}}
	}

	// create submits obj, optionally impersonating actor, and registers
	// cleanup. With a non-empty rejection it expects admission to fail with
	// that message instead.
	create := func(obj map[string]any, actor, rejection string) {
		GinkgoHelper()
		args := []string{"create", "-f", "-", "-o", "name"}
		if actor != "" {
			args = append(args, "--as", actor)
		}
		res, err := utils.KubectlStdin(toJSON(obj), args...)
		Expect(err).NotTo(HaveOccurred())
		m := obj["metadata"].(map[string]any)
		kind, name, ns := obj["kind"].(string), m["name"].(string), m["namespace"].(string)
		if res.ExitCode == 0 {
			DeferCleanup(func() {
				kubectl("-n", ns, "delete", kind, name, "--ignore-not-found", "--timeout=90s")
			})
		}
		if rejection != "" {
			Expect(res.ExitCode).NotTo(BeZero(), "unexpected admission of %s %s/%s", kind, ns, name)
			Expect(res.Stderr).To(ContainSubstring(rejection))
			return
		}
		Expect(res.Err()).NotTo(HaveOccurred())
	}
	deletePolicy := func(name, ns string) {
		GinkgoHelper()
		kubectl("-n", ns, "delete", "networkpolicy", name, "--ignore-not-found", "--timeout=90s")
	}
	// probe runs the probe binary in the tenant's probe Pod, retrying for 35s:
	// network policy changes take time to reach the dataplane, and a loaded
	// Kind node can miss one 3s request (as after the quota spec's burst of
	// applications), while a real denial or outage still fails every attempt.
	probe := func(ns, mode, target string) {
		GinkgoHelper()
		attempt := func() error {
			res, err := utils.Kubectl("-n", ns, "exec", run, "--", "/probe", mode, target)
			if err != nil {
				return err
			}
			return res.Err()
		}
		Eventually(attempt).WithTimeout(35*time.Second).WithPolling(time.Second).Should(Succeed(), "%s %s %s", ns, mode, target)
	}
	// access asks the API server's RBAC authorizer, through a
	// SubjectAccessReview, whether actor may perform verb on resource
	// ("name[.group][/subresource]", the group spelled out: unlike kubectl
	// there is no discovery, so a wrong group would be denied vacuously) in ns. Unlike kubectl auth can-i it
	// answers for kinds the cluster does not serve yet, such as Argo
	// Rollouts' before make delivery-up.
	access := func(actor, ns, verb, resource string, allowed bool) {
		GinkgoHelper()
		resource, subresource, _ := strings.Cut(resource, "/")
		name, group, _ := strings.Cut(resource, ".")
		review := map[string]any{
			"apiVersion": "authorization.k8s.io/v1", "kind": "SubjectAccessReview",
			"spec": map[string]any{"user": actor, "resourceAttributes": map[string]string{
				"namespace": ns, "verb": verb, "group": group, "resource": name, "subresource": subresource,
			}},
		}
		res, err := utils.KubectlStdin(toJSON(review), "create", "-f", "-", "-o", "jsonpath={.status.allowed}")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Err()).NotTo(HaveOccurred())
		Expect(strings.TrimSpace(res.Stdout) == "true").To(Equal(allowed), "%s %s %s in %s", actor, verb, resource, ns)
	}
	developer := func(ns string) string { return "system:serviceaccount:" + ns + ":developer" }
	assistant := func(ns string) string { return "system:serviceaccount:" + ns + ":assistant" }
	// tokenFor asks whether actor may mint a token for one named ServiceAccount.
	tokenFor := func(actor, ns, serviceAccount string) bool {
		GinkgoHelper()
		review := map[string]any{
			"apiVersion": "authorization.k8s.io/v1", "kind": "SubjectAccessReview",
			"spec": map[string]any{"user": actor, "resourceAttributes": map[string]string{
				"namespace": ns, "verb": "create", "resource": "serviceaccounts", "subresource": "token", "name": serviceAccount,
			}},
		}
		res, err := utils.KubectlStdin(toJSON(review), "create", "-f", "-", "-o", "jsonpath={.status.allowed}")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Err()).NotTo(HaveOccurred())
		return strings.TrimSpace(res.Stdout) == "true"
	}

	BeforeAll(func() {
		By("loading the probe image into Kind")
		kubectl("-n", "kube-system", "rollout", "status", "daemonset/calico-node", "--timeout=60s")
		res, err := utils.Run(nil, "docker", "build", "-t", probeImage, "-f", "examples/probe/Dockerfile", ".")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Err()).NotTo(HaveOccurred())
		Expect(utils.LoadImageToKind(probeImage)).To(Succeed())

		for _, ns := range Tenants {
			By("requiring a fresh lab in " + ns)
			// Refuse a populated lab rather than consume its quota or change its policies.
			Expect(strings.Fields(kubectl("-n", ns, "get", "papp", "-o", "jsonpath={.items[*].metadata.name}"))).
				To(Equal([]string{"hello"}), "%s must contain only the hello sample; use a fresh lab", ns)
			Expect(strings.Fields(kubectl("-n", ns, "get", "modeldeployments", "-o", "jsonpath={.items[*].metadata.name}"))).
				To(BeEmpty(), "%s must contain no model deployments; use a fresh lab", ns)
			// The platform's own policies only: tenant-isolation, the
			// database policy from config/tenants, and the databases' egress
			// that make data-up adds (ADR 0021). None of them admits another
			// tenant.
			Expect(strings.Fields(kubectl("-n", ns, "get", "networkpolicy", "-o", "jsonpath={.items[*].metadata.name}"))).
				To(SatisfyAll(ContainElements("tenant-isolation", "database"), HaveEach(BeElementOf("tenant-isolation", "database", "database-egress"))),
					"%s has unexpected policies; use a fresh lab", ns)
			kubectl("-n", ns, "wait", "--for=condition=Ready", "papp/hello", "--timeout=90s")
			kubectl("-n", ns, "wait", `--for=jsonpath={.status.used.count/platformapplications\.platform\.aegishq\.dev}`, "quota/tenant-budget", "--timeout=90s")
			kubectl("-n", ns, "wait", `--for=jsonpath={.status.used.count/modeldeployments\.platform\.aegishq\.dev}`, "quota/tenant-budget", "--timeout=90s")
			create(probePod(run, ns, "50m"), "", "")
			kubectl("-n", ns, "wait", "--for=condition=Ready", "pod/"+run, "--timeout=90s")
		}
	})

	It("serves DNS and HTTP within each tenant across nodes", func() {
		for _, ns := range Tenants {
			var pods struct {
				Items []struct {
					Metadata struct {
						DeletionTimestamp *string `json:"deletionTimestamp"`
					} `json:"metadata"`
					Spec   struct{ NodeName string } `json:"spec"`
					Status struct {
						PodIP      string `json:"podIP"`
						Conditions []struct{ Type, Status string }
					} `json:"status"`
				} `json:"items"`
			}
			out := kubectl("-n", ns, "get", "pods", "-l", "platform.aegishq.dev/application=hello", "-o", "json")
			Expect(jsonUnmarshal(out, &pods)).To(Succeed())
			var serverNode, serverIP string
			for _, p := range pods.Items {
				if p.Metadata.DeletionTimestamp != nil {
					continue
				}
				for _, c := range p.Status.Conditions {
					if c.Type == "Ready" && c.Status == "True" && serverIP == "" {
						serverNode, serverIP = p.Spec.NodeName, p.Status.PodIP
					}
				}
			}
			Expect(serverIP).NotTo(BeEmpty(), "no Ready hello Pod in %s", ns)
			probeNode := kubectl("-n", ns, "get", "pod", run, "-o", "jsonpath={.spec.nodeName}")
			Expect(serverNode).NotTo(Equal(probeNode), "probe and server must run on different nodes")

			targets[ns] = [2]string{
				fmt.Sprintf("http://hello.%s.svc.cluster.local:8080", ns),
				fmt.Sprintf("http://%s:8080", serverIP),
			}
			for _, protocol := range []string{"dns-udp", "dns-tcp"} {
				probe(ns, protocol, "hello."+ns+".svc.cluster.local")
			}
			for _, target := range targets[ns] {
				probe(ns, "allow", target)
			}
		}
	})

	for i, src := range Tenants {
		dst := Tenants[1-i]
		It(fmt.Sprintf("isolates %s from %s with RBAC and independent ingress/egress policy", src, dst), func() {
			actor := developer(src)
			By("limiting the developer to its own tenant's declarations")
			access(actor, src, "create", "platformapplications.platform.aegishq.dev", true)
			access(actor, src, "create", "modeldeployments.platform.aegishq.dev", true)
			access(actor, src, "list", "events", true) // the controller's Events about its applications
			// Canary progress and analysis results, read-only (ADR 0013).
			access(actor, src, "get", "rollouts.argoproj.io", true)
			access(actor, src, "list", "analysisruns.argoproj.io", true)
			access(actor, src, "get", "horizontalpodautoscalers.autoscaling", true)
			access(actor, src, "get", "httproutes.gateway.networking.k8s.io", true)
			// Secret sync state, read-only (ADR 0016); the Secrets themselves stay unreadable.
			access(actor, src, "get", "externalsecrets.external-secrets.io", true)
			access(actor, src, "get", "secretstores.external-secrets.io", true)
			for _, vr := range [][2]string{{"create", "platformapplications.platform.aegishq.dev"}, {"create", "modeldeployments.platform.aegishq.dev"},
				{"get", "modeldeployments.platform.aegishq.dev"}, {"get", "pods"}, {"list", "events"}, {"get", "secrets"},
				{"get", "rollouts.argoproj.io"}, {"list", "analysisruns.argoproj.io"}, {"get", "horizontalpodautoscalers.autoscaling"},
				{"get", "httproutes.gateway.networking.k8s.io"}, {"get", "externalsecrets.external-secrets.io"}, {"get", "secretstores.external-secrets.io"}} {
				access(actor, dst, vr[0], vr[1], false)
			}
			// The Gateway's TLS key lives with the Gateway, out of every tenant's reach.
			access(actor, "aegis-gateway", "get", "secrets", false)
			access(actor, "aegis-gateway", "patch", "gateways.gateway.networking.k8s.io", false)
			// Nor can a tenant reach the lab Vault's root token.
			access(actor, "vault", "get", "secrets", false)
			// Aegis writes the Rollout and Argo Rollouts the AnalysisRuns: a
			// tenant that could create either could run its own queries
			// against the shared Prometheus, or promote past a failed gate.
			for _, vr := range [][2]string{{"patch", "rollouts.argoproj.io"}, {"update", "rollouts.argoproj.io/status"}, {"create", "analysisruns.argoproj.io"},
				{"create", "analysistemplates.argoproj.io"}, {"create", "clusteranalysistemplates.argoproj.io"}, {"create", "experiments.argoproj.io"}} {
				access(actor, src, vr[0], vr[1], false)
			}
			for _, vr := range [][2]string{{"create", "deployments.apps"}, {"patch", "deployments.apps/scale"},
				// Aegis owns the autoscaler; a tenant could otherwise raise
				// maxReplicas past what its declaration says.
				{"create", "horizontalpodautoscalers.autoscaling"}, {"patch", "horizontalpodautoscalers.autoscaling"},
				// Aegis owns routes and the platform owns the Gateway.
				{"create", "httproutes.gateway.networking.k8s.io"}, {"patch", "httproutes.gateway.networking.k8s.io"},
				{"create", "gateways.gateway.networking.k8s.io"}, {"create", "referencegrants.gateway.networking.k8s.io"},
				// Aegis writes the ExternalSecrets and the platform owns the
				// store: a tenant that could write either could read another
				// key, through another identity, or push Secrets out.
				{"create", "externalsecrets.external-secrets.io"}, {"patch", "externalsecrets.external-secrets.io"},
				{"create", "secretstores.external-secrets.io"}, {"patch", "secretstores.external-secrets.io"},
				{"create", "pushsecrets.external-secrets.io"}, {"create", "serviceaccounts/token"}, {"patch", "networkpolicies.networking.k8s.io"}, {"patch", "resourcequotas"}, {"create", "rolebindings.rbac.authorization.k8s.io"}, {"get", "secrets"},
				// Tenants cannot exempt themselves from the admission policy.
				{"create", "policyexceptions.policies.kyverno.io"}, {"create", "namespacedvalidatingpolicies.policies.kyverno.io"},
				// Aegis writes databases and their backup schedules, and the
				// platform owns the backup store: a tenant that could write a
				// Cluster could restore from, or archive to, any path its key
				// reaches, or run any image as PostgreSQL (ADR 0021).
				{"create", "clusters.postgresql.cnpg.io"}, {"patch", "clusters.postgresql.cnpg.io"},
				{"create", "backups.postgresql.cnpg.io"}, {"create", "scheduledbackups.postgresql.cnpg.io"},
				{"create", "objectstores.barmancloud.cnpg.io"}, {"patch", "objectstores.barmancloud.cnpg.io"}} {
				access(actor, src, vr[0], vr[1], false)
			}
			create(application(run+"-forbidden", dst), actor, "is forbidden")
			create(model(run+"-forbidden-model", dst), actor, "is forbidden")
			access(actor, src, "list", "clusters.postgresql.cnpg.io", true)
			access(actor, dst, "list", "clusters.postgresql.cnpg.io", false)

			By("keeping the AI assistant identity read-only and inside its tenant (ADR 0017)")
			access(actor, src, "list", "pods.metrics.k8s.io", true)
			access(actor, dst, "list", "pods.metrics.k8s.io", false)
			Expect(tokenFor(actor, src, "assistant")).To(BeTrue(), "a developer mints its own tenant's assistant tokens")
			Expect(tokenFor(actor, dst, "assistant")).To(BeFalse(), "but not the other tenant's")
			for _, sa := range []string{"developer", "hello", "aegis-secrets", "default"} {
				Expect(tokenFor(actor, src, sa)).To(BeFalse(), "a developer must not mint a token for %s", sa)
			}
			bot := assistant(src)
			for _, vr := range [][2]string{{"list", "platformapplications.platform.aegishq.dev"}, {"list", "modeldeployments.platform.aegishq.dev"}, {"get", "pods"}, {"get", "pods/log"},
				{"list", "events"}, {"list", "pods.metrics.k8s.io"}, {"list", "clusters.postgresql.cnpg.io"}} {
				access(bot, src, vr[0], vr[1], true)
				access(bot, dst, vr[0], vr[1], false)
			}
			for _, vr := range [][2]string{{"create", "platformapplications.platform.aegishq.dev"}, {"patch", "platformapplications.platform.aegishq.dev"},
				{"delete", "platformapplications.platform.aegishq.dev"}, {"patch", "deployments.apps"}, {"patch", "deployments.apps/scale"},
				{"create", "modeldeployments.platform.aegishq.dev"}, {"patch", "modeldeployments.platform.aegishq.dev"}, {"delete", "modeldeployments.platform.aegishq.dev"},
				{"create", "pods/exec"}, {"create", "pods/portforward"}, {"delete", "pods"}, {"get", "secrets"}, {"get", "deployments.apps"},
				{"create", "serviceaccounts/token"}, {"get", "externalsecrets.external-secrets.io"}, {"patch", "clusters.postgresql.cnpg.io"}} {
				access(bot, src, vr[0], vr[1], false)
			}
			Expect(tokenFor(bot, src, "assistant")).To(BeFalse(), "the assistant cannot renew its own token")

			probeAll := func(mode string) {
				GinkgoHelper()
				for _, target := range targets[dst] {
					probe(src, mode, target)
				}
			}
			By("denying cross-tenant traffic by default")
			probeAll("deny")
			By("still denying when only the source opens egress")
			create(networkPolicy(run+"-egress", src, "Egress", dst), "", "")
			probeAll("deny")
			By("allowing once both sides grant: proves routing and server health, not just a timeout")
			create(networkPolicy(run+"-ingress", dst, "Ingress", src), "", "")
			probeAll("allow")
			By("denying again when the destination revokes ingress after a successful connection")
			deletePolicy(run+"-ingress", dst)
			probeAll("deny")
			create(networkPolicy(run+"-ingress", dst, "Ingress", src), "", "")
			probeAll("allow")
			By("denying when the source removes egress while ingress stays open")
			deletePolicy(run+"-egress", src)
			probeAll("deny")
			deletePolicy(run+"-ingress", dst)
		})
	}

	for i, ns := range Tenants {
		other := Tenants[1-i]
		It("enforces CPU, storage, application-count and model-count quotas in "+ns, func() {
			actor := developer(ns)
			// Three requested CPUs exceed the tenant's two-CPU aggregate budget.
			create(probePod(run+"-oversized", ns, "3"), "", "exceeded quota")
			// Databases' volumes count against a 10Gi storage budget (ADR 0021).
			create(map[string]any{"apiVersion": "v1", "kind": "PersistentVolumeClaim",
				"metadata": meta(run+"-oversized-volume", ns),
				"spec":     map[string]any{"accessModes": []string{"ReadWriteOnce"}, "resources": map[string]any{"requests": map[string]string{"storage": "11Gi"}}},
			}, "", "exceeded quota")
			// Ten application slots include hello; exercise the real count quota.
			for j := range 9 {
				create(application(fmt.Sprintf("%s-%d", run, j), ns), actor, "")
			}
			create(application(run+"-overflow", ns), actor, "exceeded quota")
			// Five model slots (ADR 0024), counted apart from applications.
			for j := range 5 {
				create(model(fmt.Sprintf("%s-model-%d", run, j), ns), actor, "")
			}
			create(model(run+"-model-overflow", ns), actor, "exceeded quota")
			By("keeping the other tenant's serving path available")
			probe(other, "allow", targets[other][0])
		})
	}

	// Kyverno policies from config/policies; their offline cases are in
	// config/policies/tests (make test-policies).
	for _, ns := range Tenants {
		It("denies images without a traceable source at admission in "+ns, func() {
			const digest = "@sha256:4f2a7c1e9b3d5a6f8e0c2b4d6a8f0e1c3b5d7a9f1e3c5b7d9a1f3e5c7b9d1a3f"
			actor := developer(ns)
			By("rejecting a developer's application with a mutable tag")
			create(applicationWithImage(run+"-tag", ns, "ghcr.io/yelethe1st/hello:v1"), actor, "must be pinned by digest")
			By("rejecting a developer's application from an unapproved registry, even by digest")
			create(applicationWithImage(run+"-registry", ns, "docker.io/library/nginx"+digest), actor, "is not from an approved registry")
			By("rejecting an administrator's Pod too: the Pod policy is a backstop for every creator")
			pod := probePod(run+"-unapproved", ns, "10m")
			pod["spec"].(map[string]any)["containers"].([]map[string]any)[0]["image"] = "busybox:1.37"
			create(pod, "", "images not from an approved registry")
			By("applying the same rules to a model's image, and to image volumes in any Pod (ADR 0024)")
			create(modelWithImage(run+"-model-tag", ns, "ghcr.io/yelethe1st/models/smollm2:v1"), actor, "spec.model.image ghcr.io/yelethe1st/models/smollm2:v1 must be pinned by digest")
			create(modelWithImage(run+"-model-registry", ns, "docker.io/ai/smollm2"+digest), actor, "is not from an approved registry")
			volumePod := probePod(run+"-volume", ns, "10m")
			volumePod["spec"].(map[string]any)["volumes"] = []map[string]any{{"name": "model", "image": map[string]string{"reference": "busybox:1.37"}}}
			create(volumePod, "", "images not from an approved registry")
			for _, obj := range []string{"papp/" + run + "-tag", "papp/" + run + "-registry", "pod/" + run + "-unapproved",
				"modeldeployment/" + run + "-model-tag", "modeldeployment/" + run + "-model-registry", "pod/" + run + "-volume"} {
				Expect(tryKubectl("-n", ns, "get", obj).ExitCode).NotTo(BeZero(), "denied %s was persisted", obj)
			}
		})
	}

	// Signed admission (config/tenants, ADR 0009). The images are real GHCR
	// releases listed in testdata/signed-images.json; Kyverno fetches their
	// signatures from GHCR and checks them against public Sigstore.
	for i, ns := range Tenants {
		other := Tenants[1-i]
		It("admits only images its own team's release workflow signed in "+ns, func() {
			var images map[string]string
			Expect(jsonUnmarshal(readTestdata("signed-images.json"), &images)).To(Succeed())
			signedPod := func(name, image string) map[string]any {
				pod := probePod(name, ns, "10m")
				c := pod["spec"].(map[string]any)["containers"].([]map[string]any)[0]
				c["image"], c["imagePullPolicy"] = image, "IfNotPresent"
				return pod
			}
			// Pods (aegis-signed-images) and PlatformApplications
			// (aegis-signed-applications) share this part of the message.
			message := "must be signed by the " + ns + " release workflow"
			actor := developer(ns)
			By("admitting the image this team's release workflow signed")
			create(signedPod(run+"-own", images[ns]), "", "")
			By("denying the other team's signed image")
			create(signedPod(run+"-other", images[other]), "", message)
			By("denying the platform controller image, signed by a different workflow")
			create(signedPod(run+"-platform", images["platform"]), "", message)
			By("denying an unsigned image from the approved registry")
			create(signedPod(run+"-unsigned", images["unsigned"]), "", message)
			By("admitting a developer's application that names this team's signed image")
			create(applicationWithImage(run+"-app-own", ns, images[ns]), actor, "")
			By("denying, at the application itself, the other team's and unsigned images")
			for _, key := range []string{other, "platform", "unsigned"} {
				create(applicationWithImage(run+"-app-"+key, ns, images[key]), actor, "spec.image "+message)
				Expect(tryKubectl("-n", ns, "get", "papp", run+"-app-"+key).ExitCode).NotTo(BeZero(), "denied application %s was persisted", key)
			}
			By("denying a change of an existing application to the other team's image")
			patch := tryKubectl("-n", ns, "patch", "papp", "hello", "--type", "merge", "--dry-run=server", "--as", actor,
				"-p", `{"spec":{"image":"`+images[other]+`"}}`)
			Expect(patch.ExitCode).NotTo(BeZero(), "image change to the other team's image was admitted")
			Expect(patch.Stderr).To(ContainSubstring("spec.image " + message))
			By("keeping the policies out of the tenant developer's reach")
			for _, policy := range []string{"aegis-signed-images", "aegis-signed-applications"} {
				for _, verb := range []string{"update", "patch", "delete"} {
					res := tryKubectl("auth", "can-i", verb, "namespacedimagevalidatingpolicies.policies.kyverno.io/"+policy, "-n", ns, "--as", actor)
					Expect(strings.TrimSpace(res.Stdout)).To(Equal("no"), "developer can %s %s", verb, policy)
				}
			}
		})
	}
})

func randomSuffix() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// readTestdata returns a file from test/e2e/testdata.
func readTestdata(name string) string {
	GinkgoHelper()
	root, err := utils.ProjectDir()
	Expect(err).NotTo(HaveOccurred())
	data, err := os.ReadFile(filepath.Join(root, "test", "e2e", "testdata", name))
	Expect(err).NotTo(HaveOccurred())
	return string(data)
}
