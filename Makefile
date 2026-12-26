# Define variables
CLI_DIR := ./cli
OUTPUT_DIR := ./bin
CLI_BINARY := kubetail

DASHBOARD_UI_DIR := ./apps/web
DASHBOARD_SERVER_DIR := ./dashboard
CLUSTER_AGENT_DIR := ./cluster/agent
DESKTOP_DIR := ./apps/desktop

# Allow version override via CLI argument (default to "dev")
VERSION ?= dev

# Define ldflags
LDFLAGS := -ldflags="-s -w -X 'github.com/kubetail-org/kubetail/cli/cmd.version=$(VERSION)'"

.DEFAULT_GOAL := build

# No target names a file it makes, and build/ is a directory.
.PHONY: build build-cli build-web build-dashboard-ui build-cli-vendored-source clean help generate check-generated check-ci-full \
	lint-cli vet-cli staticcheck-cli test-cli cover-cli \
	lint-libs vet-libs staticcheck-libs test-libs cover-libs \
	lint-cluster-api vet-cluster-api staticcheck-cluster-api test-cluster-api cover-cluster-api \
	lint-cluster-agent vet-cluster-agent test-cluster-agent cover-cluster-agent \
	install-web lint-web vet-web test-web cover-web \
	lint-local-server vet-local-server staticcheck-local-server test-local-server cover-local-server \
	test-local-server-keyring test-local-server-sandbox test-local-server-livecache test-local-server-liveswitch \
	test-local-server-kubelets \
	generate-local-server-prompts \
	install-desktop generate-desktop build-desktop lint-desktop vet-desktop test-desktop cover-desktop \
	lint-desktop-scripts lint-desktop-host lint-desktop-webview lint-desktop-shared \
	lint-desktop-headers lint-desktop-design lint-desktop-security-model \
	vet-desktop-host vet-desktop-webview \
	test-desktop-host test-desktop-webview test-desktop-host-release \
	build-desktop-server build-desktop-server-for-host build-desktop-server-dev build-desktop-webview \
	build-desktop-bwrap build-desktop-pasta build-desktop-linux-packages \
	build-desktop-vendored-source generate-desktop-icons \
	status-desktop-design record-desktop-design \
	clean-desktop-data uninstall-desktop \
	lint-e2e test-e2e \
	lint-repo lint-repo-sh lint-repo-md lint-repo-yaml lint-repo-toolchains lint-repo-digests test-repo \
	lint-tools vet-tools test-tools

# build-cli runs after the UI's copy, which it embeds.
build: build-dashboard-ui ## Build the kubetail CLI, with the UI embedded, for this platform
	@$(MAKE) --no-print-directory build-cli

build-cli: ## Build the kubetail CLI for GOOS, GOARCH and GOARM, with whatever UI dashboard/website holds
	mkdir -p $(OUTPUT_DIR)
	cd $(CLI_DIR) && CGO_ENABLED=0 go build $(LDFLAGS) -o ../$(OUTPUT_DIR)/$(CLI_BINARY) ./main.go

# tsc -b, then vite build.
build-web: ## Build the dashboard UI into apps/web/dist
	cd $(DASHBOARD_UI_DIR) && pnpm build

build-dashboard-ui: build-web ## Build the dashboard UI and copy it to dashboard/website
	rm -rf $(DASHBOARD_SERVER_DIR)/website
	cp -r $(DASHBOARD_UI_DIR)/dist $(DASHBOARD_SERVER_DIR)/website
	touch $(DASHBOARD_SERVER_DIR)/website/.gitkeep

# cli/scripts/build-vendored-source.sh. Its VERSION is SemVer, so the default
# `dev` becomes 0.0.0-dev.
build-cli-vendored-source: build-web ## Build the CLI's source with the UI and its Go modules vendored into bin/cli-source/, under VERSION
	VERSION=$(patsubst dev,0.0.0-dev,$(VERSION)) bash $(CLI_DIR)/scripts/build-vendored-source.sh $(CURDIR)/bin/cli-source

