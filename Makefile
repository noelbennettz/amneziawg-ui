# Setting SHELL to bash allows bash commands to be executed in recipes.
# This is a requirement for 'setup-envtest.sh' in the test target.
# Options are set to exit when a recipe line exits with a non-zero status, or if a command in a pipeline fails.
SHELL = /usr/bin/env bash -o pipefail
.SHELLFLAGS = -ec

##@ General

# The help target prints all targets with their descriptions organized
# by category. Categories are represented by '##@' and target descriptions by '##'.
# The awk command is responsible for reading all makefiles included in this
# invocation, looking for lines of the form xyz: ## something, and then
# pretty-printing the target and help. If there is a line with ##@ something,
# it's pretty-printed as a category.
# More info on the awk command:
# http://linuxcommand.org/lc3_adv_awk.php
# More info on ANSI escape codes for terminal formatting:
# https://en.wikipedia.org/wiki/ANSI_escape_code#SGR_parameters

.PHONY: help
help: ## List all available commands
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

##@ Frontend

# The frontend is part of the binary: the page template, the stylesheet, the ES
# modules and the six dictionaries are embedded with go:embed, so there is no
# bundle to build and nothing to copy into the image. Editing a file under
# internal/panel/assets is enough; `go build` picks it up.

##@ Backend

.PHONY: run
run: ## Build image from sources and run via docker-compose
	IMAGE=amneziawg-ui:local VERSION=$(VERSION) COMMIT=$(COMMIT) BUILD_TIME=$(BUILD_TIME) \
		docker compose -f docker-compose.yml -f docker-compose.build.yml up --build

.PHONY: build
build: check-go ## Build the server binary; the panel is inside it
	go build $(GO_BUILD_FLAGS) -o server.bin .

.PHONY: build-server
build-server: build ## The old name for build; kept so existing scripts keep working

.PHONY: exec
exec: ## Execute a command inside the container
	docker compose exec app sh

##@ Browser tests

# The playwright-go suite in e2e/ (its own Go module) drives the panel in a real
# browser and asserts against the REST API. The tests build on each other's
# state, so the instance they run against is rebuilt from an empty volume on
# every run.
#
# That instance is deliberately its own container, volume and port rather than
# the stack "make run" leaves behind: wiping the state before a test run must
# never throw away the servers you are working on.
E2E_IMAGE  ?= awgui-test
E2E_NAME   ?= awgui-test
E2E_VOLUME ?= awgui-test-data
E2E_PORT   ?= 51836
E2E_URL    ?= http://localhost:$(E2E_PORT)
# argon2id hash of "not-the-default-password" - the password the tests log in
# with. Not "changeme": the panel refuses that one at startup, so a test
# instance configured with it would never come up. The hash is written with $$
# because make would otherwise read every $argon2id... as a variable.
E2E_PASSWORD ?= $$argon2id$$v=19$$m=19456,t=2,p=1$$IxNc8lB5oTwTeuTaFbSidQ$$XE0UaF4KrEbAo4C0ch/090rqUBxxVBrvmUmMdMyXNC4
# How long to wait for the fresh container to answer, in seconds.
E2E_TIMEOUT ?= 120
# The ceiling for the whole suite, as go test -timeout takes it.
E2E_TEST_TIMEOUT ?= 20m
# Extra flags for the image build. CI points this at the GitHub Actions cache so
# a pull request does not rebuild the whole toolchain from nothing:
#   E2E_BUILD_FLAGS="--cache-from type=gha,scope=e2e --cache-to type=gha,mode=max,scope=e2e"
E2E_BUILD_FLAGS ?=

.PHONY: e2e
e2e: e2e-reset ## Rebuild the test instance from an empty volume and run the browser tests
	cd e2e && AWG_URL=$(E2E_URL) go test -count=1 -v -timeout $(E2E_TEST_TIMEOUT) .

.PHONY: e2e-reset
e2e-reset: ## Recreate the test instance from scratch, discarding every server it holds
	@$(MAKE) --no-print-directory e2e-down
	docker buildx build $(E2E_BUILD_FLAGS) --load -t $(E2E_IMAGE) .
	docker run -d --name $(E2E_NAME) -p $(E2E_PORT):$(E2E_PORT)/tcp \
		-e WEB_UI_PORT=$(E2E_PORT) -e WEB_UI_USER=admin -e 'WEB_UI_PASSWORD=$(E2E_PASSWORD)' \
		-e DEFAULT_SUBNET=10.9.0.0/24 -e 'DEFAULT_DNS=9.9.9.9,149.112.112.112' \
		-v $(E2E_VOLUME):/etc/amnezia \
		--cap-add NET_ADMIN --device /dev/net/tun \
		--sysctl net.ipv4.ip_forward=1 --sysctl net.ipv4.conf.all.src_valid_mark=1 \
		$(E2E_IMAGE)
	@printf 'waiting for %s ' $(E2E_URL); \
		deadline=$$(( $$(date +%s) + $(E2E_TIMEOUT) )); \
		until curl -fsS -o /dev/null "$(E2E_URL)/status" 2>/dev/null; do \
			if [ "$$(date +%s)" -ge "$$deadline" ]; then \
				echo "timed out after $(E2E_TIMEOUT)s"; \
				docker logs --tail 50 $(E2E_NAME); \
				exit 1; \
			fi; \
			printf '.'; sleep 2; \
		done; \
		echo ' ready'

