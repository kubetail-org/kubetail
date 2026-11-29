# Run every CI check through a make target

Answers #1630. Built on `1630-run-every-ci-check-through-a-make-target`; the PR that lands it on `main` deletes this spec.

## Goal

Every step in `ci-*.yml`, `coverage-*.yml` and `stress-*.yml` that runs a check is `run: make <target> …`. The Makefile is then the one record of what CI checks, and a CI step's command, pasted into a terminal on a machine set up as the runner is, reproduces its failure.

Today about 65 steps run a check command inline, about 30 call a script and 7 call `make`. The inline copies have already drifted from the targets:

| CI runs | make runs |
|---|---|
| `cargo clippy --all --all-targets` (`desktop-host-vet`) | `cargo clippy --all-targets` (`vet-desktop-host`) |
| `cargo fmt --all -- --check` (`desktop-host-lint`) | `cargo fmt --check` (`lint-desktop-host`) |
| `gofmt -l apps/desktop/sidecar apps/desktop/scripts` | `gofmt -l apps/desktop/sidecar` |
| `go vet` under `GOOS=windows`, and staticcheck with U1000 | neither |
| `cargo build --locked` before `cargo test` (`rust-test`) | `cargo test` alone |
| `pnpm build` (`typescript-build`, `desktop-webview-build`) | no target |

## Design

### What moves and what stays

A check moves into the Makefile: its command, its flags, its environment (`GORACE`, `SSH_AUTH_SOCK=`, `CGO_ENABLED=0`) and the tool setup it needs (`rustup component add`, `pnpm install`). How CI runs it stays in YAML: matrices, runners, path filters, caches, timeouts, job names, artifact and Codecov uploads, CodeQL.

**A target CI calls runs `pnpm install --frozen-lockfile`.** pnpm freezes the lockfile under `CI=true` on its own, so without the flag a pasted command could resolve a stale lockfile locally that CI rejects.

**Each command's path filter moves with it.** `.github/ci-config/path-filters.yml` selects a job by the files it runs. `Makefile` is in `shared` and runs every area. A script a target starts to call joins the key of each job that calls it, in the task that moves the command.

**`FULL=1` is the one switch, and it means one thing**: the whole area, on this platform. The platform is Go's `GOOS` and `GOARCH`, so a caller picks another by setting them: `GOOS=windows make vet-cli FULL=1`. Every CI step passes `FULL=1` to a scoped target, and `check-ci-full` is unchanged.

### Vet and staticcheck

CI runs `go vet` with the `go fix` check, and staticcheck, in separate jobs: staticcheck has a cache of its own and is the slow one. Each job calls one target:

| Target | Runs |
|---|---|
| `vet-<area> FULL=1` | `go vet` and the `go fix` check, on this platform; for `desktop-sidecar`, each set of tags and `check-sidecar-deps.sh` too |
| `staticcheck-<area>` | staticcheck with U1000 on, over every build `scripts/go-builds.sh` lists, reading `STATICCHECK_CACHE` |

`<area>` is `cli`, `libs`, `cluster-api` and `desktop-sidecar`.

**CI's vet job is a matrix with one leg per platform**, each on a Linux runner with `GOOS` and `GOARCH` set: `linux` and `windows` for the workspace areas, and `linux/amd64`, `linux/arm64`, `darwin/amd64` and `windows/amd64` for the sidecar. The matrix lists the platforms of `scripts/go-builds.sh`; a comment on each says to keep them in step.

**`check-sidecar-deps.sh` checks this platform alone**, the `GOOS` and `GOARCH` it runs under, so each leg reports its own platform's dependencies. It fails when its `go list` fails, so a short dependency list cannot pass.

**`staticcheck-<area>` is new, and takes staticcheck out of `vet-<area>`.** It takes no `FULL` and no platform: U1000 reports code as unused only when every build agrees, so it needs them all in one run.