# In the Linux sandbox each app's dist is a mount point and Cargo's target dir
# lives outside the repo (scripts/setup-sandbox-dev.sh), so dist is emptied
# rather than removed and cargo clean follows CARGO_TARGET_DIR.
clean: ## Remove every build output and Go's test cache
	rm -rf $(OUTPUT_DIR)
	find $(DASHBOARD_SERVER_DIR)/website -mindepth 1 ! -name .gitkeep -delete
	if [ -d $(DASHBOARD_UI_DIR)/dist ]; then find $(DASHBOARD_UI_DIR)/dist -mindepth 1 -delete; fi
	if [ -d $(DESKTOP_DIR)/dist ]; then find $(DESKTOP_DIR)/dist -mindepth 1 -delete; fi
	rm -rf $(DESKTOP_DIR)/src-tauri/binaries
	if command -v cargo >/dev/null; then cd $(CLUSTER_AGENT_DIR) && cargo clean; fi
	if command -v cargo >/dev/null; then cd $(DESKTOP_DIR)/src-tauri && cargo clean; fi
	go clean -testcache

# Each check is <verb>-<area>, over the areas CI checks and measures apart: cli
# (with dashboard/), libs, cluster-api, cluster-agent, web, local-server, desktop,
# e2e and repo. No
# target runs every area: run the areas a change touches, and CI runs them all.
#
# vet-, test- and cover-<area> check what the change reaches, through
# scripts/vet-changed.sh, test-changed.sh and cover-changed.sh: the local check
# before a push. FULL=1 runs the whole area, as CI does. lint-<area> has no
# scoped form.
#
# Under CI=true, which GitHub Actions sets, each of them fails without FULL=1:
# a scoped run there checks next to nothing and passes.
SCOPED_CHECKS := vet-cli test-cli cover-cli vet-libs test-libs cover-libs \
	vet-cluster-api test-cluster-api cover-cluster-api \
	vet-cluster-agent test-cluster-agent cover-cluster-agent \
	vet-web test-web cover-web \
	vet-local-server test-local-server cover-local-server \
	vet-desktop-host test-desktop-host \
	vet-desktop-webview test-desktop-webview cover-desktop \
	test-e2e test-repo

$(SCOPED_CHECKS): check-ci-full

check-ci-full:
	@if [ "$(CI)" = true ] && [ "$(FULL)" != 1 ]; then \
		echo "in CI, pass FULL=1: a scoped vet-, test- or cover- run checks next to nothing" >&2; exit 1; \
	fi
	@if [ "$(CI)" = true ] && [ -n "$(TARGETED)" ]; then \
		echo "in CI, unset RUN and PKG: they run the named tests alone, whatever FULL is" >&2; exit 1; \
	fi

# RUN=<regexp> and PKG=<package pattern> have a Go area's test target run those
# tests alone, through scripts/test-go.sh, whatever FULL is. Each is taken as typed,
# so a regexp's $ needs no $$.
ifneq ($(value RUN),)
override RUN := $(value RUN)
export RUN
endif
ifneq ($(value PKG),)
override PKG := $(value PKG)
export PKG
endif
TARGETED := $(if $(value RUN)$(value PKG),1)
# 1 when test-<area> runs scripts/test-go.sh, for a Go area.
TEST_GO := $(if $(filter 1,$(FULL) $(TARGETED)),1)

# The Go areas share these recipes, each called with the area's modules.

define lint-go
	test -z "$$(gofmt -l $(1))"
	sh scripts/check-license-headers.sh $(1)
	sh scripts/check-coverage-markers.sh $(1)
endef

# For this platform alone, the GOOS and GOARCH make runs under: CI vets each
# platform in a leg of its own.
define vet-go
	go vet $(foreach m,$(1),./$(m)/...)
	GO_BUILDS=host sh scripts/check-go-fix.sh $(1)
endef

# cli

lint-cli: ## Check cli/'s and dashboard/'s Go formatting, license headers and coverage markers
	$(call lint-go,cli dashboard)

vet-cli: ## Vet what the change reaches in cli/ and dashboard/ for this platform (FULL=1: all of it)
ifeq ($(FULL),1)
	$(call vet-go,cli dashboard)
else
	bash scripts/vet-changed.sh cli
endif

# staticcheck-<area> runs every build scripts/lib/go-builds.sh lists, in one run:
# U1000 reports code as unused only when every build agrees. tools/go.mod pins
# staticcheck, which reads its cache from STATICCHECK_CACHE.
staticcheck-cli: ## Run staticcheck on cli/ and dashboard/ over every platform it builds for, unused code included
	sh scripts/staticcheck.sh cli dashboard

test-cli: ## Run the tests in cli/ and dashboard/ the change reaches, with the race detector (FULL=1: build, then all of them, without and with it; RUN=<regexp> PKG=<package>: those tests alone)
ifeq ($(TEST_GO),1)
	bash scripts/test-go.sh cli dashboard
else
	bash scripts/test-changed.sh cli
endif

