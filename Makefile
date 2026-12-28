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
.PHONY: catalog cli-snapshot generate schemas kubeconform test-policies test-promotion policy-tools test-alerts monitoring-tools monitoring-up test-observability delivery-up test-delivery update-test-crds scaling-up test-scaling gateway-up test-gateway secrets-up test-secrets cost-up test-cost scanning-up test-scanning tenant-metrics-up test-tenant-metrics data-up test-data models-up test-models test-assistant infra-tools infra-check test setup-envtest test-e2e test-lifecycle build fmt vet manifests install local-up local-down tools test-isolation gitops-up gitops-publish test-gitops security-tools security-check test-security

generate:
	$(CONTROLLER_GEN) object crd:crdVersions=v1 rbac:roleName=aegis-controller paths=./... \
		output:crd:artifacts:config=config/crd output:rbac:artifacts:config=config/rbac

GOFMT_DIRS = api cmd internal config test hack examples

fmt:
	gofmt -w $(GOFMT_DIRS)

# The same format check as CI's verify job, so make test fails on it first.
vet:
	@test -z "$$(gofmt -l $(GOFMT_DIRS))" || { gofmt -l $(GOFMT_DIRS); echo 'run make fmt' >&2; exit 1; }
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

# Needs make monitoring-up. Scales the controller to zero for the incident
# exercise, so run it on its own, not alongside another stage.
test-observability:
	$(E2E) -ginkgo.label-filter=observability

# Needs make delivery-up. Rolls canaries out in team-payments, including a
# deliberately failing release, and switches strategies; run it on its own.
test-delivery:
	$(E2E) -ginkgo.label-filter=delivery

# Needs make scaling-up and make monitoring-up. Drives an autoscaled
# application in team-orders out and back in, then measures the controller
# with 10, 50 and 100 applications in a namespace of its own; run it on its own.
test-scaling:
	$(E2E) -ginkgo.label-filter=scaling

# Needs make gateway-up (after make delivery-up, for the canary spec).
# Publishes applications through the lab Gateway over HTTPS and runs a
# request-weighted canary; run it on its own.
test-gateway:
	$(E2E) -ginkgo.label-filter=gateway

# Delivers tenant secrets from the lab Vault, rotates one and checks the
# store boundary between tenants; run it after secrets-up.
test-secrets:
	$(E2E) -ginkgo.label-filter=secrets

# Needs make cost-up. Checks OpenCost's hardening, cost per tenant and per
# application at the lab prices, and that tenants cannot reach it. ADR 0018.
test-cost:
	$(E2E) -ginkgo.label-filter=cost

# The tenant-scoped Prometheus API: each tenant's developer and assistant
# read only their own namespace's series, including its cost, and the
# assistant's right-sizing uses that history. Run it after cost-up and
# tenant-metrics-up. ADR 0020.
test-tenant-metrics: build
	$(E2E) -ginkgo.label-filter=tenant-metrics

# Applications' PostgreSQL databases through CloudNativePG: migrations,
# verified TLS, tenant isolation, backups and a measured restore. Run it
# after data-up. ADR 0021.
test-data: build
	$(E2E) -ginkgo.label-filter=data

# Needs make models-up. Serves a model as a tenant, checks isolation, a failed
# model rollout that keeps serving, the revert, metrics and cleanup. ADR 0024.
test-models: build
	$(E2E) -ginkgo.label-filter=models

# Needs make scanning-up. Checks that Trivy Operator scans each tenant's
# running workloads, reports a planted secret without its value, and that
# each tenant reads only its own reports. ADR 0019.
test-scanning:
	$(E2E) -ginkgo.label-filter=scanning

# Drives aegisctl mcp as an AI assistant would, with the tenant's read-only
# assistant token; needs metrics-server (scaling-up). ADR 0017.
test-assistant: build
	$(E2E) -ginkgo.label-filter=assistant

test-e2e: test-lifecycle test-isolation gitops-up test-gitops

build:
	go build -o bin/aegis-controller ./cmd/controller
	go build -ldflags "-X github.com/Yelethe1st/aegis/internal/cli.version=$(VERSION)" -o bin/aegisctl ./cmd/aegisctl

# Regenerate the committed CRD JSON schemas, then schema-check every manifest
# the repo ships or renders, built-in kinds included.
manifests: schemas kubeconform

