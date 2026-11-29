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
.PHONY: build build-cli build-web build-dashboard-ui clean help generate check-generated check-ci-full \
	lint-cli vet-cli staticcheck-cli test-cli cover-cli profile-cli stress-cli \
	lint-libs vet-libs staticcheck-libs test-libs cover-libs profile-libs stress-libs \
	lint-cluster-api vet-cluster-api staticcheck-cluster-api test-cluster-api cover-cluster-api \
	profile-cluster-api stress-cluster-api \
	lint-cluster-agent vet-cluster-agent test-cluster-agent cover-cluster-agent profile-cluster-agent \
	lint-web vet-web test-web cover-web profile-web \
	generate-desktop build-desktop lint-desktop vet-desktop test-desktop cover-desktop \
	lint-desktop-sidecar lint-desktop-host lint-desktop-webview lint-desktop-shared \
	lint-desktop-headers lint-desktop-design lint-desktop-security-model \
	vet-desktop-sidecar vet-desktop-host vet-desktop-webview staticcheck-desktop-sidecar \
	test-desktop-sidecar test-desktop-host test-desktop-webview test-desktop-host-release test-desktop-sandbox \
	profile-desktop-sidecar profile-desktop-host profile-desktop-webview stress-desktop-sidecar \
	build-desktop-sidecar build-desktop-sidecar-for-host build-desktop-sidecar-dev build-desktop-webview \
	build-desktop-bwrap build-desktop-pasta \
	build-desktop-embedded-sources generate-desktop-prompts generate-desktop-icons \
	test-desktop-livecache test-desktop-liveswitch status-desktop-design record-desktop-design \
	clean-desktop-data clean-desktop-window uninstall-desktop \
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
	cd $(DASHBOARD_UI_DIR) && pnpm install --frozen-lockfile && pnpm build

build-dashboard-ui: build-web ## Build the dashboard UI and copy it to dashboard/website
	rm -rf $(DASHBOARD_SERVER_DIR)/website
	cp -r $(DASHBOARD_UI_DIR)/dist $(DASHBOARD_SERVER_DIR)/website
	touch $(DASHBOARD_SERVER_DIR)/website/.gitkeep

# In the Linux sandbox each app's dist is a mount point and Cargo's target dir
# lives outside the repo (scripts/sandbox-dev-setup.sh), so dist is emptied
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
# (with dashboard/), libs, cluster-api, cluster-agent, web, desktop, e2e and repo. No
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
	vet-desktop-sidecar test-desktop-sidecar vet-desktop-host test-desktop-host \
	vet-desktop-webview test-desktop-webview cover-desktop \
	test-e2e test-repo

$(SCOPED_CHECKS): check-ci-full

check-ci-full:
	@if [ "$(CI)" = true ] && [ "$(FULL)" != 1 ]; then \
		echo "make $(MAKECMDGOALS): in CI, pass FULL=1 to check the whole area" >&2; exit 1; \
	fi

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

# The race detector is missing on 386 and windows/arm64.
race-supported = case "$$(go env GOOS)/$$(go env GOARCH)" in */386 | windows/arm64) false ;; esac

# With several packages, go build links each main package, then discards it.
# The flags are CI's, byte for byte, so main's cached results replay on a PR.
define test-go
	go build $(foreach m,$(1),./$(m)/...)
	go test $(foreach m,$(1),./$(m)/...)
	if $(race-supported); then go test -race $(foreach m,$(1),./$(m)/...); \
	else echo "Skipped go test -race: $$(go env GOOS)/$$(go env GOARCH) has no race detector."; fi
endef

# replay <command>,<variables>: prints the make command that replays this run,
# with each of the variables that is set, since each selects or hardens the
# tests. The shell expands each value, so none is read as code: a dispatch
# input sets some.
replay = @echo "make $(1)$(subst } $$,}$$,$(foreach v,$(2),$${$(v):+ $(v)=$$$(v)}))"

# profile <area>: writes to OUT the coverage file the area's coverage job
# uploads, through scripts/cover-profile.sh. LEG is the sidecar's alone. Both
# reach the script from the environment, never as recipe text.
profile = bash scripts/cover-profile.sh $(1) "$$OUT" "$$LEG"

