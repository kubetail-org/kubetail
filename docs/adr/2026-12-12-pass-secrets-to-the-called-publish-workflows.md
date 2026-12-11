---
title: Pass secrets to the called publish workflows
date: 2026-12-12
scope: repo
status: Accepted
---

# Pass secrets to the called publish workflows

## Context

[Run the publish workflows from one caller](2026-12-11-run-the-publish-workflows-from-one-caller.md) had each call in `publish.yml` pass no secrets, on the belief that a called job declaring `environment: production` reads that environment's secrets itself. The first release it ran, `desktop/v0.1.1`, showed otherwise. The called jobs deployed to `production`, yet every `secrets.*` they read was empty: AUR, WinGet, Launchpad, OBS and COPR failed at their first step that reads one. A called workflow's `secrets` context holds only what its call passes. Every publish secret is a `production` environment secret; the repository holds none. Issue #2297.

## Decision

This replaces the earlier ADR's rule that no call passes secrets. Each call in `publish.yml` whose workflow reads a secret passes `secrets: inherit`. The called job still declares `environment: production`, which supplies the values and keeps the environment's tag and branch rules in force. `publish-cli-krew.yml` reads none, and its call passes none.

## Alternatives considered

- **Pass each secret by name** (`secrets: { COPR_TOKEN: ${{ secrets.COPR_TOKEN }} }`). Each call would list only what its channel reads, but the caller's job runs in no environment, so the expression reads an empty value: the secrets are environment secrets, and a job that calls a workflow cannot declare one.
- **Move the secrets to the repository.** A named pass would then work, but every workflow in the repository could read them, without the `production` environment's tag and branch rules.
- **Go back to one run per channel.** The secrets worked there, but it brings back the runs the earlier ADR removed.

## Consequences

- A called job can read any `production` secret, not only its channel's. Each channel workflow names the ones it uses; review a new `secrets.*` in one as you would a new secret.
- zizmor's `secrets-inherit` audit ignores `publish.yml` (`.github/ci-config/zizmor.yml`).
- A new channel that reads a secret needs `secrets: inherit` on its call, or it fails on its first release. A dispatch of the channel alone does not show it.

## Revisit when

GitHub lets a called workflow read its environment's secrets without the caller passing them.