# Backstage catalog entities, one per GitOps declaration (ADR 0025). The unit
# tests fail when gitops/catalog is not current.
catalog:
	go run ./cmd/aegisctl catalog --groups --out gitops/catalog gitops/environments/dev gitops/environments/prod

schemas:
	./hack/crd-schemas/generate.sh

# kubeconform's version comes from go.mod (aegisctl embeds it as a library).
KUBECONFORM = go run github.com/yannh/kubeconform/cmd/kubeconform
# Built-in schemas match the Kind cluster's Kubernetes version.
KUBECONFORM_K8S_VERSION ?= 1.35.0
CRDS_CATALOG = https://raw.githubusercontent.com/datreeio/CRDs-catalog/d330ce2bbe064d75a1ff289d09f0a4dadb8f3f8e
SCHEMA_TEMPLATE = {{ .Group }}/{{ .ResourceKind }}_{{ .ResourceAPIVersion }}.json
# deploy/argocd/patch.yaml and deploy/calico are kustomize patches, not
# complete objects; they are checked as part of the installs that use them.
# No published schema covers CustomResourceDefinition itself; the generated
# CRD is instead loaded into a real API server by every envtest run.
kubeconform:
	{ for k in config/overlays/kind config/overlays/eks config/prometheus config/cost config/scanning config/tenant-metrics config/lab-ca config/data/kind config/data/monitoring config/alerting config/models config/delivery config/gateway config/secrets/kind config/samples gitops/argocd/dev gitops/argocd/prod; do \
		kubectl kustomize "$$k" && echo ---; done; \
	  for f in gitops/environments/*/team-*/*.yaml deploy/argocd/git-fixture.yaml deploy/argocd/tenant-rbac.yaml deploy/opencost/namespace.yaml deploy/trivy-operator/namespace.yaml; do \
		cat "$$f" && echo ---; done; \
	  go run ./cmd/aegisctl render --name rendered --namespace team-payments --image registry.example.com/rendered:v1; \
	} | $(KUBECONFORM) -strict -summary -kubernetes-version $(KUBECONFORM_K8S_VERSION) \
		-skip CustomResourceDefinition \
		-schema-location default \
		-schema-location 'config/schemas/$(SCHEMA_TEMPLATE)' \
		-schema-location '$(CRDS_CATALOG)/$(SCHEMA_TEMPLATE)' -

# Kyverno CLI unit tests for the tenant admission policies as each overlay
# renders them (config/overlays/<env>/policies), against the shared cases in
# config/policies/tests; the Kind e2e suite checks the same rules at admission.
POLICY_TESTS = .local/policy-tests
test-policies: policy-tools
	rm -rf $(POLICY_TESTS) && mkdir -p $(POLICY_TESTS) && cp -R config/policies/tests/. $(POLICY_TESTS)/
	for env in kind eks; do kubectl kustomize config/overlays/$$env/policies > $(POLICY_TESTS)/$$env/policies.yaml || exit 1; done
	./bin/kyverno test $(POLICY_TESTS) --require-tests --remove-color

policy-tools:
	./scripts/policy/install-kyverno-cli.sh

# Promotion gate (ADR 0010): every declaration in gitops/environments passes
# its cluster's admission policies, signature included, and prod only uses
# images dev declared first. Needs network access and full Git history.
test-promotion: policy-tools
	./scripts/gitops/check-promotion.sh

