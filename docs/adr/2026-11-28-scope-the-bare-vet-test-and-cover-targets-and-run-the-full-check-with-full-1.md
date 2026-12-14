---
title: Scope the bare vet, test and cover targets, and run the full check with FULL=1
date: 2026-11-28
scope: repo
status: Accepted
---

# Scope the bare vet, test and cover targets, and run the full check with FULL=1

## Context

"Scope local test and vet runs to what a change reaches" added `make vet-<area>-changed` and `test-<area>-changed` as the local check before a push, and kept the full checks under the shorter `vet-<area>` and `test-<area>`. Coverage worked the other way round: `cover-<area>-changed` was scoped, and `FULL=1` ran every test.

Agents picked the short name. In the sessions counted for "Hold agents to the -changed targets with a hook", `vet-desktop` ran in 8 and `vet-desktop-changed` in 4. That ADR added a `PreToolUse` hook that refuses the full desktop targets and `test-e2e`, with `CHECKS=full` as the override. The hook was needed only because the short name was the wrong one to run.

No workflow ran a `vet-`, `test-` or `cover-` target except `ci-e2e.yml`, which ran `make test-e2e`. The others call `go`, `cargo` and `pnpm` in steps of their own.

## Decision

`make vet-<area>`, `test-<area>` and `cover-<area>` check what the change reaches, for every area: they run `scripts/vet-changed.sh`, `test-changed.sh` and `cover-changed.sh`. `FULL=1` runs the whole area instead, as CI does: staticcheck, the Local Server's other build tags and its deps check, every test suite, and for cover every suite of the area even when no line changed. The `-changed` names are gone. The desktop's `-host` and `-webview` parts and the Local Server's targets follow the same rule, and the scripts take each part as an area. `lint-<area>` has no scoped form and stays full.

Since the bare target is now the one people run, a scoped run must not pass by mistake. `go_scope` in `scripts/lib/changed.sh` fails when `go` fails, rather than reading the failure as a change that reaches nothing. It runs `go` only when a file other than Markdown changed in the module's workspace, so a change elsewhere needs no Go. A change to `go.work`, `go.work.sum` or any workspace module's `go.mod` or `go.sum` runs every workspace module whole, since the workspace shares one build list. The scoped TypeScript checks run `pnpm install` first, as the full ones do, and a lockfile change runs `tsc`. The host parts build the Local Server as one make prerequisite, so `make -j vet-desktop test-desktop` builds it once. Without `FULL=1`, that prerequisite builds only when the change reaches the host, so a webview change needs neither Go nor Rust.

`make test-e2e` has no scoped form either. Without `FULL=1` it prints that it skipped the suite; with it, it builds the images and runs the suite.

Every workflow passes `FULL=1` to the targets it runs. Under `CI=true`, which GitHub Actions sets on every runner, each scoped target fails without it: a make prerequisite, `check-ci-full`, compares the `FULL` make sees. A local run never sets `CI`, so it is unchanged.

`FULL=1` is the one switch. The `PreToolUse` hook that refused the full targets, `scripts/check-make-target-hook.sh`, is removed, and so is its `CHECKS=full` override. A full run now takes `FULL=1` typed on purpose, which is the intent `CHECKS=full` stood for. The guides say to run one only to reproduce a CI failure. A `FULL=1` run of a desktop part, `test-e2e` or a cover target prints the check to run before a push.

This supersedes "Hold agents to the -changed targets with a hook": the hook is gone. It amends "Scope local test and vet runs to what a change reaches" where that ADR keeps the full checks under the bare names and names the `-changed` targets; how the scripts scope a change stands.

## Alternatives considered

- **Keep the `-changed` names and the hook.** The hook holds agents in Claude Code alone, and only for the desktop and e2e. Everyone else still meets the full check under the short name.
- **Default to the full check under `CI=true`.** A workflow could not forget `FULL=1`, but a local run would then differ from CI's, which reproducing a failure depends on.
- **Name both forms, as `vet-<area>-all` and `vet-<area>-changed`.** Explicit, but every name is longer, and nothing says which one to run before a push.
- **Keep the hook, refusing `FULL=1` on the slow targets, with `CHECKS=full` as its override.** It guards against an agent adding `FULL=1` by habit, but there is no sign of that, and it needs two switches for one decision: `FULL=1` to run the full check and `CHECKS=full` to get past the hook.
- **Keep the hook, asking a person to approve each `FULL=1` run.** One switch, but an unattended session has no one to answer, and an agent reproducing a CI failure would stall.
- **Lint each workflow's `run:` scripts for a make run without `FULL=1`.** It fails before the job runs, even on a job a pull request's path filters skip. But it must read YAML scalars and shell as bash and make do: folded blocks, quoted escapes, subshells, `unset`, `if` bodies, redirections, `:=` and `+=`. Each review found forms a hand-written parser read wrongly, and a miss passed in silence. The guard reads the value make itself sees.

## Consequences

- One rule for vet, test and cover: the bare target is the check before a push, and `FULL=1` is CI's.
- `make test-cli` on a clean branch runs nothing and says what it skipped. Anyone used to the old meaning gets a fast pass, not the full check; the release notes say so.
- A workflow that calls one of these targets without `FULL=1` fails when the job runs. A job that a pull request's path filters skip fails only on `main`.
- A dependency bump in any workspace module runs every workspace module's tests, scoped or not.
- A new area's vet, test or cover target, or a new desktop part, adds a case to the scripts and their bats files, and the target to `SCOPED_CHECKS` in the Makefile.
- `make cover-libs FULL=1` and the like run the area's suites even on a clean branch, so a full cover run costs what CI's does.
- Nothing stops an agent from running a full desktop check before a push, which takes minutes warm and far longer cold. The guides and the Makefile's note are the only advice against it.

## Revisit when

Agents add `FULL=1` to the desktop checks or `test-e2e` before a push by habit: then a hook that refuses it, with its own override, earns its place again. Or a local tool sets `CI=true`, which fails its scoped runs.