# stress <area>: runs the area's tests under stress through scripts/stress.sh,
# which reads CPU, COUNT, RACE and STRESS_ID from the environment or the make
# command line. The first line replays the run.
define stress
	$(call replay,stress-$(1),CPU COUNT RACE STRESS_ID)
	bash scripts/stress.sh $(1)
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

# staticcheck-<area> runs every build scripts/go-builds.sh lists, in one run:
# U1000 reports code as unused only when every build agrees. tools/go.mod pins
# staticcheck, which reads its cache from STATICCHECK_CACHE.
staticcheck-cli: ## Run staticcheck on cli/ and dashboard/ over every platform it builds for, unused code included
	sh scripts/staticcheck.sh cli dashboard

test-cli: ## Run the tests in cli/ and dashboard/ the change reaches, with the race detector (FULL=1: build, then all of them, without and with it)
ifeq ($(FULL),1)
	$(call test-go,cli dashboard)
else
	bash scripts/test-changed.sh cli
endif

# Each coverage-*.yml's Gate in CI has the last word.
cover-cli: ## List the changed lines in cli/ and dashboard/ no test covers (FULL=1 runs every test)
	bash scripts/cover-changed.sh cli

profile-cli: ## Write cli/'s and dashboard/'s Go profile, as coverage-cli.yml uploads it, to OUT
	$(call profile,cli)

stress-cli: ## Run cli/'s and dashboard/'s tests under stress, as stress-*.yml does, with CPU, COUNT, RACE and STRESS_ID
	$(call stress,cli)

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

test-libs: ## Run the tests in libs/go-common/ the change reaches, with the race detector (FULL=1: build, then all of them, without and with it)
ifeq ($(FULL),1)
	$(call test-go,libs/go-common)
else
	bash scripts/test-changed.sh libs
endif

cover-libs: ## List the changed lines in libs/go-common/ no test covers (FULL=1 runs every test)
	bash scripts/cover-changed.sh libs

profile-libs: ## Write libs/go-common/'s Go profile, as coverage-libs.yml uploads it, to OUT
	$(call profile,libs)

stress-libs: ## Run libs/go-common/'s tests under stress, as stress-*.yml does, with CPU, COUNT, RACE and STRESS_ID
	$(call stress,libs)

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

test-cluster-api: ## Run the tests in cluster/api/ the change reaches, with the race detector (FULL=1: build, then all of them, without and with it)
ifeq ($(FULL),1)
	$(call test-go,cluster/api)
else
	bash scripts/test-changed.sh cluster-api
endif

cover-cluster-api: ## List the changed lines in cluster/api/ no test covers (FULL=1 runs every test)
	bash scripts/cover-changed.sh cluster-api

profile-cluster-api: ## Write cluster/api/'s Go profile, as coverage-cluster.yml uploads it, to OUT
	$(call profile,cluster-api)

stress-cluster-api: ## Run cluster/api/'s tests under stress, as stress-*.yml does, with CPU, COUNT, RACE and STRESS_ID
	$(call stress,cluster-api)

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

profile-cluster-agent: ## Write cluster/agent/'s LCOV file (needs cargo-llvm-cov), as coverage-cluster.yml uploads it, to OUT
	$(call profile,cluster-agent)

# web

# lint:tailwind is a run apart from lint for its time (.oxlintrc.tailwind.json).
lint-web: ## Lint apps/web/ and its Tailwind classes, and check its license headers and coverage markers
	cd $(DASHBOARD_UI_DIR) && pnpm install --frozen-lockfile && pnpm lint && pnpm lint:tailwind
	sh scripts/check-license-headers.sh apps/web
	sh scripts/check-coverage-markers.sh apps/web/src

# The type-check half of `pnpm build`. The tsconfigs set noEmit, so it writes no JS.
vet-web: ## Type-check apps/web/ and its tests when the change reaches its TypeScript (FULL=1: always)
ifeq ($(FULL),1)
	cd $(DASHBOARD_UI_DIR) && pnpm install --frozen-lockfile && pnpm exec tsc -b
