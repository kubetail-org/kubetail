---
title: Keep recipe logic in scripts, and call CI-only scripts directly
date: 2026-11-29
scope: repo
status: Accepted
---

# Keep recipe logic in scripts, and call CI-only scripts directly

Amends [Run every CI check through a make target](2026-11-29-run-every-ci-check-through-a-make-target.md): its coverage and stress steps, and where a target's logic lives.

## Context

Once CI called a make target for every check, the Makefile carried logic that make handles badly. `test-<area> FULL=1` ran its race pass behind a `race-supported` shell case over `go env`. `test-desktop-sidecar FULL=1` chose between the race and the plain pass the same way. `build-desktop-sidecar-for-host` found the Rust host triple, added `.exe` on Windows, kept CI's empty stub and checked whether the change reached the host, all in one recipe. A `replay` macro built each replay line from make functions.

The review of #1715 found a bug in that shape: the shared sidecar prerequisite took a target-specific variable from whichever goal reached it first, and could skip a build that `test-desktop-host-release` needed. The fix read `MAKECMDGOALS`. None of this logic could be tested with bats, and each piece had to stay within GNU make 3.81 and run under Git Bash.

Two families, `profile-<area>` and `stress-<area>`, were one-line wrappers that no one ran by hand: each needed a variable only CI sets, `OUT` or `STRESS_ID`. `profile-desktop-host` was the reason for `MAKECMDGOALS`. Issue #1716.

## Decision

Make holds what a developer runs, and CI shares those targets. A target's logic beyond a command or two lives in a script under `scripts/` with a bats file beside it. A command only CI runs is a script that CI calls directly.

- **`scripts/go-test.sh <module>...`** builds, then runs the plain and the race pass, skipping the race pass on 386 and windows/arm64. `go-test.sh apps/desktop/sidecar` runs the sidecar's build and its race or plain pass, and prints its own replay line.
- **`scripts/build-sidecar-for-host.sh always|reached`** holds the reach check, the triple, the stub check and the build. `vet-desktop-host` and `test-desktop-host` share one prerequisite that passes `always` under `FULL=1` and `reached` without it; `test-desktop-host-release` and `scripts/cover-profile.sh desktop-host` pass `always` themselves.
- **The coverage and stress steps run `bash scripts/cover-profile.sh <area> <out> [leg]` and `bash scripts/stress.sh <area>`**, and the `profile-` and `stress-` targets are gone. `stress.sh` prints its own replay line, with each value quoted.
- **`tools/cisteps` accepts a `bash scripts/<name>.sh …` line** as well as a `make` line, each after any `VAR=value` and chained to nothing.

## Alternatives considered

- **Keep the logic in recipes and test it with `make -n`.** `make -n` prints a recipe, but cannot run its branches against a stubbed `go env` or a stub binary, and the make 3.81 limits on the logic stay.
- **Keep `profile-` and `stress-<area>` as targets over the scripts.** They are a second name for a command no developer runs, and `profile-desktop-host` alone made the sidecar prerequisite read the goals.
- **Replace make with another task runner.** It would move every target and the guides that name them, for a problem a script per piece of logic solves.

## Consequences

- Each piece of logic a target or CI step runs has a bats test, and runs in bash on every OS, free of make's quirks.
- A CI step runs make or a script, and either line pasted into a terminal set up as the runner is reproduces it.
- `make test-desktop-host test-desktop-host-release` builds the sidecar twice, once for each, and under `-j` the two builds can overlap. Go's build cache makes the second quick; run the release target on its own, as CI does.
- A new check that a developer runs is still a make target; a new CI-only command is a script, with no target.

## Revisit when

A script grows into a second Makefile, coordinating targets of its own.
