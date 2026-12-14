---
title: Grant a folder to every chat on one cluster
date: 2026-12-09
scope: cross-cutting
status: Accepted
---

# Grant a folder to every chat on one cluster

## Context

A folder grant was for one chat or for every chat on every cluster
([a folder grant is its own row](../../../../local-server/docs/adr/2026-11-24-a-folder-grant-is-its-own-row-and-a-mode-and-a-rule-belong-to-a-cluster.md)).
The common folder is an infrastructure repository per environment, useful only in chats on that
environment's cluster. An always grant opened it to every cluster's chats, where the model could
mistake one environment's code for another's and every sandboxed command could read its state
files. A chat's grant was scoped right but had to be made again in every chat. `app.db`'s schema
is still one `0001_init.sql` until `desktop/v0.1.0` ships.

## Decision

An always grant names one cluster's record or none. `folder_grants` gains `cluster_id`,
referencing `clusters` with `ON DELETE CASCADE`; a `CHECK` refuses a row naming both a chat and a
cluster, since a chat's grant applies on its chat's cluster alone. One row per folder in each
place, a cluster being a place: a grant naming several clusters is several rows.

`services/foldergrants` takes a `Place` (`ChatID`, `ClusterID`, or neither for every cluster) for
`List`, `Grant` and `Revoke`. `ForRun(ctx, clusterID, chatID)` reads the chat's grants, then the
cluster's, then every cluster's. A chat's run names its chat's stored cluster, never a send's
argument. A grant for a cluster that is gone or marked for deletion is `ErrNotFound`. A write to a
cluster's grants notifies `appdb.ClusterFolderGrantsKey`.

A folder in more than one place a run reads is granted with the wider access, as
`foldercheck.Set` already resolves overlapping grants: the user granted each, and no grant
narrows another.

`folderGrant` and `folderRevoke` take an optional `clusterID`, refusing an empty one as not found;
`folderGrantsStateWatch` takes one and answers the cluster's grants in `cluster`. Settings ›
Folders picks the scope of its *Custom* group with `ScopePicker`.

## Alternatives considered

- **A grant naming a list of clusters.** One row per folder per place keeps the upsert, the revoke
  by place and the cascade as they are; a list would need its own table or a JSON column, and a
  cluster's delete would edit rows rather than remove them.
- **Narrowest grant wins.** A chat's read grant would then shut a folder an always grant opens
  read-write, so a grant could take access away, which no other grant does.
- **Derive the run's cluster from the chat in SQL.** A run with no chat yet, a send that creates
  its chat, has a cluster and no chat row to read it from.

## Consequences

A cluster's folders reach only its chats, with no grant to repeat per chat. Every caller of
`ForRun`, `Stored` and `StoredIn` must pass the chat's stored cluster: one that passes another
cluster's widens the run to that cluster's grants. The transcript's offer under a failed command
still grants for the chat or every cluster.
