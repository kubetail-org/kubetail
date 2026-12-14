---
title: Drop the server UID from memories
date: 2026-12-01
scope: local-server
status: Accepted
---

# Drop the server UID from memories

## Context

The [memory ADR](../../../apps/desktop/docs/adr/2026-09-24-memory-is-rows-scoped-to-a-cluster-or-every-cluster.md) recorded the
cluster's server UID on every write to `memories.server_uid`, read by nothing, so that notes
written before a cluster was rebuilt could be flagged later. Filling it took a lookup into the
cluster service on every write (`serverUIDLookup` in `internal/app`).

[#1875](https://github.com/kubetail-org/kubetail/issues/1875) proposes asking the user once per
cluster when its kube-context comes to reach another server, and deciding then what happens to
everything kept for the cluster, memories included. That answers the question per cluster, not
per note, so the column has no reader to wait for.

This ADR replaces the memory ADR's point 5 ("The server UID is recorded on every write and read by
nothing yet") and its alternative "Flagging notes written before a rebuild".

## Decision

**A memory records no server UID.** `memories` in `app.db`'s `0001_init.sql` has no
`server_uid` column and no `CHECK` naming it, `memory.New` takes the DB alone, and `Memory` has no
`ServerUID`. Nothing has shipped, so the column goes from the initial schema rather than by a
migration.

A server change reaches memories, if at all, through the cluster-level event #1875 specifies.

## Alternatives considered

- **Keep the column until #1875 is built.** It costs a cluster-service read on every write and a
  column nothing reads, for an answer #1875 gives without it.
- **Flag each note written against another server.** A kind or minikube cluster gets a new UID
  each time it is recreated, so a flag would fire on every note, and the user would answer the
  same question once per note instead of once per cluster.

## Consequences

- Nothing says which server a note was written against. If #1875 decides a kept note should say
  so, it adds a column of its own.
- Finding a cluster's memories by UID across renamed or aliased contexts has nothing to index.

## Revisit when

A decision needs to know, per note, which server it was written against.
