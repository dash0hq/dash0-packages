# Copyright Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

ARCH ?= amd64
FORMAT ?= all
COMPONENT ?= all
OUTPUT ?= build/packages

# VERSION overrides the per-component version derived from release.txt and
# revision.txt. Leave it unset for a real build.
VERSION ?=
version_flag = $(if $(VERSION),-version $(VERSION),)

CONTAINER_ENGINE ?= docker
LOCAL_REPO_DIR := $(CURDIR)/build/local-repo

# Suites that need built packages carry a build tag, so a plain `go test ./...`
# runs every other test package without having to list them. Vet passes all
# tags so tagged files are still checked.
ALL_TEST_TAGS := e2e,validate

.PHONY: all
all: test packages validate

.PHONY: packages
packages:
	go run ./cmd/build-packages $(version_flag) \
		-arch $(ARCH) -format $(FORMAT) -component $(COMPONENT) -output $(OUTPUT)

.PHONY: test
test:
	go vet -tags $(ALL_TEST_TAGS) ./...
	go test ./... -count=1

.PHONY: fmt
fmt:
	gofmt -w .

# features regenerates the "Features by language" section of
# packaging/common/README.md from packaging/common/features.yaml. make test
# fails when the two disagree.
.PHONY: features
features:
	go run ./cmd/feature-matrix

.PHONY: lint
lint:
	@unformatted=$$(gofmt -l .); \
	if [ -n "$$unformatted" ]; then echo "gofmt needed:"; echo "$$unformatted"; exit 1; fi
	go vet -tags $(ALL_TEST_TAGS) ./...

# ---------------------------------------------------------------------------
# Validation
# ---------------------------------------------------------------------------

# validate asserts against the built packages: identity, vendor relations,
# payload layout, and that both formats carry the same files. It needs no
# container and no network, so it is the check to run on every change.
.PHONY: validate
validate:
	go test -tags validate ./tests/validate/ -count=1

# ---------------------------------------------------------------------------
# Local package repositories, for the end-to-end tests
# ---------------------------------------------------------------------------

# The end-to-end images install through apt and dnf rather than dpkg -i, so
# that dependency resolution, weak dependencies and the Obsoletes redirect are
# exercised the way an operator would hit them.

# Signing is proven against throwaway keys in containers, so it needs no access
# to the real signing key and can run on any machine with Docker.
.PHONY: verify-signing
verify-signing:
	./repo/verify-signing.sh $(ARCH)

.PHONY: local-apt-repo
local-apt-repo:
	@mkdir -p $(LOCAL_REPO_DIR)/apt/pool
	@cp $(OUTPUT)/*.deb $(LOCAL_REPO_DIR)/apt/pool/
	$(CONTAINER_ENGINE) run --rm --platform linux/$(ARCH) \
		-v $(LOCAL_REPO_DIR)/apt:/repo \
		-v $(CURDIR)/repo:/scripts:ro \
		debian:12 /scripts/generate-apt-repo.sh /repo

.PHONY: local-rpm-repo
local-rpm-repo:
	@mkdir -p $(LOCAL_REPO_DIR)/rpm/packages
	@cp $(OUTPUT)/*.rpm $(LOCAL_REPO_DIR)/rpm/packages/
	$(CONTAINER_ENGINE) run --rm --platform linux/$(ARCH) \
		-v $(LOCAL_REPO_DIR)/rpm:/repo \
		-v $(CURDIR)/repo:/scripts:ro \
		fedora:41 /scripts/generate-rpm-repo.sh /repo

.PHONY: local-repos
local-repos: local-apt-repo local-rpm-repo

# ---------------------------------------------------------------------------
# End-to-end tests
# ---------------------------------------------------------------------------

# Each suite installs the packages into a real base image, lets the injector
# activate them, and asserts on telemetry arriving at an OTLP sink on the host.
# Nothing is asserted from inside the container, so a test can only pass if the
# whole path works.
E2E_TIMEOUT ?= 30m

.PHONY: e2e
e2e: local-repos
	go test -tags e2e ./tests/e2e/... -count=1 -timeout $(E2E_TIMEOUT)

.PHONY: e2e-dotnet
e2e-dotnet: local-repos
	go test -tags e2e ./tests/e2e/dotnet/ -count=1 -timeout $(E2E_TIMEOUT)

.PHONY: e2e-java
e2e-java: local-repos
	go test -tags e2e ./tests/e2e/java/ -count=1 -timeout $(E2E_TIMEOUT)

.PHONY: e2e-opentelemetry
e2e-opentelemetry: local-repos
	go test -tags e2e ./tests/e2e/opentelemetry/ -count=1 -timeout $(E2E_TIMEOUT)

.PHONY: e2e-nodejs
e2e-nodejs: local-repos
	go test -tags e2e ./tests/e2e/nodejs/ -count=1 -timeout $(E2E_TIMEOUT)

.PHONY: e2e-python
e2e-python: local-repos
	go test -tags e2e ./tests/e2e/python/ -count=1 -timeout $(E2E_TIMEOUT)

.PHONY: e2e-ruby
e2e-ruby: local-repos
	go test -tags e2e ./tests/e2e/ruby/ -count=1 -timeout $(E2E_TIMEOUT)

.PHONY: e2e-userdata
e2e-userdata: local-repos
	go test -tags e2e ./tests/e2e/userdata/ -count=1 -timeout $(E2E_TIMEOUT)

.PHONY: clean
clean:
	rm -rf build
