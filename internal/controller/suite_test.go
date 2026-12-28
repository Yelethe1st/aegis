package controller

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	cnpgv1 "github.com/cloudnative-pg/api/pkg/api/v1"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
)

// The envtest suite runs the reconciler against a real kube-apiserver and
// etcd with the generated CRD installed, covering what the fake client in the
// unit tests cannot: API-server defaulting, OpenAPI/CEL validation, the status
// subresource, finalizers and owner references.
//
// envtest runs no controllers: there is no garbage collector, Deployment
// controller, Argo Rollouts controller or namespace controller. Specs write
// Deployment and Rollout status themselves, and garbage-collection
// assertions live in test/e2e.

var (
	ctx       context.Context
	cancel    context.CancelFunc
	testEnv   *envtest.Environment
	cfg       *rest.Config
	k8sClient client.Client
)

func TestControllers(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Controller Suite")
}

var _ = BeforeSuite(func() {
	logf.SetLogger(zap.New(zap.WriteTo(GinkgoWriter), zap.UseDevMode(true)))
	ctx, cancel = context.WithCancel(context.TODO())

	Expect(platform.AddToScheme(scheme.Scheme)).To(Succeed())
	Expect(gatewayv1.Install(scheme.Scheme)).To(Succeed())
	Expect(cnpgv1.AddToScheme(scheme.Scheme)).To(Succeed())

	By("bootstrapping test environment")
	testEnv = &envtest.Environment{
		CRDDirectoryPaths: []string{
			filepath.Join("..", "..", "config", "crd", "platform.aegishq.dev_platformapplications.yaml"),
			filepath.Join("..", "..", "config", "crd", "platform.aegishq.dev_modeldeployments.yaml"),
			// The pinned Argo Rollouts release's Rollout CRD, so the Rollouts
			// Aegis writes for the Canary strategy meet its real schema.
			filepath.Join("..", "..", "test", "crds", "argo-rollouts", "rollouts.argoproj.io.yaml"),
			// Gateway API's standard-channel HTTPRoute CRD, for exposure.
			filepath.Join("..", "..", "test", "crds", "gateway-api", "httproutes.gateway.networking.k8s.io.yaml"),
			// The pinned External Secrets Operator's ExternalSecret CRD, for
			// secrets.
			filepath.Join("..", "..", "test", "crds", "external-secrets", "externalsecrets.external-secrets.io.yaml"),
			// The pinned CloudNativePG release's Cluster and ScheduledBackup
			// CRDs, for databases. Its webhook does not run here.
			filepath.Join("..", "..", "test", "crds", "cloudnative-pg"),
		},
		ErrorIfCRDPathMissing: true,
	}
	// Lets IDEs run the suite without KUBEBUILDER_ASSETS once
	// `make setup-envtest` has downloaded the binaries.
	if dir := firstFoundEnvTestBinaryDir(); dir != "" {
		testEnv.BinaryAssetsDirectory = dir
	}

	var err error
	cfg, err = testEnv.Start()
	Expect(err).NotTo(HaveOccurred())
	Expect(cfg).NotTo(BeNil())

	// An uncached client keeps every read consistent with the previous
	// write, so specs can call Reconcile directly without polling.
	k8sClient, err = client.New(cfg, client.Options{Scheme: scheme.Scheme})
	Expect(err).NotTo(HaveOccurred())
})

var _ = AfterSuite(func() {
	By("tearing down the test environment")
	cancel()
	Expect(testEnv.Stop()).To(Succeed())
})

func firstFoundEnvTestBinaryDir() string {
	base := filepath.Join("..", "..", "bin", "k8s")
	entries, err := os.ReadDir(base)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if entry.IsDir() {
			return filepath.Join(base, entry.Name())
		}
	}
	return ""
}