# Each coverage-*.yml's Gate in CI has the last word.
cover-cli: ## List the changed lines in cli/ and dashboard/ no test covers (FULL=1 runs every test)
	bash scripts/cover-changed.sh cli

# libs

lint-libs: ## Check libs/go-common/'s Go formatting, license headers and coverage markers
	$(call lint-go,libs/go-common)

vet-libs: ## Vet what the change reaches in libs/go-common/ for this platform (FULL=1: all of it)
ifeq ($(FULL),1)
	$(call vet-go,libs/go-common)
else
	bash scripts/vet-changed.sh libs
endif

staticcheck-libs: ## Run staticcheck on libs/go-common/ over every platform it builds for, unused code included
	sh scripts/staticcheck.sh libs/go-common

test-libs: ## Run the tests in libs/go-common/ the change reaches, with the race detector (FULL=1: build, then all of them, without and with it; RUN=<regexp> PKG=<package>: those tests alone)
ifeq ($(TEST_GO),1)
	bash scripts/test-go.sh libs/go-common
else
	bash scripts/test-changed.sh libs
endif

cover-libs: ## List the changed lines in libs/go-common/ no test covers (FULL=1 runs every test)
	bash scripts/cover-changed.sh libs

# cluster-api

lint-cluster-api: ## Check cluster/api/'s Go formatting, license headers and coverage markers
	$(call lint-go,cluster/api)

vet-cluster-api: ## Vet what the change reaches in cluster/api/ for this platform (FULL=1: all of it)
ifeq ($(FULL),1)
	$(call vet-go,cluster/api)
else
	bash scripts/vet-changed.sh cluster-api
endif

staticcheck-cluster-api: ## Run staticcheck on cluster/api/ over every platform it builds for, unused code included
	sh scripts/staticcheck.sh cluster/api

test-cluster-api: ## Run the tests in cluster/api/ the change reaches, with the race detector (FULL=1: build, then all of them, without and with it; RUN=<regexp> PKG=<package>: those tests alone)
ifeq ($(TEST_GO),1)
	bash scripts/test-go.sh cluster/api
else
	bash scripts/test-changed.sh cluster-api
endif

cover-cluster-api: ## List the changed lines in cluster/api/ no test covers (FULL=1 runs every test)
	bash scripts/cover-changed.sh cluster-api

# cluster-agent

lint-cluster-agent: ## Check cluster/agent/'s Rust formatting, license headers and coverage markers
	cd $(CLUSTER_AGENT_DIR) && rustup component add rustfmt
	cd $(CLUSTER_AGENT_DIR) && cargo fmt --all -- --check
	sh scripts/check-license-headers.sh cluster/agent
	sh scripts/check-coverage-markers.sh cluster/agent

vet-cluster-agent: ## Run clippy on cluster/agent/ when the change reaches it (FULL=1: always)
ifeq ($(FULL),1)
	cd $(CLUSTER_AGENT_DIR) && rustup component add clippy
	cd $(CLUSTER_AGENT_DIR) && cargo clippy --all --all-targets -- -D warnings
else
	bash scripts/vet-changed.sh cluster-agent
endif

test-cluster-agent: ## Test cluster/agent/ when the change reaches it (FULL=1: build, then test, always)
ifeq ($(FULL),1)
	cd $(CLUSTER_AGENT_DIR) && cargo build --locked
	cd $(CLUSTER_AGENT_DIR) && cargo test
else
	bash scripts/test-changed.sh cluster-agent
endif

cover-cluster-agent: ## List the changed lines in cluster/agent/ no test covers (needs cargo-llvm-cov)
	bash scripts/cover-changed.sh cluster-agent

# Each app installs once, as a prerequisite of every target that runs its pnpm
# scripts, so make -j never runs two installs in one node_modules. The scripts
# those targets run install only without PNPM_INSTALLED.
WEB_PNPM_TARGETS := build-web lint-web vet-web test-web cover-web generate check-generated
DESKTOP_PNPM_TARGETS := build-desktop-webview lint-desktop-webview vet-desktop-webview \
	test-desktop-webview cover-desktop generate generate-desktop check-generated \
	build-desktop-linux-packages

$(WEB_PNPM_TARGETS): install-web
$(DESKTOP_PNPM_TARGETS): install-desktop
$(WEB_PNPM_TARGETS) $(DESKTOP_PNPM_TARGETS): export PNPM_INSTALLED = 1

install-web: ## Install apps/web/'s dependencies from its lockfile
	cd $(DASHBOARD_UI_DIR) && pnpm install --frozen-lockfile

