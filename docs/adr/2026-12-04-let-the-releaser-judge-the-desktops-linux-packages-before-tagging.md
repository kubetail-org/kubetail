---
title: Let the releaser judge the desktop's Linux packages before tagging
date: 2026-12-04
scope: repo
status: Accepted
amended_by: 2026-12-04-run-the-build-checks-daily.md
---

# Let the releaser judge the desktop's Linux packages before tagging

## Context

`packages.yml` calls `packages-desktop.yml` on each push to `main`, in a concurrency group where a newer push replaces the run still waiting ([call the package workflows from packages.yml with a concurrency group](2026-12-04-call-the-package-workflows-from-packages-yml-with-a-concurrency-group.md)). `release-desktop.yml`'s Plan refused a tag push unless the desktop's Linux packages had passed on the tagged commit. Since a commit's run could be replaced, the gate, `scripts/check-desktop-packages.sh`, had to search for a verdict, dispatch `packages-desktop.yml` on the tag when there was none, and wait up to 90 minutes.

That cost a polling script and its bats file, `actions: write` on Plan, a full runner for Plan where `ubuntu-slim` would do, and a coupling to the caller job's name `desktop` in `packages.yml`. A planned `packages-cli.yml` would copy the pattern into `release-cli.yml`.

A person already cuts every release with the `release-desktop` skill from `{upstream}/main` and publishes the draft by hand. Pull requests work the same way: CI reports, and the reviewer reads the checks before merging ([report CI and coverage without requiring them to merge](2026-11-19-report-ci-and-coverage-without-requiring-them-to-merge.md)). Issue #1988.

## Decision

No workflow gates a desktop release on the Linux packages. Before tagging, the `release-desktop` skill shows the result of the `desktop / …` jobs in the latest `packages.yml` run on `main`, and in HEAD's commit's run if it has one, and asks the releaser whether to continue. It informs; the releaser decides, and may dispatch `packages-desktop.yml` when HEAD's commit has no run.

This replaces the gate in the ADR above. Its concurrency group, and `packages.yml` calling each `packages-<component>.yml`, hold.

## Alternatives considered

- **Keep the gate.** It stops a bad tag before signing, at the cost above, and a release waits up to 90 minutes when the commit's run was replaced.
- **Gate on the latest finished run on `main`.** Simpler to find, but a later or earlier commit's result says nothing certain about the tagged one, so it is no stronger than the releaser reading it.
- **Fail Plan when no run holds a verdict, and ask for a dispatch by hand.** Still a polling script and a job-name coupling, and one more manual step.

## Consequences

- `scripts/check-desktop-packages.sh` and its bats file are gone, Plan needs no `actions: write` and runs on `ubuntu-slim`, and nothing reads `packages.yml`'s job names in CI.
- A tag whose Linux packages fail is no longer refused: the release builds, and the releaser catches it before publishing the draft. `check-bundle-linux` still installs the `.deb` the release ships.
- A distro leg that breaks for reasons not ours blocks no release; the desktop ADRs that note a leg "gates `release-desktop.yml`" describe the gate this replaces.
- A `packages-cli.yml` adds a step to the `release-cli` skill, not a gate to `release-cli.yml`.
- The skill reads jobs by the caller job's name `desktop`: renamed, the skill shows no jobs, which the releaser sees.

## Revisit when

Releases are cut without a person, or a release ships a broken Linux package that the releaser passed over.
