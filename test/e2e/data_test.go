//go:build e2e

package e2e

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Yelethe1st/aegis/test/utils"
)

// Needs make data-up. Each application here gets its own CloudNativePG
// database; the notes sample migrates it, writes to it over verified TLS and
// summarizes what it holds, so a restore can be compared row for row. No
// credential appears in a command line, the output or a failure message.
var _ = Describe("Databases", Ordered, Label("data"), func() {
	const (
		ns         = "team-payments"
		other      = "team-orders"
		app        = "notes"
		pitr       = "notes-pitr"
		restored   = "notes-restored"
		image      = "aegis.local/notes:dev"
		probeImage = "aegis.local/probe:dev"
		rcImage    = "docker.io/rustfs/rc:v0.1.38@sha256:3c080aff53f0d3b06554fd08711d05c80be40bd7e56001874d7df5e18d5ec88a"
	)
	type summary struct {
		Count       int64  `json:"count"`
		LastID      int64  `json:"lastID"`
		Checksum    string `json:"checksum"`
		LastCreated string `json:"lastCreated"`
	}
	var backup string     // the first application's archive
	var created time.Time // when the first application was declared

	apply := func(manifest []byte) {
		GinkgoHelper()
		res, err := utils.KubectlStdin(manifest, "apply", "--validate=strict", "-f", "-")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Err()).NotTo(HaveOccurred())
	}
	declaration := func(name string, restore map[string]any) []byte {
		database := map[string]any{
			"storage":    "1Gi",
			"migrations": map[string]any{"command": []string{"/notes", "migrate"}},
		}
		if restore != nil {
			database["restore"] = restore
		}
		return toJSON(map[string]any{
			"apiVersion": "platform.aegishq.dev/v1alpha1", "kind": "PlatformApplication",
			"metadata": map[string]any{"name": name, "namespace": ns},
			"spec": map[string]any{
				"image": image, "port": 8080, "replicas": 1, "database": database,
				"resources": map[string]any{
					"requests": map[string]string{"cpu": "20m", "memory": "32Mi"},
					"limits":   map[string]string{"cpu": "200m", "memory": "64Mi"},
				},
			},
		})
	}
	// ready waits for the application's Ready condition on its current
	// generation and returns how long that took.
	ready := func(name string, timeout time.Duration) time.Duration {
		GinkgoHelper()
		start := time.Now()
		Eventually(func(g Gomega) {
			out, err := jsonpath(ns, "platformapplication", name,
				`{.metadata.generation}/{.status.conditions[?(@.type=="Ready")].observedGeneration}/{.status.conditions[?(@.type=="Ready")].status}/{.status.conditions[?(@.type=="Ready")].message}`)()
			g.Expect(err).NotTo(HaveOccurred())
			parts := strings.SplitN(out, "/", 4)
			g.Expect(parts).To(HaveLen(4))
			g.Expect(parts[1]).To(Equal(parts[0]), "Ready is for an older generation")
			g.Expect(parts[2]).To(Equal("True"), parts[3])
		}).WithTimeout(timeout).WithPolling(5 * time.Second).Should(Succeed())
		return time.Since(start)
	}
	// portForward forwards a free local port to the application's Service,
	// as the platform team would reach it, and returns its base URL. The
	// forward ends when the spec does, or when the Service's Pod goes.
	portForward := func(name string) string {
		GinkgoHelper()
		ctx, cancel := context.WithCancel(context.Background())
		cmd := exec.CommandContext(ctx, "kubectl", "--context", utils.KubeContext, "-n", ns, "port-forward", "service/"+name, ":8080")
		out, err := cmd.StdoutPipe()
		Expect(err).NotTo(HaveOccurred())
		Expect(cmd.Start()).To(Succeed())
		DeferCleanup(func() { cancel(); _ = cmd.Wait() })
		port := make(chan string, 1)
		go func() {
			defer GinkgoRecover()
			s := bufio.NewScanner(out)
			for s.Scan() {
				if m := regexp.MustCompile(`Forwarding from 127\.0\.0\.1:(\d+)`).FindStringSubmatch(s.Text()); m != nil {
					port <- m[1]
					break
				}
			}
			_, _ = io.Copy(io.Discard, out)
		}()
		var p string
		Eventually(port).WithTimeout(30 * time.Second).Should(Receive(&p))
		return "http://127.0.0.1:" + p
	}
	client := &http.Client{Timeout: 5 * time.Second}
	getJSONFrom := func(url string, out any) error {
		resp, err := client.Get(url)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			return fmt.Errorf("%s: %s %s", url, resp.Status, body)
		}
		return json.NewDecoder(resp.Body).Decode(out)
	}
	type note struct {
		ID      int64  `json:"id"`
		Created string `json:"created"`
	}
	post := func(base, body string) (note, error) {
		var n note
		resp, err := client.Post(base+"/notes", "text/plain", strings.NewReader(body))
		if err != nil {
			return n, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return n, fmt.Errorf("POST /notes: %s", resp.Status)
		}
		return n, json.NewDecoder(resp.Body).Decode(&n)
	}
	summarize := func(base string) summary {
		GinkgoHelper()
		var s summary
		Eventually(func() error { return getJSONFrom(base+"/notes/summary", &s) }).WithTimeout(time.Minute).Should(Succeed())
		return s
	}
	report := func(name, text string) {
		AddReportEntry("data: "+name, text)
		_, _ = fmt.Fprintf(GinkgoWriter, "data: %s: %s\n", name, text)
	}
	// probe runs the probe sample in a tenant namespace, as a tenant Pod.
	probe := func(namespace string, args ...string) utils.Result {
		GinkgoHelper()
		name := "data-probe"
		if tryKubectl("-n", namespace, "get", "pod", name).ExitCode != 0 {
			apply(toJSON(map[string]any{"apiVersion": "v1", "kind": "Pod",
				"metadata": map[string]any{"name": name, "namespace": namespace},
				"spec": map[string]any{
					"automountServiceAccountToken": false,
					"securityContext":              map[string]any{"runAsNonRoot": true, "runAsUser": 10001, "runAsGroup": 10001, "seccompProfile": map[string]string{"type": "RuntimeDefault"}},
					"containers": []map[string]any{{
						"name": "probe", "image": probeImage, "imagePullPolicy": "Never", "args": []string{"hold"},
						"resources": map[string]any{
							"requests": map[string]string{"cpu": "20m", "memory": "16Mi"},
							"limits":   map[string]string{"cpu": "100m", "memory": "32Mi"},
						},
						"securityContext": map[string]any{"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true, "capabilities": map[string]any{"drop": []string{"ALL"}}},
					}},
				}}))
			DeferCleanup(func() { kubectl("-n", namespace, "delete", "pod", name, "--ignore-not-found", "--timeout=90s") })
			kubectl("-n", namespace, "wait", "--for=condition=Ready", "pod/"+name, "--timeout=120s")
		}
		res, err := utils.Kubectl(append([]string{"-n", namespace, "exec", name, "--", "/probe"}, args...)...)
		Expect(err).NotTo(HaveOccurred())
		return res
	}

	BeforeAll(func() {
		kubectl("-n", "cnpg-system", "rollout", "status", "deployment/cnpg-controller-manager", "--timeout=120s")
		kubectl("-n", "cnpg-system", "rollout", "status", "deployment/barman-cloud", "--timeout=120s")
		kubectl("-n", "aegis-backups", "rollout", "status", "deployment/rustfs", "--timeout=120s")
		for _, t := range Tenants {
			kubectl("-n", t, "get", "objectstore", "backups")
		}
		kubectl("-n", "aegis-system", "rollout", "status", "deployment/aegis-controller", "--timeout=120s")
		for _, img := range []struct{ tag, dockerfile string }{{image, "examples/notes/Dockerfile"}, {probeImage, "examples/probe/Dockerfile"}} {
			res, err := utils.Run(nil, "docker", "build", "-t", img.tag, "-f", img.dockerfile, ".")
			Expect(err).NotTo(HaveOccurred())
			Expect(res.Err()).NotTo(HaveOccurred())
			Expect(utils.LoadImageToKind(img.tag)).To(Succeed())
		}
		DeferCleanup(func() {
			for _, name := range []string{app, pitr, restored} {
				kubectl("-n", ns, "delete", "platformapplication", name, "--ignore-not-found", "--timeout=180s")
			}
		})
	})

	It("creates the database, migrates it before the application starts, and connects over verified TLS", func() {
		created = time.Now()
		apply(declaration(app, nil))
		took := ready(app, 8*time.Minute)
		report("database and application ready", took.Round(time.Second).String())

		uid := kubectl("-n", ns, "get", "platformapplication", app, "-o", "jsonpath={.metadata.uid}")
		backup = kubectl("-n", ns, "get", "platformapplication", app, "-o", "jsonpath={.status.database.backupName}")
		Expect(backup).To(Equal(app + "-" + uid[:8]))
		Expect(kubectl("-n", ns, "get", "cluster", app+"-db", "-o", "jsonpath={.metadata.ownerReferences[0].kind}/{.metadata.ownerReferences[0].name}")).
			To(Equal("PlatformApplication/" + app))

		By("running the migration to completion before the application container")
		out := kubectl("-n", ns, "get", "pods", "-l", "platform.aegishq.dev/application="+app, "-o",
			`jsonpath={range .items[*]}{.status.initContainerStatuses[?(@.name=="migrate")].state.terminated.exitCode}/{.status.initContainerStatuses[?(@.name=="migrate")].state.terminated.reason}{"\n"}{end}`)
		Expect(strings.Fields(out)).To(HaveEach("0/Completed"))

		By("connecting over TLS, verified against the mounted CA and host name")
		base := portForward(app)
		var tls struct {
			SSL     bool   `json:"ssl"`
			Version string `json:"version"`
		}
		Eventually(func() error { return getJSONFrom(base+"/tls", &tls) }).WithTimeout(time.Minute).Should(Succeed())
		Expect(tls.SSL).To(BeTrue())
		report("application connection", "TLS "+tls.Version+", server certificate and host name verified (sslmode=verify-full)")
		files := kubectl("-n", ns, "get", "deployment", app, "-o", `jsonpath={.spec.template.spec.volumes[?(@.name=="database")].projected.sources[1].secret.items[*].key}`)
		Expect(files).To(Equal("ca.crt"), "only the CA certificate is mounted from the CA Secret, never its key")
	})

	It("runs the database Pods hardened, in the tenant's quota", func() {
		var pods struct {
			Items []struct {
				Metadata struct {
					Name string `json:"name"`
				} `json:"metadata"`
				Spec struct {
					SecurityContext struct {
						RunAsNonRoot *bool  `json:"runAsNonRoot"`
						RunAsUser    *int64 `json:"runAsUser"`
					} `json:"securityContext"`
					AutomountServiceAccountToken *bool `json:"automountServiceAccountToken"`
					Containers                   []struct {
						Name            string `json:"name"`
						SecurityContext struct {
							ReadOnlyRootFilesystem   *bool `json:"readOnlyRootFilesystem"`
							AllowPrivilegeEscalation *bool `json:"allowPrivilegeEscalation"`
							Capabilities             struct {
								Drop []string `json:"drop"`
							} `json:"capabilities"`
						} `json:"securityContext"`
					} `json:"containers"`
					InitContainers []struct {
						Name            string `json:"name"`
						SecurityContext struct {
							ReadOnlyRootFilesystem   *bool `json:"readOnlyRootFilesystem"`
							AllowPrivilegeEscalation *bool `json:"allowPrivilegeEscalation"`
						} `json:"securityContext"`
					} `json:"initContainers"`
				} `json:"spec"`
			} `json:"items"`
		}
		Expect(jsonUnmarshal(kubectl("-n", ns, "get", "pods", "-l", "cnpg.io/cluster="+app+"-db,cnpg.io/podRole=instance", "-o", "json"), &pods)).To(Succeed())
		Expect(pods.Items).NotTo(BeEmpty())
		for _, p := range pods.Items {
			s := p.Spec
			Expect(s.SecurityContext.RunAsNonRoot).To(Equal(ptrTo(true)), p.Metadata.Name)
			Expect(s.SecurityContext.RunAsUser).To(Equal(ptrTo(int64(26))), "%s: the image's postgres user (ADR 0021, Deviations)", p.Metadata.Name)
			for _, c := range s.Containers {
				Expect(c.SecurityContext.ReadOnlyRootFilesystem).To(Equal(ptrTo(true)), "%s/%s", p.Metadata.Name, c.Name)
				Expect(c.SecurityContext.AllowPrivilegeEscalation).To(Equal(ptrTo(false)), "%s/%s", p.Metadata.Name, c.Name)
				Expect(c.SecurityContext.Capabilities.Drop).To(ContainElement("ALL"), "%s/%s", p.Metadata.Name, c.Name)
			}
			for _, c := range s.InitContainers {
				Expect(c.SecurityContext.ReadOnlyRootFilesystem).To(Equal(ptrTo(true)), "%s/%s", p.Metadata.Name, c.Name)
				Expect(c.SecurityContext.AllowPrivilegeEscalation).To(Equal(ptrTo(false)), "%s/%s", p.Metadata.Name, c.Name)
			}
		}
		Expect(kubectl("get", "namespace", ns, "-o", `jsonpath={.metadata.labels.pod-security\.kubernetes\.io/enforce}`)).To(Equal("restricted"))
		used := kubectl("-n", ns, "get", "resourcequota", "tenant-budget", "-o", `jsonpath={.status.used.requests\.storage}/{.status.used.persistentvolumeclaims}`)
		report("team-payments quota used (storage/PVCs)", used)
		Expect(used).To(HavePrefix("1Gi/1"))
	})

	It("leaves the generated Cluster alone once it matches the spec", func() {
		generation := kubectl("-n", ns, "get", "cluster", app+"-db", "-o", "jsonpath={.metadata.generation}")
		// Longer than the controller's 30-second resync, so it reconciles
		// the application at least once in between.
		Consistently(jsonpath(ns, "cluster", app+"-db", "{.metadata.generation}")).
			WithTimeout(45 * time.Second).WithPolling(5 * time.Second).Should(Equal(generation))
		events := kubectl("-n", ns, "get", "events.events.k8s.io", "--field-selector", "regarding.name="+app, "-o", "jsonpath={range .items[*]}{.reason}:{.note}{\"\\n\"}{end}")
		Expect(events).NotTo(ContainSubstring("Updated Cluster"))
	})

	It("lets the tenant's own Pods reach the database, and no other tenant's", func() {
		res := probe(ns, "tcp", app+"-db-rw."+ns+".svc:5432")
		Expect(res.Err()).NotTo(HaveOccurred(), "the tenant's own Pod could not reach its database: %s", res.Stderr)
		res = probe(other, "deny", "http://"+app+"-db-rw."+ns+".svc:5432/")
		Expect(res.Err()).NotTo(HaveOccurred(), "team-orders reached team-payments' database: %s", res.Stderr)

		By("letting the developer read the database's status, not write it or read its credentials")
		developer := "system:serviceaccount:" + ns + ":developer"
		for _, check := range []struct{ verb, resource, want string }{
			{"get", "clusters.postgresql.cnpg.io", "yes"},
			{"list", "backups.postgresql.cnpg.io", "yes"},
			{"create", "clusters.postgresql.cnpg.io", "no"},
			{"patch", "scheduledbackups.postgresql.cnpg.io", "no"},
			{"create", "backups.postgresql.cnpg.io", "no"},
			{"patch", "objectstores.barmancloud.cnpg.io", "no"},
			{"get", "secrets/" + app + "-db-app", "no"},
		} {
			res := tryKubectl("auth", "can-i", check.verb, check.resource, "-n", ns, "--as", developer)
			Expect(strings.TrimSpace(res.Stdout)).To(Equal(check.want), "developer %s %s", check.verb, check.resource)
		}
	})

	It("backs up to the tenant's own bucket, which no other tenant's key can read", func() {
		Eventually(func() (string, error) {
			return utils.MustKubectl("-n", ns, "get", "backups", "-l", "cnpg.io/cluster="+app+"-db", "-o", "jsonpath={.items[*].status.phase}")
		}).WithTimeout(5 * time.Minute).WithPolling(5 * time.Second).Should(ContainSubstring("completed"))

		By("listing each bucket with team-orders' key, from the store's own namespace")
		const pod = "rustfs-isolation"
		apply(toJSON(map[string]any{"apiVersion": "v1", "kind": "Pod",
			"metadata": map[string]any{"name": pod, "namespace": "aegis-backups", "labels": map[string]string{"app.kubernetes.io/name": "rustfs-setup"}},
			"spec": map[string]any{
				"restartPolicy": "Never", "automountServiceAccountToken": false,
				"securityContext": map[string]any{"runAsNonRoot": true, "runAsUser": 10001, "runAsGroup": 10001, "seccompProfile": map[string]string{"type": "RuntimeDefault"}},
				"containers": []map[string]any{{
					"name": "check", "image": rcImage, "imagePullPolicy": "IfNotPresent",
					"command": []string{"sh", "-c", `export HOME=/tmp
rc alias set lab https://rustfs.aegis-backups.svc:9000 "$(cat /key/ACCESS_KEY_ID)" "$(cat /key/ACCESS_SECRET_KEY)" --ca-bundle /ca/ca.crt -q
if rc ls lab/backups-team-orders >/dev/null 2>&1; then echo "own=listed"; else echo "own=denied"; fi
if rc ls lab/backups-team-payments >/dev/null 2>&1; then echo "other=listed"; else echo "other=denied"; fi
if echo probe | rc pipe lab/backups-team-orders/e2e-probe >/dev/null 2>&1; then echo "own-write=allowed"; rc rm lab/backups-team-orders/e2e-probe >/dev/null 2>&1; else echo "own-write=denied"; fi
if echo probe | rc pipe lab/backups-team-payments/e2e-probe >/dev/null 2>&1; then echo "other-write=allowed"; else echo "other-write=denied"; fi`},
					"resources":       map[string]any{"requests": map[string]string{"cpu": "10m", "memory": "32Mi"}, "limits": map[string]string{"cpu": "200m", "memory": "64Mi"}},
					"securityContext": map[string]any{"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true, "capabilities": map[string]any{"drop": []string{"ALL"}}},
					"volumeMounts": []map[string]any{
						{"name": "key", "mountPath": "/key", "readOnly": true},
						{"name": "ca", "mountPath": "/ca", "readOnly": true},
						{"name": "tmp", "mountPath": "/tmp"},
					},
				}},
				"volumes": []map[string]any{
					{"name": "key", "secret": map[string]any{"secretName": "tenant-team-orders"}},
					{"name": "ca", "secret": map[string]any{"secretName": "rustfs-tls", "items": []map[string]string{{"key": "ca.crt", "path": "ca.crt"}}}},
					{"name": "tmp", "emptyDir": map[string]any{}},
				},
			}}))
		DeferCleanup(func() { kubectl("-n", "aegis-backups", "delete", "pod", pod, "--ignore-not-found", "--timeout=60s") })
		Eventually(jsonpath("aegis-backups", "pod", pod, "{.status.phase}")).WithTimeout(2 * time.Minute).Should(Equal("Succeeded"))
		out := kubectl("-n", "aegis-backups", "logs", pod)
		Expect(strings.Fields(out)).To(Equal([]string{"own=listed", "other=denied", "own-write=allowed", "other-write=denied"}))
		report("team-orders' key", "lists and writes its own bucket; listing and writing team-payments' are denied")
	})

	It("scrapes the database's metrics, closed to other tenants", func() {
		series := fmt.Sprintf(`{namespace=%q, application=%q}`, ns, app)
		By("scraping the instance through the platform's PodMonitor, labelled with its tenant and application")
		Eventually(values("cnpg_collector_up" + series)).WithTimeout(3 * time.Minute).WithPolling(10 * time.Second).Should(Equal([]string{"1"}))
		Eventually(values("cnpg_pg_stat_archiver_archived_count" + series + " > 0")).WithTimeout(2 * time.Minute).WithPolling(10 * time.Second).Should(HaveLen(1))
		// The plugin's view of the completed base backup (previous spec).
		Eventually(values("barman_cloud_cloudnative_pg_io_last_available_backup_timestamp" + series + " > 0")).
			WithTimeout(3 * time.Minute).WithPolling(10 * time.Second).Should(HaveLen(1))
		namespaces, err := values(fmt.Sprintf(`count by (namespace) (cnpg_collector_up{application=%q})`, app))()
		Expect(err).NotTo(HaveOccurred())
		Expect(namespaces).To(HaveLen(1), "the series carry the Pod's own namespace, which the tenant metrics API filters on")
		// No database alert has been even pending since the database was
		// declared, including while its first backup ran: Prometheus keeps
		// every pending and firing alert as an ALERTS series.
		window := time.Since(created).Round(time.Minute) + time.Minute
		history, err := query(fmt.Sprintf(`max_over_time(ALERTS{alertname=~"AegisDatabase.*", namespace=%q}[%ds])`, ns, int(window.Seconds())))
		Expect(err).NotTo(HaveOccurred())
		var active []string
		for _, r := range history {
			active = append(active, r.Metric["alertname"]+" "+r.Metric["application"]+" "+r.Metric["alertstate"])
		}
		Expect(active).To(BeEmpty(), "database alerts active in a healthy lab within the last %s", window)

		By("letting the tenant's own Pods reach the exporter, and no other tenant's")
		ip := kubectl("-n", ns, "get", "pod", app+"-db-1", "-o", "jsonpath={.status.podIP}")
		Expect(ip).NotTo(BeEmpty())
		res := probe(ns, "tcp", ip+":9187")
		Expect(res.Err()).NotTo(HaveOccurred(), "the tenant's own Pod could not reach the exporter: %s", res.Stderr)
		res = probe(other, "deny", "http://"+ip+":9187/metrics")
		Expect(res.Err()).NotTo(HaveOccurred(), "team-orders reached team-payments' database exporter: %s", res.Stderr)
	})

	It("restores to a point in time and to the end of the archive, measuring recovery", func() {
		base := portForward(app)
		By("writing a first set of notes, and letting PostgreSQL archive them")
		for i := range 50 {
			_, err := post(base, fmt.Sprintf("before-%03d", i))
			Expect(err).NotTo(HaveOccurred())
		}
		first := summarize(base)
		Expect(first.Count).To(BeNumerically(">=", 50))
		// archive_timeout is 60s: past it, the WAL holding these notes is in
		// the store.
		time.Sleep(90 * time.Second)
		target := time.Now().UTC()
		time.Sleep(2 * time.Second)

		By("writing continuously until the application and its database are deleted")
		var (
			mu      sync.Mutex
			written note
			stop    = make(chan struct{})
			done    = make(chan struct{})
		)
		go func() {
			defer GinkgoRecover()
			defer close(done)
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				case <-time.After(500 * time.Millisecond):
				}
				if n, err := post(base, fmt.Sprintf("after-%04d", i)); err == nil {
					mu.Lock()
					written = n
					mu.Unlock()
				}
			}
		}()
		// A point-in-time restore completes only once it replays a commit
		// after the target, so some must be archived before the deletion:
		// longer than archive_timeout (60s) plus the archiving itself.
		// With 30s, the deletion's data loss (up to 21s measured) could
		// swallow all of them, and the restore never became ready.
		time.Sleep(90 * time.Second)
		kubectl("-n", ns, "delete", "platformapplication", app, "--wait=false")
		Eventually(notFound(ns, "cluster", app+"-db")).WithTimeout(3 * time.Minute).Should(BeTrue())
		close(stop)
		<-done
		mu.Lock()
		last := written
		mu.Unlock()
		Expect(last.ID).To(BeNumerically(">", first.LastID), "no note was written after the first set")
		Eventually(notFound(ns, "platformapplication", app)).WithTimeout(3 * time.Minute).Should(BeTrue())

		By("restoring one database to the point in time, and one to the end of the archive")
		DeferCleanup(func() {
			if !CurrentSpecReport().Failed() {
				return
			}
			// PostgreSQL's recovery messages, which name the target and where
			// recovery stopped; no statement or credential.
			for _, name := range []string{pitr, restored} {
				out := tryKubectl("-n", ns, "logs", "-l", "cnpg.io/cluster="+name+"-db", "--all-containers", "--prefix", "--tail=400").Stdout
				for _, line := range strings.Split(out, "\n") {
					if strings.Contains(line, "recovery") || strings.Contains(line, "FATAL") {
						_, _ = fmt.Fprintln(GinkgoWriter, line)
					}
				}
			}
		})
		apply(declaration(pitr, map[string]any{"backup": backup, "targetTime": target.Format(time.RFC3339)}))
		apply(declaration(restored, map[string]any{"backup": backup}))
		var wg sync.WaitGroup
		took := map[string]time.Duration{}
		for _, name := range []string{pitr, restored} {
			wg.Add(1)
			go func() {
				defer GinkgoRecover()
				defer wg.Done()
				d := ready(name, 12*time.Minute)
				mu.Lock()
				took[name] = d
				mu.Unlock()
			}()
		}
		wg.Wait()

		atTime := summarize(portForward(pitr))
		Expect(atTime).To(Equal(first), "the point-in-time restore holds exactly the notes written before the target time")

		latest := summarize(portForward(restored))
		Expect(latest.Count).To(Equal(latest.LastID), "the restored notes are a gap-free prefix of the ones written")
		Expect(latest.LastID).To(BeNumerically(">", first.LastID), "the WAL after the base backup was replayed")
		Expect(latest.LastID).To(BeNumerically("<=", last.ID))
		lost := last.ID - latest.LastID
		lastWritten, err := time.Parse(time.RFC3339Nano, last.Created)
		Expect(err).NotTo(HaveOccurred())
		lastRestored, err := time.Parse(time.RFC3339Nano, latest.LastCreated)
		Expect(err).NotTo(HaveOccurred())
		window := lastWritten.Sub(lastRestored)
		Expect(window).To(BeNumerically("<=", 2*time.Minute), "more than archive_timeout plus a margin was lost")

		for _, name := range []string{pitr, restored} {
			own := kubectl("-n", ns, "get", "platformapplication", name, "-o", "jsonpath={.status.database.backupName}")
			Expect(own).To(HavePrefix(name+"-"), "a restored database archives under its own name")
			Expect(own).NotTo(Equal(backup))
		}
		report("restore to a point in time (RTO)", took[pitr].Round(time.Second).String()+", exactly the "+strconv.FormatInt(first.Count, 10)+" notes before the target")
		report("restore to the end of the archive (RTO)", took[restored].Round(time.Second).String())
		report("data lost at deletion (RPO)", fmt.Sprintf("%d of %d notes, the last %s of writes (archive_timeout 60s)", lost, last.ID, window.Round(time.Second)))
	})

	// Last, so the archive backlog an outage leaves cannot reach into the
	// restores above. It uses the restored database, which archives under
	// its own name and is not restored from.
	It("alerts while WAL archiving fails, and resolves once the store is back", func() {
		By("stopping the backup store while notes are written")
		base := portForward(restored)
		stop := make(chan struct{})
		done := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(done)
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				case <-time.After(2 * time.Second):
				}
				_, _ = post(base, fmt.Sprintf("archive-%04d", i))
			}
		}()
		DeferCleanup(func() {
			kubectl("-n", "aegis-backups", "scale", "deployment/rustfs", "--replicas=1")
			kubectl("-n", "aegis-backups", "rollout", "status", "deployment/rustfs", "--timeout=180s")
		})
		kubectl("-n", "aegis-backups", "scale", "deployment/rustfs", "--replicas=0")
		start := time.Now()
		alert := "AegisDatabaseWALArchivingFailing " + ns + "/" + restored
		// The archive command hangs on a store that does not answer, and
		// PostgreSQL records no failure for about 25 minutes (measured), so
		// the rule's second half applies: a segment waiting (one is due at
		// least every 60s while anything is written) and nothing archived
		// for 5 minutes, seen after a scrape (30s), the exporter's cache
		// (30s) and a rule evaluation (30s).
		Eventually(alertStates).WithTimeout(9 * time.Minute).WithPolling(10 * time.Second).Should(HaveKeyWithValue(alert, "pending"))
		pending := time.Since(start)
		Eventually(alertStates).WithTimeout(7 * time.Minute).WithPolling(10 * time.Second).Should(HaveKeyWithValue(alert, "firing"))
		firing := time.Since(start)

		By("starting the store again, and seeing the alert resolve once a segment is archived")
		kubectl("-n", "aegis-backups", "scale", "deployment/rustfs", "--replicas=1")
		kubectl("-n", "aegis-backups", "rollout", "status", "deployment/rustfs", "--timeout=180s")
		restored := time.Now()
		Eventually(alertStates).WithTimeout(6 * time.Minute).WithPolling(10 * time.Second).ShouldNot(HaveKey(alert))
		resolved := time.Since(restored)
		close(stop)
		<-done
		report("WAL archiving alert", fmt.Sprintf("pending after %s, firing after %s (for: 5m), resolved %s after the store was back",
			pending.Round(time.Second), firing.Round(time.Second), resolved.Round(time.Second)))
	})
})

func ptrTo[T any](v T) *T { return &v }
