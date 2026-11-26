SHELL := /bin/sh
IMAGE ?= aegis-controller:dev
# controller-tools v0.23 is built against k8s.io/* v0.37, matching go.mod.
CONTROLLER_GEN = go run sigs.k8s.io/controller-tools/cmd/controller-gen@v0.23.0
# setup-envtest from controller-runtime's release-0.25 branch (matches go.mod),
# pinned to its last tools/setup-envtest commit rather than the moving branch.
SETUP_ENVTEST = go run sigs.k8s.io/controller-runtime/tools/setup-envtest@v0.25.3-0.20261103101038-958eb302c9d0
# As in the Kubebuilder scaffold: envtest's API server minor follows k8s.io/api.
ENVTEST_K8S_VERSION ?= $(shell go list -m -f "{{ .Version }}" k8s.io/api | awk -F'[v.]' '{printf "1.%d", $$3}')
ENVTEST_DIR = $(CURDIR)/bin/envtest
.PHONY: generate test test-integration envtest build fmt manifests install local-up local-down tools test-isolation gitops-up test-gitops security-tools security-check test-security

generate:
	$(CONTROLLER_GEN) object paths=./api/... crd:crdVersions=v1 output:crd:artifacts:config=config/crd

fmt:
	gofmt -w api cmd internal

test:
	go test -race ./...
	go vet ./...

envtest:
	$(SETUP_ENVTEST) use $(ENVTEST_K8S_VERSION) --bin-dir $(ENVTEST_DIR) -p path

test-integration:
	KUBEBUILDER_ASSETS="$$($(SETUP_ENVTEST) use $(ENVTEST_K8S_VERSION) --bin-dir $(ENVTEST_DIR) -p path)" \
		go test -race -tags integration -count=1 ./internal/controller/...
	go vet -tags integration ./...

build:
	go build -o bin/aegis-controller ./cmd/controller
	go build -o bin/aegisctl ./cmd/aegisctl

manifests:
	kubectl kustomize config/default > /dev/null
	kubectl kustomize gitops/argocd > /dev/null
	kubectl kustomize gitops/environments/dev > /dev/null

install:
	kubectl apply -k config/crd

test-isolation:
	./scripts/isolation-test.sh

gitops-up:
	./scripts/gitops-up.sh

test-gitops:
	python3 scripts/gitops.py test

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
