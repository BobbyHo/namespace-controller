include ./build/Makefile.base

.DEFAULT_GOAL := help

CRD_OPTIONS ?= "crd:allowDangerousTypes=true"

# ---- Local-run defaults (mirror config.base.yaml) ----
METRICS_ADDR         ?= :8080
HEALTH_PROBE_ADDR    ?= :8081
LEADER_ELECT         ?= false
ZAP_DEVEL            ?= true
ZAP_LOG_LEVEL        ?= debug

# ---- Container image ----
# Image variables can be set in three ways (highest precedence first):
#   1. Command line:   make docker-build REGISTRY=docker.io/myuser IMAGE_TAG=v0.1.0
#   2. override.yaml:  copy override.yaml.example to override.yaml and edit (auto-loaded when present)
#   3. Defaults below (used when neither of the above supply a value)
OVERRIDE_FILE ?= override.yaml
ifneq ($(wildcard $(OVERRIDE_FILE)),)
  _ov_REGISTRY   := $(shell grep '^REGISTRY:'   $(OVERRIDE_FILE) 2>/dev/null | sed 's/REGISTRY:[[:space:]]*//'   | tr -d '[:space:]')
  _ov_IMAGE_NAME := $(shell grep '^IMAGE_NAME:' $(OVERRIDE_FILE) 2>/dev/null | sed 's/IMAGE_NAME:[[:space:]]*//' | tr -d '[:space:]')
  _ov_IMAGE_TAG  := $(shell grep '^IMAGE_TAG:'  $(OVERRIDE_FILE) 2>/dev/null | sed 's/IMAGE_TAG:[[:space:]]*//'  | tr -d '[:space:]')
  ifneq ($(_ov_REGISTRY),)
    REGISTRY   ?= $(_ov_REGISTRY)
  endif
  ifneq ($(_ov_IMAGE_NAME),)
    IMAGE_NAME ?= $(_ov_IMAGE_NAME)
  endif
  ifneq ($(_ov_IMAGE_TAG),)
    IMAGE_TAG  ?= $(_ov_IMAGE_TAG)
  endif
endif
REGISTRY   ?= ghcr.io/bobbyho
IMAGE_NAME ?= namespace-controller
IMAGE_TAG  ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo "v0.1.0")
IMAGE      ?= $(REGISTRY)/$(IMAGE_NAME):$(IMAGE_TAG)

##@ Development

.PHONY: manifests
manifests: controller-gen ## Generate CRD manifests.
	$(CONTROLLER_GEN) $(CRD_OPTIONS) paths="./..." output:crd:artifacts:config=config/crd/bases

.PHONY: generate
generate: controller-gen ## Generate DeepCopy, DeepCopyInto, and DeepCopyObject implementations.
	$(CONTROLLER_GEN) object paths="./..."

.PHONY: fmt
fmt: ## Run go fmt.
	go fmt ./...

.PHONY: test
test: ## Run unit tests.
	go test ./...

##@ Build

.PHONY: build
build: manifests generate fmt ## Build manager binary.
	go build -o bin/manager main.go

.PHONY: run
run: build install-crds ## Build, install CRDs, then run the controller against the current kubeconfig context.
	./bin/manager \
		--metrics-bind-address=$(METRICS_ADDR) \
		--health-probe-bind-address=$(HEALTH_PROBE_ADDR) \
		--leader-elect=$(LEADER_ELECT) \
		--zap-devel=$(ZAP_DEVEL) \
		--zap-log-level=$(ZAP_LOG_LEVEL)

.PHONY: docker-build
docker-build: ## Build the controller container image (IMAGE=repo:tag to override).
	bash Dockerfile.sh | docker build \
		--build-arg BUILD_DATE=$(shell date -u +%Y-%m-%dT%H:%M:%SZ) \
		--build-arg SOURCE_COMMIT=$(shell git rev-parse HEAD) \
		-t $(IMAGE) \
		-f - .

.PHONY: docker-push
docker-push: ## Push the controller container image (IMAGE=repo:tag to override).
	docker push $(IMAGE)

.PHONY: clean
clean: ## Remove the bin directory.
	rm -rf bin

##@ Deploy

NAMESPACE ?= namespace-controller

.PHONY: deploy
deploy: ## Deploy the controller via Helm (NAMESPACE, IMAGE_TAG, FORCE=true overridable).
	kubectl create namespace $(NAMESPACE) --dry-run=client -o yaml | kubectl apply -f -
	@# Adopt the CRD if it was previously installed outside of Helm (e.g. via make install-crds).
	@# Without these labels/annotations Helm refuses to take ownership of the existing resource.
	kubectl annotate crd namespaceclasses.bobbyho.io \
		meta.helm.sh/release-name=namespace-controller \
		meta.helm.sh/release-namespace=$(NAMESPACE) \
		--overwrite 2>/dev/null || true
	kubectl label crd namespaceclasses.bobbyho.io \
		app.kubernetes.io/managed-by=Helm \
		--overwrite 2>/dev/null || true
	helm upgrade --install namespace-controller ./helm \
		--namespace $(NAMESPACE) \
		--set image.tag=$(IMAGE_TAG)
	@# FORCE=true triggers a rollout restart so pods are recreated even if the image tag is unchanged.
	$(if $(filter true,$(FORCE)),kubectl rollout restart deployment/namespace-controller -n $(NAMESPACE),)

.PHONY: undeploy
undeploy: ## Remove the Helm release and delete the CRD.
	helm uninstall namespace-controller --namespace $(NAMESPACE) --ignore-not-found
	kubectl delete crd namespaceclasses.bobbyho.io --ignore-not-found

.PHONY: install-crds
install-crds: manifests kustomize ## Install CRDs into the cluster.
	$(KUSTOMIZE) build config/crd | kubectl apply -f -

.PHONY: uninstall-crds
uninstall-crds: manifests kustomize ## Uninstall CRDs from the cluster.
	$(KUSTOMIZE) build config/crd | kubectl delete --ignore-not-found=$(ignore-not-found) -f -

ifndef ignore-not-found
  ignore-not-found = false
endif
