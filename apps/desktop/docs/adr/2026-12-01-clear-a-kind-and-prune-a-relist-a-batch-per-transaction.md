---
title: Clear a kind and prune a relist a batch per transaction
date: 2026-12-01
scope: local-server
status: Accepted
---

# Clear a kind and prune a relist a batch per transaction

## Context

A cache file has one write connection, and every kind's writes queue for it. `Store.ClearKind`
and a relist's prune (`sweepObjects`, run by `ReplaceSession.Commit`) each deleted a whole
kind's worth of rows in one transaction. On Pods with history (`BenchmarkClearAKindOfPods`,
`BenchmarkPruneAKindOfPods`, Linux arm64), that held the writer for:

| Objects | `ClearKind` | Relist prune |
|---|---|---|
| 1,000 | 99 ms | 35–88 ms |
| 10,000 | 1.1 s | 0.37–0.54 s |
| 100,000 | 19 s | 4.9–6.4 s |

The janitor holds the writer for about 40 ms a batch. Both writes passed that from about 1,000
objects, and the first relist after the app was closed for weeks can prune tens of thousands at
startup. The time is spread over the statements, each an index search, so no index would
shorten it.

## Decision

**A clear and a relist's prune take a batch of objects per transaction**, each at its own write
position, announced as it commits (`file.writeBatch`, `kubestore/store.go`). The batch sizes are
fields of the file, `clearBatchSize` (300) and `pruneBatchSize` (800) in production, chosen to
hold the writer near 40 ms.

- **A clear** first deletes the kind's cookie, so the kind no longer reads as listed
  (`ListedKinds`). Each transaction after it takes a batch of the kind's uids from `objects` and
  `deleted_objects` (`clearObjects`, `kubestore/objects.go`), logs the live ones' deletes, and
  deletes their side tables, histories and links, then the rows. The last, a short batch, also
  deletes the kind's count, which the triggers keep exact until then. `ClearKind` returns once
  the kind is empty.
- **A prune** pages through the kind in `objects_kind_ns_name`'s order, the rowid breaking a
  tie. Each transaction reads the next page of objects off the index (`stmtSelectSweepPage`),
  records those of the page below the session's mark in `deleted_objects`
  (`stmtRecordSweptObjects`, so the transaction's seq names its own batch alone), logs their
  deletes and deletes them. A batch is bounded by the objects it examines, not those it takes,
  so a relist that keeps all or most of a kind holds the writer a page at a time too. The
  resume point is local to one `Commit`: a retry starts from the kind's first object. The
  last, a short page, writes the new cookie. Until a page of the relist has deleted the old
  cookie, each transaction of the prune deletes it.
- **The events table is still cleared and pruned in one transaction.** Nothing has measured a
  need to batch it.

The deletes log keeps its promise ([write positions and the deletes log](2026-08-30-write-positions-and-the-deletes-log.md)):
each batch logs its deletes before it makes them, in its own transaction at its own position.

## Alternatives considered

- **An index for the prune's predicate.** Nothing scans; each statement is already an index
  search, and the time is the rows' own. An index on `updated_at` would cost every relist's
  touch of an unchanged object a second b-tree write. Paging over the index gives a batch the
  same bound without it.
- **Batch the events too.** A clear or a prune of the events table was not measured as the long
  hold, and batching it would add a second batching scheme over a table with no side tables.

## Consequences

- **A reader may see a partly cleared or partly pruned kind between two batches.** Each batch is
  consistent: the count is its rows', and every history and link row names an object in
  `objects` or `deleted_objects`. A relist's pages already committed one transaction each, so a
  relist was never atomic to a reader.
- **A clear that fails part way** leaves a kind with no cookie: the next list relists it and
  prunes the live rows left, and the janitor trims the deleted objects by retention.
- **A prune that fails part way** leaves no cookie, which the relist's first page or the
  prune's first transaction deleted. The next start cold-lists and prunes the rest.
- A cached-data watch reads each batch's deletes past its cursor as it would any write's.
- A prune's batch examines a page whatever it takes: one that keeps none
  (`BenchmarkPruneAKindOfPods`), half (`BenchmarkPruneHalfAKindOfPods`) or all
  (`BenchmarkPruneNoneOfAKindOfPods`) each holds the writer a page at a time.
- **The prune's tiebreak is the rowid**, which only a full `VACUUM` renumbers. The janitor's
  vacuum is incremental; a full one mid-prune would make a page skip or repeat objects.
- A close of the file waits out the batch in progress, not the rest: the batches stop between
  two once the file is closing.

## Revisit when

A batch no longer holds the writer near the janitor's 40 ms, or the events table is measured
holding it as long.
