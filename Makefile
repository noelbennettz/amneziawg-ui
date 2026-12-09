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

# Name of the WebAssembly bundle; the generated loader page fetches exactly
# this file name.
WASM_NAME = bundle

# Reproducible, stripped builds. "fyne package --release" already applies the
# same two to the wasm bundle itself, so only the server needs them spelled
# out here.
#
# The build's identity goes in through the linker, which is what /api/version
# answers with and what the image labels carry in a container. A shallow clone
# or a source tarball has no tag and no history, and both fall back to
# something true rather than an empty string.
VERSION    ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT     ?= $(shell git rev-parse --short=8 HEAD 2>/dev/null || echo unknown)
BUILD_TIME ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
VERSION_PKG = amneziawg-web-ui/internal/version
GO_BUILD_FLAGS = -trimpath -ldflags="-s -w -X $(VERSION_PKG).Version=$(VERSION) -X $(VERSION_PKG).Commit=$(COMMIT) -X $(VERSION_PKG).BuildTime=$(BUILD_TIME)"

# Where "fyne package" writes its output: the loader page, its light and dark
# stylesheets, the spinners, wasm_exec.js and the bundle itself. Everything in there is
# generated, and gitignored.
WASM_DIR = web-ui/wasm

# The CJK faces are not in the bundle: they weigh 17 MB, and only a browser that
# reads Chinese, Japanese or Korean asks for them. They are served from font/
# next to the bundle instead, which is what the wasm side fetches when
# navigator.languages needs them, and they are copied here from the style
# package so the source tree holds one copy. The OFL licence goes with them: the
# files are redistributed by base image and release alike.
FONT_DIR = web-ui/internal/ui/style/font

.PHONY: web-ui
web-ui: check-go web-ui-version web-ui-clean ## Build the Fyne WebAssembly frontend into web-ui/wasm/
	cd web-ui && go tool fyne package -os wasm --name $(WASM_NAME) --release
	@mkdir -p $(WASM_DIR)/font
	@cp $(FONT_DIR)/NotoSansSC-Regular.otf $(FONT_DIR)/NotoSansSC-Bold.otf $(FONT_DIR)/LICENSE-OFL.txt $(WASM_DIR)/font/

# The header shows the release the bundle was built from, and "fyne package"
# reads that release out of FyneApp.toml (bumping Build there itself on every
# run). This keeps the Version line in step with the newest git tag rather
# than leaving it to be remembered by hand. The image resolves the tag the
# same way, inline in its frontend stage, so the two builds agree without the
# Dockerfile having to call make.
.PHONY: web-ui-version
web-ui-version: ## Sync Version in web-ui/FyneApp.toml with the newest git tag
	@tag=$$(git describe --tags --abbrev=0 2>/dev/null | sed 's/^v//' || true); \
	current=$$(sed -n 's/^Version = "\(.*\)"/\1/p' web-ui/FyneApp.toml); \
	if [ -z "$$tag" ]; then \
		echo "  no git tag found - web-ui/FyneApp.toml keeps Version $$current"; \
	elif [ "$$tag" != "$$current" ]; then \
		sed -i "s/^Version = .*/Version = \"$$tag\"/" web-ui/FyneApp.toml; \
		echo "  web-ui/FyneApp.toml: Version $$current -> $$tag"; \
	fi

.PHONY: web-ui-clean
web-ui-clean: ## Remove the built frontend bundle
	rm -rf $(WASM_DIR)
	mkdir -p $(WASM_DIR)

##@ Backend

.PHONY: run
run: ## Build image from sources and run via docker-compose
	IMAGE=amneziawg-ui:local VERSION=$(VERSION) COMMIT=$(COMMIT) BUILD_TIME=$(BUILD_TIME) \
		docker compose -f docker-compose.yml -f docker-compose.build.yml up --build

.PHONY: build
build: web-ui ## Build the frontend bundle and the server binary that serves it
	go build $(GO_BUILD_FLAGS) -o server.bin .

.PHONY: build-server
build-server: check-go ## Build only the server; it serves the bundle already in web-ui/wasm
	go build $(GO_BUILD_FLAGS) -o server.bin .

