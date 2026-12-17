# Entry point for every task in this repo. Run `make help` for the list.
#
# Tools run in Docker, so the host needs only Docker, make and git (on Windows, work inside WSL2).
# Each component (kmod/, go/, web/) owns a Dockerfile with `test` and `lint` stages that these
# targets build. A target whose component doesn't exist yet prints a "skip" line naming the
# PLAN.md phase that adds it, and succeeds, so `make test` stays green while the repo grows.

COMPOSE     ?= docker compose
DOCKER_TEST ?= docker build --progress=plain --target test --no-cache-filter test
DOCKER_LINT ?= docker build --progress=plain --target lint

# $(call when,PATH,PHASE,COMMAND): run COMMAND if PATH exists; otherwise say so and succeed.
when = if [ -e "$(1)" ]; then $(3); else echo "skip $@: $(1) does not exist yet (PLAN.md Phase $(2))"; fi

.DEFAULT_GOAL := help
.PHONY: help up down reset logs test test-c test-go test-web e2e load-test lint kmod-golden

help: ## List the available targets
	@echo "Usage: make <target>"
	@echo
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z0-9_-]+:.*## / {printf "  %-10s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

up: ## Build and start the whole stack in the foreground (UI on http://localhost:3000)
	@$(call when,docker-compose.yml,1,$(COMPOSE) up --build)

down: ## Stop the stack and keep its data volumes
	@$(call when,docker-compose.yml,1,$(COMPOSE) down --remove-orphans)

reset: ## Stop the stack and delete its volumes (database and kernel socket)
	@$(call when,docker-compose.yml,1,$(COMPOSE) down --volumes --remove-orphans)

logs: ## Follow the logs of every service
	@$(call when,docker-compose.yml,1,$(COMPOSE) logs --follow --tail=200)

test: test-c test-go test-web ## Run every test suite in Docker

test-c: ## C tests for kmod, with sanitizers
	@$(call when,kmod/Dockerfile,4,$(DOCKER_TEST) kmod)

test-go: ## Go tests with the race detector, against a throwaway PostgreSQL
	@$(call when,go/Dockerfile,1,bash scripts/test-go.sh)

test-web: ## Web typecheck and unit tests
	@$(call when,web/Dockerfile,1,$(DOCKER_TEST) web)

e2e: ## End-to-end resilience tests against the running stack
	@$(call when,scripts/e2e.sh,12,bash scripts/e2e.sh)

load-test: ## Run 1,000+ simulated drones and record server metrics
	@$(call when,scripts/load-test.sh,12,bash scripts/load-test.sh)

lint: ## Linters for every component (C static analysis, golangci-lint, ESLint)
	@$(call when,kmod/Dockerfile,4,$(DOCKER_LINT) kmod)
	@$(call when,go/Dockerfile,1,$(DOCKER_LINT) go)
	@$(call when,web/Dockerfile,1,$(DOCKER_LINT) web)

kmod-golden: ## Regenerate the Go decoder's golden kframes from the C structs (after a kproto.h change)
	docker build --quiet --target build -t dronewatch/kmod-build:dev kmod >/dev/null
	docker run --rm dronewatch/kmod-build:dev build/kevent_dump > go/internal/agent/kbridge/testdata/kevents.golden.bin
