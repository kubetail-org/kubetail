---
title: A collection watch frame carries its item whole
date: 2026-12-19
scope: cross-cutting
status: Accepted
amends:
  - [A window names its cluster by ID in the URL](2026-12-19-a-window-names-its-cluster-by-id-in-the-url.md)
---

# A collection watch frame carries its item whole

## Context

A collection watch frame's item is nullable, so that the `Bookmark` can leave it out. When a
non-null field under the item failed, GraphQL nulled the item, and Local-Server sent an `Added` or
`Modified` with an `id` and a null item. A field failed on a zero `Time!`, which gqlgen marshals
as null with an error, or on a resolver error: stored JSON that did not parse, a nested list whose
read failed, or `ClusterPrincipal.permissions`, which always failed.

The webview folded such a frame into an *unresolved* id, kept the item's last row and counted it
in the list. Every view over a list then had a state to handle: the active cluster, the cluster
picker, the chats, the log window, the memories and the inbox each drew an "unreadable" branch,
and a default cluster was chosen only from a *settled* list, one with nothing unresolved.

## Decision

**An `Added` or `Modified` always carries its item, and a publisher that cannot build one ends
the stream.** Three layers hold it:

1. **No resolver under an item fails by its data.** `monitor.MonitorTarget` carries its unknown
   signals and `monitor.Incident` its subject's attributes parsed, so their resolvers have no
   error path; the monitor's watches compare records by value. The nested lists under a cluster,
   a cache and a cached kind, and `permissions`, are nullable, so a failed read nulls that field
   alone; an empty read still answers `[]`.
2. **A frame whose item went null ends the stream.** `SubscriptionFailureExtension` reads each
   collection watch frame's errors against the operation's selection. When one nulled the item, it
   sends the errors in the frame's place, marked `subscriptionFailed: "stream"`, and cancels the
   operation. The webview reports the failure and reconnects, as for any drop: it holds a live
   list, and a replay that fails before its `Bookmark` holds nothing
   ([hold at the fold](2026-12-18-hold-a-watchs-last-result-at-the-fold.md)).
3. **A test keeps the inventory true.** `TestCollectionWatchItemsStayWhole` fails on a non-null
   field with a resolver under any frame's item that its reviewed list lacks, and
   `TestACollectionWatchEndsOnAFrameWhoseItemWentNull` holds a case per watch.

`collectionWatchReducer` folds `items` alone and ignores an upsert with no item. A default cluster
is chosen from a live list.

## Alternatives considered

- **Keep handling a null item in each view.** Every new view over a list would need the branch,
  and a list with an unresolved id could never be trusted as whole, so the active cluster needed a
  standing for it. A frame that cannot be built is a failure of the read, and the read already
  reports failures.
- **Make every field under an item nullable.** It would move the null down to each field, and
  every view would handle a missing timestamp or label instead of a missing row.
- **Drop the failing row from the stream.** The list would then lack a row that exists, and a
  view would read its absence as a deletion.

## Consequences

- A row that fails on every read ends every replay, and its list stays failed. That is the honest
  state: the list cannot be read whole.
- A new resolver under an item must be nullable, unable to fail, or reviewed into the test's list.
- A zero timestamp is not prevented at its source; the ended stream reports it.

## Revisit when

A collection watch needs to serve a row that is legitimately partial.
