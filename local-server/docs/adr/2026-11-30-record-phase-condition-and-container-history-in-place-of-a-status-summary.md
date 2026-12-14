---
title: Record phase, condition and container history in place of a status summary
date: 2026-11-30
scope: local-server
status: Accepted
amended_by: [Keep a deleted object and its history in a table of its own](2026-11-30-keep-a-deleted-object-and-its-history-in-a-table-of-its-own.md)
---

# Record phase, condition and container history in place of a status summary

## Context

The cache kept one `status_summary` per object and saved every change to it in `status_history`.
The summary meant something different per kind: a Pod's phase or a container's failure reason, a
Deployment's `Available 3/3`, a Service's type and IP. A query could not rely on it, and its
history was hard to read. KubeQuery and the monitor both read it. The decision was made in
[#1719](https://github.com/kubetail-org/kubetail/issues/1719) and built in #1731.

## Decision

The cache saves what Kubernetes itself defines, and no summary of its own: `objects.phase` (an
object's `status.phase`, any kind), a `conditions` table (`status.conditions`, any kind) and, for a
Pod, the `containers` it already had. Each has a history: `phase_history`, `condition_history` and
`container_status_history`, written by `kubestore/history.go`. A Pod's node column is `node_name`.

- **A row is one change the cache saw**, added only when the value differs from what the cache
  holds, so a relist that changes nothing adds none.
- **Rows are ordered by `seq`, never by `at`.** `seq` is the write's number, from the counter
  `objects.write_seq` uses, and is saved in the file. `at` is the wall clock when the cache saw the
  change. It can go backwards across a restart, and after a gap several changes share an `at` that
  says only that they happened by then. Every "newest" and "in order", the janitor's included, uses
  `seq`.
- **A phase or condition that goes away is a row of its own.** For a phase it is a NULL `phase`,
  since a present phase is never NULL. A condition needs `removed = 1`, since a present condition
  can have a NULL status and reason.
- **A container is never removed, and is known by its name.** Kubernetes refuses a change to a
  Pod's containers, and the cache does not track ephemeral ones. A name is unique within a Pod, and
  a query reads it without a join.
- **A history's oldest row says only what held then.** It is the state as the cache found it, at
  first sight or after a trim, not a change. When that state began is unknown.
- **What the history cannot know**: changes while the app was closed or disconnected beyond the
  last one, the restarts between two rows whose counts differ by more than one, and Kubernetes'
  `lastTransitionTime`, which is not bumped when only a reason changes.
- **The three tables share one age limit**, `Retention.HistoryTTL`, 30 days. Nothing sets the
  tables apart. It was 7 days for `status_history`; the row limit now bounds the histories that
  change often, so the age limit bounds only those that change seldom, which are small.
- **Each history keeps at most `Retention.HistoryMaxRows`, 100.** A crash-looping container adds
  about 36 rows an hour; without a limit one would add thousands a week. The cost: 100 rows cover
  about three hours of a crash loop, so the start of a longer one can be unknown.
- **The newest row is always kept**, however old, so an object's current state stays in its
  history while the object exists. A history whose newest row is a removal older than `HistoryTTL`
  is deleted whole: no row says "absent" as well as that one, and without it a resource that names
  a new condition type per operation would keep a row per operation for its life.
- **Both limits run hourly** (`Retention.HistorySweepInterval`): on the first sweep after the file
  opens, then on the first timed sweep after the interval, never on a sweep a write started. The
  row limit reads a whole index and the age limit revisits every old row it keeps, on the cache's
  only write connection; the janitor sweeps every five minutes and after every write.

History is deleted with its object: each table is in `cascadeTables` and `ClearKind`.

## Alternatives considered

- **Keep the summary and give it one meaning.** Any one meaning drops what the others carried, and
  the summary would still be Kubetail's reading of the object, not what Kubernetes reports.
- **Order by `at`, or by Kubernetes' `lastTransitionTime`.** The clock goes backwards across a
  restart, and `lastTransitionTime` exists only on conditions and misses reason-only changes.
- **One age limit per table.** No table needed a different one.
- **No row limit.** One crash loop left running for weeks would dominate the cache.

## Consequences

Every object write runs two or three more statements, and a Pod's write a fourth; a write at the
held body runs one. `apps/desktop/docs/notes/kubequery.md` has the measurements. The history rows
must be written before the object row and its side tables, since each statement finds a change by
comparing with the rows those steps overwrite. A new history table needs an entry in
`cascadeTables`, in `ClearKind` and in the janitor's sweep.

The janitor trims these three tables, not `status_history`, which the
[janitor ADR](2026-09-02-kubestore-janitor.md) and the
[cache-size ADR](2026-09-03-bound-the-cache-by-total-size.md) name.

## Revisit when

A user needs the start of a crash loop longer than the row limit covers, or the history of a
deleted object ([#1722](https://github.com/kubetail-org/kubetail/issues/1722)).