install-desktop: ## Install apps/desktop/'s dependencies from its lockfile
	cd $(DESKTOP_DIR) && pnpm install --frozen-lockfile

# web

# lint:tailwind is a run apart from lint for its time (.oxlintrc.tailwind.json).
lint-web: ## Lint apps/web/ and its Tailwind classes, and check its license headers and coverage markers
	cd $(DASHBOARD_UI_DIR) && pnpm lint && pnpm lint:tailwind
	sh scripts/check-license-headers.sh apps/web
	sh scripts/check-coverage-markers.sh apps/web/src

# The type-check half of `pnpm build`. The tsconfigs set noEmit, so it writes no JS.
vet-web: ## Type-check apps/web/ and its tests when the change reaches its TypeScript (FULL=1: always)
ifeq ($(FULL),1)
	cd $(DASHBOARD_UI_DIR) && pnpm exec tsc -b
else
	bash scripts/vet-changed.sh web
endif

test-web: ## Run the tests in apps/web/ the change reaches (FULL=1: all of them)
ifeq ($(FULL),1)
	cd $(DASHBOARD_UI_DIR) && pnpm test run
else
	bash scripts/test-changed.sh web
endif

cover-web: ## List the changed lines in apps/web/ no test covers (FULL=1 runs every test)
	bash scripts/cover-changed.sh web

# FULL=1 reproduces a CI failure, so a FULL=1 run prints the check to run
# before a push.
full-note = @echo "note: CI runs $@ FULL=1; before a push, run make $(1)"

# local-server

# Local-Server is a module outside go.work, so its Go commands run in its
# directory. It ships inside Kubetail Desktop, whose targets build and bundle it.

lint-local-server: ## Check Local-Server's Go formatting, license headers and coverage markers
	test -z "$$(gofmt -l local-server)"
	sh scripts/check-license-headers.sh local-server
	sh scripts/check-coverage-markers.sh local-server

# go vet and go fix check Local-Server for this platform, the GOOS and GOARCH
# make runs under, untagged and under each tag scripts/lib/go-builds.sh lists: the
# live checks sit behind tags no other target builds, and vetting them keeps
# them compiling. CI vets each platform in a leg of its own.
# local-server/scripts/check-deps.sh keeps the typed Kubernetes clients out of the binary.
vet-local-server: ## Vet what the change reaches in Local-Server (FULL=1: all of it, for each tag, with its deps check)
ifeq ($(FULL),1)
	$(call full-note,vet-local-server)
	GO_BUILDS=host sh scripts/vet-go.sh local-server
	sh local-server/scripts/check-deps.sh
	GO_BUILDS=host sh scripts/check-go-fix.sh local-server
else
	bash scripts/vet-changed.sh local-server
endif

staticcheck-local-server: ## Run staticcheck on Local-Server over every platform and tag it builds for, unused code included
	sh scripts/staticcheck.sh local-server

# As CI tests Local-Server. The script's first line replays the run, so make
# echoes no command before it.
test-local-server: ## Run the tests in Local-Server the change reaches, with the race detector (FULL=1: build, then all of them; RUN=<regexp> PKG=<package>: those tests alone)
ifeq ($(TEST_GO),1)
	@bash scripts/test-go.sh local-server
	$(if $(TARGETED),,$(call full-note,test-local-server))
else
	bash scripts/test-changed.sh local-server
endif

# On macOS it tests the keyring of each build that never ships: a
# debug build with cgo, which uses go-keyring as tauri dev does, and a build
# without cgo, untagged and under debug, which must keep no credential. CI
# runs it on macOS.
test-local-server-keyring: ## Test Local-Server's keyring under -tags debug, and built without cgo
	cd local-server && go test -tags debug ./internal/lib/oskeyring
	cd local-server && CGO_ENABLED=0 go test ./internal/lib/oskeyring
	cd local-server && CGO_ENABLED=0 go test -tags debug ./internal/lib/oskeyring

# TestTheFilter* read the seccomp filter's verdicts; TestTheShell* install it
# and ask the kernel; TestConfine* set the limits through raw syscalls. CI runs
# them on each Linux arch, as the filter and the syscalls are per arch.
test-local-server-sandbox: ## Run Local-Server's seccomp filter tests (Linux only)
	cd local-server && go test -run '^Test(The(Filter|Shell)|Confine)' ./internal/run/sandbox