`lint-<area>` stays one target. CI's lint jobs run its three checks as three steps today; they become one step, and the log still names the failing command.

### Tests

`test-<area> FULL=1` holds the area's one copy of its test flags, and CI's test job calls it on every leg:

- **It builds before it tests** (`go build`, `cargo build --locked`), as CI's jobs do.
- **A workspace area runs the plain `go test`, then `go test -race`**, as CI's two steps do today. It skips the race pass where the race detector is missing: `GOARCH=386` and `windows/arm64`, read from `go env`.
- **The sidecar runs one or the other**: its race command, or `go test ./...` where the race detector is missing, with no `-short` and no `-gcflags`.
- **CI's test steps per job become one**, and `cli-test-386` and `libs-test-386` become `GOARCH=386 make test-<area> FULL=1`.
- **The flags stay byte for byte what CI passes today**, environment included, so `main`'s cached results keep replaying on a PR.

`test-desktop-host-release` runs `cargo build --release` and `cargo test --release` for `desktop-host-test-release`. `test-desktop-sandbox` runs the sandbox tests `desktop-apparmor-check` runs before its install.

**A target prints its resolved command first when a variable selects or hardens its tests**, so the log line replays the job: `make test-e2e FULL=1 KIND_NODE_IMAGE=…` on the Kubernetes 1.21 leg, and `KUBETAIL_REQUIRE_SANDBOX=1 KUBETAIL_TEST_AZ=… make test-desktop-sidecar FULL=1` with each variable `setup-environment` set. Without the first a missing sandbox skips its tests instead of failing them; without the second the Azure tests skip. `KIND_NODE_IMAGE` takes effect only when `e2e/scripts/up.sh` creates the cluster, so the e2e replay starts with no `kubetail-e2e` cluster.

### The host's stub sidecar

CI's host jobs keep `.github/actions/stub-sidecar` as setup: it creates an empty file where `tauri-build` looks for the sidecar. `build-desktop-sidecar-for-host` skips when that file exists and is empty, so a CI step builds no sidecar and a local run builds the real one, as now.

`test-desktop-host-release` and `profile-desktop-host` depend on it too. They have no scoped form, so for them it builds whenever there is no stub: otherwise a clean checkout with no host diff would reach `tauri-build` with no binary.

### Coverage

`profile-<area> OUT=<file>` writes the file the area's coverage job uploads: a Go profile or a Rust LCOV file through `tools/coverignore`, or Vitest's LCOV output. `<area>` is each Codecov flag's component: `cli`, `libs`, `cluster-api`, `cluster-agent`, `web`, `desktop-sidecar`, `desktop-host` and `desktop-webview`. The logic moves out of the YAML into `scripts/cover-profile.sh`, and `scripts/cover-changed.sh` calls `make profile-<area>` under `FULL=1` instead of keeping its own copy, so the host's sidecar prerequisite applies on both paths. Its scoped run keeps its narrower `-coverpkg`.

A profile is the area's whole suite on this host, and each leg of a CI matrix runs it. **`profile-desktop-sidecar` alone also takes `LEG=<goos>`**, since CI splits the sidecar's suite across its legs: the `darwin` and `windows` legs run only the packages whose files differ from Linux, and only the `linux` leg runs the `-tags debug` pass. `LEG` must name this host's `GOOS`. Without it the sidecar's profile is every package and the debug pass, which is what `cover-desktop FULL=1` asks for.

### Stress

`stress-<area>` runs `scripts/stress.sh <area>`: the `go test` pipeline, the per-package log and `scripts/stress.go`'s report, as the workflows run them today. It reads `CPU`, `COUNT`, `RACE` and `STRESS_ID` from the environment. It prints its resolved command first, as the test targets do: `make stress-<area> CPU=… COUNT=… RACE=… STRESS_ID=…`. A failing test fails the job after the report is written. `<area>` is `cli`, `libs`, `cluster-api` and `desktop-sidecar`.

### Steps that stay inline

