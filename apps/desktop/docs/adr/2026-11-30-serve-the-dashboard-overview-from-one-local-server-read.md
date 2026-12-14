---
title: Serve the Dashboard Overview from one Local Server read, over a stored pod status
date: 2026-11-30
scope: cross-cutting
status: Accepted
amended_by:
  - 2026-12-01-judge-each-objects-status-in-the-local-server.md
  - ../../../../local-server/docs/adr/2026-12-01-show-each-objects-status-in-kubequerys-objects-view.md
  - 2026-12-06-judge-each-objects-status-with-labels-and-verdicts-that-agree-across-kinds.md
---

# Serve the Dashboard Overview from one Local Server read, over a stored pod status

## Context

The Dashboard Overview shows about twenty numbers and a few rows. `useOverview` computed them in
the webview from eight unshared watches: every pod, node, workload and event in the cluster
crossed the IPC bridge before the first tile drew, and the cost grew with the cluster
([#1674](https://github.com/kubetail-org/kubetail/issues/1674)). The Local Server already held the
same data in SQLite.

Two of the numbers depend on a pod's status as `kubectl get pods` prints it: whether it is
running, failing or pending. Only the webview could read that status (`podStatus`), from the
body. The [status-summary ADR](../../../../local-server/docs/adr/2026-11-30-record-phase-condition-and-container-history-in-place-of-a-status-summary.md)
had just removed `status_summary`, a column that meant something different per kind and that
KubeQuery and the monitor both queried.

## Decision

**The Local Server stores a pod's status for the dashboard alone.** `objects` carries
`status_verdict`, `status_reason` and `status_changed_at`, filled for core Pods by
`kubestore/podstatus.go`, a port of kubectl's `printPod`, from the sanitized body. The Pods
table, the Overview's tiles and its *Needs attention* rows read this one reading. It has one
meaning, it has no history, and no KubeQuery view shows it: a query still reads what Kubernetes
defines (`phase`, `conditions`, `containers`), and the monitor keeps its own signals. The
status-summary ADR stands.

**The Overview is one state watch, computed on each read with no kept counters.**
`clusterCachedDataOverviewStateWatch` (`CachedData().WatchOverviewStateByNamespace`) runs
`Store.GetOverviewByNamespace` in one read transaction, through indexes, and sends a value of
fixed size: the totals, and at most three rows per list. Subscribers to one cache and namespace
share one loop (`sharedStateWatch` over an `overviewSource`). It reads on a change to the
store, spaced no closer than 500 ms or five times the last read's duration, and every 30
seconds, which moves the warnings' hour forward. It counts only the kinds the catalog lists,
as each kind's own page does, and reads again when the catalog changes. `owner_refs.owner_kind` lets it tell a
CronJob's Job from a standalone one when the cache does not hold the CronJob.

## Alternatives considered

- **Keep the reading in the webview, and give both sides one test table.** Two
  implementations of one reading drift, and the Overview would still need the bodies.
- **Read the problem pods' bodies at read time, and store no status.** The counts by verdict are
  the expensive part: every pod's body, on every read.
- **Keep the counts up to date with triggers**, as `kind_counts` is. It removes most of a
  read's cost, at the price of work on every object write. A read of every namespace takes
  about 9 ms at 10,000 pods and 105 ms at 100,000, and the spacing keeps a large cluster's
  recounts from filling a core, so it is not needed yet.

## Consequences

The page downloads a few kilobytes whatever the cluster's size. Each Pod write runs the
status reading once more; `writerVersion` is 3, so a relist rewrites a row an older build
derived. A change to `podstatus.go` changes the Pods table and the Overview together, and its
test table is the one record of what each pod body reads as. A new list on the Overview keeps
the value's size fixed only if it is capped, as `overviewRowLimit` caps the three there are.

## Revisit when

A user's cluster, or the 100,000-pod benchmark, makes a read slow enough that the Overview lags:
then keep the per-namespace counts with triggers.
