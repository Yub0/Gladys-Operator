SHELL := /bin/bash
CONTROLLER_GEN ?= controller-gen
GO ?= go
BIN_DIR ?= bin

.PHONY: manifests generate fmt vet test build

manifests:
	$(CONTROLLER_GEN) crd paths="./..." output:crd:artifacts:config=config/crd/bases

generate:
	$(CONTROLLER_GEN) object paths="./..."

fmt:
	gofmt -s -w api cmd internal

vet:
	$(GO) vet ./...

test:
	$(GO) test ./...

build:
	$(GO) build -o $(BIN_DIR)/manager ./cmd/main.go