# Each reaches the vendors and spends real tokens, so nothing runs it
# automatically: run it before a catalog change, or a change to how a wire
# replays another's rows, lands, and paste its lines into the PR.
test-local-server-livecache: ## Check every model whose key is set reads its second turn from the cache
	cd local-server && go test -tags livecache -count=1 -v -run TestEveryModelReadsItsSecondTurnFromTheCache ./internal/agent/catalog

test-local-server-liveswitch: ## Walk one chat across every dialect with the keys in the environment
	cd local-server && go test -tags liveswitch -count=1 -v -run TestAChatSwitchesAcrossEveryDialect ./internal/agent/catalog

# It makes a kind cluster per Kubernetes release in RELEASES, so it needs kind,
# kubectl and Docker. No check of a change runs it: what a kubelet answers
# changes with Kubernetes, not with Kubetail's code. KUBELET_TABLE_KIND_CONFIG
# names a kind config.
RELEASES ?= latest
test-local-server-kubelets: ## Run the kubelet table on a kind cluster per Kubernetes release (RELEASES="1.21.14 latest", ROWS="<id> <id>")
	@test -n "$(strip $(RELEASES))" || { echo "RELEASES names no Kubernetes release" >&2; exit 2; }
	cd local-server && KUBELET_TABLE_KIND="$(RELEASES)" KUBELET_TABLE_ROWS="$(ROWS)" go test -count=1 -v -timeout 60m -run '^TestRealKubeletsAnswerAsTheTableSays$$' ./internal/services/logs/logstest

cover-local-server: ## List the changed lines in local-server/ no test covers (FULL=1 runs every test)
	bash scripts/cover-changed.sh local-server

# The goldens are the system prompt and every tool's offer, per kind of run and
# machine (local-server/internal/app/testdata/prompt/), a question's context block and
# the subagent's assembled prompt (local-server/internal/agent/chat/testdata/). Review
# the diff: it is the model's view of the change, byte for byte where the cache
# depends on it.
generate-local-server-prompts: ## Rewrite the goldens that pin what Local-Server's model reads, after changing a prompt or an offer
	cd local-server && go test ./internal/app ./internal/agent/chat -run 'MatchesItsGolden|TestTheSubagentsPromptIsAssembledInOrder' -update

# desktop

# Tauri's externalBin bundles src-tauri/binaries/kubetail-local-server-
# <rust-host-triple>, and tauri-build fails without it, so every cargo command
# on the host builds Local-Server first.

build-desktop: build-desktop-server build-desktop-webview ## Build Local-Server, webview and host for this platform, unbundled
	cd $(DESKTOP_DIR)/src-tauri && cargo build

# tsc -b, then vite build.
build-desktop-webview: ## Build the desktop app's webview into apps/desktop/dist
	cd $(DESKTOP_DIR) && pnpm build

build-desktop-server: ## Build Local-Server into src-tauri/binaries/, untagged, as every release does
	cd $(DESKTOP_DIR) && go run scripts/build-server.go

# `tauri dev` runs the same build.
build-desktop-server-dev: ## Build Local-Server under -tags debug, which lets KUBETAIL_OAUTH_ISSUER and friends redirect it
	cd $(DESKTOP_DIR) && go run scripts/build-server.go -tags debug

build-desktop-bwrap: ## Build the pinned bwrap the desktop's Linux packages carry into src-tauri/linux/ (Linux only)
	cd $(DESKTOP_DIR) && bash scripts/build-bwrap.sh

build-desktop-pasta: ## Build the pinned pasta the desktop's Linux packages carry into src-tauri/linux/ (Linux only)
	cd $(DESKTOP_DIR) && bash scripts/build-pasta.sh

# Bundles Local-Server, bwrap and pasta already built, so build-desktop-server,
# build-desktop-bwrap and build-desktop-pasta run first, on the same machine.
build-desktop-linux-packages: ## Bundle the desktop's .deb and .rpm into bin/desktop-packages/, under VERSION, RPM_VERSION and RPM_RELEASE (Linux only)
	cd $(DESKTOP_DIR) && bash scripts/build-linux-packages.sh $(CURDIR)/bin/desktop-packages

# Bundles the webview, bwrap's and pasta's tarballs already built, so
# build-desktop-webview, build-desktop-bwrap and build-desktop-pasta run first.
# Cargo builds only a SemVer version, so the default `dev` becomes 0.0.0-dev.
build-desktop-vendored-source: ## Build the desktop's source with its dependencies vendored into bin/desktop-source/, under VERSION (needs cargo-vendor-filterer)
	cd $(DESKTOP_DIR) && VERSION=$(patsubst dev,0.0.0-dev,$(VERSION)) bash scripts/build-vendored-source.sh $(CURDIR)/bin/desktop-source