Each carries a marker comment on the line above its `- name:`: `# ci-inline: <reason>`. A marker without a reason exempts nothing.

| Step | Reason |
|---|---|
| `desktop-apparmor-check`'s `test "$(sysctl -n kernel.apparmor_restrict_unprivileged_userns)" = 1` | asserts the stock runner restricts user namespaces, which the job exists to test under |
| `go run scripts/restore-mtime.go` | rewrites every file's mtime: setup for CI's test cache, harmful in a working tree |
| `coveragegate` in each `coverage-*.yml` | reads Codecov's API for this run |
| `cli-alpine`'s `serve --test` | runs inside an Alpine container per arch |
| `desktop-apparmor-check`'s install and `check-sandbox-chain.sh` | installs into `/usr` as root on a stock runner |
| the image smoke tests (`docker run … --help`) | run the image the job just built |
| the five system package installs (shellcheck, Bats on each OS, the sandbox's build tools) | setup, not a check |

### The lint

`tools/cisteps`, beside `tools/cicallers`, checks every `run:` step in a `ci-*.yml`, `coverage-*.yml` or `stress-*.yml`. A step passes when each line of its script is a `make` command, after any `VAR=value` assignments, or when the step carries a `ci-inline` marker with a reason. A plan job's `run: true` is the one other step that passes. A line that chains another command to `make` fails. The lint does not try to recognize a check: every other step needs `make` or a reason. `make lint-repo-yaml` runs it.

### Runners

- **macOS ships GNU make 3.81.** Every target CI calls there stays within it: no `.ONESHELL`, `$(file …)`, `!=` or `::=`.
- **Windows runs `make` through Git Bash.** Task 1 confirms GNU make is on the Windows images CI uses, and `setup-environment` installs it where it is not. `shell-test` goes from checkout straight to installing Bats, so if make needs installing it calls `setup-environment` too. Every target CI calls there stays POSIX-shell clean.

## Tasks

Each task is a commit or more on this branch. Status: Planned.

1. **Vet and tests.** `staticcheck-<area>` for every Go area, and `vet-<area> FULL=1` without staticcheck. The build step, the plain and race passes and the printed command in `test-<area> FULL=1`. `--frozen-lockfile` in the targets CI calls. Make on the Windows runners. Fix the drift in the table above. No workflow changes yet.
2. **desktop** (needs 1). `ci-desktop.yml` calls make for every check: the vet matrix with `check-sidecar-deps.sh` on this platform, `staticcheck-desktop-sidecar`, `test-desktop-host-release`, `test-desktop-sandbox`, and new `build-desktop-webview` (`pnpm install` and `pnpm build`). The host prerequisite skips on the stub.
3. **cli, libs, cluster** (needs 1). `ci-cli.yml`, `ci-libs.yml` and `ci-cluster.yml`, the vet matrices and the 386 jobs included. `cli-alpine`'s build step, which runs on the Ubuntu host, calls new `build-cli` under the leg's `GOARCH` and `GOARM`: the CLI alone, without building the UI.
4. **web and repo** (needs 1). `ci-web.yml` calls new `build-web`, which `build-dashboard-ui` then depends on. In `ci-repo.yml`:
   - `markdown-lint` calls `make lint-repo-md`, and `lychee-action` and its `git ls-files` step go.
   - `python-lint` calls `make lint-e2e`.
   - `tools-test` calls new `lint-tools`, `vet-tools` and `test-tools`, which take over `tools/` and `scripts/stress.go` from the inline commands and from `test-repo`. `lint-repo` keeps calling `lint-tools` for the license headers.
   - `shell-test` calls `make test-repo FULL=1`, which is then `bats scripts/` alone.
5. **Coverage** (needs 1, 2). `scripts/cover-profile.sh`, `profile-<area>`, every `coverage-*.yml`, and `cover-changed.sh` over the same script. Run the sidecar's profile with and without `LEG` on macOS or Windows.
6. **Stress** (needs 1). `scripts/stress.sh`, `stress-<area>` and every `stress-*.yml`. A deliberately failing run on a dispatch in a fork, since `report-stress.yml` opens and comments on issues.
7. **The lint** (needs 1–6). `tools/cisteps`, the `ci-inline` markers, and `lint-repo-yaml` running it.

## Acceptance

- `make lint-repo-yaml` passes. `tools/cisteps`' tests fail each of these lines, taken from today's workflows, in a step with no marker or with `# ci-inline:` and no reason: `go test ./...`, `sh scripts/check-license-headers.sh cli dashboard`, `test -z "$(gofmt -l cli dashboard)"` and `test "$(sysctl -n kernel.apparmor_restrict_unprivileged_userns)" = 1`. They fail an unmarked `make lint-cli && go test ./...`. They pass `KIND_NODE_IMAGE=… make test-e2e FULL=1` and `run: true`.
- `make vet-cli` vets what the change reaches on this platform; `make vet-cli FULL=1` vets all of it on this platform, and under `GOOS=windows` vets Windows, with no staticcheck either way; `make staticcheck-cli` reports unused code.
- On `linux/amd64`, `make test-libs FULL=1` runs `go build`, `go test` and `go test -race` over `./libs/go-common/...`; with `GOARCH=386` it runs the first two alone.
- The Kubernetes 1.21 leg of `ci-e2e.yml` prints `make test-e2e FULL=1 KIND_NODE_IMAGE=kindest/node:v1.21.14` first. Run with no `kubetail-e2e` cluster, that line creates one whose server version is 1.21.
- The sidecar's linux/amd64 test leg prints both `KUBETAIL_REQUIRE_SANDBOX=1` and `KUBETAIL_TEST_AZ=/opt/kubetail-az/bin/az` in its command. On a machine with no sandbox, that line fails the sandbox tests, where the bare target skips them.
- `GOOS=windows make vet-desktop-sidecar FULL=1` checks the Windows dependencies alone, and fails when `go list` does.
- A CI job's step, run locally under the same `GOOS` and `GOARCH`, runs the same commands with the same flags.
- With an empty file where `tauri-build` looks for the sidecar, `make test-desktop-host FULL=1` runs no Go build. On a clean checkout with no host diff, `make test-desktop-host-release` and `make cover-desktop FULL=1` each build the sidecar and pass `tauri-build`.
- On Linux, `make profile-desktop-sidecar LEG=linux OUT=…` writes the profile `coverage-desktop.yml`'s Linux leg uploads for the same tree.
- In a fork, a dispatch of a `stress-*.yml` with a deliberately failing test exits nonzero, still uploads the `stress/` artifact `report-stress.yml` reads, and its log's first line replays it with the same `CPU`, `COUNT`, `RACE` and `STRESS_ID`.
- A PR changing only `scripts/cover-profile.sh` selects every coverage job that calls it.

After this branch lands on `main`, and not before, check the cache: on the first `main` run, then a PR after it, the PR's test steps print `(cached)` for an unchanged package.

## When it lands

- **Root `CLAUDE.md`, *Checks***: name `staticcheck-<area>` and say that CI calls each target; drop "no target runs `vite build`". Its *Go modules → Checks* says `vet-<area> FULL=1` leaves staticcheck to `staticcheck-<area>`.
- **`.github/CLAUDE.md`**: a check step is `run: make <target>`; an inline one carries `ci-inline`; `tools/cisteps` enforces it.
- **`apps/desktop/sidecar/CLAUDE.md`**: CI's builds are `make vet-desktop-sidecar FULL=1` under each platform's `GOOS` and `GOARCH`, and `make staticcheck-desktop-sidecar`.
- **Each area's `CLAUDE.md` and `README.md` `## Checks`**: `staticcheck-<area>` and `profile-<area>`, where they list targets.
- **ADR**: run every CI check through a make target. It extends the ADR on running each area's checks locally with CI as the backstop.
