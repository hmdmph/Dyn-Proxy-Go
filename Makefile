# Go parameters
GOCMD=go
GOBUILD=$(GOCMD) build
GOCLEAN=$(GOCMD) clean
GOTEST=$(GOCMD) test
GOMOD=$(GOCMD) mod
BINARY_NAME=dyn-proxy-go
DOCKER_IMAGE=docker.io/hmdmph/dyn-proxy-go
VERSION=0.2.0
PLATFORMS=linux/amd64,linux/arm64
RELEASE_TARGETS=linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64
KIND_CLUSTER=kind-cluster

# Default target
.DEFAULT_GOAL := help

## help: Show this help message
.PHONY: help
help:
	@echo "Available commands:"
	@echo ""
	@sed -n 's/^##//p' $(MAKEFILE_LIST) | column -t -s ':' | sed -e 's/^/ /'
	@echo ""

## build: Build the binary
.PHONY: build
build:
	$(GOBUILD) -o $(BINARY_NAME) .

## clean: Clean build files
.PHONY: clean
clean:
	$(GOCLEAN)
	rm -rf $(BINARY_NAME) dist

## test: Run tests
.PHONY: test
test:
	$(GOTEST) -race ./...

## test-coverage: Run tests with coverage
.PHONY: test-coverage
test-coverage:
	$(GOTEST) -v -coverprofile=coverage.out ./...
	$(GOCMD) tool cover -html=coverage.out

## run: Run the application with default settings
.PHONY: run
run: build
	./$(BINARY_NAME)

## run-dev: Run with the example proxy list and debug logging
.PHONY: run-dev
run-dev: build
	./$(BINARY_NAME) -log-level=debug -proxy-list=./examples/proxies.yaml

## deps: Download and tidy dependencies
.PHONY: deps
deps:
	$(GOMOD) download
	$(GOMOD) tidy

## fmt: Format Go code
.PHONY: fmt
fmt:
	$(GOCMD) fmt ./...

## vet: Run go vet
.PHONY: vet
vet:
	$(GOCMD) vet ./...

## lint: Run golangci-lint (requires golangci-lint to be installed)
.PHONY: lint
lint:
	golangci-lint run

## docker-build: Build the multi-architecture image
.PHONY: docker-build
docker-build:
	-podman manifest rm $(DOCKER_IMAGE):$(VERSION)
	podman build --format docker --platform $(PLATFORMS) --manifest $(DOCKER_IMAGE):$(VERSION) .

## docker-build-local: Build the image for this machine only
.PHONY: docker-build-local
docker-build-local:
	podman build --format docker -t $(DOCKER_IMAGE):$(VERSION)-local .

## docker-run: Run the published image
.PHONY: docker-run
docker-run:
	podman run -p 8080:8080 --rm $(DOCKER_IMAGE):$(VERSION)

## docker-run-dev: Run the local image with the example proxy list
.PHONY: docker-run-dev
docker-run-dev: docker-build-local
	podman run -p 8080:8080 --rm -e LOG_LEVEL=debug \
		-e PROXY_LIST="$$(cat examples/proxies.yaml)" \
		$(DOCKER_IMAGE):$(VERSION)-local

## docker-push: Push the multi-architecture image to Docker Hub
.PHONY: docker-push
docker-push:
	podman manifest push --all $(DOCKER_IMAGE):$(VERSION)

## kind-create: Create the Kind cluster
.PHONY: kind-create
kind-create:
	kind create cluster --name $(KIND_CLUSTER)

## kind-load: Load the local image into the Kind cluster
.PHONY: kind-load
kind-load: docker-build-local
	podman tag $(DOCKER_IMAGE):$(VERSION)-local $(DOCKER_IMAGE):$(VERSION)
	podman save $(DOCKER_IMAGE):$(VERSION) | kind load image-archive /dev/stdin --name $(KIND_CLUSTER)

## k8s-deploy: Deploy to Kubernetes (requires kubectl and k8s manifests)
.PHONY: k8s-deploy
k8s-deploy:
	kubectl apply -f k8s/

## k8s-delete: Delete from Kubernetes
.PHONY: k8s-delete
k8s-delete:
	kubectl delete -f k8s/

## kind-deploy: Build, load into Kind, and deploy to Kubernetes
.PHONY: kind-deploy
kind-deploy: kind-load k8s-deploy

## kind-setup: Complete Kind setup - create cluster, build, load, and deploy
.PHONY: kind-setup
kind-setup: kind-create kind-load k8s-deploy

## install-tools: Install development tools
.PHONY: install-tools
install-tools:
	$(GOCMD) install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest

## all: Run fmt, vet, test, and build
.PHONY: all
all: fmt vet test build

## release: Build release binaries and checksums into dist/
.PHONY: release
release:
	rm -rf dist && mkdir -p dist
	@set -e; for target in $(RELEASE_TARGETS); do \
		os=$${target%/*}; arch=$${target#*/}; ext=; \
		if [ $$os = windows ]; then ext=.exe; fi; \
		echo "building $$target"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GOBUILD) -trimpath -ldflags="-s -w" -o dist/$(BINARY_NAME)-$$os-$$arch$$ext .; \
	done
	cd dist && shasum -a 256 $(BINARY_NAME)-* > checksums.txt