# Separate from e2e-reset so a finished run can be cleaned up without starting
# another instance, and so the volumes are gone even if the tests failed.
.PHONY: e2e-down
e2e-down: ## Remove the test instance and its volume
	@docker rm -f $(E2E_NAME) >/dev/null 2>&1 || true
	@docker volume rm -f $(E2E_VOLUME) >/dev/null 2>&1 || true

##@ Profiling

# The pprof handlers are only mounted when the server is started with
# WEB_UI_PPROF=1, and they sit behind the same basic auth as the rest of the
# API. Override any of these on the command line, e.g.
#   make profile-cpu PPROF_PORT=51836 PPROF_SECONDS=60
PPROF_HOST ?= localhost
PPROF_PORT ?= 54845
PPROF_USER ?= admin
# The plaintext password of the running panel, not the hash that goes into
# WEB_UI_PASSWORD. There is no default: on a first start the panel has no
# password until one is chosen on /setup (docker compose logs app prints the
# one-time link), and "changeme" is refused.
PPROF_PASSWORD ?=
# How long the CPU profile is collected for, in seconds.
PPROF_SECONDS ?= 30
# Where the downloaded profiles are kept; gitignored.
PPROF_DIR ?= profiles
# Extra flags for "go tool pprof". Empty means its interactive prompt;
# "-http=:8081" opens the web UI instead (needs graphviz), "-top -nodecount=20"
# just prints the hot spots and exits.
PPROF_FLAGS ?=-http=:8081

PPROF_URL = http://$(PPROF_HOST):$(PPROF_PORT)/debug/pprof

# Which kind of profile "profile-diff" compares: heap, cpu or alloc.
PPROF_KIND ?= heap

.PHONY: profile-mem
profile-mem: check-go ## Fetch the heap profile and open it in "go tool pprof"
	@mkdir -p $(PPROF_DIR)
	@test -n "$(PPROF_PASSWORD)" || { echo "set PPROF_PASSWORD to the panel's password - the first start prints it, docker compose logs app"; exit 1; }
	@out="$(PPROF_DIR)/heap-$$(date +%Y%m%d-%H%M%S).pprof"; \
	curl -fsS -u "$(PPROF_USER):$(PPROF_PASSWORD)" -o "$$out" "$(PPROF_URL)/heap?gc=1"; \
	echo "saved $$out"; \
	go tool pprof $(PPROF_FLAGS) "$$out"

.PHONY: profile-cpu
profile-cpu: check-go ## Collect a CPU profile (PPROF_SECONDS, default 30s) and open it in "go tool pprof"
	@mkdir -p $(PPROF_DIR)
	@test -n "$(PPROF_PASSWORD)" || { echo "set PPROF_PASSWORD to the panel's password - the first start prints it, docker compose logs app"; exit 1; }
	@echo "Collecting $(PPROF_SECONDS)s of CPU profile from $(PPROF_URL) - put the server under load now"
	@out="$(PPROF_DIR)/cpu-$$(date +%Y%m%d-%H%M%S).pprof"; \
	curl -fsS --max-time $$(($(PPROF_SECONDS) + 30)) -u "$(PPROF_USER):$(PPROF_PASSWORD)" \
		-o "$$out" "$(PPROF_URL)/profile?seconds=$(PPROF_SECONDS)"; \
	echo "saved $$out"; \
	go tool pprof $(PPROF_FLAGS) "$$out"

.PHONY: profile-alloc
profile-alloc: check-go ## Fetch the allocation profile (everything allocated since start, freed included)
	@mkdir -p $(PPROF_DIR)
	@test -n "$(PPROF_PASSWORD)" || { echo "set PPROF_PASSWORD to the panel's password - the first start prints it, docker compose logs app"; exit 1; }
	@out="$(PPROF_DIR)/alloc-$$(date +%Y%m%d-%H%M%S).pprof"; \
	curl -fsS -u "$(PPROF_USER):$(PPROF_PASSWORD)" -o "$$out" "$(PPROF_URL)/allocs"; \
	echo "saved $$out"; \
	go tool pprof $(PPROF_FLAGS) -sample_index=alloc_space "$$out"