else
	bash scripts/vet-changed.sh web
endif

test-web: ## Run the tests in apps/web/ the change reaches (FULL=1: all of them)
ifeq ($(FULL),1)
	cd $(DASHBOARD_UI_DIR) && pnpm install --frozen-lockfile && pnpm test run
else
	bash scripts/test-changed.sh web
endif

cover-web: ## List the changed lines in apps/web/ no test covers (FULL=1 runs every test)
	bash scripts/cover-changed.sh web

profile-web: ## Write apps/web/'s LCOV file, as coverage-web.yml uploads it, to OUT
	$(call profile,web)

# desktop

# The sidecar is a module outside go.work, so its Go commands run in its
# directory. Tauri's externalBin bundles src-tauri/binaries/kubetail-sidecar-
# <rust-host-triple>, and tauri-build fails without it, so every cargo command
# on the host builds the sidecar first.

build-desktop: build-desktop-sidecar build-desktop-webview ## Build the desktop app's sidecar, webview and host for this platform, unbundled
	cd $(DESKTOP_DIR)/src-tauri && cargo build

# tsc -b, then vite build.
build-desktop-webview: ## Build the desktop app's webview into apps/desktop/dist
	cd $(DESKTOP_DIR) && pnpm install --frozen-lockfile && pnpm build

build-desktop-sidecar: ## Build the desktop app's sidecar into src-tauri/binaries/, untagged, as every release does
	cd $(DESKTOP_DIR) && go run scripts/build-sidecar.go

# `tauri dev` runs the same build.
build-desktop-sidecar-dev: ## Build the desktop app's sidecar under -tags debug, which lets KUBETAIL_OAUTH_ISSUER and friends redirect it
	cd $(DESKTOP_DIR) && go run scripts/build-sidecar.go -tags debug

build-desktop-bwrap: ## Build the pinned bwrap the desktop's Linux packages carry into src-tauri/linux/ (Linux only)
	cd $(DESKTOP_DIR) && bash scripts/build-bwrap.sh

build-desktop-pasta: ## Build the pinned pasta the desktop's Linux packages carry into src-tauri/linux/ (Linux only)
	cd $(DESKTOP_DIR) && bash scripts/build-pasta.sh

build-desktop-embedded-sources: ## Bundle bwrap's and pasta's source into the desktop's src-tauri/linux/embedded-sources.tar.gz
	cd $(DESKTOP_DIR) && bash scripts/build-embedded-sources.sh

# scripts/generate.sh. src-tauri/build.rs emits the Rust gRPC bindings on every
# build, so build-desktop surfaces their errors.
generate-desktop: ## Regenerate the desktop app's committed protoc, gqlgen and codegen output
	bash scripts/generate.sh desktop

# The goldens are the system prompt and every tool's offer, per kind of run and
# machine (sidecar/internal/app/testdata/prompt/), a question's context block and
# the subagent's assembled prompt (sidecar/internal/agent/chat/testdata/). Review
# the diff: it is the model's view of the change, byte for byte where the cache
# depends on it.
generate-desktop-prompts: ## Rewrite the goldens that pin what the desktop's model reads, after changing a prompt or an offer
	cd $(DESKTOP_DIR)/sidecar && go test ./internal/app ./internal/agent/chat -run 'MatchesItsGolden|TestTheSubagentsPromptIsAssembledInOrder' -update

