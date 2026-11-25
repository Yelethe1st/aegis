SHELL := /bin/sh
IMAGE ?= aegis-controller:dev
CONTROLLER_GEN = go run sigs.k8s.io/controller-tools/cmd/controller-gen@v0.20.0
.PHONY: generate test build fmt manifests install local-up local-down tools test-isolation gitops-up test-gitops security-tools security-check test-security

generate:
	$(CONTROLLER_GEN) object paths=./api/... crd:crdVersions=v1 output:crd:artifacts:config=config/crd

fmt:
	gofmt -w api cmd internal

test:
	go test -race ./...
	go vet ./...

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
