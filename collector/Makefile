# Makefile for OVN collector (release tags v* at repo root trigger collector-release when collector/** changes)

CONTAINER_ENGINE ?= podman
IMAGE_REGISTRY ?= quay.io
IMAGE_USER ?= dbewley
IMAGE_NAME ?= ovn-collector
IMAGE_TAG ?= latest
IMAGE_PLATFORMS ?= linux/amd64,linux/arm64
IMAGE_PLATFORM ?= linux/amd64
IMAGE_PLATFORM_AMD64 ?= linux/amd64
IMAGE_PLATFORM_ARM64 ?= linux/arm64
BUILD_ARGS ?=

IMG ?= $(IMAGE_REGISTRY)/$(IMAGE_USER)/$(IMAGE_NAME):$(IMAGE_TAG)
IMAGE_MANIFEST_WORK ?= localhost/$(IMAGE_NAME):$(IMAGE_TAG)-multiarch
IMAGE_AMD64_WORK ?= localhost/$(IMAGE_NAME):$(IMAGE_TAG)-amd64
IMAGE_ARM64_WORK ?= localhost/$(IMAGE_NAME):$(IMAGE_TAG)-arm64

.PHONY: help fmt vet test build run image push clean eval-collector eval-test eval-smoke eval models-bundle models-run models-image models-push

help: ## Show this help message
	@echo 'Usage: make [target]'
	@echo ''
	@echo 'Targets:'
	@awk 'BEGIN {FS = ":.*?## "} /^[a-zA-Z_-]+:.*?## / {printf "\033[36m%-20s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)

fmt: ## Run go fmt
	go fmt ./...

vet: ## Run go vet
	go vet ./...

test: ## Run unit tests
	go test ./...

build: fmt vet test ## Build collector binary
	mkdir -p bin
	go build -o bin/ovn-collector ./cmd/ovn-collector

run: ## Run collector locally, with the MCP server on at /mcp (COLLECTOR_MCP_ENABLED=false turns it off)
	COLLECTOR_MCP_ENABLED=$${COLLECTOR_MCP_ENABLED:-true} go run ./cmd/ovn-collector

# The MCP eval suite (ovn-recon-khy.7) is its own Go module in evals/, so the
# targets above never build or test it. See evals/README.md.
EVAL_ARGS ?=

eval-collector: ## Build the collector binary the eval suite runs (no fmt, vet or tests)
	mkdir -p bin
	go build -o bin/ovn-collector ./cmd/ovn-collector

eval-test: eval-collector models-bundle ## Test the eval suite's checks, corpus and answer key (no API key, no tokens)
	cd evals && EVALS_REQUIRE_COLLECTOR=1 go test -count=1 ./...

eval-smoke: eval-collector models-bundle ## Run two eval tasks once (needs ANTHROPIC_API_KEY; spends tokens)
	cd evals && go run . run -tasks smoke -label smoke $(EVAL_ARGS)

eval: eval-collector models-bundle ## Run the MCP eval suite (needs ANTHROPIC_API_KEY; spends tokens). EVAL_ARGS="-reps 3 -label baseline"
	cd evals && go run . run $(EVAL_ARGS)

# The derived-model sidecar (ovn-recon-khy.10.1): the plugin's TypeScript models,
# bundled from ../src and run under Node in a second container of the collector
# pod. The bundle needs `npm ci` at the repository root; its image is built with
# the repository root as context, because the models live in ../src.
MODELS_IMAGE_NAME ?= ovn-collector-models
MODELS_IMG ?= $(IMAGE_REGISTRY)/$(IMAGE_USER)/$(MODELS_IMAGE_NAME):$(IMAGE_TAG)
MODELS_SOCKET ?= /tmp/ovn-recon-models.sock
# docker buildx reads models/Dockerfile.dockerignore by itself; podman reads the
# repository root's .dockerignore (the plugin image's) unless told otherwise.
MODELS_BUILD_FLAGS = -f models/Dockerfile
ifeq ($(CONTAINER_ENGINE),podman)
MODELS_BUILD_FLAGS += --ignorefile models/Dockerfile.dockerignore
endif

