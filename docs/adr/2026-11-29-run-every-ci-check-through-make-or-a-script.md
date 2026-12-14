---
title: Run every CI check through make or a script
date: 2026-11-29
scope: repo
status: Accepted
---

# Run every CI check through make or a script

Extends [Run each area's own checks locally, with CI as the backstop](2026-11-19-run-each-areas-own-checks-locally-with-ci-as-the-backstop.md).

## Context

The make targets were the local record of each area's checks, and CI kept a second one. About 65 steps in `ci-*.yml`, `coverage-*.yml` and `stress-*.yml` ran a check inline, about 30 called a script and 7 called `make`. The copies had drifted: CI ran `cargo clippy --all --all-targets` where make ran `--all-targets`, gofmt over one more directory, `go vet` under `GOOS=windows` and staticcheck with U1000 where make ran neither, and `cargo build --locked` before `cargo test` where make ran the tests alone. `pnpm build` had no target at all. A CI failure could not be reproduced by pasting its command, and a fix to one copy left the other wrong. Issue #1630.

Moving every check into make put logic into the Makefile that make handles badly: a race pass behind a shell case over `go env`, and a shared Local Server prerequisite that found the Rust host triple, kept CI's empty stub and checked whether the change reached the host. The prerequisite took a target-specific variable from whichever goal reached it first, and could skip a build `test-desktop-host-release` needed; the fix read `MAKECMDGOALS`. None of it could be tested with bats, and each piece had to stay within GNU make 3.81 and run under Git Bash. Coverage and stress targets were one-line wrappers that needed a variable only CI sets, and no one ran them by hand. Issue #1716.

## Decision

Make holds what a developer runs, and CI shares those targets. A command only CI runs is a script CI calls directly. Every step of those workflows that runs a check is `run: make <target> …` or `run: bash scripts/<name>.sh …`. A target holds the check's command, flags, environment and the tool setup it needs; the YAML keeps how CI runs it: matrices, runners, path filters, caches, timeouts and uploads. `tools/cisteps`, run by `make lint-repo-yaml`, fails a step whose script is anything but make or script commands, after any `VAR=value` and chained to nothing, unless the step carries `# ci-inline: <reason>`.

- **A target's logic beyond a command or two lives in a script under `scripts/`**, with a bats file beside it. Make coordinates targets; the script decides.
- **`FULL=1` means the whole area on this platform**, and the platform is Go's `GOOS` and `GOARCH`. CI's vet jobs are a matrix of Linux legs, one per platform `scripts/lib/go-builds.sh` lists, each running `make vet-<area> FULL=1` under its `GOOS` and `GOARCH`.
- **Staticcheck is a target of its own**, `staticcheck-<area>`, over every build at once: U1000 reports code as unused only when every build agrees, so it cannot run per platform.
- **`test-<area> FULL=1` builds, then tests** with CI's flags byte for byte, through `scripts/test-go.sh`: without and with the race detector where the platform has one, so `main`'s cached results replay on a pull request. A run a variable hardens prints the command that replays it first, each value quoted.
- **The host's Local Server is built by `scripts/build-desktop-server.sh always|reached`.** `vet-desktop-host` and `test-desktop-host` share one prerequisite that passes `always` under `FULL=1` and `reached` without it; `test-desktop-host-release` and the host's coverage pass `always` themselves.
- **Coverage and stress are scripts CI calls directly**: `scripts/cover-profile.sh <area> <out> [leg]`, which `scripts/cover-changed.sh` also runs under `FULL=1`, and `scripts/stress.sh <area>`. They have no make target.
- **The few steps that stay inline say why**: an assertion about the runner, setup that would harm a working tree, a call to Codecov's API, a run inside a container or against the image the job built, an install as root, and system package installs.

## Alternatives considered

- **Keep the inline steps and diff them against the targets in a lint.** It would catch drift, not prevent it, and a check would still live in two places.
- **Call scripts from CI for every check, without make.** The scripts would be the one record, but the guides name make targets, and a target's environment and prerequisites (the host's Local Server, `pnpm install`) would move into every caller.
- **Keep the logic in recipes and test it with `make -n`.** `make -n` prints a recipe, but cannot run its branches against a stubbed `go env` or a stub binary, and the make 3.81 limits on the logic stay.
- **Give the CI-only scripts make targets too.** They would be a second name for a command no developer runs, and a coverage target was what made the Local Server prerequisite read the goals.
- **Recognize check commands in the lint** (`go test`, `cargo`, `pnpm`). A list of commands is never complete; requiring make, a script or a reason for every step needs none.

## Consequences

- A CI step's command, pasted into a terminal set up as the runner is, reproduces its failure.
- Each piece of logic a target or CI step runs has a bats test, and runs in bash on every OS, free of make's quirks.
- `make test-<area> FULL=1` runs the plain and the race pass, so it takes longer locally than before.
- `make test-desktop-host test-desktop-host-release` builds the Local Server twice, once for each; Go's build cache makes the second quick. Under `-j` the two can run at once, so `apps/desktop/scripts/build-server.go` builds to a file that stays beside the binary, so Go skips an unchanged link, and publishes it by a copy renamed over the binary: a cargo build never reads half of one. Two builds that both relink can still interleave their writes to the kept file.
- The Windows runners install GNU make, which their images lack, in `setup-environment`, and run it through Git Bash. Targets CI calls on macOS stay within make 3.81.
- A change to the Makefile runs every area's CI jobs, since `Makefile` is in the `shared` filter.
- A new check a developer runs is a new target; a new CI-only command is a script, with no target; anything else is a step with a reason.

## Revisit when

A check needs a runner feature neither make nor a script can reach, the `ci-inline` steps grow into a second list of checks, or a script grows into a second Makefile, coordinating targets of its own.
