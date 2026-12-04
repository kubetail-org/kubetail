---
title: Run the build checks daily
date: 2026-12-04
scope: repo
status: Accepted
---

# Run the build checks daily

## Context

`check-builds.yml` calls each `check-builds-<component>.yml` on every push to `main`, under `ci.yml`'s concurrency rule: one run runs and one waits ([call the package workflows from packages.yml with a concurrency group](2026-12-04-call-the-package-workflows-from-packages-yml-with-a-concurrency-group.md)). The rule was chosen so that a release gate could find a verdict for the tagged commit.

That gate is gone. The `release-desktop` skill shows the latest run on `main` and the releaser decides ([let the releaser judge the desktop's Linux packages before tagging](2026-12-04-let-the-releaser-judge-the-desktops-linux-packages-before-tagging.md)). No release waits on a run.

`check-builds-desktop.yml` takes 20 to 45 minutes on a dozen runners. Docker images, Homebrew and the CLI's packages are next, each a workflow of its own, so the cost grows with each push and with each target. A run per push now buys one thing: it names the commit that broke a build. Issue #1998.

## Decision

`check-builds.yml` runs daily, at 01:37 UTC, and on dispatch, with no `push` trigger. It takes the shape of `check-channels.yml`: one concurrency group, `check-builds`, and a Plan job every caller job needs, which skips a fork's scheduled run. A run that starts while another runs waits for it rather than cancelling it.

Each `check-builds-<component>.yml` keeps `workflow_call` and `workflow_dispatch`, and still files an issue when it fails on `main`. A dispatch runs one component alone, on any commit. The caller's Plan is the one that checks the repository, so a component's workflow does not repeat it.

## Alternatives considered

- **Keep a run per push.** It names the breaking commit, and pays for a full run per burst of pushes, more with each target.
- **Run on a push that touches a component's paths.** It cuts the runs, but a build also breaks without a change of ours: a distro image moves, a mirror drops a package. Only a schedule catches those, and the path filters would have to track every file a build reads.
- **Run weekly, as `riscv64.yml` does.** Cheaper still, but a breakage could sit a week, and the latest result the releaser sees could be days older than HEAD.

## Consequences

- A breakage on `main` shows up up to a day after it lands.
- A failure narrows the cause to a day's commits, not one; the failure issue links the run, and the reader bisects that range.
- The release skill's latest run is usually from the night before. HEAD's commit has a run only when someone dispatched one.
- The cost is one run a day per target, whatever the push rate.
- Runs made before the rename to `check-builds.yml` sit under the old file name, so the skill finds none until the first scheduled or dispatched run.

## Revisit when

A release starts to wait on these runs again, or a day's commits grow too many to bisect a failure.
