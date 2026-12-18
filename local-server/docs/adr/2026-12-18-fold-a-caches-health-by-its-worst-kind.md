---
title: Fold a cache's health by its worst kind
date: 2026-12-18
scope: local-server
status: Accepted
---

# Fold a cache's health by its worst kind

## Context

`readCacheHealth` folds every kind's state into one verdict for the cache
([cache health fold](2026-09-02-cache-health-fold.md)). Past its cache-wide arms it took the
reason and the class of failure of the first offender in sorted order
([a failed sync carries its class of failure](../../../apps/desktop/docs/adr/2026-11-03-a-failed-sync-carries-its-class-of-failure.md)).
Sorted order says nothing about severity. With `apps/v1/deployments` resuming and `v1/pods`
failing, the cache read `Resuming`. Once the webview drew a catching-up verdict as syncing, a
failing kind hid behind a green arrow. The verdict also decides `Trusted`, so a kind that found
another server behind the context could lose to a kind that sorted first and leave the cache's
rows trusted.

## Decision

The verdict is the worst offender's reason and class of failure. `offenderSeverity` ranks a
refusal (`IdentityMismatch`) above a hard failure (`SyncFailed`, and any reason it does not
name), a hard failure above a stall (`Stale`), a stall above a wait (`NoConnection`), and a wait
above a catch-up (`Syncing`, `Resyncing`, `Resuming`). Among equals the first in sorted order
wins. A refusal is the cache's verdict as soon as any kind reports it, ahead of the arm that
reads `Connecting` while some kind has not answered: KubeQuery answers a `Connecting` cache
from kinds listed in an earlier session. `UnhealthyKindRefs` stays in sorted order. A reader that wants the kinds behind the verdict
picks the refs whose reason is the verdict's.

A cache with no kinds whose discovery sweep is failing reads `DiscoveryFailed`, not
`Connecting`, and is not trusted.

## Alternatives considered

- **Keep the first offender and rank in the webview.** Every other reader of the verdict
  (`Trusted`, KubeQuery, the cluster card, the monitor) would still see the first offender.
- **Sort the refs by severity.** The order would move whenever a kind changed reason, and
  readers that key a subscription on a ref would re-key with it.

## Consequences

A new kind reason ranks as a failure until `offenderSeverity` names it, so it never hides behind a
catch-up. `cacheHealthReasons` lists every reason the fold can send, and
`graph/cluster-cache-health-reasons.json` publishes it for the webview.
