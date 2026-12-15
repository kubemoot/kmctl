BINARY  := kubectl-kmoot
MODULE  := github.com/kubemoot/kmoot
VERSION ?= dev
LDFLAGS := -s -w -X $(MODULE)/internal/version.Version=$(VERSION)

LOCALBIN := $(shell pwd)/bin
GOLANGCI_LINT := $(LOCALBIN)/golangci-lint
GOLANGCI_LINT_VERSION ?= v2.14.0

.PHONY: build
build: ## Build the kubectl-kmoot binary
	CGO_ENABLED=0 go build -ldflags="$(LDFLAGS)" -o $(BINARY) .

.PHONY: build-all
build-all: ## Compile every package (nothing is written)
	CGO_ENABLED=0 go build -ldflags="-s -w" ./...

.PHONY: test
test: ## Run unit tests with coverage
	go test -coverprofile=cover.out ./...

.PHONY: test-race
test-race: ## Run unit tests with the race detector (requires CGO)
	CGO_ENABLED=1 go test -race ./...

ENVTEST := $(LOCALBIN)/setup-envtest
# go.mod is the version source, as in the integration workflow: setup-envtest from
# the controller-runtime release branch kmoot builds with, and the API server at
# the Kubernetes minor of its client-go.
ENVTEST_VERSION ?= $(shell go list -m -f '{{.Version}}' sigs.k8s.io/controller-runtime | sed -E 's/^v([0-9]+)\.([0-9]+)\..*/release-\1.\2/')
ENVTEST_K8S_VERSION ?= $(shell go list -m -f '{{.Version}}' k8s.io/client-go | sed -E 's/^v0\.([0-9]+)\..*/1.\1/')

.PHONY: setup-envtest
setup-envtest: $(LOCALBIN) ## Install setup-envtest + the apiserver/etcd binaries
	@test -x $(ENVTEST) || GOBIN=$(LOCALBIN) go install sigs.k8s.io/controller-runtime/tools/setup-envtest@$(ENVTEST_VERSION)

.PHONY: test-integration
test-integration: setup-envtest ## Tier 2 drift tests vs current CRDs (set KMOOT_CRD_DIR)
	KUBEBUILDER_ASSETS="$$($(ENVTEST) use $(ENVTEST_K8S_VERSION) --bin-dir $(LOCALBIN) -p path)" \
		go test -tags=integration ./internal/integration/...

.PHONY: test-scaffold-applies
test-scaffold-applies: ## kubectl kmoot crew init's output applies to the Kubemoot API (CRDs from go.mod's pin; CRD_DIR=... to choose)
	scripts/scaffold-applies.sh $(CRD_DIR)

.PHONY: test-e2e-kind
test-e2e-kind: ## Medium tier: kubectl kmoot against the Kubemoot operator in a throwaway kind cluster (KUBEMOOT_CHART=...)
	scripts/e2e-kind.sh

.PHONY: test-businit-kind
test-businit-kind: ## Medium tier: the bus-init pod's override reaches its container, with the real kubectl in a throwaway kind cluster
	go test -tags=kind -run TestBusInitOverridesReachTheContainerInKind ./internal/install/

.PHONY: lint
lint: golangci-lint ## Run golangci-lint (CC<=10, dupl, fmt)
	$(GOLANGCI_LINT) run

.PHONY: fmt
fmt: ## Format the code
	gofmt -w .

# verify runs its steps in order; test writes cover.out, so they must not run in parallel.
.NOTPARALLEL:

.PHONY: verify
verify: tidy-check build-all test lint ## What CI's short gate runs: tidy check, build, unit tests with coverage, lint

.PHONY: tidy-check
tidy-check: ## Fail when go.mod or go.sum is not tidy
	go mod tidy -diff

.PHONY: tidy
tidy: ## Tidy go.mod / go.sum
	go mod tidy

.PHONY: hooks
hooks: ## Install the git pre-commit gate (gofmt + lint); sets core.hooksPath, which blocks the pre-commit framework's pre-push hook (CONTRIBUTING.md)
	git config core.hooksPath .githooks

.PHONY: golangci-lint
golangci-lint: $(LOCALBIN) ## Install golangci-lint into ./bin if missing
	@test -x $(GOLANGCI_LINT) || GOBIN=$(LOCALBIN) go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

$(LOCALBIN):
	mkdir -p $(LOCALBIN)

.PHONY: help
help: ## List targets
	@grep -hE '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN{FS=":.*?## "}{printf "  %-16s %s\n", $$1, $$2}'
