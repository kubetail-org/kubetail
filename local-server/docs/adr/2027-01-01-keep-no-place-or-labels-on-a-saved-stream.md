---
title: Keep no place or labels on a saved stream
date: 2027-01-01
scope: local-server
status: Accepted
---

# Keep no place or labels on a saved stream

## Context

Amends [Keep a cluster cache's log lines in a file of its own, evicted by
read](2026-10-17-the-log-cache.md): its point that a stream's place, labels and times are a
snapshot from the mirror.

Each row of `streams` kept the pod's node, region, zone, OS, arch and labels, and whether the
container was the pod's default. They were there so a view could read a pod the cluster no longer
has. [Show the previous and current runs of living
pods](2026-12-22-show-the-previous-and-current-runs-of-living-pods.md) ended that: a view reads
only the pods the mirror holds, and the mirror tells where each runs and which container is its
default.

So nothing read the snapshot, and it still cost. Every page compared it. A label that changed
took the file's write lock. Two statements kept the default mark right across a pod's rows, and
every resolve read the labels out of each pod's body.

## Decision

**A `streams` row holds what names an instance, its pod's UID, and its times.** It is the
namespace, pod, pod UID, container, `container_id`, `started_at` and `finished_at`.

- **The pod's UID stays**, since the janitor asks by it which pods are gone.
- **The times stay**, since the trim and `dropUnproven` cut a stream by them. A time once known
  is kept.
- **`PutStreams` writes only a new row or a time the file did not know.** Any other filing takes
  no write lock.
- **The seven columns go by an edit to `0001_init.sql`.** The same edit folds in
  `0002_chunks_is_replaced.sql`. A file made before it is refused and not upgraded. A shipped
  schema changes only by a new migration
  ([ADR](../../../apps/desktop/docs/adr/2026-11-08-a-shipped-schema-changes-only-by-a-new-migration.md)),
  and this one has not shipped: no desktop release reads `<cache>/server/logs/`.

## Alternatives considered

- **Keep the columns, unread, for a later view of deleted pods.** That view also needs the
  deleted pod's owners and a way to report holes nobody can see. What a row must keep is decided
  with it, and a value nobody reads is a value nobody notices is wrong.
- **Keep the columns and stop updating them.** The rows would state a place and labels that may
  be out of date.
- **A third migration that drops the columns.** It would carry old files forward, at the cost of
  a migration and its test for a file that is a cache.

## Consequences

`PutStreams` is two statements and a lookup, and a resolve reads no labels. No page or tail
answers differently.

The file cannot say where a deleted pod ran or what its labels were. A file made before this
change fails to open until it is deleted, which discards its saved logs.

## Revisit when

A view reads the saved logs of pods the cluster no longer has.
