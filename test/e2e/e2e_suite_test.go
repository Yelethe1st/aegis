//go:build e2e

// Package e2e holds the Kind end-to-end suite: behaviour that needs real
// controllers (garbage collection, Deployments, Calico networking, Argo CD).
// It runs against the kind-aegis cluster from make local-up, in stages:
//
//	make test-lifecycle   imperative sample lifecycle (before GitOps adoption)
//	make test-isolation   two-tenant RBAC, network policy and quotas
//	make gitops-up && make test-gitops
package e2e

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Yelethe1st/aegis/test/utils"
)

// Tenants are the two sample tenants created by make local-up.
var Tenants = []string{"team-payments", "team-orders"}

func TestE2E(t *testing.T) {
	RegisterFailHandler(Fail)
	_, _ = fmt.Fprintf(GinkgoWriter, "Starting Aegis e2e suite against context %s\n", utils.KubeContext)
	RunSpecs(t, "Aegis e2e suite")
}

var _ = BeforeSuite(func() {
	SetDefaultEventuallyTimeout(3 * time.Minute)
	SetDefaultEventuallyPollingInterval(2 * time.Second)

	By("checking the lab cluster is reachable")
	kubectl("cluster-info")
})

// kubectl runs kubectl against the lab cluster and fails the spec on a
// non-zero exit, returning stdout.
func kubectl(args ...string) string {
	GinkgoHelper()
	out, err := utils.MustKubectl(args...)
	Expect(err).NotTo(HaveOccurred())
	return out
}

// tryKubectl runs kubectl and returns the result without asserting on it.
func tryKubectl(args ...string) utils.Result {
	GinkgoHelper()
	res, err := utils.Kubectl(args...)
	Expect(err).NotTo(HaveOccurred())
	return res
}

// jsonpath returns one field of an object.
func jsonpath(namespace, kind, name, path string) func() (string, error) {
	return func() (string, error) {
		return utils.MustKubectl("-n", namespace, "get", kind, name, "-o", "jsonpath="+path)
	}
}

func getJSON(out any, namespace, kind, name string) {
	GinkgoHelper()
	Expect(utils.GetJSON(out, namespace, kind, name)).To(Succeed())
}

func toJSON(obj any) []byte {
	GinkgoHelper()
	b, err := json.Marshal(obj)
	Expect(err).NotTo(HaveOccurred())
	return b
}

// notFound reports whether `kubectl get` says the object is gone.
func notFound(namespace, kind, name string) func() bool {
	return func() bool {
		res, err := utils.Kubectl("-n", namespace, "get", kind, name)
		return err == nil && res.ExitCode != 0 && containsNotFound(res.Stderr)
	}
}

func containsNotFound(stderr string) bool {
	return strings.Contains(stderr, "NotFound") || strings.Contains(stderr, "not found")
}

func jsonUnmarshal(s string, out any) error {
	return json.Unmarshal([]byte(s), out)
}
