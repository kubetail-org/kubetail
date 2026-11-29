# Run every CI check through a make target

Answers #1630. Branch: `wip/ci-checks-through-make`.

## Goal

Every step in `ci-*.yml`, `coverage-*.yml` and `stress-*.yml` that runs a check is `run: make <target> …`. The Makefile is then the one record of what CI checks, and a CI step's command, pasted into a terminal, reproduces its failure.

Today about 65 steps run a check command inline, about 30 call a script and 7 call `make`. The inline copies have already drifted from the targets:

| CI runs | make runs |
|---|---|
| `cargo clippy --all --all-targets` (`desktop-host-vet`) | `cargo clippy --all-targets` (`vet-desktop-host`) |
| `cargo fmt --all -- --check` (`desktop-host-lint`) | `cargo fmt --check` (`lint-desktop-host`) |
| `gofmt -l apps/desktop/sidecar apps/desktop/scripts` | `gofmt -l apps/desktop/sidecar` |
| `go vet` under `GOOS=windows`, and staticcheck with U1000 | neither: `GO_BUILDS=host` is hard-coded |
| `cargo build --locked` before `cargo test` (`rust-test`) | `cargo test` alone |
| `pnpm build` (`typescript-build`, `desktop-webview-build`) | no target |

## Design

### What moves and what stays

A check moves into the Makefile: its command, its flags, its environment (`GORACE`, `SSH_AUTH_SOCK=`, `CGO_ENABLED=0`) and the tool setup it needs (`rustup component add`, `pnpm install`). How CI runs it stays in YAML: matrices, runners, path filters, caches, timeouts, job names, artifact and Codecov uploads, CodeQL.

`pnpm install` in a target needs no `--frozen-lockfile`: pnpm turns it on itself under `CI=true`.

### The two switches

- **`FULL=1`** checks the whole area, as today. Every CI step passes it to a scoped target.
- **`GO_BUILDS`** picks the Go builds. It becomes a make variable, `GO_BUILDS ?= host`, exported to `scripts/go-vet.sh`, `check-go-fix.sh` and `staticcheck.sh`. `host` checks this platform once per set of tags, as now. `all` checks every build `scripts/go-builds.sh` lists, which covers `GOOS=windows go vet`, the sidecar's other platforms and tags, and staticcheck with U1000 on. The scripts fail on any other value.

Both are passed on the command line. `check-ci-full` reads `CI=true` only to refuse a run that would check less than CI means to: a scoped target without `FULL=1`, as today, and now a Go vet part without `GO_BUILDS=all`. Neither switch is ever set from `CI`.

The workspace modules' `vet-go` recipe calls `scripts/go-vet.sh` instead of `go vet`, so they get the platform switch as the sidecar does. `go-builds.sh` already lists `linux` and `windows` for them.

### Parts follow CI's jobs

CI runs `go vet` with the `go fix` check, and staticcheck, in separate jobs: staticcheck has a cache of its own and is the slow one. So each Go area's vet is built from parts, and `vet-<area> FULL=1` runs them all:

| Part | Runs |
|---|---|
| `govet-<area>` | `go vet` and the `go fix` check, over `GO_BUILDS`; for `desktop-sidecar`, `check-sidecar-deps.sh` too |
| `staticcheck-<area>` | staticcheck, over `GO_BUILDS`, reading `STATICCHECK_CACHE` |

`<area>` is `cli`, `libs`, `cluster-api` and `desktop-sidecar`. A part always checks the whole area and takes no `FULL`: it exists to be called alone.

`lint-<area>` stays one target. CI's lint jobs run its three checks as three steps today; they become one step, and the log still names the failing command.

### Tests

`test-<area> FULL=1` holds the area's one copy of its test flags, and CI's test job calls it on every leg:

- **It builds before it tests** (`go build`, `cargo build --locked`), as CI's jobs do.
- **It drops `-race` where the race detector is missing**: `GOARCH=386` and `windows/arm64`, read from `go env`. CI's two test steps per job (`go test` on windows/arm64, `go test -race` elsewhere) become one, and `cli-test-386` and `libs-test-386` become `GOARCH=386 make test-<area> FULL=1`.
- **The flags stay byte for byte what CI passes today**, environment included, so `main`'s cached results keep replaying on a PR.

`test-desktop-host-release` runs `cargo build --release` and `cargo test --release` for `desktop-host-test-release`. `test-desktop-sandbox` runs the sandbox tests `desktop-apparmor-check` runs before its install.

### Builds CI checks

`build-web` and `build-desktop-webview` run `pnpm install` and `pnpm build`. `build-dashboard-ui` depends on `build-web`. CI's two build jobs call them.

### The host's stub sidecar

`desktop-host-vet` and `desktop-host-test` stub the sidecar binary (`.github/actions/stub-sidecar`) rather than build it. `vet-desktop-host` and `test-desktop-host` depend on `build-desktop-sidecar-for-host`, which skips its build under `SIDECAR=stub` and creates the stub instead; the action's script moves into `apps/desktop/scripts/stub-sidecar.sh`. A local run builds the real sidecar, as now.

### Coverage

`profile-<area> OUT=<file>` writes the profile CI uploads: the area's tests under `-covermode=atomic -coverpkg=…`, the merge of its passes (the sidecar's untagged and `-tags debug` runs, its OS-split package list off Linux) and `tools/coverignore`. `<area>` is each Codecov flag's component: `cli`, `libs`, `cluster-api`, `cluster-agent`, `web`, `desktop-sidecar`, `desktop-host` and `desktop-webview`. The logic moves out of the YAML into `scripts/cover-profile.sh <area> <out>`, and `scripts/cover-changed.sh` calls it under `FULL=1` instead of keeping its own copy. Its scoped run keeps its narrower `-coverpkg`.

### Stress

`stress-<area>` runs `scripts/stress.sh <area>`: the `go test -cpu -shuffle=on -count -timeout 90m -json` pipeline, the per-package log through `jq`, and `scripts/stress.go`'s report. It reads `CPU`, `COUNT`, `RACE` and `STRESS_ID` from the environment, as the workflows set them. `<area>` is `cli`, `libs`, `cluster-api` and `desktop-sidecar`.

### Repo checks

- `markdown-lint` calls `make lint-repo-md`. `check-markdown-links.sh` already runs the pinned lychee; `lychee-action` and the `git ls-files` step go, with their keep-in-step comments.
- `python-lint` calls `make lint-e2e`.
- `tools-test` calls new `lint-tools`, `vet-tools` and `test-tools`, which take over `tools/` and `scripts/stress.go` from the inline commands and from `test-repo`. `lint-repo` keeps calling `lint-tools` for the license headers.
- `shell-test` calls `make test-repo FULL=1`, which is then `bats scripts/` alone.
- zizmor's online audits are settled: `yaml-lint` already passes `GH_TOKEN` to `make lint-repo-yaml`.

### Steps that stay inline

Each carries a marker comment on the line above its `- name:`: `# ci-inline: <reason>`. A marker without a reason exempts nothing.

| Step | Reason |
|---|---|
| `go run scripts/restore-mtime.go` | rewrites every file's mtime: setup for CI's test cache, harmful in a working tree |
| `coveragegate` in each `coverage-*.yml` | reads Codecov's API for this run |
| `cli-alpine`'s cross build and `serve --test` | runs inside an Alpine container per arch |
| `desktop-apparmor-check`'s install and `check-sandbox-chain.sh` | installs into `/usr` as root on a stock runner |
| the image smoke tests (`docker run … --help`) | run the image the job just built |
| installing a tool (`apt-get`, `brew`, `npm install -g bats`) | setup, not a check |

### The lint

`tools/cisteps`, beside `tools/cicallers`, fails on a `run:` step in a `ci-*.yml`, `coverage-*.yml` or `stress-*.yml` whose script runs `go`, `gofmt`, `cargo`, `pnpm`, `npx`, `uv`, `bats`, or a script under `scripts/` or `apps/*/scripts/`, unless the step carries a `ci-inline` marker with a reason. A line is matched on its first word after any `VAR=value` assignments. `make lint-repo-yaml` runs it.