# Kubetail Desktop ships no mobile app, so the Android and iOS sets are dropped.
# icon.icns comes from app-macos.svg, which follows Apple's icon grid. tray.png
# comes from tray-macos.svg at 18pt @2x, the height tray-icon draws a macOS tray
# image at.
generate-desktop-icons: ## Regenerate the desktop's src-tauri/icons/, public/favicon.ico and src/assets/icons/ from src-icons/
	cd $(DESKTOP_DIR) && rm -rf src-tauri/icons
	cd $(DESKTOP_DIR) && pnpm tauri icon src-icons/app-light.svg
	cd $(DESKTOP_DIR) && rm -rf src-tauri/icons/android src-tauri/icons/ios
	cd $(DESKTOP_DIR) && pnpm tauri icon src-icons/app-macos.svg -o src-tauri/icons/macos
	cd $(DESKTOP_DIR) && mv src-tauri/icons/macos/icon.icns src-tauri/icons/icon.icns && rm -rf src-tauri/icons/macos
	cd $(DESKTOP_DIR) && pnpm tauri icon src-icons/tray-macos.svg --png 36 -o src-tauri/icons/tray
	cd $(DESKTOP_DIR) && mv src-tauri/icons/tray/36x36.png src-tauri/icons/tray.png && rmdir src-tauri/icons/tray
	cd $(DESKTOP_DIR) && cp src-tauri/icons/icon.ico public/favicon.ico
	cd $(DESKTOP_DIR) && mkdir -p src/assets/icons && cp src-icons/app-light.svg src-icons/app-dark.svg src/assets/icons/

# Each full desktop check runs its parts, which share no output, so make -j
# runs them in parallel. A part iterates on one component, or reproduces a CI
# failure in it, without paying for the others.

lint-desktop: lint-desktop-sidecar lint-desktop-host lint-desktop-webview lint-desktop-shared ## Lint the desktop app's sidecar, host and webview, and the checks that span them

lint-desktop-sidecar: ## Check the Go formatting of the desktop sidecar and the desktop's scripts
	test -z "$$(gofmt -l $(DESKTOP_DIR)/sidecar $(DESKTOP_DIR)/scripts)"

lint-desktop-host: ## Check the desktop host's Rust formatting
	cd $(DESKTOP_DIR)/src-tauri && cargo fmt --all -- --check

# lint:tailwind is a run apart from lint for its time (.oxlintrc.tailwind.json).
lint-desktop-webview: ## Lint the desktop app's webview and its Tailwind classes
	cd $(DESKTOP_DIR) && pnpm install --frozen-lockfile && pnpm lint && pnpm lint:tailwind

lint-desktop-shared: lint-desktop-headers lint-desktop-design lint-desktop-security-model ## Check the desktop app's license headers, coverage markers, design manifest and security model

# CI runs it in each part's lint job, so a change to any part checks it.
lint-desktop-headers: ## Check the desktop app's license headers and coverage markers
	sh scripts/check-license-headers.sh apps/desktop
	sh scripts/check-coverage-markers.sh apps/desktop

lint-desktop-design: ## Check the desktop's design manifest against the code it names
	cd tools && go run ./designsync check

lint-desktop-security-model: ## Check the desktop's security model against the tests and files it cites
	cd tools && go run ./securitymodel check

# FULL=1 reproduces a CI failure, so a FULL=1 run prints the check to run
# before a push.
full-note = @echo "note: CI runs $@ FULL=1; before a push, run make $(1)"

vet-desktop: vet-desktop-sidecar vet-desktop-host vet-desktop-webview ## Vet what the change reaches in the desktop app's sidecar, host and webview for this platform (FULL=1: all of it)

# go vet and go fix check the sidecar for this platform, the GOOS and GOARCH
# make runs under, untagged and under each tag scripts/go-builds.sh lists: the
# live checks sit behind tags no other target builds, and vetting them keeps
# them compiling. CI vets each platform in a leg of its own.
# check-sidecar-deps.sh keeps the typed Kubernetes clients out of the binary.
vet-desktop-sidecar: ## Vet what the change reaches in the desktop sidecar (FULL=1: all of it, for each tag, with its deps check)
ifeq ($(FULL),1)
	$(call full-note,vet-desktop-sidecar)
	GO_BUILDS=host sh scripts/go-vet.sh apps/desktop/sidecar
	sh $(DESKTOP_DIR)/scripts/check-sidecar-deps.sh
	GO_BUILDS=host sh scripts/check-go-fix.sh apps/desktop/sidecar
else
	bash scripts/vet-changed.sh desktop-sidecar
endif