models-bundle: ## Bundle the derived-model sidecar into models/dist (needs `npm ci` at the repository root)
	cd .. && node collector/models/build.js

models-run: models-bundle ## Run the sidecar locally on MODELS_SOCKET; start the collector with COLLECTOR_MODELS_SOCKET set to the same path
	MODELS_SOCKET=$(MODELS_SOCKET) node models/dist/models.cjs

models-image: ## Build a local single-platform sidecar image
	$(CONTAINER_ENGINE) build --platform $(IMAGE_PLATFORM) $(MODELS_BUILD_FLAGS) -t $(MODELS_IMG) ..

models-push: ## Build and push a multi-arch sidecar image manifest
	@echo "Building and pushing $(MODELS_IMG) for $(IMAGE_PLATFORMS)"
ifeq ($(CONTAINER_ENGINE),podman)
	- $(CONTAINER_ENGINE) manifest rm localhost/$(MODELS_IMAGE_NAME):$(IMAGE_TAG)-multiarch
	$(CONTAINER_ENGINE) build --platform=$(IMAGE_PLATFORM_AMD64) $(MODELS_BUILD_FLAGS) -t localhost/$(MODELS_IMAGE_NAME):$(IMAGE_TAG)-amd64 $(BUILD_ARGS) ..
	$(CONTAINER_ENGINE) build --platform=$(IMAGE_PLATFORM_ARM64) $(MODELS_BUILD_FLAGS) -t localhost/$(MODELS_IMAGE_NAME):$(IMAGE_TAG)-arm64 $(BUILD_ARGS) ..
	$(CONTAINER_ENGINE) manifest create localhost/$(MODELS_IMAGE_NAME):$(IMAGE_TAG)-multiarch
	$(CONTAINER_ENGINE) manifest add localhost/$(MODELS_IMAGE_NAME):$(IMAGE_TAG)-multiarch localhost/$(MODELS_IMAGE_NAME):$(IMAGE_TAG)-amd64
	$(CONTAINER_ENGINE) manifest add localhost/$(MODELS_IMAGE_NAME):$(IMAGE_TAG)-multiarch localhost/$(MODELS_IMAGE_NAME):$(IMAGE_TAG)-arm64
	$(CONTAINER_ENGINE) manifest push --all localhost/$(MODELS_IMAGE_NAME):$(IMAGE_TAG)-multiarch $(MODELS_IMG)
else
	$(CONTAINER_ENGINE) buildx build --push --platform=$(IMAGE_PLATFORMS) $(BUILD_ARGS) $(MODELS_BUILD_FLAGS) -t $(MODELS_IMG) ..
endif

image: ## Build a local single-platform collector container image
	$(CONTAINER_ENGINE) build --platform $(IMAGE_PLATFORM) -t $(IMG) .

push: ## Build and push a multi-arch collector image manifest
	@echo "Building and pushing $(IMG) for $(IMAGE_PLATFORMS)"
ifeq ($(CONTAINER_ENGINE),podman)
	- $(CONTAINER_ENGINE) manifest rm $(IMAGE_MANIFEST_WORK)
	$(CONTAINER_ENGINE) build --platform=$(IMAGE_PLATFORM_AMD64) -t $(IMAGE_AMD64_WORK) $(BUILD_ARGS) .
	$(CONTAINER_ENGINE) build --platform=$(IMAGE_PLATFORM_ARM64) -t $(IMAGE_ARM64_WORK) $(BUILD_ARGS) .
	$(CONTAINER_ENGINE) manifest create $(IMAGE_MANIFEST_WORK)
	$(CONTAINER_ENGINE) manifest add $(IMAGE_MANIFEST_WORK) $(IMAGE_AMD64_WORK)
	$(CONTAINER_ENGINE) manifest add $(IMAGE_MANIFEST_WORK) $(IMAGE_ARM64_WORK)
	$(CONTAINER_ENGINE) manifest push --all $(IMAGE_MANIFEST_WORK) $(IMG)
else
	$(CONTAINER_ENGINE) buildx build --push --platform=$(IMAGE_PLATFORMS) $(BUILD_ARGS) -t $(IMG) .
endif

clean: ## Remove build artifacts
	rm -rf bin
