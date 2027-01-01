---
title: Hold unread lines, and evict by position
date: 2027-01-01
scope: local-server
status: Accepted
---

# Hold unread lines, and evict by position

## Context

Amends [Keep a cluster cache's log lines in a file of its own, evicted by
read](2026-10-17-the-log-cache.md): its point that eviction is LRU by read, and its rejection of
eviction by age. Amends [Saved logs leave the file only through the byte
budget](2026-12-22-saved-logs-leave-the-file-only-through-the-byte-budget.md) where it repeats that
order. The byte budget and each stream's share of it stand.

Two rules kept the janitor from lines a reader needed. A demand's write was **held** from its
commit until its caller's walk returned, and held chunks went last. A page also **stamped**
`read_at` on the chunks of the lines it showed, and the janitor kept a stamped chunk for `ReadTTL`,
ten minutes, and then evicted in the order of the stamps.

We tested which of them lets a read finish. A file was kept at its budget, each rule was turned off
in turn, and a sweep was forced after every saved batch, before the caller's walk, and between
pages. The budgets were small, 2 KB to 80 KB. Each cell is the GETs sent to the cluster, or *fails*
for a read that ended with `errNoProgress`.

| Scenario | Both rules | Hold off | Stamp off |
| --- | --- | --- | --- |
| Page going newer | fails | fails | 60 |
| Page going older | fails | fails | 105 |
| Four streams, going older | fails | fails | 296 |
| Tail | 33 | fails | 33 |
| Scroll back five pages beside a busy stream | 4 | fails | 16 |

No run lost, repeated or misplaced a line.

The stamp comes after a page has shown its lines, so it protects what was read, not what is about to
be. Once stamped chunks fill the budget, the only chunk left to evict is the new one the reader has
yet to walk. With the hold alone, every scenario finished.

## Decision

**One rule protects what a reader is about to read: the hold** (`Store.WriteHeld`,
`Store.HoldChunks`, `Handle.Walked`). It needs no clock, and it covers the one moment that matters,
between a read's commit and its caller's walk.

**The file evicts by position**: the chunk with the oldest first line goes first (`from_ns,
from_ord, id`). As before, an open chunk never goes, a stream over its share gives up its chunks
before the file's budget is looked at, and a held chunk goes only when no unheld one is left.

**Nothing records when a chunk was read.** The `read_at` column, `Retention.ReadTTL`,
`Store.Stamp` and the page's stamping are gone, so a page writes nothing but what it fetched. The
column goes by an edit to `0001_init.sql`, since no desktop release reads `<cache>/server/logs/`.

A read still returns `Proved` for a range a chunk link records. It does not decide whether a read
finishes, but it saves reads of the cluster: 105 against 155 for the page going older.

## Alternatives considered

- **Keep `read_at` as the eviction order alone, with no `ReadTTL`.** In the runs that approximate it,
  reads finished and the scroll back stayed at 4 GETs. It keeps the column, the stamping and a write
  a page, for a saving seen only when a user goes back over a file at its budget.
- **Keep `read_at` and drop the hold.** Every scenario failed. It finishes only if a demand's writes
  are stamped as well, and the file then grew to 5 to 13 times its budget.
- **Keep both.** It is what failed in three of the five scenarios.

## Consequences

- **Scrolling back can read the cluster again**: 16 GETs against 4 in the scenario above. A line the
  node has rotated away by then is a hole.
- Old lines someone is reading go before newer lines nobody opened. That is the case the log cache
  ADR rejected eviction by age for. `StreamShare` still bounds what one busy stream takes.
- **A budget smaller than a page can still end a read with an error.** At the smallest budgets, 8 of
  12 random logs ended with `errNoProgress`, and none with a wrong answer.
- A log file made since [the stream snapshot's
  removal](2027-01-01-keep-no-place-or-labels-on-a-saved-stream.md) still opens, and keeps an unused
  `read_at` column. Nobody needs to delete anything.

The test did not cover a rotation, the eviction of a mark at a log's beginning, nor budgets near the
production one of 1 GiB.

## Revisit when

Users scrolling back over a full file wait on the cluster often enough to notice. The eviction order
by last read is then the first thing to try.