staticcheck-desktop-sidecar: ## Run staticcheck on the desktop sidecar over every platform and tag it builds for, unused code included
	sh scripts/staticcheck.sh apps/desktop/sidecar

# One prerequisite, so make vet-desktop test-desktop builds the sidecar once,
# and never twice at once under -j. Without FULL=1 it builds only when the
# change reaches the host, so a webview change needs no Go or Rust; the
# targets with no scoped form build it always. Go's build cache makes it
# quick when the sidecar did not change. It leaves the empty stub CI's host
# jobs make (.github/actions/stub-sidecar) in place, so they need no Go.
vet-desktop-host test-desktop-host test-desktop-host-release profile-desktop-host: build-desktop-sidecar-for-host

# From the goals, not a target-specific variable: make runs the shared
# prerequisite once, under whichever goal reaches it first.
sidecar-always := $(filter test-desktop-host-release profile-desktop-host,$(MAKECMDGOALS))

build-desktop-sidecar-for-host:
	@if [ "$(FULL)" = 1 ] || [ -n "$(sidecar-always)" ] || bash -c '. scripts/changed.sh && desktop_host_reached'; then \
		triple=$${KUBETAIL_HOST_TRIPLE:-$$(cd $(DESKTOP_DIR)/src-tauri && rustc -vV | sed -n 's/^host: //p')}; \
		bin=$(DESKTOP_DIR)/src-tauri/binaries/kubetail-sidecar-$$triple; \
		case $$bin in *windows*) bin=$$bin.exe ;; esac; \
		if [ -f "$$bin" ] && [ ! -s "$$bin" ]; then \
			echo "Built no sidecar: $$bin is the stub."; \
		else \
			echo "cd $(DESKTOP_DIR) && go run scripts/build-sidecar.go"; \
			cd $(DESKTOP_DIR) && go run scripts/build-sidecar.go; \
		fi; \
	fi

vet-desktop-host: ## Run clippy on the desktop host when the change reaches it (FULL=1: always), after building the sidecar
ifeq ($(FULL),1)
	$(call full-note,vet-desktop-host)
	cd $(DESKTOP_DIR)/src-tauri && cargo clippy --all --all-targets -- -D warnings
else
	bash scripts/vet-changed.sh desktop-host
endif

vet-desktop-webview: ## Type-check the desktop app's webview when the change reaches its TypeScript (FULL=1: always)
ifeq ($(FULL),1)
	$(call full-note,vet-desktop-webview)
	cd $(DESKTOP_DIR) && pnpm install --frozen-lockfile && pnpm exec tsc -b
else
	bash scripts/vet-changed.sh desktop-webview
endif

test-desktop: test-desktop-sidecar test-desktop-host test-desktop-webview ## Run the tests the change reaches in the desktop app's sidecar, with the race detector, its host and its webview (FULL=1: all of them)

# As CI tests the sidecar. checkptr, which -race turns on, is off for modernc's
# packages, where it spends a quarter of agent/chat's CPU. modernc's
# transpiled SQLite (sqlite/lib) is also left out of the race instrumentation,
# which runs every memory access it makes through ThreadSanitizer. The later
# -gcflags pattern wins for it, and without -race checkptr is off too. libc
# stays instrumented: without it, the detector loses happens-before edges and
# reports false races.
# stress-desktop.yml instruments everything. The login shell's tests read
# SSH_AUTH_SOCK. GORACE drops the race detector's one-second sleep at each
# clean exit. -short: a sweep a test shrinks under it runs whole in
# stress-desktop.yml. Where the race detector is missing, the plain run takes
# its place. KUBETAIL_REQUIRE_SANDBOX fails the sandbox's tests rather than
# skipping them, and KUBETAIL_TEST_AZ names the az the Azure tests run.
test-desktop-sidecar: ## Run the tests in the desktop sidecar the change reaches, with the race detector (FULL=1: build, then all of them)
ifeq ($(FULL),1)
	$(call replay,test-desktop-sidecar FULL=1,KUBETAIL_REQUIRE_SANDBOX KUBETAIL_TEST_AZ)
	$(call full-note,test-desktop-sidecar)
	cd $(DESKTOP_DIR)/sidecar && go build ./...
	cd $(DESKTOP_DIR)/sidecar && if $(race-supported); then \
		GORACE=atexit_sleep_ms=0 SSH_AUTH_SOCK= \
		go test -race -short -gcflags='modernc.org/...=-d=checkptr=0' \
		-gcflags='modernc.org/sqlite/lib=-race=false' ./...; \
	else go test ./...; fi
