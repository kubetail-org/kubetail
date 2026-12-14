---
title: Vacuum a cache file above a floor, and drain it in bites the janitor wakes itself for
date: 2026-11-30
scope: local-server
status: Accepted
---

# Vacuum a cache file above a floor, and drain it in bites the janitor wakes itself for

## Context

Each open cache file has one janitor (`runJanitor`, `kubestore/janitor.go`), started with the
file and stopped by its close. It trims the tables nothing upstream owns and runs
`PRAGMA incremental_vacuum` to hand free pages back. The writers that free pages (a relist's
prune, `ClearKind`, a `Remove`) do not vacuum, since the file has one write connection.

Under the [earlier janitor](2026-09-02-kubestore-janitor.md) a sweep vacuumed whenever
`freelist_count > 0`, at most 2048 pages, on a write's wake or the 5-minute tick. Measured in the
Linux arm64 sandbox:

- After a `ClearKind` of 30,000 Pods (74,370 free pages) an idle cache handed back one bite a
  tick, about 3 hours for the rest. An idle cache writes nothing, so nothing woke the janitor
  sooner.
- A vacuum cost 20 to 68 µs a page, so 2048 pages held the writer for 140 ms.
- In a rollout of 12,000 writes, vacuuming on any free page made 3,979 vacuum calls and moved
  9,772 pages that the next inserts would have reused. Behind a floor it made 5 calls.

## Decision

- **The freelist decides, never what the sweep deleted.** A rows-deleted gate would strand the
  file at its high-water mark.
- **A file keeps up to the larger of `freePagesFloor` (256) and `1/freePagesFloorDivisor` (1/8) of
  its pages free**, as beehive's SQLite store does. One threshold: above it a sweep takes its full
  bite, and may land below it. `page_count` is read only when the freelist is above 256, and
  again only after a bite. Both counts are read on the reader pool: a sweep takes the writer
  only to vacuum and to checkpoint.
- **One vacuum takes at most `vacuumPagesPerSweep` (512) pages**, about 35 ms at the slowest rate
  measured, under the 40 ms a `trimDeletedObjects` batch holds the writer for.
- **A checkpoint follows each vacuum, and waits on no reader.** In WAL mode the database file
  shrinks only when the vacuum's truncation leaves the log. `checkpoint` runs `TRUNCATE` with the
  busy timeout lifted for the statement, so a reader on the log never holds the writer for its five
  seconds; it counts as done only when SQLite reports no busy and every frame moved. The sweep then
  reads the freelist and page count again rather than predict them: a vacuum can also drop a
  pointer-map page. Every checkpoint the janitor runs is this one.
- **The bound is the vacuum's, not the checkpoint's.** A checkpoint copies whatever the log holds,
  on the writer, about 6 µs a page in the sandbox: 6 ms for the 1000 pages SQLite's auto-checkpoint
  lets a log reach, and around 100 ms for a 65 MiB log a reader held past it. That copy is owed
  whoever runs it: without the janitor, the next commit's auto-checkpoint pays it on the same
  writer. Only a second write connection would take it off the writer, and the cache has one.
- **A checkpoint a reader held back is owed** (`file.checkpointOwed`), set by whichever checkpoint
  ran last. A sweep retries an owed one first, on a wake or a tick, and
  none bites while it is owed, since each bite would only grow a log nothing can move. A sweep tries
  at most one checkpoint that fails: the reader that held it holds the rest of the sweep too.
- **A log larger than its database is a checkpoint owed too** (`logOutweighsDatabase`). SQLite's
  own checkpoints reuse a log and never shrink it, so one that grew under a reader would keep its
  size until the close.
- **A sweep that leaves the freelist above the floor wakes the janitor again** (`wakeJanitor`), so
  a backlog drains in consecutive bites with the writer free between them. A sweep whose step
  failed or whose checkpoint is owed waits for the tick or the next commit.
- **The size check runs no vacuum and no checkpoint.** `SizeLimit` is judged on the pages in use,
  which neither moves. → [judge the cache size limit on the pages in use](2026-12-01-judge-the-cache-size-limit-on-the-pages-in-use.md)
- **The trims run on the tick, never on a wake**: a busy cluster wakes the janitor after nearly
  every commit, and each trim reads its whole table. The history and deleted-object limits run at
  most every `HistorySweepInterval`; the deletes log is trimmed every tick, by age, and each kind's
  `trimmed_through` records how far, in the trim's own transaction, so a reader that takes a
  kind's mark and the entries above it in one transaction cannot be trimmed between the two. A
  zero TTL keeps its table whole.
- **The stop is a cancel, then a wait for the janitor to return.** The last `Release`, a `Clear`,
  a `Remove` and `Manager.Close` stop it while holding `m.mu`, so `Stats` and every other manager
  call wait out the statement in flight, which the cancel aborts. The first sweep runs inside the
  goroutine rather than inline in `openFile`, so no vacuum runs under `m.mu`.

## Alternatives considered

- **Vacuum on any free page.** Hands back pages a churning cluster's next inserts reuse, and costs
  the writer thousands of calls in a rollout.
- **A second, lower threshold to drain down to.** Beehive has one threshold, and one is enough to
  stop the churn.
- **A shorter tick.** Wakes every idle cache to do nothing; the re-wake runs only while there is a
  backlog.

## Consequences

A file keeps up to the larger of 256 pages and 1/8 of its pages free. An idle cache hands a
backlog back within seconds of the sweep that finds it. A stopped cache holds no claim, so no
janitor sweeps it: what its file holds free when it stops stays until a `Clear`, and does not
count toward its limit.
A change to the bite or the floor is measured against the writer's other holds: the bite must stay
under the longest of them.

## Revisit when

A vacuum's cost per page changes enough that 512 pages hold the writer longer than a trim batch.
