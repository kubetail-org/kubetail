---
title: Run every CI check through a make target
date: 2026-11-29
scope: repo
status: Accepted
amended_by: 2026-11-29-keep-recipe-logic-in-scripts-and-call-ci-only-scripts-directly.md
---

# Run every CI check through a make target

Extends [Run each area's own checks locally, with CI as the backstop](2026-11-19-run-each-areas-own-checks-locally-with-ci-as-the-backstop.md).

## Context

The make targets were the local record of each area's checks, and CI kept a second one. About 65 steps in `ci-*.yml`, `coverage-*.yml` and `stress-*.yml` ran a check inline, about 30 called a script and 7 called `make`. The copies had drifted: CI ran `cargo clippy --all --all-targets` where make ran `--all-targets`, gofmt over one more directory, `go vet` under `GOOS=windows` and staticcheck with U1000 where make ran neither, and `cargo build --locked` before `cargo test` where make ran the tests alone. `pnpm build` had no target at all. A CI failure could not be reproduced by pasting its command, and a fix to one copy left the other wrong. Issue #1630.

## Decision

Every step of those workflows that runs a check is `run: make <target> …`. A target holds the check's command, flags, environment and the tool setup it needs; the YAML keeps how CI runs it: matrices, runners, path filters, caches, timeouts and uploads. `tools/cisteps`, run by `make lint-repo-yaml`, fails a step whose script is anything but make commands, unless the step carries `# ci-inline: <reason>`.

- **`FULL=1` means the whole area on this platform**, and the platform is Go's `GOOS` and `GOARCH`. CI's vet jobs are a matrix of Linux legs, one per platform `scripts/go-builds.sh` lists, each running `make vet-<area> FULL=1` under its `GOOS` and `GOARCH`.
- **Staticcheck is a target of its own**, `staticcheck-<area>`, over every build at once: U1000 reports code as unused only when every build agrees, so it cannot run per platform.
- **`test-<area> FULL=1` builds, then tests** with CI's flags byte for byte, without and with the race detector where the platform has one, so `main`'s cached results replay on a pull request. A target a variable hardens prints the command that replays it first.
- **Coverage and stress move into scripts** that both CI and local runs call: `scripts/cover-profile.sh` behind `profile-<area>`, which `scripts/cover-changed.sh` runs under `FULL=1`, and `scripts/stress.sh` behind `stress-<area>`.
- **The few steps that stay inline say why**: an assertion about the runner, setup that would harm a working tree, a call to Codecov's API, a run inside a container or against the image the job built, an install as root, and system package installs.

## Alternatives considered

- **Keep the inline steps and diff them against the targets in a lint.** It would catch drift, not prevent it, and a check would still live in two places.
- **Call the scripts from CI directly, without make.** The scripts would be the one record, but the guides name make targets, and a target's environment and prerequisites (the host's sidecar, `pnpm install`) would move into every caller.
- **Recognize check commands in the lint** (`go test`, `cargo`, `pnpm`). A list of commands is never complete; requiring make or a reason for every step needs none.

## Consequences

- A CI step's command, pasted into a terminal set up as the runner is, reproduces its failure.
- `make test-<area> FULL=1` runs the plain and the race pass, so it takes longer locally than before.
- The Windows runners install GNU make, which their images lack, in `setup-environment`, and run it through Git Bash. Targets CI calls on macOS stay within make 3.81.
- A change to the Makefile runs every area's CI jobs, since `Makefile` is in the `shared` filter.
- A new check in CI is a new target, or a step with a reason.

## Revisit when

A check needs a runner feature no make target can reach, or the `ci-inline` steps grow into a second list of checks.
