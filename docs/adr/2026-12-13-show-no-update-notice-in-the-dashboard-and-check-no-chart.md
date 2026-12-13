---
title: Show no update notice in the Dashboard and check no chart
date: 2026-12-13
scope: cross-cutting
status: Accepted
---

# Show no update notice in the Dashboard and check no chart

## Context

Until #2310 the Dashboard had an update checker of its own beside the CLI's. Its `cliLatestVersion` query asked the GitHub API for the latest `cli/v*` release, uncached, and the web UI showed a banner when the CLI that served the page was older, with a cache and a dismissal of its own in local storage. Its `clusterVersionStatus` query compared the installed chart, from the Helm releases in `desktop` or `KUBETAIL_CHART_VERSION` in `cluster`, with the latest `kubetail-<semver>` chart release. The web UI asked it in `desktop` alone, marked the Cluster API's row in the server status and listed both in a bell's popover. `libs/go-common/versioncheck` held the GitHub client.

The CLI now prints its own notice from a signed manifest ([ADR](2026-12-13-check-a-signed-manifest-in-the-background-and-only-notify.md)). `kubetail serve` and the Dashboard it embeds are to be removed in favour of the desktop app.

## Decision

The Dashboard and the web UI show no update notice, and nothing checks the cluster's chart.

- The schema has no `cliLatestVersion`, `clusterVersionStatus` or `VersionStatus`. `helmListReleases` stays.
- The web UI has no banner, no bell and no update mark in the server status.
- `cliVersion` leaves the page's runtime config and `config.Config`; the page no longer knows which CLI serves it.
- `libs/go-common/versioncheck`, `helm.OldestChartVersion` and `helm.IsUpdateAvailable` are gone.

A user of `kubetail serve` sees the CLI's notice in the terminal that runs it.

This changes two accepted decisions. In [release each component by its own tag](2026-11-09-release-each-component-by-its-own-tag.md), nothing in this repo reads the chart's tag for an upgrade notice, and nothing here parses the `cli/v` tag of the latest release; the tag contract stands for CLIs already released. In [embed the UI by a copy step](2026-11-09-embed-the-ui-by-a-copy-step-and-render-from-the-vite-manifest.md), `runtimeConfig` no longer carries `cliVersion`.

## Alternatives considered

- **Rebuild the Dashboard's notice on the signed manifest.** The CLI that serves the page already checks, and prints in the terminal it runs in. A second checker would mean a second cache and a second dismissal, for a component that is leaving.
- **Keep the chart check.** Nothing signed GitHub's answer, the Dashboard cached none of it, and the CLI's update keys say nothing about a chart. A signed chart channel is work of its own.
- **Keep `cliVersion` in the runtime config for later use.** Nothing reads it; a field kept for later is one more thing to keep in step.

## Consequences

- A user of `kubetail serve` is told of no new chart; the in-cluster Dashboard's page never asked. Until a chart check returns, both learn of one from the chart's own release.
- The Helm chart may stop setting `KUBETAIL_CHART_VERSION`; the Dashboard ignores it.
- The browser makes no request that names a release, and the Dashboard makes none to GitHub.

## Revisit when

The Dashboard outlives `kubetail serve`, or the chart gets a signed release channel.
