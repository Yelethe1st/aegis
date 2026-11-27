SHELL := /bin/sh
IMAGE ?= aegis-controller:dev
# controller-tools v0.23 is built against k8s.io/* v0.37, matching go.mod.
CONTROLLER_GEN = go run sigs.k8s.io/controller-tools/cmd/controller-gen@v0.23.0
# setup-envtest from controller-runtime's release-0.25 branch (matches go.mod),
# pinned to its last tools/setup-envtest commit rather than the moving branch.
SETUP_ENVTEST = go run sigs.k8s.io/controller-runtime/tools/setup-envtest@v0.25.3-0.20261103101038-958eb302c9d0
# As in the Kubebuilder scaffold: envtest's API server minor follows k8s.io/api.
ENVTEST_K8S_VERSION ?= $(shell go list -m -f "{{ .Version }}" k8s.io/api | awk -F'[v.]' '{printf "1.%d", $$3}')
LOCALBIN = $(CURDIR)/bin
# aegisctl --version; release builds pass VERSION explicitly.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
# Kind e2e specs (test/e2e) run against the kind-aegis cluster from make local-up.
E2E = PATH="$(LOCALBIN):$$PATH" go test -tags=e2e -count=1 -timeout=30m ./test/e2e/ -v -ginkgo.v
.PHONY: generate test setup-envtest test-e2e test-lifecycle build fmt vet manifests install local-up local-down tools test-isolation gitops-up gitops-publish test-gitops security-tools security-check test-security

generate:
	$(CONTROLLER_GEN) object paths=./api/... crd:crdVersions=v1 output:crd:artifacts:config=config/crd

fmt:
	gofmt -w api cmd internal test hack

vet:
	go vet ./...
	go vet -tags=e2e ./test/...

# Unit tests plus the envtest suite, as in the Kubebuilder scaffold. Kind e2e
# specs are excluded by their build tag.
test: vet setup-envtest
	KUBEBUILDER_ASSETS="$$($(SETUP_ENVTEST) use $(ENVTEST_K8S_VERSION) --bin-dir $(LOCALBIN) -p path)" \
		go test -race $$(go list ./... | grep -v /test/e2e)

setup-envtest:
	@$(SETUP_ENVTEST) use $(ENVTEST_K8S_VERSION) --bin-dir $(LOCALBIN) -p path >/dev/null

# Stages must run in this order: lifecycle and isolation need the imperative
# samples, gitops runs after make gitops-up hands them to Argo CD.
test-lifecycle:
	$(E2E) -ginkgo.label-filter=lifecycle

test-isolation:
	$(E2E) -ginkgo.label-filter=isolation

test-gitops:
	$(E2E) -ginkgo.label-filter=gitops

test-e2e: test-lifecycle test-isolation gitops-up test-gitops

build:
	go build -o bin/aegis-controller ./cmd/controller
	go build -ldflags "-X aegis.dev/aegis/internal/cli.version=$(VERSION)" -o bin/aegisctl ./cmd/aegisctl

manifests:
	kubectl kustomize config/default > /dev/null
	kubectl kustomize gitops/argocd > /dev/null
	kubectl kustomize gitops/environments/dev > /dev/null

install:
	kubectl apply -k config/crd

gitops-up:
	./scripts/gitops-up.sh

# Publish the local fixture's committed HEAD to the in-cluster Git server.
gitops-publish:
	go run ./hack/gitops-fixture publish

security-tools:
	./scripts/security/install-trivy.sh

security-check:
	python3 scripts/security/check.py all

test-security:
	python3 -m unittest discover -s scripts/security -p 'test_*.py'
	python3 scripts/security/negative-test.py

local-up:
	./scripts/local-up.sh

tools:
	GOBIN=$(CURDIR)/bin go install sigs.k8s.io/kind@v0.31.0

local-down:
	PATH="$(CURDIR)/bin:$$PATH" kind delete cluster --name aegis