# Every snapshot is kept under its own timestamp, so the two most recent ones
# of a kind are a before/after pair: pprof subtracts the older from the newer
# and shows only what the change moved. Works across binaries - the samples
# are matched by function name, not by address.
.PHONY: profile-diff
profile-diff: check-go ## Compare the two most recent profiles (PPROF_KIND=heap|cpu|alloc)
	@files=$$(ls -1 "$(PPROF_DIR)"/$(PPROF_KIND)-*.pprof 2>/dev/null | sort || true); \
	count=$$(printf '%s' "$$files" | grep -c . || true); \
	if [ "$$count" -lt 2 ]; then \
		echo "need two $(PPROF_KIND) profiles in $(PPROF_DIR)/, have $$count"; \
		echo "take another snapshot with: make profile-$(if $(filter cpu,$(PPROF_KIND)),cpu,$(if $(filter alloc,$(PPROF_KIND)),alloc,mem))"; \
		exit 1; \
	fi; \
	base=$$(printf '%s\n' "$$files" | tail -2 | head -1); \
	new=$$(printf '%s\n' "$$files" | tail -1); \
	echo "base: $$base"; \
	echo "new:  $$new"; \
	go tool pprof $(PPROF_FLAGS) -base "$$base" "$$new"

.PHONY: profile-clean
profile-clean: ## Remove the downloaded profiles
	rm -rf $(PPROF_DIR)

##@ Backend utilities

.PHONY: check-go
check-go: ## Check Go version
	@v=$$(go env GOVERSION); case "$$v" in \
		go1.2[6-9]*|go1.[3-9][0-9]*) ;; \
		*) echo "Please use Go 1.26 or newer (the image builds with the version in the Dockerfile)"; exit 1 ;; \
	esac

.PHONY: vet
vet: check-go ## Run go vet over both modules
	go vet ./...
	cd e2e && go vet ./...

# The licence gate CI runs: a strict allowlist for every Go dependency, plus the
# one named Unlicense exception for Fyne's text stack (see the script).
.PHONY: licences
licences: check-go ## Check every Go dependency's licence (needs go-licenses)
	scripts/check-licences.sh

.PHONY: fix
fix: check-go ## Run go fix
	go fix ./...

.PHONY: deploy
deploy: ## Deploy via docker (host name is requested at runtime)
	@read -p "Enter host for deployment: " HOST; \
	echo "build"; \
	docker buildx build --load --file Dockerfile --progress=plain --tag "proxy:latest" .; \
	echo "exporting image"; \
	docker save "proxy:latest" > "proxy.tar"; \
	echo "remove local image"; \
	docker image rm -f "proxy:latest"; \
	echo "copying to $$HOST"; \
	rsync -avzP --mkpath deploy/.env \
		Makefile \
		docker-compose.yml \
		proxy.tar \
		"$$HOST:/usr/local/include/proxy/"; \
	echo "deploying on $$HOST"; \
	ssh "$$HOST" "cd /usr/local/include/proxy && (docker compose down || true) && (docker image rm -f 'proxy:latest' || true) && docker load < proxy.tar && IMAGE=proxy:latest docker compose up -d && rm -rf /usr/local/include/proxy"

##@ Updates

# Upstream sources of the two components the image pins by exact tag. The
# Dockerfile stays the single source of truth: this target only reads the
# pinned values out of it and reports, it never edits anything.
AWG_GO_REPO    ?= https://github.com/amnezia-vpn/amneziawg-go.git
AWG_TOOLS_REPO ?= https://github.com/amnezia-vpn/amneziawg-tools.git

.PHONY: check-updates
check-updates: ## Compare AWG_GO_VERSION/AWG_TOOLS_VERSION from the Dockerfile with the latest upstream tags
	@pinned() { sed -n "s/^ARG $$1=//p" Dockerfile | head -1; }; \
	latest() { \
		git ls-remote --tags --refs "$$1" 2>/dev/null \
			| sed 's|.*refs/tags/||' \
			| grep -E '^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9]+)?$$' \
			| sort -V | tail -1; \
	}; \
	outdated=0; \
	report() { \
		if [ -z "$$3" ]; then \
			status='lookup failed'; \
		elif [ "$$2" = "$$3" ]; then \
			status='up to date'; \
		else \
			status='UPDATE AVAILABLE'; outdated=$$((outdated + 1)); \
		fi; \
		printf '  %-16s %-18s %-18s %s\n' "$$1" "$$2" "$${3:-?}" "$$status"; \
	}; \
	printf '\n  %-16s %-18s %-18s %s\n' 'COMPONENT' 'PINNED' 'LATEST' 'STATUS'; \
	report AWG_GO    "$$(pinned AWG_GO_VERSION)"    "$$(latest $(AWG_GO_REPO))"; \
	report AWG_TOOLS "$$(pinned AWG_TOOLS_VERSION)" "$$(latest $(AWG_TOOLS_REPO))"; \
	echo; \
	if [ "$$outdated" -gt 0 ]; then \
		echo "  $$outdated component(s) behind upstream - bump the ARG lines at the top of Dockerfile"; \
	else \
		echo '  Both versions pinned in Dockerfile are current'; \
	fi; \
	echo
