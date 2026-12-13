---
title: Run the publish workflows from one caller
date: 2026-12-11
scope: repo
status: Accepted
amended_by: 2026-12-12-pass-secrets-to-the-called-publish-workflows.md
---

# Run the publish workflows from one caller

## Context

Each channel a release reaches has a workflow of its own, `publish-<component>-<channel>.yml`: eleven for the CLI and nine for the desktop. Each triggered on `release: released` and gated its jobs on the repository and the tag's prefix, and `desktop-released.yml` dispatched `publish-desktop-updates.yml` on `main`. A release so started about 21 runs, half of them skipped whole because they belonged to the other component. On `desktop/v0.1.0`, eleven skipped `publish-cli-*` runs sat beside the real ones, and the one failure, `publish-desktop-guru`, was easy to miss. Issue #2295.

CI, coverage and the daily checks already solve this with one caller per family ([run CI as one workflow per area](2026-11-19-run-ci-as-one-workflow-per-area.md)).

## Decision

`publish.yml` runs on `release: released` and calls each `publish-<component>-<channel>.yml` as a job, gated on the repository and on the tag's prefix, `cli/v` or `desktop/v`. A release is one run: its component's channels are its jobs, and the other component's show as skipped.

Each channel workflow takes `workflow_call`, with the inputs of its `workflow_dispatch`, and keeps `workflow_dispatch`, so one channel can still be re-published alone. A called workflow sees the caller's `github` context, so its gates and its parsing of the tag work unchanged on a release. Each call grants `contents: read` and passes no secrets: a called job that needs one declares `environment: production` and reads that environment's secrets itself.

`publish-desktop-updates.yml` is not called. A release runs its workflows as the tag's commit has them, and the update manifest must be signed with `main`'s code and key policy, so `publish.yml`'s `desktop-updates` job dispatches it on `main`, as `desktop-released.yml` did; that file is gone. `tools/cicallers` fails when `publish.yml` misses a `publish-*.yml` beside it, `publish-desktop-updates.yml` excepted.

## Alternatives considered

- **Keep one run per channel.** Nothing to change, and each channel's history stays under its own name, but every release keeps burying its failures among skipped runs of the other component.
- **One caller per component, `publish-cli.yml` and `publish-desktop.yml`.** Each run would hold only its own channels, but both would still start on every release, one of them only to skip.
- **Keep `desktop-released.yml` for the dispatch.** It isolated the one job that holds `actions: write`, but it is a second run per desktop release for a single step. In `publish.yml` the permission is still the one job's.

## Consequences

- A release starts one `publish` run, plus `publish-desktop-updates` for a desktop final.
- A channel's release runs are listed under `publish`, not its own file; its dispatches stay under its own file.
- GitHub allows 50 unique reusable workflows per caller; `publish.yml` calls 19.
- A new channel needs a job in `publish.yml`, or `make lint-repo-yaml` fails.
- A called workflow's top-level `permissions:` cannot exceed what its call grants: a channel that needs more adds it to its call.

## Revisit when

A channel must run from `main` rather than the tag, as the update manifest does, or the channels near GitHub's limit on reusable workflows.
