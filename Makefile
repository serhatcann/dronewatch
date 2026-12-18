# Entry point for every task in this repo. Run `make help` for the list.
#
# Tools run in Docker, so the host needs only Docker, make and git (on Windows, work inside WSL2).
# Each component (kmod/, go/, web/) owns a Dockerfile with `test` and `lint` stages that these
# targets build.

COMPOSE     ?= docker compose
DOCKER_TEST ?= docker build --progress=plain --target test --no-cache-filter test
DOCKER_LINT ?= docker build --progress=plain --target lint

.DEFAULT_GOAL := help
.PHONY: help up down reset logs test test-c test-go test-web load-test lint kmod-golden

help: ## List the available targets
	@echo "Usage: make <target>"
	@echo
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z0-9_-]+:.*## / {printf "  %-10s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

up: ## Build and start the whole stack in the foreground (UI on http://localhost:3000)
	$(COMPOSE) up --build

down: ## Stop the stack and keep its data volumes
	$(COMPOSE) down --remove-orphans

reset: ## Stop the stack and delete its volumes (database and kernel socket)
	$(COMPOSE) down --volumes --remove-orphans

logs: ## Follow the logs of every service
	$(COMPOSE) logs --follow --tail=200

test: test-c test-go test-web ## Run every test suite in Docker

test-c: ## C tests for kmod, with sanitizers
	$(DOCKER_TEST) kmod

test-go: ## Go tests with the race detector, against a throwaway PostgreSQL
	bash scripts/test-go.sh

test-web: ## Web typecheck and unit tests
	$(DOCKER_TEST) web

load-test: ## Measure the running stack under 1,000 drones and check what it stored
	bash scripts/load-test.sh

lint: ## Linters for every component (C static analysis, golangci-lint, ESLint)
	$(DOCKER_LINT) kmod
	$(DOCKER_LINT) go
	$(DOCKER_LINT) web

kmod-golden: ## Regenerate the Go decoder's golden kframes from the C structs (after a kproto.h change)
	docker build --quiet --target build -t dronewatch/kmod-build:dev kmod >/dev/null
	docker run --rm dronewatch/kmod-build:dev build/kevent_dump > go/internal/agent/kbridge/testdata/kevents.golden.bin
