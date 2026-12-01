//go:build e2e

package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Yelethe1st/aegis/test/utils"
)

// Drives the local Git fixture from make gitops-up. Every change is a new
// commit; history is never reset. On failure the initial tree is restored in
// a new, auditable commit.
var _ = Describe("GitOps delivery", Ordered, Label("gitops"), func() {
	var (
		fixture  *utils.Fixture
		payments string
		initial  string
		scaled   string
		failed   bool
	)
	replicasLine := regexp.MustCompile(`(?m)^  replicas: \d+$`)

	head := func() string {
		GinkgoHelper()
		rev, err := fixture.Head()
		Expect(err).NotTo(HaveOccurred())
		return rev
	}
	git := func(args ...string) {
		GinkgoHelper()
		_, err := fixture.Git(args...)
		Expect(err).NotTo(HaveOccurred())
	}
	commit := func(message string) string {
		GinkgoHelper()
		rev, err := fixture.Commit(message)
		Expect(err).NotTo(HaveOccurred())
		return rev
	}
	publish := func() string {
		GinkgoHelper()
		rev, err := fixture.Publish()
		Expect(err).NotTo(HaveOccurred())
		return rev
	}
	writeFile := func(path, content string) {
		GinkgoHelper()
		Expect(os.WriteFile(path, []byte(content), 0o644)).To(Succeed())
	}
	readFile := func(path string) string {
		GinkgoHelper()
		b, err := os.ReadFile(path)
		Expect(err).NotTo(HaveOccurred())
		return string(b)
	}
	// waitSynced waits until both Applications sync revision; the payments
	// Application must reach paymentsHealth, orders must stay Healthy.
	waitSynced := func(revision, paymentsHealth string) {
		GinkgoHelper()
		for i, app := range utils.Applications {
			want := utils.ApplicationStatus{Revision: revision, Sync: "Synced", Health: "Healthy"}
			if i == 0 {
				want.Health = paymentsHealth
			}
			Eventually(func() (utils.ApplicationStatus, error) {
				return utils.GetApplicationStatus(app)
			}).WithTimeout(4*time.Minute).Should(Equal(want), "%s did not reach %v", app, want)
		}
	}
	deploymentReplicas := func(name string) func() (int, error) {
		return func() (int, error) {
			out, err := jsonpath("team-payments", "deployment", name, "{.spec.replicas}")()
			if err != nil {
				return 0, err
			}
			return strconv.Atoi(out)
		}
	}

	BeforeAll(func() {
		var err error
		fixture, err = utils.NewFixture()
		Expect(err).NotTo(HaveOccurred())
		payments = fixture.PaymentsDeclaration()
		initial = head()
		dirty, err := fixture.Git("status", "--porcelain")
		Expect(err).NotTo(HaveOccurred())
		Expect(dirty).To(BeEmpty(), "the suite requires a clean fixture")
		Expect(readFile(payments)).To(ContainSubstring("  replicas: 1\n"), "the suite requires one payments replica")
		waitSynced(initial, "Healthy")

		DeferCleanup(func() {
			if !failed {
				return
			}
			By("restoring the initial tree in a new commit")
			git("restore", "--source", initial, "--staged", "--worktree", ".")
			if dirty, _ := fixture.Git("status", "--porcelain"); dirty != "" {
				git("commit", "-m", "Restore fixture after failed integration test")
			}
			publish()
		})
	})

	AfterEach(func() {
		if CurrentSpecReport().Failed() {
			failed = true
		}
	})

	It("lets Argo CD write only declarations in the tenant namespaces", func() {
		actor := "system:serviceaccount:argocd:argocd-application-controller"
		for _, tc := range []struct {
			ns, resource string
			allowed      bool
		}{
			{"team-payments", "platformapplications", true},
			{"team-orders", "platformapplications", true},
			{"default", "platformapplications", false},
			{"team-payments", "deployments", false},
			{"team-payments", "services", false},
		} {
			res := tryKubectl("auth", "can-i", "create", tc.resource, "-n", tc.ns, "--as", actor)
			want, code := "no", 1
			if tc.allowed {
				want, code = "yes", 0
			}
			Expect(strings.TrimSpace(res.Stdout)).To(Equal(want), "Argo create %s in %s", tc.resource, tc.ns)
			Expect(res.ExitCode).To(Equal(code))
		}
	})

	It("rolls out a Git commit to the generated Deployment", func() {
		updated := replicasLine.ReplaceAllString(readFile(payments), "  replicas: 2")
		Expect(updated).NotTo(Equal(readFile(payments)), "expected one replica field in the fixture")
		writeFile(payments, updated)
		scaled = commit("Scale payments to two replicas")
		waitSynced(scaled, "Healthy")
		Eventually(deploymentReplicas("hello")).Should(Equal(2))
	})

	It("self-heals drift in the declaration from Git", func() {
		// Change only the CR: Argo repairs it from Git, then Aegis converges.
		kubectl("-n", "team-payments", "patch", "papp", "hello", "--type=merge", "-p", `{"spec":{"replicas":3}}`)
		utils.RefreshApplications()
		Eventually(jsonpath("team-payments", "papp", "hello", "{.spec.replicas}")).Should(Equal("2"))
		waitSynced(scaled, "Healthy")
	})

	It("reports Synced/Degraded for a valid commit with an invalid application, and recovers by revert", func() {
		// Admitted by the CRD schema, rejected by Aegis validation.
		writeFile(payments, readFile(payments)+"  resources:\n    requests: {cpu: \"2\"}\n    limits: {cpu: \"1\"}\n")
		waitSynced(commit("Exercise an invalid resource declaration"), "Degraded")
		git("revert", "--no-edit", "HEAD")
		waitSynced(publish(), "Healthy")
	})

	It("fails the sync of a commit the admission policy denies, keeping the running version, and recovers by revert", func() {
		image := regexp.MustCompile(`(?m)^  image: (.+)$`)
		// The running image is whatever the fixture declares: the signed
		// release in gitops/environments/dev, or aegis.local/hello:dev in a
		// fixture seeded before ADR 0010.
		match := image.FindStringSubmatch(readFile(payments))
		Expect(match).To(HaveLen(2), "no image in %s", payments)
		running := match[1]
		writeFile(payments, image.ReplaceAllString(readFile(payments), "  image: ghcr.io/yelethe1st/hello:v1"))
		denied := commit("Exercise an image the admission policy denies")
		app := utils.Applications[0]
		// Kyverno rejects the apply; Argo CD reports the denial on the
		// sync operation for that revision and leaves the live object alone.
		Eventually(func() string {
			return kubectl("-n", "argocd", "get", "application", app, "-o",
				`jsonpath={.status.operationState.syncResult.revision} {.status.operationState.phase} {.status.sync.status} {.status.operationState.message}`)
		}).WithTimeout(4 * time.Minute).Should(SatisfyAll(
			HavePrefix(denied+" Failed OutOfSync "),
			ContainSubstring("must be pinned by digest"),
		))
		Expect(kubectl("-n", "team-payments", "get", "papp", "hello", "-o", "jsonpath={.spec.image}")).To(Equal(running))
		Expect(kubectl("-n", "team-payments", "get", "deployment", "hello", "-o", "jsonpath={.spec.template.spec.containers[0].image}")).To(Equal(running))
		git("revert", "--no-edit", "HEAD")
		waitSynced(publish(), "Healthy")
	})

	It("rolls back with git revert, not an imperative Argo rollback", func() {
		git("revert", "--no-edit", scaled)
		waitSynced(publish(), "Healthy")
		Eventually(deploymentReplicas("hello")).Should(Equal(1))
	})

	It("prunes a removed declaration and finalizes its resources", func() {
		// Keep hello in the tree so the sync set is never empty.
		dir := filepath.Dir(payments)
		extra := strings.NewReplacer("name: hello", "name: gitops-prune-check", "replicas: 1", "replicas: 0").Replace(readFile(payments))
		writeFile(filepath.Join(dir, "prune-check.yaml"), extra)
		kustomization := filepath.Join(dir, "kustomization.yaml")
		writeFile(kustomization, strings.Replace(readFile(kustomization), "[application.yaml]", "[application.yaml, prune-check.yaml]", 1))
		waitSynced(commit("Add temporary application for prune validation"), "Healthy")
		Eventually(func() int {
			return tryKubectl("-n", "team-payments", "get", "deployment", "gitops-prune-check").ExitCode
		}).Should(BeZero())

		git("revert", "--no-edit", "HEAD")
		waitSynced(publish(), "Healthy")
		for _, kind := range []string{"papp", "deployment", "service"} {
			Eventually(notFound("team-payments", kind, "gitops-prune-check")).Should(BeTrue(), "%s was not pruned", kind)
		}
	})

	It("rejects Applications outside the AppProject's destinations and sources", func() {
		var base struct {
			Spec map[string]any `json:"spec"`
		}
		getJSON(&base, "argocd", "application", utils.Applications[0])
		for _, tc := range []struct {
			suffix, needle string
			modify         func(spec map[string]any)
		}{
			{"destination", "allowed destinations", func(s map[string]any) { s["destination"].(map[string]any)["namespace"] = "team-orders" }},
			{"source", "not permitted", func(s map[string]any) {
				s["source"].(map[string]any)["repoURL"] = "https://example.invalid/not-approved.git"
			}},
		} {
			var spec map[string]any
			Expect(json.Unmarshal(toJSON(base.Spec), &spec)).To(Succeed())
			delete(spec, "syncPolicy")
			tc.modify(spec)
			name := "aegis-denied-" + tc.suffix
			obj := map[string]any{"apiVersion": "argoproj.io/v1alpha1", "kind": "Application",
				"metadata": map[string]any{"name": name, "namespace": "argocd"}, "spec": spec}
			res, err := utils.KubectlStdin(toJSON(obj), "create", "-f", "-")
			Expect(err).NotTo(HaveOccurred())
			Expect(res.Err()).NotTo(HaveOccurred())
			DeferCleanup(func() { tryKubectl("-n", "argocd", "delete", "application", name, "--wait=false") })

			Eventually(func() ([]string, error) {
				var app struct {
					Status struct {
						Conditions []struct{ Type, Message string } `json:"conditions"`
					} `json:"status"`
				}
				if err := utils.GetJSON(&app, "argocd", "application", name); err != nil {
					return nil, err
				}
				var invalid []string
				for _, c := range app.Status.Conditions {
					if c.Type == "InvalidSpecError" {
						invalid = append(invalid, c.Message)
					}
				}
				return invalid, nil
			}).Should(ContainElement(ContainSubstring(tc.needle)), "AppProject did not reject the unapproved %s", tc.suffix)
		}
	})

	It("tracks only declarations in Argo CD, never generated children", func() {
		for _, app := range utils.Applications {
			var obj struct {
				Status struct {
					Resources []struct{ Kind string } `json:"resources"`
				} `json:"status"`
			}
			getJSON(&obj, "argocd", "application", app)
			Expect(obj.Status.Resources).To(HaveLen(1), "%s tracked resources", app)
			Expect(obj.Status.Resources[0].Kind).To(Equal("PlatformApplication"))
		}
	})
})