else
	bash scripts/test-changed.sh desktop-sidecar
endif

test-desktop-host: ## Test the desktop host when the change reaches it (FULL=1: build, then test, always), after building the sidecar
ifeq ($(FULL),1)
	$(call full-note,test-desktop-host)
	cd $(DESKTOP_DIR)/src-tauri && cargo build
	cd $(DESKTOP_DIR)/src-tauri && cargo test
else
	bash scripts/test-changed.sh desktop-host
endif

# The release profile turns cfg!(debug_assertions) off, which the shipped app
# runs without.
test-desktop-host-release: ## Build and test the desktop host's release profile, after building the sidecar
	cd $(DESKTOP_DIR)/src-tauri && cargo build --release
	cd $(DESKTOP_DIR)/src-tauri && cargo test --release

# TestTheFilter* read the seccomp filter's verdicts; TestTheShell* install it
# and ask the kernel. CI runs them on each Linux arch, as the filter is per arch.
test-desktop-sandbox: ## Run the desktop sidecar's seccomp filter tests (Linux only)
	cd $(DESKTOP_DIR)/sidecar && go test -run '^TestThe(Filter|Shell)' ./internal/run/sandbox

test-desktop-webview: ## Run the tests in the desktop app's webview the change reaches (FULL=1: all of them)
ifeq ($(FULL),1)
	$(call full-note,test-desktop-webview)
	cd $(DESKTOP_DIR) && pnpm install --frozen-lockfile && pnpm test run
else
	bash scripts/test-changed.sh desktop-webview
endif

# Each reaches the vendors and spends real tokens, so nothing runs it
# automatically: run it before a catalog change, or a change to how a wire
# replays another's rows, lands, and paste its lines into the PR.
test-desktop-livecache: ## Check every model whose key is set reads its second turn from the cache
	cd $(DESKTOP_DIR)/sidecar && go test -tags livecache -count=1 -v -run TestEveryModelReadsItsSecondTurnFromTheCache ./internal/agent/catalog

test-desktop-liveswitch: ## Walk one desktop chat across every dialect with the keys in the environment
	cd $(DESKTOP_DIR)/sidecar && go test -tags liveswitch -count=1 -v -run TestAChatSwitchesAcrossEveryDialect ./internal/agent/catalog

cover-desktop: ## List the changed lines in apps/desktop/ no test covers (FULL=1 runs every suite; the host's needs cargo-llvm-cov)
	bash scripts/cover-changed.sh desktop

# LEG=<goos> runs the part of the suite coverage-desktop.yml's leg for that OS
# runs; without it, the whole suite and the debug pass.
profile-desktop-sidecar: ## Write the desktop sidecar's Go profile, as coverage-desktop.yml uploads it, to OUT (LEG=<goos>: that leg's part)
	$(call profile,desktop-sidecar)

profile-desktop-host: ## Write the desktop host's LCOV file, as coverage-desktop.yml uploads it, to OUT (needs cargo-llvm-cov), after building the sidecar
	$(call profile,desktop-host)

profile-desktop-webview: ## Write the desktop webview's LCOV file, as coverage-desktop.yml uploads it, to OUT
	$(call profile,desktop-webview)

stress-desktop-sidecar: ## Run the desktop sidecar's tests under stress, as stress-desktop.yml does, with CPU, COUNT, RACE and STRESS_ID
	$(call stress,desktop-sidecar)

# designsync reads Figma when FIGMA_TOKEN is set. On macOS an unset one comes
# from the Keychain item kubetail-figma-token; without either, the code side alone.
status-desktop-design record-desktop-design: export FIGMA_TOKEN ?= $(shell security find-generic-password -s kubetail-figma-token -w 2>/dev/null)

