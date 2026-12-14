---
title: Judge the cache size limit on the pages in use
date: 2026-12-01
scope: local-server
status: Accepted
---

# Judge the cache size limit on the pages in use

## Context

`Retention.SizeLimit` was judged on the cache's three files summed: the database and its
`-wal`/`-shm` sidecars ([bound the cache by total size](2026-09-03-bound-the-cache-by-total-size.md)).
The janitor's verdict stops the cache, the stop closes the file and its janitor, and the stopped
cache is then held while its closed file's bytes are over the limit
([a stopped cache is held by its record](2026-09-03-a-stopped-cache-is-held-by-its-record.md)).
`ClusterCache` has no periodic pass, so nothing measures a stopped cache again.

The file sum moves with things that are not data:

- **Free pages.** A file holds them until a vacuum hands them back, and a stopped cache has no
  janitor to vacuum. A cache stopped with free pages in it was over on bytes for good, so the
  janitor had to empty the freelist before it could say over.
- **The log.** Its pages rewrite ones the database already counts, so the janitor had to
  checkpoint before it measured.
- **A reader on the log.** It holds back the checkpoint, and with it the vacuum's truncation.

So the verdict needed a vacuum, a checkpoint and a `stat` to agree, on a file with one writer
that other commits queue for and readers that pin the log. Each ordering left a gap: a reader
held the drain and the limit with it, a prune freed pages between the freelist read and the
`stat`, a truncation a reader held made the file read over until a close that nothing measured
after.

## Decision

**The limit is judged on the bytes of the pages in use**: `(page_count - freelist_count) *
page_size`, read in one statement (`liveBytesSQL`, `kubestore/statements.go`), so the three
counts are of one snapshot. The log's pages are in it once, whether new or rewritten. Free pages and the
log's own size are not.

- **The janitor judges it each sweep** (`checkSizeLimit`, `kubestore/janitor.go`) and publishes
  the verdict when it changed. The size check runs no vacuum and no checkpoint, and waits on
  neither. It reads on the reader pool, so a sweep with nothing to vacuum never takes the
  writer.
- **A stopped cache is held on the same measure**: `Stats.LiveBytes`, read through the open file
  or a read-only open of a closed one, against `Stats.SizeLimitBytes` (the cache pass's
  `checkSizeLimit`, `services/cluster/caches.go`). The janitor's verdict is still the only way
  in.
- **`Stats.Bytes` stays the three files summed.** It is what the cache costs on disk. The state
  watch reports both: `bytes`, and `liveBytes` beside the `sizeLimitBytes` that caps it.

This replaces the measure in [bound the cache by total size](2026-09-03-bound-the-cache-by-total-size.md)
and in [a stopped cache is held by its record](2026-09-03-a-stopped-cache-is-held-by-its-record.md).
The rest of both stands: one ceiling for every table, the verdict as the way in, the record's
condition as what holds the stop.

## Alternatives considered

- **Keep the file sum, and empty the freelist before judging.** The verdict has to be exact at
  the moment it is published, since nothing measures after it, and no ordering of vacuum,
  checkpoint and `stat` is exact beside a writer and a reader.
- **Keep the file sum, and measure a stopped cache again.** A periodic pass or a measurement
  after the close makes a wrong verdict pass. The janitor keeps every ordering it had, and a
  cache still stops and starts on pages that hold nothing.
- **Count the log's size too.** A log a reader pins is disk, but the close removes it, so a
  cache stopped on it reads under once closed, and nothing then starts it again.

## Consequences

The verdict is one read. A reader on the log, a checkpoint owed, a vacuum behind or failing, and
a truncation not yet applied no longer move it, and a stopped cache reads what the janitor read.

The file can be larger than the limit. The database file is as large as the pages in use have
ever been, since an insert takes a free page before the file grows; the janitor hands the pages
above the floor back ([vacuum a cache file above a floor](2026-11-30-vacuum-a-cache-file-above-a-floor-and-drain-it-in-bites.md)).
So the database overshoots the limit by no more than the limit's own softness.

**The log is not bounded by the limit.** SQLite's auto-checkpoint and the janitor's checkpoints
keep it small, except while a reader holds a snapshot: then a cache that rewrites its rows grows
the log for as long as the reader holds, with the pages in use unchanged. The limit does not
stop that cache. Once the reader goes, the next sweep truncates a log that outweighs its
database.

`bytes` and the limit are different quantities, so a cache can report more `bytes` than its
limit without being over it. A client renders how full a cache is from `liveBytes`.

## Revisit when

A reader is found to hold the log long enough for it to matter on disk. The answer is then a
bound on the reader or on the log, not the log in the limit.
