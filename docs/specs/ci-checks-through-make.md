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

**A target CI calls runs `pnpm install --frozen-lockfile`.** pnpm freezes the lockfile under `CI=true` on its own, so without the flag a pasted command could resolve a stale lockfile locally that CI rejects.

**Each command's path filter moves with it.** `.github/ci-config/path-filters.yml` selects a job by the files it runs. `Makefile` is in `shared` and runs every area. A script a target starts to call joins the key of each job that calls it, in the task that moves the command.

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
- **It runs the plain `go test` where the race detector is missing**: `GOARCH=386` and `windows/arm64`, read from `go env`. The plain command is the one CI runs there today, not the race command without `-race`: the sidecar's is `go test ./...`, with no `-short` and no `-gcflags`. CI's two test steps per job become one, and `cli-test-386` and `libs-test-386` become `GOARCH=386 make test-<area> FULL=1`.
- **The flags stay byte for byte what CI passes today**, environment included, so `main`'s cached results keep replaying on a PR.

`test-desktop-host-release` runs `cargo build --release` and `cargo test --release` for `desktop-host-test-release`. `test-desktop-sandbox` runs the sandbox tests `desktop-apparmor-check` runs before its install.

### Builds CI checks

`build-web` and `build-desktop-webview` run `pnpm install` and `pnpm build`. `build-dashboard-ui` depends on `build-web`. CI's two build jobs call them.

### The host's stub sidecar

Five jobs stub the sidecar binary with `.github/actions/stub-sidecar` rather than build it: `desktop-host-vet`, `desktop-host-test`, `desktop-host-test-release`, `coverage-desktop.yml`'s `desktop-host-coverage` and `codeql.yml`'s Rust analysis. The stub's script moves into `apps/desktop/scripts/stub-sidecar.sh`, and the action stays as a thin wrapper over it, so CodeQL and each job not yet moved keep working. `vet-desktop-host`, `test-desktop-host`, `test-desktop-host-release` and `profile-desktop-host` depend on `build-desktop-sidecar-for-host`, which runs the stub script instead of the build under `SIDECAR=stub`. A local run builds the real sidecar, as now. The `desktop-host` filter watches the script beside the action.

### Coverage

`profile-<area> OUT=<file>` writes a filtered profile: the area's tests under `-covermode=atomic -coverpkg=…`, the merge of its passes and `tools/coverignore`. `<area>` is each Codecov flag's component: `cli`, `libs`, `cluster-api`, `cluster-agent`, `web`, `desktop-sidecar`, `desktop-host` and `desktop-webview`. The logic moves out of the YAML into `scripts/cover-profile.sh`, which `scripts/cover-changed.sh` calls under `FULL=1` instead of keeping its own copy. Its scoped run keeps its narrower `-coverpkg`.

**A profile is either the whole suite or one CI leg**, and the caller says which:

- **Without `LEG`** it is the whole suite on this host: every package, and for the sidecar the `-tags debug` pass too. `cover-<area> FULL=1` asks for this, so a developer on macOS who changes a platform-independent package still runs its tests.
- **With `LEG=<goos>`** it is that CI matrix leg: CI combines its legs into one result. The sidecar's `darwin` and `windows` legs run only the packages whose files differ from Linux, and only its `linux` leg runs the debug pass. `LEG` must name this host's `GOOS`. Each `coverage-*.yml` passes `LEG=${{ matrix.goos }}`.

`scripts/cover-profile.sh` joins the path-filter key of each area whose coverage job calls it.

### Stress

`stress-<area>` runs `scripts/stress.sh <area>`: the `go test -cpu -shuffle=on -count -timeout 90m -json` pipeline, the per-package log through `jq`, and `scripts/stress.go`'s report. It reads `CPU`, `COUNT`, `RACE` and `STRESS_ID` from the environment, as the workflows set them. `<area>` is `cli`, `libs`, `cluster-api` and `desktop-sidecar`.

**A failing test still fails the job, after the report.** The workflows' `shell: bash` sets `pipefail`, so `go test`'s status survives the `tee` and `jq` after it. `scripts/stress.sh` is a bash script that sets `-o pipefail` itself, keeps `go test`'s status, writes `stress/stress.json` and runs the report, then exits with that status. The upload and `report-stress.yml` read `stress/` as now.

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
| `desktop-apparmor-check`'s `test "$(sysctl -n kernel.apparmor_restrict_unprivileged_userns)" = 1` | asserts the stock runner restricts user namespaces, which the job exists to test under |
| `go run scripts/restore-mtime.go` | rewrites every file's mtime: setup for CI's test cache, harmful in a working tree |
| `coveragegate` in each `coverage-*.yml` | reads Codecov's API for this run |
| `cli-alpine`'s cross build and `serve --test` | runs inside an Alpine container per arch |
| `desktop-apparmor-check`'s install and `check-sandbox-chain.sh` | installs into `/usr` as root on a stock runner |
| the image smoke tests (`docker run … --help`) | run the image the job just built |
| installing a tool (`apt-get`, `brew`, `npm install -g bats`) | setup, not a check |

### The lint

`tools/cisteps`, beside `tools/cicallers`, checks every `run:` step in a `ci-*.yml`, `coverage-*.yml` or `stress-*.yml`. A step passes when each line of its script is a `make` command, after any `VAR=value` assignments, or when the step carries a `ci-inline` marker with a reason. A plan job's `run: true` is the one other step that passes. The lint does not try to recognize a check: every other step needs `make` or a reason, so `sh scripts/…`, `test -z "$(gofmt -l …)"` and an install step all need one. `make lint-repo-yaml` runs it.

### Runners

