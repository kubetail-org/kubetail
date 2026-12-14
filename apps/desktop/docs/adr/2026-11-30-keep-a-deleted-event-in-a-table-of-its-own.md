---
title: Keep a deleted event in a table of its own
date: 2026-11-30
scope: local-server
status: Superseded by [2026-11-30-key-a-deleted-event-by-its-uid-and-search-events-with-like](2026-11-30-key-a-deleted-event-by-its-uid-and-search-events-with-like.md)
---

# Keep a deleted event in a table of its own

## Context

The cluster cache keeps a deleted object and its history for 30 days
([deleted-objects ADR](2026-11-30-keep-a-deleted-object-and-its-history-in-a-table-of-its-own.md)).
Its events went when the API server dropped them, an hour after each last recurred, so KubeQuery
joined `deleted_objects` to `events` and found nothing. Events hold what the histories do not:
scheduling failures, probe messages, image pull errors, evictions.
[#1796](https://github.com/kubetail-org/kubetail/issues/1796) asked to keep them. It was built in
#1812, #1815 and #1817.

A deleted event is not a fact about the cluster. Nearly every one is the server's TTL; a deleted
namespace, a `kubectl delete event` and a relist that could not read an event look the same to
the cache. A busy cluster also deletes far more events than objects.

## Decision

A watch delete or a relist's prune of an event copies it to `deleted_events` before deleting it
from `events`, in the same transaction. `ClearKind` of core Events empties both tables; clearing
the cache removes the file.

- **A table of its own.** `events` stays what the cluster has now, for the dashboard snapshot,
  the cached-data watch, the relist's prune, `KindsIn` and the `kind_counts` triggers.
- **One id for an event's whole life.** `events.id` is `INTEGER PRIMARY KEY AUTOINCREMENT`, and a
  `deleted_events` row keeps the id its `events` row had. `AUTOINCREMENT` stops SQLite reusing
  the id of a deleted newest row. A uid written again is live again under a new id, and its
  `deleted_events` row goes.
- **One search index.** `events_fts` indexes the `events_text` view, both tables by id. A kept
  delete leaves its entry; a trimmed or cleared deleted event takes it.
- **No body.** The columns hold what a question reads; the body would be over 40% of a kept row.
  There is no `relisted` or `confirmed_at`: nothing happened in the cluster to confirm.
- **Kept by its own limits.** A deleted event does not go with its involved object's
  `deleted_objects` row, and that row does not hold it.
- **Three limits**, at each history sweep: `HistoryTTL` (30 days) from `at`, the cache's own
  clock; the newest `DeletedWarningEventsMax` (50,000) `Warning` events; and the newest
  `DeletedOtherEventsMax` (100,000) others. The caps order by `(seq, id)`, since one prune gives
  every event it removes one `seq`. Each limit deletes in batches of 1,000.
- **KubeQuery's `events` view is both tables**, `UNION ALL`, with `deleted_at` and a null `body`
  for a deleted event. The prompt says a delete is not something that happened, and names the
  query shapes that read both tables whole.

The caps come from the size budget. On 100,000 synthetic events a deleted event took 675 bytes
with its indexes and search entry, against 1,180 with its body, so 150,000 take about 100 MB, 5%
of the 2 GiB `SizeLimit`, as the deleted objects were given. A batch of 1,000 past a cap holds
the writer about 16 ms; a prune of 20,000 events about 0.4 s. The deletion rate of a busy cluster
was not measured, so the caps are provisional.

## Alternatives considered

- **A `deleted_at` column on `events`.** Search would work unchanged, but every live read would
  need the filter, and the `kind_counts` triggers would count deleted rows. One missed filter
  shows the dashboard an event the cluster dropped.
- **A second search index for `deleted_events`.** The prompt's `rowid IN (SELECT rowid FROM
  events_fts(…))` would need two forms, and the view two rowid spaces.
- **Tie an event to its object's `deleted_objects` row.** Most events are about objects still
  live, and an event's `involved_uid` may name no cached object at all. A kept object would hold
  its events past their limits.
- **Keep the body.** It nearly doubles a row for fields, such as `involvedObject.fieldPath`, that
  a column can hold when a question needs them.
- **One cap.** A burst of `Normal` events would push out the `Warning` ones.

## Consequences

Every event upsert writes `sqlite_sequence`, an update included; in memory an update was about
27% slower. A prune copies each event it removes. A new path that deletes from `events` must
choose whether it keeps the event, and one that keeps it copies with the delete's own predicate.
An event's message, which nothing redacts, stays on disk up to 30 days rather than about an hour
(DATA-11).

## Revisit when

A busy cluster's measured deletion rate makes the caps reach back too little, or deleted events
crowd the cache; or the `AUTOINCREMENT` cost shows on a real cluster.