# scripts/generate.sh. src-tauri/build.rs emits the Rust gRPC bindings on every
# build, so build-desktop surfaces their errors.
generate-desktop: ## Regenerate the desktop app's committed protoc, gqlgen and codegen output
	bash scripts/generate.sh desktop

# Kubetail Desktop ships no mobile app, so the Android and iOS sets are dropped.
# icon.icns comes from app-macos.svg, which follows Apple's icon grid. tray.png
# comes from tray-macos.svg at 18pt @2x, the height tray-icon draws a macOS tray
# image at. tray-color.png, the Windows and Linux tray, comes from mark-light.svg
# at 64px, which the OS scales down to its tray's size.
generate-desktop-icons: ## Regenerate the desktop's src-tauri/icons/, public/favicon.ico and src/assets/icons/ from src-icons/
	cd $(DESKTOP_DIR) && rm -rf src-tauri/icons
	cd $(DESKTOP_DIR) && pnpm tauri icon src-icons/app-light.svg
	cd $(DESKTOP_DIR) && rm -rf src-tauri/icons/android src-tauri/icons/ios
	cd $(DESKTOP_DIR) && pnpm tauri icon src-icons/app-macos.svg -o src-tauri/icons/macos
	cd $(DESKTOP_DIR) && mv src-tauri/icons/macos/icon.icns src-tauri/icons/icon.icns && rm -rf src-tauri/icons/macos
	cd $(DESKTOP_DIR) && pnpm tauri icon src-icons/tray-macos.svg --png 36 -o src-tauri/icons/tray
	cd $(DESKTOP_DIR) && mv src-tauri/icons/tray/36x36.png src-tauri/icons/tray.png && rmdir src-tauri/icons/tray
	cd $(DESKTOP_DIR) && pnpm tauri icon src-icons/mark-light.svg --png 64 -o src-tauri/icons/tray
	cd $(DESKTOP_DIR) && mv src-tauri/icons/tray/64x64.png src-tauri/icons/tray-color.png && rmdir src-tauri/icons/tray
	cd $(DESKTOP_DIR) && cp src-tauri/icons/icon.ico public/favicon.ico
	cd $(DESKTOP_DIR) && rm -rf src/assets/icons && mkdir src/assets/icons && cp src-icons/mark-light.svg src-icons/mark-dark.svg src/assets/icons/

# Each full desktop check runs its parts, which share no output, so make -j
# runs them in parallel. A part iterates on one component, or reproduces a CI
# failure in it, without paying for the others.

lint-desktop: lint-desktop-scripts lint-desktop-host lint-desktop-webview lint-desktop-shared ## Lint the desktop's scripts, host and webview, and the checks that span them

lint-desktop-scripts: ## Check the Go formatting of the desktop's scripts
	test -z "$$(gofmt -l $(DESKTOP_DIR)/scripts)"

lint-desktop-host: ## Check the desktop host's Rust formatting
	cd $(DESKTOP_DIR)/src-tauri && cargo fmt --all -- --check

# lint:tailwind is a run apart from lint for its time (.oxlintrc.tailwind.json).
lint-desktop-webview: ## Lint the desktop app's webview and its Tailwind classes
	cd $(DESKTOP_DIR) && pnpm lint && pnpm lint:tailwind

lint-desktop-shared: lint-desktop-headers lint-desktop-design lint-desktop-security-model ## Check the desktop app's license headers, coverage markers, design manifest and security model

# CI runs it in each part's lint job, so a change to any part checks it.
lint-desktop-headers: ## Check the desktop app's license headers and coverage markers
	sh scripts/check-license-headers.sh apps/desktop
	sh scripts/check-coverage-markers.sh apps/desktop

lint-desktop-design: ## Check the desktop's design manifest against the code it names
	cd tools && go run ./designsync check

lint-desktop-security-model: ## Check the desktop's security model against the tests and files it cites
	cd tools && go run ./securitymodel check

vet-desktop: vet-desktop-host vet-desktop-webview ## Vet what the change reaches in the desktop's host and webview for this platform (FULL=1: all of it)

# One prerequisite, so make vet-desktop test-desktop builds Local-Server once,
# and never twice at once under -j. Without FULL=1 it builds only when the
# change reaches the host.
vet-desktop-host test-desktop-host: build-desktop-server-for-host