- **macOS ships GNU make 3.81.** Every target CI calls there stays within it: no `.ONESHELL`, `$(file …)`, `!=` or `::=`. The Makefile uses none today.
- **Windows runs `make` through Git Bash.** Task 1 confirms GNU make is on the Windows images CI uses, and `setup-environment` installs it where it is not. Every target CI calls there stays POSIX-shell clean.

## Tasks

Each task is a PR into `wip/ci-checks-through-make`. Status: Planned.

Each task that moves a command updates the path-filter keys of the jobs that now call a new script, and checks which jobs a PR changing only that script selects.

1. **Switches and parts.** `GO_BUILDS` as a make variable with `host` and `all`, the `check-ci-full` guard for it, `vet-go` over `go-vet.sh`, the `govet-` and `staticcheck-` parts of every Go area, the plain-test rule and the build step in `test-<area> FULL=1`, `--frozen-lockfile` in the targets CI calls. `scripts/go-vet.sh` joins the `go-common` key, since the workspace modules' vet now calls it. Make on the Windows runners. Fix the drift in the table above. No workflow changes yet.
2. **desktop.** `ci-desktop.yml` calls make for every check: the parts, `SIDECAR=stub` over `stub-sidecar.sh` with the action as its wrapper, `test-desktop-host-release`, `test-desktop-sandbox`, `build-desktop-webview`. The `desktop-host` key watches `stub-sidecar.sh`. The sidecar guide's note on CI's builds names `GO_BUILDS=all`.
3. **cli, libs, cluster.** `ci-cli.yml`, `ci-libs.yml` and `ci-cluster.yml`, the 386 jobs included.
4. **web and repo.** `ci-web.yml` with `build-web`; `ci-repo.yml` with `lint-tools`, `vet-tools`, `test-tools` and `lint-repo-md` in place of `lychee-action`.
5. **Coverage.** `scripts/cover-profile.sh` with its two forms, `profile-<area>`, every `coverage-*.yml` and the stubbed host coverage job, `cover-changed.sh` over the same script, and the script in each coverage job's key. Run both forms on macOS or Windows.
6. **Stress.** `scripts/stress.sh`, `stress-<area>`, every `stress-*.yml`. A deliberately failing run on a dispatch.
7. **The lint.** `tools/cisteps`, the `ci-inline` markers, and `lint-repo-yaml` running it.

Tasks 3 and 4 need only task 1. Tasks 5 and 6 need task 1. Task 7 needs every other task.

## Acceptance

- `make lint-repo-yaml` passes. `tools/cisteps`' tests fail each of these lines, taken from today's workflows, in a step with no marker or with `# ci-inline:` and no reason: `go test ./...`, `sh scripts/check-license-headers.sh cli dashboard`, `test -z "$(gofmt -l cli dashboard)"` and `test "$(sysctl -n kernel.apparmor_restrict_unprivileged_userns)" = 1`. They pass `KIND_NODE_IMAGE=… make test-e2e FULL=1` and `run: true`.
- Each check step in the three families of workflows is `make <target> …` or carries a marker with a reason.
- `make vet-cli FULL=1` vets this platform; `make vet-cli FULL=1 GO_BUILDS=all` vets Linux and Windows and runs staticcheck with U1000; `CI=true make govet-cli` fails and names `GO_BUILDS=all`.
- `make test-libs FULL=1` with `GOARCH=386` runs `go test ./libs/go-common/...`, and on `linux/amd64` `go test -race ./libs/go-common/...`.
- `make test-desktop-sidecar FULL=1` runs `go test ./...` on windows/arm64, and elsewhere `GORACE=atexit_sleep_ms=0 SSH_AUTH_SOCK= go test -race -short -gcflags='modernc.org/...=-d=checkptr=0' -gcflags='modernc.org/sqlite/lib=-race=false' ./...`.
- A CI job's step, run locally under the same `GOOS`, `GOARCH` and switches, runs the same commands with the same flags.
- On macOS, `make cover-desktop FULL=1` runs every sidecar package and the debug pass; `make profile-desktop-sidecar LEG=darwin OUT=…` runs only the packages that split by OS, with no debug pass. Both checked on macOS or Windows, not only Linux.
- On Linux, `make profile-desktop-sidecar LEG=linux OUT=…` writes the profile `coverage-desktop.yml`'s Linux leg uploads for the same tree.
- A dispatch of a `stress-*.yml` with a deliberately failing test exits nonzero and still uploads the `stress/` artifact `report-stress.yml` reads.
- A PR changing only `scripts/cover-profile.sh` selects every coverage job that calls it; one changing only `scripts/go-vet.sh` selects the vet jobs of `cli`, `libs`, `cluster-api` and `desktop-sidecar`; one changing only `apps/desktop/scripts/stub-sidecar.sh` selects the desktop host's jobs.

After `wip/ci-checks-through-make` lands on `main`, and not before, check the cache: on the first `main` run, then a PR after it, the PR's test steps print `(cached)` for an unchanged package.

## When it lands

- **Root `CLAUDE.md`, *Checks***: name `GO_BUILDS` beside `FULL=1`, the parts, and that CI calls each target; drop "no target runs `vite build`". Its *Go modules → Checks* says `vet-<area>` vets this platform unless `GO_BUILDS=all`.
- **`.github/CLAUDE.md`**: a check step is `run: make <target>`; an inline one carries `ci-inline`; `tools/cisteps` enforces it.
- **`apps/desktop/sidecar/CLAUDE.md`**: CI's builds are `make vet-desktop FULL=1 GO_BUILDS=all`.
- **Each area's `CLAUDE.md` and `README.md` `## Checks`**: the parts and `profile-<area>`, where they list targets.
- **ADR**: run every CI check through a make target, and pass the platform switch explicitly. It extends the ADR on running each area's checks locally with CI as the backstop.