status-desktop-design: ## List the desktop components and screens whose code or design moved since their last sync, reading Figma with FIGMA_TOKEN
	cd tools && go run ./designsync status

record-desktop-design: ## Record the desktop design entries in IDS as in sync: their code's blobs and, with FIGMA_TOKEN, Figma's hash
	cd tools && go run ./designsync record $(IDS)

# Apart from clean, so clearing build outputs never deletes a developer's chats.
# It refuses while a dev sidecar runs.
clean-desktop-data: ## Delete the desktop dev app's data, cache, config and state directories (database, chats, settings, mirror, logs)
	go -C $(DESKTOP_DIR)/sidecar run ./scripts/clean-dev-data.go

clean-desktop-window: ## Delete the desktop dev app's saved window frame
	go -C $(DESKTOP_DIR)/sidecar run ./scripts/clean-dev-data.go -window-state

# For testing a first run, an install or an upgrade of a release build. It
# lists what it deletes and asks first; YES=1 skips the question.
uninstall-desktop: ## Uninstall the desktop release and delete all its data, webview profile and keyring entries (YES=1 skips the prompt)
	go -C $(DESKTOP_DIR)/sidecar run ./scripts/uninstall-desktop.go

# e2e

lint-e2e: ## Lint the e2e suite
	cd e2e && uv sync --group dev && uv run ruff check . && uv run ruff format --check .

# The suite has no scoped form, so it runs only with FULL=1. The kind cluster
# persists across runs; e2e/scripts/down.sh deletes it. ONLY_BUILD=1 suits
# iterating on the Cluster API or Cluster Agent while a cluster is up.
test-e2e: ## With FULL=1, build the images and the CLI, then run the e2e suite (ONLY_BUILD=1 skips the run)
ifeq ($(FULL),1)
	$(call replay,test-e2e FULL=1,KIND_NODE_IMAGE)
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

lint-repo-sh: ## Lint every shell script
	git ls-files '*.sh' | xargs shellcheck -x

# scripts/check-markdown-links.sh and scripts/check-claude-md.sh
lint-repo-md: ## Check local paths and anchors in every Markdown file, and every tracked CLAUDE.md against its byte budget
	sh scripts/check-markdown-links.sh
	sh scripts/check-claude-md.sh

# actionlint type-checks the workflows and composite actions and shellchecks
# their `run:` blocks; zizmor audits them against .github/ci-config/zizmor.yml.
# zizmor's online audits run only when GH_TOKEN is set, as in CI. tools/go.mod
# pins actionlint. tools/cicallers checks that ci.yml, coverage.yml and
# stress.yml call every area workflow beside them, and tools/cisteps that each
# of their steps runs make or says why not.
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
	bats scripts/
else
	bash scripts/test-changed.sh repo
endif

# tools/ is a module outside go.work, and scripts/stress.go, the stress
# report, a file outside any module.
STRESS_GO := scripts/stress.go scripts/stress_test.go

lint-tools: ## Check tools/'s and scripts/stress.go's Go formatting, and tools/'s and scripts/' license headers
	sh scripts/check-license-headers.sh tools scripts
	cd tools && test -z "$$(gofmt -l .)"
	test -z "$$(gofmt -l $(STRESS_GO))"

vet-tools: ## Vet tools/ and scripts/stress.go
	cd tools && go vet ./...
	go vet $(STRESS_GO)

test-tools: ## Test tools/ and scripts/stress.go
	cd tools && go test ./...
	go test $(STRESS_GO)

# scripts/generate.sh
generate: ## Regenerate the committed protoc, gqlgen, codegen and CLI config output, the desktop's included
	bash scripts/generate.sh

# scripts/check-generated.sh
check-generated: ## Regenerate the committed output with generate, and fail on a change
	bash scripts/check-generated.sh

# Prints each target's `##` description.
help: ## Show this help message
	@awk 'BEGIN {FS = ":.*## "} /^[a-z0-9-]+:.*## / {printf "  %-32s %s\n", $$1, $$2}' $(MAKEFILE_LIST)