.PHONY: exec
exec: ## Execute a command inside the container
	docker compose exec app sh

##@ Browser tests

# The playwright-go suite in e2e/ (its own Go module) drives the real
# WebAssembly UI and asserts against the REST API. It expects an instance with
# no servers configured and builds state across the tests (02 creates the
# server 03 adds a client to), so it needs a clean backend on every run.
#
# That backend is deliberately its own container, volume and port rather than
# the stack "make run" leaves behind: wiping the state before a test run must
# never throw away the servers you are working on.
E2E_IMAGE  ?= awgui-test
E2E_NAME   ?= awgui-test
E2E_VOLUME ?= awgui-test-data
E2E_PORT   ?= 51836
E2E_URL    ?= http://localhost:$(E2E_PORT)
# A second instance, started with AUTO_START_SERVERS=false: the create form's
# auto-start switch takes its value from the backend, and the only way to see
# that from outside a canvas is to create a server and look at whether it came
# up. Its own port and volume so the two instances cannot see each other.
E2E_NAME_NOAUTO   ?= awgui-test-noautostart
E2E_VOLUME_NOAUTO ?= awgui-test-noautostart-data
E2E_PORT_NOAUTO   ?= 51837
E2E_URL_NOAUTO    ?= http://localhost:$(E2E_PORT_NOAUTO)
# A third instance, started the other way: the push switch, the panel's address
# and the token it issued, so it registers out and publishes nothing. The
# browser tests serve the panel it registers with, on E2E_CONTROLLER_PORT, and
# hand it a command - which is how the whole channel (beat, work, execution,
# result) is exercised against the real binary. Its own port and volume.
E2E_NAME_PUSH   ?= awgui-test-push
E2E_VOLUME_PUSH ?= awgui-test-push-data
E2E_PORT_PUSH   ?= 51838
E2E_URL_PUSH    ?= http://localhost:$(E2E_PORT_PUSH)
# The push instance registers with a controller the browser tests start on
# this port: 16_command_test.go serves it from the test process, and the
# container reaches the host through host.docker.internal.
E2E_CONTROLLER_PORT ?= 51839
# The second instance is also the one started in pull mode, so the scoped
# token is exercised through the real guard and the real route table rather than
# a unit test's fake. The third sends the same value out, and nothing on it
# accepts it - one token, to show that the two directions are not the same
# credential. Long enough for the 32-character floor, and no character make or
# compose would expand.
E2E_CONTROLLER_TOKEN ?= 0f6a2c1d4e8b7a90c3d5e2f1a4b6c8d0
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
# Empty locally, where the local layer cache is already the thing that saves the
# work.
E2E_BUILD_FLAGS ?=

.PHONY: e2e
e2e: e2e-reset ## Rebuild the test instances from empty volumes and run the browser tests
	cd e2e && AWG_URL=$(E2E_URL) AWG_URL_NOAUTOSTART=$(E2E_URL_NOAUTO) AWG_URL_PUSH=$(E2E_URL_PUSH) AWG_NAME_PUSH=$(E2E_NAME_PUSH) AWG_CONTROLLER_PORT=$(E2E_CONTROLLER_PORT) go test -count=1 -v -timeout $(E2E_TEST_TIMEOUT) .

