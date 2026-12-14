---
title: Keep a deleted object and its history in a table of its own
date: 2026-11-30
scope: local-server
status: Accepted
amended_by: [Record each spec change as a diff, masked when it is written](2026-11-30-record-each-spec-change-as-a-diff.md)
---

# Keep a deleted object and its history in a table of its own

## Context

The cluster cache records how each object's phase, conditions and containers change
([history ADR](2026-11-30-record-phase-condition-and-container-history-in-place-of-a-status-summary.md)).
It deleted that history with the object, which lost the history most worth asking about: the
crash-looping Pod a rollout replaced, the Pod evicted from a node, the Pod of a failed Job.
[#1722](https://github.com/kubetail-org/kubetail/issues/1722) asked to keep it, so KubeQuery can
answer "what happened to the Pod that was here an hour ago?". It was built in #1780.

## Decision

Every delete from `objects` writes a `deleted_objects` row first: the object's identity, its
controller, its node, its creation time, and the position and time of the delete. Core Events
leave none.

- **A table of its own.** `objects` holds what the cluster has now, and every statement, view and
  `kind_counts` trigger that reads it assumes so.
- **The history and the links live as long as that row.** The history tables (`historyTables`)
  and the link tables, `labels`, `refs`, `selectors`, `selector_terms` and `owner_refs`
  (`linkTables`), are not cleared by a delete. `cascadeTables` clears only what an object is now,
  its `containers` and `conditions`. The links say what the object used and what selected it,
  which is what a question about a deleted Pod needs; they are kept as they stood, not as the
  cluster is now. A history or link row's uid is always in `objects` or `deleted_objects`.
- **Only a top-level object keeps its last body**, up to 64 KiB compressed. A controlled object's
  body is not kept: a busy cluster deletes thousands of Pods a day. Its owner's template is the
  closest record of its spec, though it lacks what was added to the Pod itself, such as an
  injected container.
- **An object's controller is a column of its own row**, `objects.owner_uid`, so its deleted row
  can name the controller without reading `owner_refs`.
- **`relisted` says how the cache learned of the delete.** 0: the watch reported it. 1: a relist
  found the object missing, so it went at some time since the last list, or the cache could not
  read its body and the cluster may still have it. A later watch delete sets a relisted row to 0
  and keeps the rest.
- **A uid that comes back starts again.** Writing it deletes its `deleted_objects` row, its
  history and its links first. The recorded delete was wrong, so the history across the gap cannot
  be described.
- **`ClearKind` removes the kind's deleted objects too**, with the history and links of both.
  After a user clears a kind, nothing of it can be read. A clear is not a delete in the cluster,
  so it leaves no row.
- **The janitor bounds the table** at each history sweep: rows older than `HistoryTTL` go, the
  newest `DeletedObjectsMax` (14,000) stay, and kept bodies sum to at most
  `DeletedBodiesMaxBytes` (64 MiB). A trimmed row takes its history and links with it, in
  batches of 1,000.

The limits were set by measurement. With no cluster reachable, a mix of nine Pods to one
top-level object, built from the test fixtures, came to about 113 MB for 15,000 deleted objects
with their links. That passes 5% of the 2 GiB `SizeLimit`, so the count is 14,000, about 105 MB.
Without a body budget, 15,000 bodies of 64 KiB would take 940 MiB.

This replaces the history ADR's rule that history is deleted with its object.

## Alternatives considered

- **Mark the `objects` row deleted.** Every reader of `objects` would need the filter, and the
  `kind_counts` triggers would count the mark. One missed filter reports a deleted object as
  live.
- **Keep the history and drop the links.** A deleted Pod could no longer say which ConfigMaps it
  read or which Service selected it, which is what a question about its failure needs.
- **Keep every body.** A busy cluster's Pods would fill the cache, and the owner's template says
  most of what the body would.
- **Merge a revived object's history across the gap.** A condition that went away in the gap would
  have no row to say so, and the history would claim a continuity it does not have.
- **Leave a cleared kind's deleted objects.** The user's clear would leave readable data of the
  kind behind, and a kind no longer served would keep rows nothing trims by kind.

## Consequences

Every delete writes one more row, and a relist prune of 500 Pods takes 23 ms. A full write also
runs one `DELETE` on `deleted_objects` for the revival. The janitor holds the writer for up to
40 ms a batch. A new side table must join `historyTables`, `linkTables` or `cascadeTables`, and
`ClearKind`, for the kind's live and deleted objects; tests assert after every kind of delete
that each history row's uid is in `objects` or `deleted_objects`.

A preferred-version change clears the old version, so its deleted objects and their history are
lost.

## Revisit when

Measurements on real clusters show deleted objects crowding the cache, or a user needs a deleted
object's history across a preferred-version change.