# promtool checks and unit-tests the alert rules the cluster loads: the
# PrometheusRule's groups are extracted next to config/prometheus/tests.
ALERT_TESTS = .local/alert-tests
test-alerts: monitoring-tools
	rm -rf $(ALERT_TESTS) && mkdir -p $(ALERT_TESTS) && cp config/prometheus/tests/*.yaml $(ALERT_TESTS)/
	cp config/cost/tests/*.yaml config/scanning/tests/*.yaml config/data/monitoring/tests/*.yaml $(ALERT_TESTS)/
	go run ./hack/prometheus-rules config/prometheus/rules.yaml > $(ALERT_TESTS)/rules.yaml
	go run ./hack/prometheus-rules config/cost/rules.yaml > $(ALERT_TESTS)/cost-rules.yaml
	go run ./hack/prometheus-rules config/scanning/rules.yaml > $(ALERT_TESTS)/scanning-rules.yaml
	go run ./hack/prometheus-rules config/data/monitoring/rules.yaml > $(ALERT_TESTS)/database-rules.yaml
	./bin/promtool check rules $(ALERT_TESTS)/rules.yaml $(ALERT_TESTS)/cost-rules.yaml $(ALERT_TESTS)/scanning-rules.yaml $(ALERT_TESTS)/database-rules.yaml
	./bin/promtool test rules $(ALERT_TESTS)/*.test.yaml

monitoring-tools:
	./scripts/monitoring/install-helm.sh
	./scripts/monitoring/install-promtool.sh

# Prometheus Operator, Prometheus and Grafana in the Kind lab, plus
# config/prometheus (ADR 0012).
monitoring-up: monitoring-tools
	./scripts/monitoring-up.sh

# Argo Rollouts and the canary analysis in the Kind lab (ADR 0013). Needs
# make monitoring-up.
delivery-up:
	./scripts/delivery-up.sh

# metrics-server in the Kind lab, for HorizontalPodAutoscalers (ADR 0014).
scaling-up:
	./scripts/scaling-up.sh

# cert-manager, Envoy Gateway, the platform Gateway and lab CA, and the Argo
# Rollouts Gateway API plugin in the Kind lab (ADR 0015).
gateway-up:
	./scripts/gateway-up.sh

secrets-up:
	./scripts/secrets-up.sh

# OpenCost in the Kind lab, reading the lab Prometheus, with fixed lab
# prices (ADR 0018). Needs make monitoring-up.
cost-up: monitoring-tools
	./scripts/cost-up.sh

# Trivy Operator in the Kind lab: rescans tenant workloads while they run,
# with alerts in the lab Prometheus (ADR 0019). Needs make monitoring-up.
scanning-up: monitoring-tools
	./scripts/scanning-up.sh

tenant-metrics-up:
	./scripts/tenant-metrics-up.sh

# CloudNativePG, the Barman Cloud plugin, a backup store per tenant, and the
# databases' metrics and alerts (ADR 0021). Needs make monitoring-up.
data-up:
	./scripts/data-up.sh

# The Kind lab's model stage (ADR 0024): the pinned llama.cpp runtime, a
# small pinned model built into an image, and model metrics (after
# monitoring-up).
models-up:
	./scripts/models-up.sh

# Refresh the third-party CRDs the envtest suite loads (Argo Rollouts'
# Rollout, Gateway API's HTTPRoute, the External Secrets Operator's
# ExternalSecret, CloudNativePG's Cluster and ScheduledBackup), after bumping
# their release.env.
update-test-crds:
	./hack/argo-rollouts-crd/update.sh
	./hack/gateway-api-crd/update.sh
	./hack/external-secrets-crd/update.sh
	./hack/cloudnative-pg-crd/update.sh

install:
	kubectl apply -k config/crd

gitops-up:
	./scripts/gitops-up.sh

# Publish the local fixture's committed HEAD to the in-cluster Git server.
gitops-publish:
	go run ./hack/gitops-fixture publish

# aegisctl release binaries (.goreleaser.yaml): every OS and architecture,
# with checksums and SBOMs, unsigned and unpublished. CI runs it on every
# push; release tags publish the same build, signed (release-cli job).
cli-snapshot: security-tools
	./scripts/release/install-goreleaser.sh
	PATH="$(CURDIR)/bin:$$PATH" ./bin/goreleaser check
	PATH="$(CURDIR)/bin:$$PATH" ./bin/goreleaser release --snapshot --clean --skip=sign

security-tools:
	./scripts/security/install-trivy.sh

# Terraform for the AWS foundations (infrastructure/, ADR 0011). Offline:
# no AWS account or credentials. Formats, validates and runs the mocked
# terraform tests of every root and module, then scans the Terraform with
# Trivy, failing on any HIGH or CRITICAL finding without a reasoned ignore.
TF_DIRS = infrastructure/bootstrap infrastructure/modules/platform infrastructure/environments/prod
infra-tools:
	./scripts/infra/install-terraform.sh

infra-check: infra-tools security-tools
	./bin/terraform fmt -check -recursive infrastructure
	for d in $(TF_DIRS); do \
		./bin/terraform -chdir=$$d init -backend=false -input=false -lockfile=readonly >/dev/null && \
		./bin/terraform -chdir=$$d validate && \
		{ [ ! -d $$d/tests ] || ./bin/terraform -chdir=$$d test; } || exit 1; \
	done
	./bin/trivy config --cache-dir .local/trivy-cache --skip-version-check --misconfig-scanners terraform \
		--severity HIGH,CRITICAL --exit-code 1 infrastructure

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