.PHONY: e2e-reset
e2e-reset: ## Recreate the test instances from scratch, discarding every server they hold
	@$(MAKE) --no-print-directory e2e-down
	docker buildx build $(E2E_BUILD_FLAGS) --load -t $(E2E_IMAGE) .
	docker run -d --name $(E2E_NAME) -p $(E2E_PORT):$(E2E_PORT)/tcp \
		-e WEB_UI_PORT=$(E2E_PORT) -e WEB_UI_USER=admin -e 'WEB_UI_PASSWORD=$(E2E_PASSWORD)' \
		-e DEFAULT_SUBNET=10.9.0.0/24 -e 'DEFAULT_DNS=9.9.9.9,149.112.112.112' \
		-v $(E2E_VOLUME):/etc/amnezia \
		--cap-add NET_ADMIN --device /dev/net/tun \
		--sysctl net.ipv4.ip_forward=1 --sysctl net.ipv4.conf.all.src_valid_mark=1 \
		$(E2E_IMAGE)
	docker run -d --name $(E2E_NAME_NOAUTO) -p $(E2E_PORT_NOAUTO):$(E2E_PORT_NOAUTO)/tcp \
		-e WEB_UI_PORT=$(E2E_PORT_NOAUTO) -e WEB_UI_USER=admin -e 'WEB_UI_PASSWORD=$(E2E_PASSWORD)' \
		-e AUTO_START_SERVERS=false \
		-e WEB_UI_CONTROLLER=true -e 'WEB_UI_CONTROLLER_TOKEN=$(E2E_CONTROLLER_TOKEN)' \
		-v $(E2E_VOLUME_NOAUTO):/etc/amnezia \
		--cap-add NET_ADMIN --device /dev/net/tun \
		--sysctl net.ipv4.ip_forward=1 --sysctl net.ipv4.conf.all.src_valid_mark=1 \
		$(E2E_IMAGE)
	docker run -d --name $(E2E_NAME_PUSH) -p $(E2E_PORT_PUSH):$(E2E_PORT_PUSH)/tcp \
		-e WEB_UI_PORT=$(E2E_PORT_PUSH) -e WEB_UI_USER=admin -e 'WEB_UI_PASSWORD=$(E2E_PASSWORD)' \
		-e AUTO_START_SERVERS=false \
		-e WEB_UI_CONTROLLER_PUSH=true \
		-e 'WEB_UI_CONTROLLER_TOKEN=$(E2E_CONTROLLER_TOKEN)' \
		--add-host=host.docker.internal:host-gateway \
		-e WEB_UI_CONTROLLER_URL=http://host.docker.internal:$(E2E_CONTROLLER_PORT)/instances/register \
		-e WEB_UI_CONTROLLER_HEARTBEAT_SECONDS=10 \
		-v $(E2E_VOLUME_PUSH):/etc/amnezia \
		--cap-add NET_ADMIN --device /dev/net/tun \
		--sysctl net.ipv4.ip_forward=1 --sysctl net.ipv4.conf.all.src_valid_mark=1 \
		$(E2E_IMAGE)
	@for url in $(E2E_URL) $(E2E_URL_NOAUTO) $(E2E_URL_PUSH); do \
		printf 'waiting for %s ' "$$url"; \
		deadline=$$(( $$(date +%s) + $(E2E_TIMEOUT) )); \
		until curl -fsS -o /dev/null "$$url/status" 2>/dev/null; do \
			if [ "$$(date +%s)" -ge "$$deadline" ]; then \
				echo "timed out after $(E2E_TIMEOUT)s"; \
				docker logs --tail 50 $(E2E_NAME); \
				docker logs --tail 50 $(E2E_NAME_NOAUTO); \
				docker logs --tail 50 $(E2E_NAME_PUSH); \
				exit 1; \
			fi; \
			printf '.'; sleep 2; \
		done; \
		echo ' ready'; \
	done

# Separate from e2e-reset so a finished run can be cleaned up without starting
# another instance, and so the volumes are gone even if the tests failed.
.PHONY: e2e-down
e2e-down: ## Remove the test instances and their volumes
	@docker rm -f $(E2E_NAME) >/dev/null 2>&1 || true
	@docker rm -f $(E2E_NAME_NOAUTO) >/dev/null 2>&1 || true
	@docker rm -f $(E2E_NAME_PUSH) >/dev/null 2>&1 || true
	@docker volume rm -f $(E2E_VOLUME) >/dev/null 2>&1 || true
	@docker volume rm -f $(E2E_VOLUME_NOAUTO) >/dev/null 2>&1 || true
	@docker volume rm -f $(E2E_VOLUME_PUSH) >/dev/null 2>&1 || true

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
vet: check-go ## Run go vet over every module
	go vet ./...
	cd web-ui && GOOS=js GOARCH=wasm go vet ./...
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