### Runners

- **macOS ships GNU make 3.81.** Every target CI calls there stays within it: no `.ONESHELL`, `$(file …)`, `!=` or `::=`. The Makefile uses none today.
- **Windows runs `make` through Git Bash.** Task 1 confirms GNU make is on the Windows images CI uses, and `setup-environment` installs it where it is not. Every target CI calls there stays POSIX-shell clean.

## Tasks

Each task is a PR into `wip/ci-checks-through-make`. Status: Planned.

1. **Switches and parts.** `GO_BUILDS` as a make variable with `host` and `all`, the `check-ci-full` guard for it, `vet-go` over `go-vet.sh`, the `govet-` and `staticcheck-` parts of every Go area, the `-race` rule and the build step in `test-<area> FULL=1`. Make on the Windows runners. Fix the drift in the table above. No workflow changes yet.
2. **desktop.** `ci-desktop.yml` calls make for every check: the parts, `SIDECAR=stub`, `test-desktop-host-release`, `test-desktop-sandbox`, `build-desktop-webview`. The sidecar guide's note on CI's builds names `GO_BUILDS=all`.
3. **cli, libs, cluster.** `ci-cli.yml`, `ci-libs.yml` and `ci-cluster.yml`, the 386 jobs included.
4. **web and repo.** `ci-web.yml` with `build-web`; `ci-repo.yml` with `lint-tools`, `vet-tools`, `test-tools` and `lint-repo-md` in place of `lychee-action`.
5. **Coverage.** `scripts/cover-profile.sh`, `profile-<area>`, every `coverage-*.yml`, and `cover-changed.sh` over the same script.
6. **Stress.** `scripts/stress.sh`, `stress-<area>`, every `stress-*.yml`.
7. **The lint.** `tools/cisteps`, the `ci-inline` markers, and `lint-repo-yaml` running it.

Tasks 3 and 4 need only task 1. Tasks 5 and 6 need task 1. Task 7 needs every other task.

## Acceptance

- `make lint-repo-yaml` passes, and fails on a workflow step `run: go test ./...` with no marker, or with `# ci-inline:` and no reason.
- Each check step in the three families of workflows is `make <target> …` or carries a marker with a reason.
- `make vet-cli FULL=1` vets this platform; `make vet-cli FULL=1 GO_BUILDS=all` vets Linux and Windows and runs staticcheck with U1000; `CI=true make govet-cli` fails and names `GO_BUILDS=all`.
- `make test-libs FULL=1` with `GOARCH=386` runs without `-race`, and on `linux/amd64` with it.
- On the first `main` run after task 3 lands, a PR's test jobs that follow it replay cached results (a test step's log shows `(cached)` for an unchanged package).
- A CI job's step, run locally under the same `GOOS`, `GOARCH` and switches, runs the same commands with the same flags.
- `make cover-desktop FULL=1` and `coverage-desktop.yml` write the same sidecar profile for the same tree.

## When it lands

- **Root `CLAUDE.md`, *Checks***: name `GO_BUILDS` beside `FULL=1`, the parts, and that CI calls each target; drop "no target runs `vite build`". Its *Go modules → Checks* says `vet-<area>` vets this platform unless `GO_BUILDS=all`.
- **`.github/CLAUDE.md`**: a check step is `run: make <target>`; an inline one carries `ci-inline`; `tools/cisteps` enforces it.
- **`apps/desktop/sidecar/CLAUDE.md`**: CI's builds are `make vet-desktop FULL=1 GO_BUILDS=all`.
- **Each area's `CLAUDE.md` and `README.md` `## Checks`**: the parts and `profile-<area>`, where they list targets.
- **ADR**: run every CI check through a make target, and pass the platform switch explicitly. It extends the ADR on running each area's checks locally with CI as the backstop.
