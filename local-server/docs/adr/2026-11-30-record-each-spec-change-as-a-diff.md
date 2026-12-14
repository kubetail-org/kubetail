---
title: Record each spec change as a diff, masked when it is written
date: 2026-11-30
scope: local-server
status: Accepted
---

# Record each spec change as a diff, masked when it is written

## Context

The cluster cache records how an object's status changed, and keeps a deleted object's history
([deleted objects ADR](2026-11-30-keep-a-deleted-object-and-its-history-in-a-table-of-its-own.md)).
KubeQuery could find when a failure began, but not the question that follows: which change caused
it. [#1723](https://github.com/kubetail-org/kubetail/issues/1723) asked for a table of generation
numbers. It was built in #1781 as a table of diffs instead.

## Decision

Each write that changes an object's **tracked part** adds a `spec_changes` row: when the cache saw
it, `relisted`, and `changes`, a JSON array of one entry per field that changed, with its path and
its old and new values (`specdiff.go`).

- **A diff, not a generation or a snapshot.** A generation says something changed, not what, and
  ConfigMaps, Secrets and RBAC objects have none. A diff names the field, and a row stays small:
  a value over 1 KiB is replaced by its length, and a row holds at most 64 entries and 16 KiB.
- **The tracked part** is the stored body without `status`, `apiVersion`, `kind` and every key of
  `metadata` but `labels` and `annotations`. It needs no list of kinds. Labels and annotations are
  in it because other objects act on them: a selector matches labels, and an ingress controller
  reads annotations. EndpointSlice is left out: its endpoints are state its controller derives.
- **A list of named items is compared by name**, so adding a container is one entry, and a
  reorder is an entry of its own, since init containers run in order.
- **No row for a create or a delete.** `created_at` and `deleted_objects` already record them;
  the `spec_changes` view shows a top-level object's delete beside its changes.
- **Values are masked when the row is written**, by the rules KubeQuery's renderer uses
  (`safe.MaskCredentials`). A diff moves a value away from the key or `name` that marks it as a
  credential, so the renderer could no longer tell. The differ compares the original values, so a
  changed credential is still an entry, with `old` and `new` as `[redacted]`.
- **A Secret's change is found without its values.** A value is a fingerprint, so a changed one is
  a masked entry at its key. When a Secret's `resourceVersion` moves and nothing the cache can
  compare changed, the row has one entry saying its values may have changed.
- **A write under the stored `resourceVersion` records nothing.** The server did not write the
  object, so only the cache's projection moved, as when the fingerprint key changes. The stored
  body is not even read.
- **`seq` orders one object's rows and nothing more.** Each kind has its own stream, so a Pod's
  failure can be written before the ConfigMap change that caused it.
- **Every history and change row carries its write's `resourceVersion`**, and a deleted object
  its watch delete's. On an etcd-backed API server it is etcd's revision, one counter for core
  kinds and custom resources, so it gives the server's order across kinds, for a change a relist
  found late too. The API calls it opaque, and an aggregated API or a resource in a separate etcd
  counts on its own, so the prompt has the model compare it as an integer and say when it did.
  Without it, a change seen after a failure's onset stays a suspect.
- **`relisted` marks a row a relist wrote**: the change happened at some time since the kind was
  last listed, which can be days.
- **A crash loop's onset is read off the kubelet's run times.** `container_status_history` keeps
  `lastState.terminated`'s `startedAt` and `finishedAt`, and `crash_loop_onsets` begins a loop
  after the latest run of ten minutes, when the kubelet starts its back-off over. The cache's own
  times cannot measure a run: a readiness change splits one run, and a sync gap is no run.
- **The prompt gives rules, not queries.** It names `spec_changes`, `crash_loop_onsets` and
  `related`, and states how to read them: the onset, then the nearby changes of what `related`
  lists and of the namespace, ordered by `seq` then `uid`. The model writes the query, and
  KubeQuery's deadline and row limit bound it.
- **`related` reads today's links.** It lists an object's owners, references, selectors and
  node as the cache holds them now. A change that removed its own link is found only in the
  namespace, which is why the prompt reads both.
- **No newest row is kept.** The age limit removes every row past `HistoryTTL`, unlike the status
  histories': the current spec is in `objects`, and a deleted object's last body in
  `deleted_objects`. Each object keeps its newest 100 rows.

Every Pod adds a row or two, kept with the deleted Pod, so `DeletedObjectsMax` falls from 14,000
to 13,000 to keep deleted objects near 5% of the 2 GiB `SizeLimit`.

## Alternatives considered

- **A generation table**, as the issue asked. It cannot say what changed, and many kinds have
  no generation.
- **A snapshot of each spec.** A Deployment is kilobytes; most changes are one field, and the
  model would have to diff the snapshots itself.
- **Mask at read time, as KubeQuery does for a body.** A diff entry loses the context the
  renderer masks by.
- **Ship the suspect queries in the prompt.** They fixed choices the model is better placed to
  make, and every review of them found a rule they got wrong. Views carry the rules that need
  code, such as the onset; the prompt states the rest.
- **Order across kinds by time.** The cache's clock is when it saw a write, and the server's
  `managedFields` times are per manager, to the second, and absent on a status write.
- **Measure a run from the cache's own history rows.** A readiness change or a sync gap misreads
  it.
- **Record links as they were at each change.** Every link table would need a history of its
  own.

## Consequences

A write whose tracked part moved reads and diffs the stored body; a status update costs one hash
and one lookup, and a page of 500 status updates is about 3% slower. A spec change is recorded
before the object row is written, since the diff reads the row the write replaces. The table is
an entry of `historyTables`, so every clear and limit reaches it. An object a controller rewrites
on a timer adds a row per rewrite, up to its 100.

## Revisit when

Rows that controllers write on a timer crowd out real changes, or the model needs what an object
depended on at a past time.
