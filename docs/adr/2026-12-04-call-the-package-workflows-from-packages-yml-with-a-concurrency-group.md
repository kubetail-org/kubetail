---
title: Call the package workflows from packages.yml with a concurrency group
date: 2026-12-04
scope: repo
status: Superseded by [run-the-build-checks-daily](2026-12-04-run-the-build-checks-daily.md)
amended_by: 2026-12-04-let-the-releaser-judge-the-desktops-linux-packages-before-tagging.md
---

# Call the package workflows from packages.yml with a concurrency group

## Context

`packages-desktop.yml` builds Kubetail Desktop's `.deb`, `.rpm` and AUR packages on every push to `main`, installs them on a matrix of distros, runs the sandbox in VMs and builds from vendored source ([build and install the desktop's Linux packages on every push to main](2026-12-04-build-and-install-the-desktops-linux-packages-on-every-push-to-main.md)). `release-desktop.yml`'s Plan refused a tag unless a `packages-desktop.yml` run on the tagged commit had succeeded. So the workflow took no concurrency group: GitHub replaces a pending run in a group with a newer one, and a commit whose run was replaced could never be released.

The cost was a full run, about twenty minutes on a dozen runners, for every commit of a burst of pushes, all in parallel, mostly for commits no one tags. A `packages-cli.yml` was planned, which would copy the problem. Issue #1979.

## Decision

`packages.yml` runs on each push to `main` and on dispatch, and calls each `packages-<component>.yml`, as `ci.yml` calls the `ci-*.yml` files. It holds `ci.yml`'s concurrency rule: pushes to `main` share one group that never cancels a running run, so at most one run runs and one waits, and each dispatch has a group of its own. `packages-desktop.yml` is `on: workflow_call` and `workflow_dispatch`, with no group of its own. `tools/cicallers` fails when `packages.yml` misses a `packages-*.yml` beside it.

`release-desktop.yml`'s Plan runs `scripts/check-desktop-packages.sh` on the tagged commit. It passes when a `packages.yml` run on the commit has every `desktop / …` job successful or skipped, at least one successful, or when a dispatched `packages-desktop.yml` run on it succeeded. It judges a `packages.yml` run by its desktop jobs, not its conclusion, so another component's failure blocks no desktop release, and it matches them by the caller job's name, so a job renamed inside `packages-desktop.yml` still counts. It fails when a desktop job or a dispatched run failed, and waits while a run is in progress. When no run holds a verdict, because the commit's run was replaced or cancelled, it dispatches `packages-desktop.yml` on the tag, whose run reports the tagged commit as `head_sha`, and waits for it, within the step's 90-minute timeout.

## Alternatives considered

- **Keep no concurrency group.** The gate stays simple, and every push pays for a full run.
- **A concurrency group on `packages-desktop.yml` itself.** It would work for one component, and each new `packages-*.yml` would have to copy the rule.
- **Cancel the running run on a newer push.** Fewer runs still, but a steady stream of pushes would leave no commit with a finished run, and a release would always wait.
- **Fail Plan when the commit's run was replaced, and ask for a dispatch by hand.** One more manual step on every release cut from a commit in the middle of a burst.
- **Gate on the `packages.yml` run's conclusion.** A failing CLI package would block a desktop release.

## Consequences

- A burst of pushes to `main` runs at most two package runs at once, one running and one waiting.
- Tagging a commit whose run was replaced costs a release one full `packages-desktop.yml` run, about twenty minutes, before any signing.
- `release-desktop.yml`'s Plan needs `actions: write` to dispatch.
- The caller job in `packages.yml` must stay named `desktop`: the gate reads its job names.
- A `packages-cli.yml`, and a gate on it in `release-cli.yml`, follow the same pattern.

## Revisit when

A release cannot wait for a run, or the package runs grow long enough that the waiting run itself becomes the bottleneck.