build-desktop-server-for-host:
	@bash scripts/build-desktop-server.sh $(if $(filter 1,$(FULL)),always,reached)

vet-desktop-host: ## Run clippy on the desktop host when the change reaches it (FULL=1: always), after building the server
ifeq ($(FULL),1)
	$(call full-note,vet-desktop-host)
	cd $(DESKTOP_DIR)/src-tauri && cargo clippy --all --all-targets -- -D warnings
else
	bash scripts/vet-changed.sh desktop-host
endif

vet-desktop-webview: ## Type-check the desktop app's webview when the change reaches its TypeScript (FULL=1: always)
ifeq ($(FULL),1)
	$(call full-note,vet-desktop-webview)
	cd $(DESKTOP_DIR) && pnpm exec tsc -b
else
	bash scripts/vet-changed.sh desktop-webview
endif

test-desktop: test-desktop-host test-desktop-webview ## Run the tests the change reaches in the desktop's host and webview (FULL=1: all of them)

test-desktop-host: ## Test the desktop host when the change reaches it (FULL=1: build, then test, always), after building the server
ifeq ($(FULL),1)
	$(call full-note,test-desktop-host)
	cd $(DESKTOP_DIR)/src-tauri && cargo build
	cd $(DESKTOP_DIR)/src-tauri && cargo test
else
	bash scripts/test-changed.sh desktop-host
endif

# The release profile turns cfg!(debug_assertions) off, which the shipped app
# runs without. It has no scoped form, so it builds Local-Server always.
test-desktop-host-release: ## Build and test the desktop host's release profile, after building the server
	@bash scripts/build-desktop-server.sh always
	cd $(DESKTOP_DIR)/src-tauri && cargo build --release
	cd $(DESKTOP_DIR)/src-tauri && cargo test --release

test-desktop-webview: ## Run the tests in the desktop app's webview the change reaches (FULL=1: all of them)
ifeq ($(FULL),1)
	$(call full-note,test-desktop-webview)
	cd $(DESKTOP_DIR) && pnpm test run
else
	bash scripts/test-changed.sh desktop-webview
endif

cover-desktop: ## List the changed lines in apps/desktop/ no test covers (FULL=1 runs both suites; the host's needs cargo-llvm-cov)
	bash scripts/cover-changed.sh desktop

# designsync reads Figma when FIGMA_TOKEN is set. On macOS an unset one comes
# from the Keychain item kubetail-figma-token; without either, the code side alone.
status-desktop-design record-desktop-design: export FIGMA_TOKEN ?= $(shell security find-generic-password -s kubetail-figma-token -w 2>/dev/null)

status-desktop-design: ## List the desktop components and screens whose code or design moved since their last sync, reading Figma with FIGMA_TOKEN
	cd tools && go run ./designsync status

record-desktop-design: ## Record the desktop design entries in IDS as in sync: their code's blobs and, with FIGMA_TOKEN, Figma's hash
	cd tools && go run ./designsync record $(IDS)

# Apart from clean, so clearing build outputs never deletes a developer's chats.
clean-desktop-data: ## Delete this worktree's desktop dev profile's data, cache, config and state directories (ALL=1: every dev profile); quit the dev apps first
	go -C local-server run ./scripts/clean-dev-data.go $(if $(filter 1,$(ALL)),-all)

# For testing a first run, an install or an upgrade of a release build. It
# lists what it deletes and asks first; YES=1 skips the question.
uninstall-desktop: ## Uninstall the desktop release and delete all its data, webview profile and keyring entries (YES=1 skips the prompt)
	go -C local-server run ./scripts/uninstall-desktop.go

# e2e

lint-e2e: ## Lint the e2e suite
	cd e2e && uv sync --group dev && uv run ruff check . && uv run ruff format --check .

# The suite has no scoped form, so it runs only with FULL=1. The first line
# replays the run, with KIND_NODE_IMAGE and ONLY_BUILD when set. The kind cluster persists across runs;
# e2e/scripts/down.sh deletes it. ONLY_BUILD=1 suits iterating on the Cluster
# API or Cluster Agent while a cluster is up.
test-e2e: ## With FULL=1, build the images and the CLI, then run the e2e suite (ONLY_BUILD=1 skips the run)
ifeq ($(FULL),1)
	@bash scripts/print-replay.sh "make test-e2e FULL=1" KIND_NODE_IMAGE ONLY_BUILD
	$(call full-note,lint-e2e and the tests you changed)
	bash e2e/scripts/build.sh
