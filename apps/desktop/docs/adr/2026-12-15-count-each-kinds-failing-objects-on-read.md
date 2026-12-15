---
title: Count each kind's failing objects on read
date: 2026-12-15
scope: cross-cutting
status: Accepted
---

# Count each kind's failing objects on read

## Context

The dashboard's resource nav showed one count per kind. Finding a broken object meant opening
each kind's table. The cache already judges each object's status when it writes it, into
`objects.status_verdict` (`kubestore/objectstatus.go`), for about 20 built-in kinds. The index
`objects_kind_verdict (api_version, kind, status_verdict, namespace, …)` holds every object that
has a verdict.

The nav's counts come from the kind catalog read, which the kinds watch runs again after each
burst of writes, at most every 250 ms. The total comes off `kind_counts`, a table triggers keep,
since counting it on read would visit every object; a namespace's total is counted on read
through `objects_namespace_kind`.

"Pending" covers a pod starting, a Job running a step, a rollout and an object being deleted:
mostly a cluster's normal life.

## Decision

The nav's catalog read, `stmtSelectKindCatalogIn` (`Store.KindCatalogIn`), returns
`failingCount` per kind beside `count`, in the same scope: the namespace for a namespaced kind,
the whole cache for a cluster-scoped one. It is a `COUNT(*)` over a range of
`objects_kind_verdict`, taken on every read. The catalog's other readers, discovery, the
cache controller's sync state and the chat's cluster card (`CachedData().ListKindCatalog`), use
`stmtSelectKindCatalog`, which counts no verdict and stays O(kinds). `TestTheFailingCountIsServedByTheVerdictIndex` pins the index.

The webview draws the failing count in red ahead of the total, only above 0 (`RowCounts`,
`nav-item.tsx`). A closed group draws its kinds' sum. An open group draws only its total, since
its kinds show their own.

The nav counts no pending objects. The kind's table and the Overview show them.

## Alternatives considered

**A table of counts by kind, namespace and verdict, kept by triggers**, as `kind_counts` is. It
makes the read cheaper, but costs every write that moves a verdict. It was measured before the
nav dropped the pending count, so both forms counted failing and pending objects, on a cache of
135,000 objects, 12,450 of them failing or pending (Linux arm64). That fixture was an earlier
form of `fillVerdicts`, and neither it nor the trigger cache was committed: only the chosen read
is reproducible.

| | Count on read | Trigger cache |
| --- | --- | --- |
| Catalog read, whole cache (no verdict counts: 0.22 ms) | 1.53 ms | 0.41 ms |
| Catalog read, one namespace (no verdict counts: 0.90 ms) | 1.12 ms | 0.78 ms |
| Bare `UPDATE` of one object's verdict | 46 µs | 71 µs |
| Bare insert and delete of one pending object | 118 µs | 132 µs |
| A watch's `ApplyChange` of a Pod whose verdict moves | 1.6 ms | 1.6 ms (within noise) |

A cache of failing counts alone would cost the writer less than the table shows: its triggers
would work only when a write moves an object into or out of failing, and the insert and delete
row, of a pending object, would cost it nothing. The write rows are an upper bound, not the case
against the cache. The case is the read: with the failing count alone,
`BenchmarkReadTheKindCatalog` (`fillVerdicts`: 2,001 failing and 10,250 pending) takes 0.99 ms
for the whole cache, 1.14 ms for a namespace with no failing Pods and 1.33 ms for the one that
holds them all. It runs on the reader pool, never on the writer, only while a window shows the
nav, and needs no triggers. Most of its cost is a lookup per catalog kind, but it grows with the
failing objects: replayed in SQL alone, the whole-cache read rose from about 0.5 ms to 6.3 ms
with all 100,000 Pods failing.

**Count pending objects too, in amber.** Every rollout and starting Pod would light the nav, and
a count that is usually nonzero teaches the eye to skip the column, the red with it. Some real
problems read as pending: a Pod that cannot be scheduled, one whose readiness never passes, a
claim that never binds.

**Count only objects pending past a threshold.** It would catch those problems without the
noise, but the count would change with time: the watch would need a timer re-read, and no
trigger could keep it.

**A colored dot in place of a number.** It hides how many.

## Consequences

The nav's catalog read now grows with the number of catalog kinds and a cache's failing objects,
where its whole-cache form was O(kinds). `BenchmarkReadTheKindCatalog` measures it. A
`KindCatalogRow` read by `KindCatalog` carries 0 for `FailingCount`. A kind with no status
reader, a custom resource included, counts 0 failing.

A Pod stuck in scheduling or never ready leaves the nav alone; it shows in its table's Pending
tab and the Overview.

A change of verdict alone moves the catalog row, so the kinds watch sends the kind again as
`Modified` (`TestWatchKindCollectionReportsAVerdictOnlyChange`).

## Revisit when

The catalog read shows in a profile of a large cluster, one with many failing objects or many
windows watching the nav: then group the failing objects in one
pass over an index that leads with the verdict, or cache the counts in a table of their own. Or
users miss stuck pending objects in the nav: then count those pending past a threshold, read
again on a timer.
