NAME ?= prldevops
export PACKAGE_NAME ?= $(NAME)
export DOCKER_PACKAGE_NAME ?= prl-devops-service
export DOCKER_IMAGE_REPOSITORY ?= ghcr.io/parallels/$(DOCKER_PACKAGE_NAME)
ifeq ($(OS),Windows_NT)
	export VERSION:=$(shell type VERSION)
else
	export VERSION:=$(shell cat VERSION)
	export BUILD_ID:=$(shell date +%s)
	export SHORT_VERSION:=$(shell echo $(VERSION) | cut -d'.' -f1,2)
	export BUILD_VERSION:=$(shell echo $(SHORT_VERSION).$(BUILD_ID))
	export GIT_COMMIT:=$(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
	export BUILD_DATE:=$(shell date -u +%Y-%m-%dT%H:%M:%SZ)
endif

VERSION_PKG = github.com/Parallels/prl-devops-service/version
BASE_LDFLAGS = -X '$(VERSION_PKG).buildVersion=$(VERSION)' \
               -X '$(VERSION_PKG).buildDate=$(BUILD_DATE)' \
               -X '$(VERSION_PKG).buildCommit=$(GIT_COMMIT)'

COBERTURA = cobertura

GOX = gox

GOLANGCI_LINT = golangci-lint

GOSEC = gosec

SWAG = swag

START_SUPER_LINTER_CONTAINER = start_super_linter_container

DEVELOPMENT_TOOLS = $(GOX) $(COBERTURA) $(GOLANGCI_LINT) $(SWAG) $(bundler)
SECURITY_TOOLS = $(GOSEC)

.PHONY: help
help:
  # make version
	# make test / test-race / test-integration
	# make lint
	# make build
	# make generate-swagger
	# make generate-postman
	# make dev-services-up / dev-services-down
	# make dev-local-up / dev-local-verify / dev-local-logs / dev-local-down / dev-local-reset
	# make dev-host-build / dev-host-run / dev-host-register DEV_HOST_TOKEN=...

.PHONY: version
version:
	@echo Version: $(VERSION)

.PHONY: test
test:
	@echo "Running tests..."
	@cd src && go test -count=1 ./...

# D-8 (#425): scripts/test never existed in-tree — retargeted to mirror the CI Test step.
# Integration needs Postgres: docker run --rm -d -e POSTGRES_PASSWORD=postgres -e POSTGRES_DB=prl_test -p 127.0.0.1:5432:5432 postgres:16
.PHONY: test-race
test-race:
	@echo "Running tests with race detector..."
	@cd src && go test -count=1 -race ./...

.PHONY: test-integration
test-integration:
	@echo "Running Postgres integration suite..."
	@cd src && POSTGRES_TEST_DSN=$${POSTGRES_TEST_DSN:-postgres://postgres:postgres@127.0.0.1:5432/prl_test?sslmode=disable} \
	  go test -tags integration -count=1 ./database/...

# ── prlctl integration tiers ────────────────────────────────────────────────
# Two suites sit behind build tags so that plain `make test` never spawns a
# hypervisor, real or fake:
#
#   prlctl_integration — the service against a fake prlctl. Runs anywhere.
#   prlctl_real        — the service against the real Parallels Desktop CLI.
#                        Needs macOS with Parallels installed; see
#                        docs/docs/devops/getting-started/prlctl-testing.md.
#
# GOTMPDIR is pinned inside the tree because the fake CLI is executed as a real
# binary and /tmp is mounted noexec on some runners.
GOTMPDIR ?= $(CURDIR)/src/.gotmp

.PHONY: test-prlctl
test-prlctl:
	@echo "Running the fake-prlctl integration suite..."
	@mkdir -p $(GOTMPDIR)
	@cd src && GOTMPDIR=$(GOTMPDIR) go test -tags prlctl_integration -count=1 -timeout 30m ./integration_test/prlctl/

.PHONY: test-prlctl-race
test-prlctl-race:
	@echo "Running the fake-prlctl integration suite with the race detector..."
	@mkdir -p $(GOTMPDIR)
	@cd src && GOTMPDIR=$(GOTMPDIR) go test -tags prlctl_integration -count=1 -race -timeout 45m ./integration_test/prlctl/

.PHONY: test-prlctl-v
test-prlctl-v:
	@echo "Running the fake-prlctl integration suite verbosely..."
	@mkdir -p $(GOTMPDIR)
	@cd src && GOTMPDIR=$(GOTMPDIR) go test -tags prlctl_integration -count=1 -v -timeout 30m ./integration_test/prlctl/

.PHONY: test-prlctl-real
test-prlctl-real:
	@echo "Running the real-prlctl suite (needs macOS with Parallels Desktop)..."
	@mkdir -p $(GOTMPDIR)
	@cd src && GOTMPDIR=$(GOTMPDIR) go test -tags prlctl_real -count=1 -v -timeout 45m ./integration_test/prlctl/

.PHONY: capture-prlctl-fixtures
capture-prlctl-fixtures:
	@echo "Capturing real prlctl output as fixtures (needs macOS with Parallels Desktop)..."
	@mkdir -p $(GOTMPDIR)
	@cd src && GOTMPDIR=$(GOTMPDIR) PRLCTL_CAPTURE=1 go test -tags prlctl_real -count=1 -v -run TestCapture -timeout 30m ./integration_test/prlctl/

.PHONY: fake-prlctl-install
fake-prlctl-install:
	@echo "Building the standalone fake prlctl into src/.gotmp/fakeprlctl..."
	@mkdir -p $(GOTMPDIR)
	@cd src && GOTMPDIR=$(GOTMPDIR) go build -o .gotmp/fakeprlctl ./testsupport/fakeprlctl/cmd/fakeprlctl
	@echo "Run 'eval $$(src/.gotmp/fakeprlctl)' to point prlctl and prlsrvctl at the fake."

.PHONY: coverage
coverage:
	@echo "Running coverage report..."
ifeq ("$(wildcard coverage)","")
	@echo "Creating coverage directory..."
	@mkdir coverage
endif
	@cd src && go test -coverprofile coverage.txt -covermode count -v ./...
	@cd src && gocov convert coverage.txt | gocov-xml >../coverage/cobertura-coverage.xml
	@cd src && rm coverage.txt

.PHONY: lint
lint: $(START_SUPER_LINTER_CONTAINER)
	@echo "Running linter..."
	@docker cp $(PACKAGE_NAME)-linter:/tmp/lint/super-linter.log .
	@echo "Linter report saved to super-linter.log"
	@docker stop $(PACKAGE_NAME)-linter
	@echo "Linter finished."

.PHONY: security
security-check:
	@echo "Running Security Check..."
	@scripts/security-check -d ./src

.PHONY: build
build:
	@echo "Building..."
ifeq ($(wildcard ./out/.*),)
	@echo "Creating out directory..."
	@mkdir out
	@mkdir out/binaries
endif
	@cd src && go build -ldflags="$(BASE_LDFLAGS) -X '$(VERSION_PKG).buildChannel=stable'" -o ../out/binaries/$(PACKAGE_NAME)
	@echo "Build finished."

.PHONY: build-canary
build-canary:
	@echo "Building Canary..."
ifeq ($(wildcard ./out/.*),)
	@echo "Creating out directory..."
	@mkdir out
	@mkdir out/binaries
endif
	@cd src && go build -ldflags="$(BASE_LDFLAGS) -X '$(VERSION_PKG).buildChannel=canary'" -o ../out/binaries/$(PACKAGE_NAME)
	@echo "Build finished."

.PHONY: build-beta
build-beta:
	@echo "Building Beta..."
ifeq ($(wildcard ./out/.*),)
	@echo "Creating out directory..."
	@mkdir out
	@mkdir out/binaries
endif
	@cd src && go build -ldflags="$(BASE_LDFLAGS) -X '$(VERSION_PKG).buildChannel=beta'" -o ../out/binaries/$(PACKAGE_NAME)
	@echo "Build finished."

.PHONY: build-linux-amd64
build-linux-amd64:
	@echo "Building..."
ifeq ($(wildcard ./out/.*),)
	@echo "Creating out directory..."
	@mkdir out
	@mkdir out/binaries
endif
	@cd src && CGO_ENABLED=0 GOOS="linux" GOARCH="amd64" go build -ldflags="$(BASE_LDFLAGS) -X '$(VERSION_PKG).buildChannel=stable'" -o ../out/binaries/$(PACKAGE_NAME)-linux-amd64
	@echo "Build finished."

.PHONY: build-windows-amd64
build-windows-amd64:
	@echo "Building..."
ifeq ($(wildcard ./out/.*),)
	@echo "Creating out directory..."
	@mkdir out
	@mkdir out/binaries
endif
	@cd src && CGO_ENABLED=0 GOOS="windows" GOARCH="amd64" go build -ldflags="$(BASE_LDFLAGS) -X '$(VERSION_PKG).buildChannel=stable'" -o ../out/binaries/$(PACKAGE_NAME)-windows-amd64
	@echo "Build finished."

.PHONY: build-alpine
build-alpine:
	@echo "Building..."
ifeq ($(wildcard ./out/.*),)
	@echo "Creating out directory..."
	@mkdir out
	@mkdir out/binaries
endif
	@cd src && CGO_ENABLED=0 GOOS=linux go build -ldflags="$(BASE_LDFLAGS) -w -s -X '$(VERSION_PKG).buildChannel=stable'" -o ../out/binaries/$(PACKAGE_NAME)-alpine
	@echo "Build finished."

.PHONY: push-alpha-container
push-alpha-container:
	@echo "Building $(BUILD_VERSION) Alpha Container..."
	@docker build --platform linux/amd64,linux/arm64 \
		-t $(DOCKER_IMAGE_REPOSITORY):$(BUILD_VERSION)-alpha \
		-t $(DOCKER_IMAGE_REPOSITORY):latest-alpha \
		--build-arg VERSION=$(BUILD_VERSION) \
		--build-arg BUILD_ENV=canary \
		--build-arg OS=linux \
		--build-arg ARCHITECTURE=amd64 \
		-f Dockerfile .
	@echo "Pushing $(BUILD_VERSION) Container..."
	@echo "Pushing $(DOCKER_IMAGE_REPOSITORY):$(BUILD_VERSION)-alpha tag..."
	@docker push $(DOCKER_IMAGE_REPOSITORY):$(BUILD_VERSION)-alpha
	@echo "Pushing $(DOCKER_IMAGE_REPOSITORY):latest-alpha tag..."
	@docker push $(DOCKER_IMAGE_REPOSITORY):latest-alpha
	@echo "Build finished. Pushed to $(DOCKER_IMAGE_REPOSITORY):$(BUILD_VERSION)-alpha and $(DOCKER_IMAGE_REPOSITORY):latest-alpha."

.PHONY: clean-alpha
clean-alpha-container:
	@echo "Removing all alpha versions from $(DOCKER_IMAGE_REPOSITORY)..."
	@IMAGE_REPOSITORY=$(DOCKER_IMAGE_REPOSITORY) ./.github/workflow_scripts/remove-docker-images.sh rm --filter '.*alpha.*$$'
	@echo "All alpha versions removed."

.PHONY: push-beta-container
push-beta-container:
	@echo "Building $(BUILD_VERSION) Beta Container..."
	@docker build --platform linux/amd64,linux/arm64 \
		-t $(DOCKER_IMAGE_REPOSITORY):$(BUILD_VERSION)-beta \
		-t $(DOCKER_IMAGE_REPOSITORY):unstable \
		--build-arg VERSION=$(BUILD_VERSION) \
		--build-arg BUILD_ENV=canary \
		--build-arg OS=linux \
		--build-arg ARCHITECTURE=amd64 \
		-f Dockerfile .
	@echo "Pushing $(BUILD_VERSION) Container..."
	@echo "Pushing $(DOCKER_IMAGE_REPOSITORY):$(BUILD_VERSION)-beta tag..."
	@docker push $(DOCKER_IMAGE_REPOSITORY):$(BUILD_VERSION)-beta
	@echo "Pushing $(DOCKER_IMAGE_REPOSITORY):unstable tag..."
	@docker push $(DOCKER_IMAGE_REPOSITORY):unstable
	@echo "Build finished. Pushed to $(DOCKER_IMAGE_REPOSITORY):$(BUILD_VERSION)-beta and $(DOCKER_IMAGE_REPOSITORY):unstable."

.PHONY: clean-beta
clean-beta-container:
	@echo "Removing all beta versions from $(DOCKER_IMAGE_REPOSITORY)..."
	@IMAGE_REPOSITORY=$(DOCKER_IMAGE_REPOSITORY) ./.github/workflow_scripts/remove-docker-images.sh rm --filter ".*beta.*$$"
	@echo "All beta versions removed."

.PHONY: clean
clean:
	@echo "Cleaning..."
ifneq ("$(wildcard bin)","")
	@echo "Removing bin directory..."
	@rm -rf bin
endif
ifneq ("$(wildcard out)","")
	@echo "Removing out directory..."
	@rm -rf out
endif
ifneq ("$(wildcard coverage)","")
	@echo "Removing coverage directory..."
	@rm -rf out
endif
ifneq ("$(wildcard tmp)","")
	@echo "Removing tmp directory..."
	@rm -rf out
endif
	@echo "Clean finished."

.PHONY: generate-swagger
generate-swagger:
	@echo "Generating Swagger..."
	@cd src && swag fmt
	@cd src && swag init -g main.go

.PHONY: generate-postman
generate-postman: generate-swagger
	@echo "Generating Postman collection..."
	@scripts/generate-postman.sh

.PHONY: generate-api-docs
generate-api-docs: generate-swagger
	@echo "Generating API documentation..."
	@go run src/api_documentation/api_generate.go

.PHONY: generate-all-docs
generate-all-docs: generate-swagger generate-postman generate-api-docs
	@echo "All documentation generated successfully"


.PHONY: deps
deps: $(DEVELOPMENT_TOOLS) $(SECURITY_TOOLS)

.PHONY: release-check
release-check: test lint generate-swagger generate-postman coverage security-check

.PHONY: build-docs
build-docs:
	@echo "Building Documentation..."
	@cd docs && bundle exec jekyll build

.PHONY: serve-docs
serve-docs:
	@echo "Serving Documentation..."
	@cd docs && bundle exec jekyll serve

.PHONY: build-helm-chart
build-helm-chart:
	@echo "Building Helm Chart..."
	@helm package ./helm -d ./docs/charts
	@helm repo index ./docs/charts --url https://parallels.github.io/prl-devops-service/charts --merge ./docs/charts/index.yaml

sign-macos-app:
	@echo "Building App App..."
	@if [ -f ./out/binaries/$(PACKAGE_NAME) ]; then \
		echo "Removing previous MacOS App..."; \
		rm ./out/binaries/$(PACKAGE_NAME); \
	fi
	@if [ -f ./out/binaries/$(PACKAGE_NAME).zip ]; then \
		echo "Removing previous MacOS App Bundle..."; \
		rm ./out/binaries/$(PACKAGE_NAME).zip; \
	fi
	@make build
	@echo "Signing MacOS App..."
	@codesign --force --deep --strict --verbose --options=runtime,library --sign "Developer ID Application: Carlos Lapao (KXLX56937Q)" --entitlements prldevops.entitlements ./out/binaries/$(PACKAGE_NAME)
	@echo "MacOS App signed."
	@echo "Notarizing MacOS App..."
	@cd ./out/binaries && ditto -c -k --sequesterRsrc $(PACKAGE_NAME) $(PACKAGE_NAME).zip
	@xcrun notarytool submit ./out/binaries/$(PACKAGE_NAME).zip --keychain-profile "notary-credentials" --wait
	@echo "Verifying MacOS App..."
	@codesign --verify --verbose ./out/binaries/$(PACKAGE_NAME)
	@spctl -t open --context context:primary-signature -a -vvv ./out/binaries/$(PACKAGE_NAME)

$(COBERTURA):
	@echo "Installing cobertura..."
	@go install github.com/axw/gocov/gocov@latest
	@go install github.com/AlekSi/gocov-xml@latest
	@go install github.com/matm/gocov-html/cmd/gocov-html@latest

$(GOX):
	@echo "Installing gox..."
	@go install github.com/mitchellh/gox@latest

$(GOLANGCI_LINT):
	@echo "Installing golangci-lint..."
	@go install github.com/golangci/golangci-lint/cmd/golangci-lint@latest

$(GOSEC):
	@echo "Installing gosec..."
	@go install github.com/securego/gosec/v2/cmd/gosec@latest

$(SWAG):
	@echo "Installing swag..."
	@go install github.com/swaggo/swag/cmd/swag@latest

$(bundler):
	@echo "Installing bundler..."
	@bundler install

$(START_SUPER_LINTER_CONTAINER):
ifeq ($(OS), Windows_NT)
	$(eval CONTAINER_ID := $(shell  docker ps -a -q -f "name=$(PACKAGE_NAME)-linter"))
	$(eval REPO := $(shell git rev-parse --abbrev-ref HEAD))
	@IF "$(CONTAINER_ID)" EQU "" (\
	docker run --name $(PACKAGE_NAME)-linter -e DEFAULT_BRANCH=main -e RUN_LOCAL=true -e VALIDATE_ALL_CODEBASE=true -e VALIDATE_JSCPD=false -e CREATE_LOG_FILE=true -e VALIDATE_GO=false -v .:/tmp/lint ghcr.io/super-linter/super-linter:latest \
	) \
	ELSE (\
	docker start $(PACKAGE_NAME)-linter --attach \
	);
else
	$(eval CONTAINER_ID := $(shell docker ps -a | grep $(PACKAGE_NAME)-linter | awk '{print $$1}'))
	$(eval REPO := $(shell git rev-parse --abbrev-ref HEAD))
	@if [ -z $(CONTAINER_ID) ]; then \
	echo "Linter container does not exist, creating it..."; \
	docker run --platform linux/amd64 --name $(PACKAGE_NAME)-linter -e DEFAULT_BRANCH=$(REPO) -e RUN_LOCAL=true -e VALIDATE_ALL_CODEBASE=true -e VALIDATE_JSCPD=false -e CREATE_LOG_FILE=true -e VALIDATE_GO=false -v .:/tmp/lint ghcr.io/super-linter/super-linter:slim-latest; \
	else \
	echo "Linter container already exists $(CONTAINER_ID), starting it..."; \
	docker start $(PACKAGE_NAME)-linter --attach; \
	fi
endif


# ---------------------------------------------------------------------------
# Local testing stack — catalog node, orchestrator node and Postgres in
# compose, plus the macOS host agent that joins them natively.
#
# Fixed ports, published to 127.0.0.1 only (this stack must not answer the
# LAN):  5436 postgres | 5080 catalog | 5081 orchestrator | 5090 host agent
#
# Configuration lives in developer/config (one file per node, read through
# --config), everything mutable in developer/data. Walkthrough:
# docs/docs/devops/getting-started/local-testing-stack.md
# ---------------------------------------------------------------------------

DEV_SERVICES_COMPOSE ?= developer/docker-compose.dev.yml
DEV_LOCAL_IMAGE ?= prl-devops-service:local
DEV_LOCAL_CONFIG_DIR := developer/config
DEV_LOCAL_KEYS_FILE := $(DEV_LOCAL_CONFIG_DIR)/keys/dev.keys
DEV_LOCAL_DATA_DIR := developer/data
DEV_CATALOG_PORT ?= 5080
DEV_ORCHESTRATOR_PORT ?= 5081
DEV_HOST_PORT ?= 5090
DEV_HOST_NAME ?= mac-lab-1

# Mutable state for the host agent lives outside the repository on purpose, so
# `make dev-local-reset` can never delete a developer's VMs or catalog cache.
DEV_HOST_STATE_DIR ?= $(HOME)/.prl-devops-dev

# Map the developer's own architecture to GOARCH. Hard-coding amd64 would put
# an Apple Silicon mac under emulation for the whole session.
ifeq ($(OS),Windows_NT)
	DEV_LOCAL_ARCH := amd64
else
	DEV_LOCAL_ARCH := $(if $(filter arm64 aarch64,$(shell uname -m)),arm64,amd64)
endif
DEV_LOCAL_BINARY := out/binaries/prl-devops-service-linux-$(DEV_LOCAL_ARCH)
DEV_HOST_BINARY := out/binaries/$(PACKAGE_NAME)

# The two values that must survive a restart. Without a stable JWT secret every
# `up` logs everyone out; without a stable encryption key the catalog-manager
# credentials stored in the orchestrator database stop being decryptable.
# Committed key material is not an option, so this generates it once, unreadable
# by anyone else, and never overwrites it.
.PHONY: dev-local-keys
dev-local-keys:
	@if [ -f $(DEV_LOCAL_KEYS_FILE) ]; then \
		echo "$(DEV_LOCAL_KEYS_FILE) exists, keeping it"; \
	else \
		umask 077; \
		mkdir -p $(dir $(DEV_LOCAL_KEYS_FILE)) && \
		{ \
			echo "JWT_HMACS_SECRET=$$(openssl rand -base64 32 | tr -d '\n')"; \
			echo "ENCRYPTION_PRIVATE_KEY=$$(openssl genrsa 2048 2>/dev/null | openssl base64 -A)"; \
		} > $(DEV_LOCAL_KEYS_FILE) && \
		chmod 600 $(DEV_LOCAL_KEYS_FILE) && \
		echo "Generated $(DEV_LOCAL_KEYS_FILE)"; \
	fi

# Always recompiles: a silently stale binary is the fastest way to spend an
# hour debugging a bug that was already fixed.
.PHONY: dev-local-build
dev-local-build:
	@echo "Building $(DEV_LOCAL_IMAGE) (linux/$(DEV_LOCAL_ARCH), commit $(GIT_COMMIT))..."
	@if [ ! -d out/binaries ]; then mkdir -p out/binaries; fi
	@cd src && CGO_ENABLED=0 GOOS=linux GOARCH=$(DEV_LOCAL_ARCH) go build -ldflags="$(BASE_LDFLAGS) -X '$(VERSION_PKG).buildChannel=dev'" -o ../$(DEV_LOCAL_BINARY)
	@docker build --build-arg BINARY=$(notdir $(DEV_LOCAL_BINARY)) -t $(DEV_LOCAL_IMAGE) -f developer/Dockerfile.dev .
	@echo "Built $(DEV_LOCAL_IMAGE) from commit $(GIT_COMMIT)."

# The two mount directories are created instead of committed. A placeholder file
# inside the Postgres mount is precisely what makes its entrypoint refuse to
# initialise the cluster ("Data directory ... is not empty!"), so nothing of ours
# may live in there.
.PHONY: dev-local-dirs
dev-local-dirs:
	@mkdir -p $(DEV_LOCAL_DATA_DIR)/postgres $(DEV_LOCAL_DATA_DIR)/catalog-machines

# Compose's own dependency gate is not trusted for the bring-up: on a first boot
# Postgres spends its startup in initdb and the initdb.d scripts, and a dependent
# started against a still-initialising database reports
# "dependency failed to start: container postgres is unhealthy" and never starts —
# the second run worked only because the database had finished by then. So the
# database comes up alone, is waited for explicitly, and only then do the app
# nodes start, against a Postgres that is already serving.
.PHONY: dev-local-up
dev-local-up: dev-local-dirs dev-local-keys dev-local-build
	@docker compose -f $(DEV_SERVICES_COMPOSE) up -d postgres
	@printf 'Waiting for devops-postgres to report healthy'
	@for i in $$(seq 1 60); do \
		status=$$(docker inspect --format '{{.State.Health.Status}}' devops-postgres 2>/dev/null || echo starting); \
		if [ "$$status" = "healthy" ]; then break; fi; \
		printf '.'; \
		sleep 2; \
	done; \
	echo ""; \
	if [ "$$status" != "healthy" ]; then \
		echo "FAIL: devops-postgres is $$status after 120s; last 40 log lines:"; \
		docker logs --tail 40 devops-postgres 2>&1 | tail -n 40; \
		exit 1; \
	fi; \
	echo "OK:   devops-postgres is healthy"
	@docker compose -f $(DEV_SERVICES_COMPOSE) up -d --wait
	@$(MAKE) --no-print-directory dev-local-ps

.PHONY: dev-local-down
dev-local-down:
	@docker compose -f $(DEV_SERVICES_COMPOSE) down

.PHONY: dev-local-ps
dev-local-ps:
	@docker compose -f $(DEV_SERVICES_COMPOSE) ps

.PHONY: dev-local-logs
dev-local-logs:
	@docker compose -f $(DEV_SERVICES_COMPOSE) logs -f catalog orchestrator

# Container health plus both unauthenticated health probes. Steps 5 to 7 of the
# docs ladder need credentials and are deliberately not automated here.
.PHONY: dev-local-verify
dev-local-verify:
	@echo "Verifying local testing stack..."
	@for name in devops-postgres devops-catalog devops-orchestrator; do \
		status=$$(docker inspect --format '{{.State.Health.Status}}' $$name 2>/dev/null || echo missing); \
		if [ "$$status" != "healthy" ]; then \
			echo "FAIL: $$name is $$status"; \
			docker logs --tail 40 $$name 2>&1 | tail -n 40; \
			exit 1; \
		fi; \
		echo "OK:   $$name is healthy"; \
	done
	@for port in $(DEV_CATALOG_PORT) $(DEV_ORCHESTRATOR_PORT); do \
		response=$$(curl -fsS --max-time 5 http://127.0.0.1:$$port/api/health/probe 2>/dev/null); \
		if [ -z "$$response" ]; then \
			echo "FAIL: no answer on http://127.0.0.1:$$port/api/health/probe"; \
			exit 1; \
		fi; \
		echo "OK:   127.0.0.1:$$port -> $$response"; \
	done
	@echo "Local testing stack is up."

# Empties the data folder so the Postgres init scripts run again. The tracked
# .gitignore inside it is what keeps a thousand Postgres files out of
# `git status`, so it survives; the mount directories are recreated because
# `find -delete` sweeps empty directories along with their contents.
.PHONY: dev-local-reset
dev-local-reset:
	@docker compose -f $(DEV_SERVICES_COMPOSE) down
	@find $(DEV_LOCAL_DATA_DIR) -mindepth 1 -depth \
		-not -name '.gitignore' -delete
	@$(MAKE) --no-print-directory dev-local-dirs
	@echo "Emptied $(DEV_LOCAL_DATA_DIR); mount directories recreated."

.PHONY: dev-services-up
dev-services-up: dev-local-up

.PHONY: dev-services-down
dev-services-down: dev-local-down

# The host runs natively because Parallels Desktop is the product under test
# there — it cannot live in a container.
.PHONY: dev-host-build
dev-host-build:
	@$(MAKE) --no-print-directory build

.PHONY: dev-host-run
dev-host-run:
	@if [ ! -x $(DEV_HOST_BINARY) ]; then \
		echo "$(DEV_HOST_BINARY) not found - run 'make dev-host-build' first."; exit 1; \
	fi
	@mkdir -p $(DEV_HOST_STATE_DIR)/db $(DEV_HOST_STATE_DIR)/cache $(DEV_HOST_STATE_DIR)/data
	@DB_PATH=$(DEV_HOST_STATE_DIR)/db/prl-devops-host.db \
		CATALOG_CACHE_FOLDER=$(DEV_HOST_STATE_DIR)/cache \
		DATABASE_FOLDER=$(DEV_HOST_STATE_DIR)/data \
		$(DEV_HOST_BINARY) api --config=$(CURDIR)/$(DEV_LOCAL_CONFIG_DIR)/host.yaml

# Registering needs an enrollment token, which needs a root login — that is
# stage 2's bootstrap, so until then this prints the exact calls instead of
# making up credentials.
.PHONY: dev-host-register
dev-host-register:
	@if [ ! -x $(DEV_HOST_BINARY) ]; then \
		echo "$(DEV_HOST_BINARY) not found - run 'make dev-host-build' first."; exit 1; \
	fi
	@if [ -z "$(DEV_HOST_TOKEN)" ]; then \
		echo "usage: make dev-host-register DEV_HOST_TOKEN=<enrollment-token> [DEV_HOST_NAME=$(DEV_HOST_NAME)]"; \
		echo; \
		echo "Mint a token against the local orchestrator:"; \
		echo "  TOKEN=\$$(curl -fsS -X POST http://127.0.0.1:$(DEV_ORCHESTRATOR_PORT)/api/v1/auth/token \\"; \
		echo "    -H 'Content-Type: application/json' \\"; \
		echo "    -d '{\"username\":\"root\",\"password\":\"Dev0ps-Loca1-Dev0ps\"}' \\"; \
		echo "    | sed -n 's/.*\"token\":\"\([^\"]*\)\".*/\1/p')"; \
		echo "  curl -fsS -X POST http://127.0.0.1:$(DEV_ORCHESTRATOR_PORT)/api/v1/orchestrator/enrollment-token \\"; \
		echo "    -H 'Content-Type: application/json' -H \"Authorization: Bearer \$$TOKEN\" \\"; \
		echo "    -d '{\"host_name\":\"$(DEV_HOST_NAME)\",\"ttl_minutes\":60}'"; \
		exit 1; \
	fi
	@$(DEV_HOST_BINARY) register-with-orchestrator \
		--orchestrator-url=http://127.0.0.1:$(DEV_ORCHESTRATOR_PORT) \
		--orchestrator-token=$(DEV_HOST_TOKEN) \
		--host-name=$(DEV_HOST_NAME) \
		--port=$(DEV_HOST_PORT)