ifndef ONLY_BUILD
	bash e2e/scripts/up.sh
	cd e2e && uv run pytest -v
endif
else
	@echo "Skipped the e2e suite: FULL=1 runs it, as CI does. Before a push, run make lint-e2e and the tests you changed."
endif

# repo: what belongs to no component. CI runs each lint-repo-* in a job of its own.

lint-repo: lint-repo-sh lint-repo-md lint-repo-yaml lint-repo-toolchains lint-repo-digests lint-tools ## Run every lint-repo-*, and lint-tools for tools/'s and scripts/' license headers

# scripts/check-bats-negations.sh
lint-repo-sh: ## Lint every shell script, and fail on a bats line that starts with !
	git ls-files -z '*.sh' '*.bash' | xargs -0 shellcheck -x
	sh scripts/check-bats-negations.sh

# scripts/check-markdown-links.sh and scripts/check-claude-md.sh
lint-repo-md: ## Check local paths and anchors in every Markdown file, and every tracked CLAUDE.md against its byte budget
	sh scripts/check-markdown-links.sh
	sh scripts/check-claude-md.sh

# actionlint type-checks the workflows and composite actions and shellchecks
# their `run:` blocks; zizmor audits them against .github/ci-config/zizmor.yml.
# zizmor's online audits run only when GH_TOKEN is set, as in CI. tools/go.mod
# pins actionlint. tools/cicallers checks that ci.yml, coverage.yml,
# check-builds.yml, check-channels.yml and stress.yml call every area workflow
# beside them, and tools/cisteps that each of their steps runs make or a
# script, or says why not.
lint-repo-yaml: ## Lint every YAML file, then the workflows with actionlint, zizmor, cicallers and cisteps
	uv tool run yamllint@1.38.0 --strict .
	sc=$$(command -v shellcheck) || { echo "shellcheck not found" >&2; exit 1; }; \
		cd tools && SHELLCHECK_OPTS="--severity=warning --exclude=SC2155" \
		go tool actionlint -shellcheck "$$sc" -config-file ../.github/ci-config/actionlint.yaml
	uv tool run zizmor@1.31.1 --config .github/ci-config/zizmor.yml .
	cd tools && go run ./cicallers ../.github/workflows
	cd tools && go run ./cisteps ../.github/workflows

# scripts/check-toolchain-versions.sh
lint-repo-toolchains: ## Check the Dockerfiles' golang, node and rust images, and the desktop's Rust and pnpm pins, match CI's versions
	sh scripts/check-toolchain-versions.sh

# scripts/check-image-digests.sh
lint-repo-digests: ## Check every image a Dockerfile pulls is pinned by digest
	sh scripts/check-image-digests.sh

test-repo: ## Run the bats files of the changed scripts (FULL=1: all of them)
ifeq ($(FULL),1)
	bats scripts/ scripts/lib/ apps/desktop/scripts/
else
	bash scripts/test-changed.sh repo
endif

# tools/ is a module outside go.work, and the Go scripts in scripts/ are files
# outside any module: the stress report and the CI Go cache trim. Each script
# is a main of its own, so each is vetted and tested apart.
SCRIPTS_GO := stress trim-go-cache

lint-tools: ## Check tools/'s and scripts/' Go formatting, and tools/'s and scripts/' license headers
	sh scripts/check-license-headers.sh tools scripts
	cd tools && test -z "$$(gofmt -l .)"
	test -z "$$(gofmt -l $(foreach s,$(SCRIPTS_GO),scripts/$(s).go scripts/$(s)_test.go))"

vet-tools: ## Vet tools/ and scripts/' Go scripts
	cd tools && go vet ./...
	$(foreach s,$(SCRIPTS_GO),go vet scripts/$(s).go scripts/$(s)_test.go &&) true

test-tools: ## Test tools/ and scripts/' Go scripts
	cd tools && go test ./...
	$(foreach s,$(SCRIPTS_GO),go test scripts/$(s).go scripts/$(s)_test.go &&) true

# scripts/generate.sh
generate: ## Regenerate the committed protoc, gqlgen, codegen and CLI config output, the desktop's included
	bash scripts/generate.sh

# scripts/check-generated.sh
check-generated: ## Regenerate the committed output with generate, and fail on a change
	bash scripts/check-generated.sh

# Prints each target's `##` description.
help: ## Show this help message
	@awk 'BEGIN {FS = ":.*## "} /^[a-z0-9-]+:.*## / {printf "  %-32s %s\n", $$1, $$2}' $(MAKEFILE_LIST)
