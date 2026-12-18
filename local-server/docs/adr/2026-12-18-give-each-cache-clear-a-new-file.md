---
title: Give each cache clear a new file
date: 2026-12-18
scope: local-server
status: Accepted
---

# Give each cache clear a new file

## Context

`internal/kubestore` keeps one SQLite file per cache behind a refcounted `Manager`
([one store per cache](2026-08-26-cache-store-per-cache.md)). A `Clear` closed the cache's file,
deleted it and created a fresh one at the same path, all under the manager's one lock. A `Store`
resolved its file on every call, so the claims held across the clear followed it to the new file.

Closing a file waits for every operation in flight on it, and then for its pools under
`sqlitepool.CloseBudget`. For that whole time every open, read, write, release and `Stats` call on
every cache waited for the lock. One slow query on one cache stalled the dashboard for all of
them (#2507).

The same path was the reason the lock had to be held. A reader that looked mid-clear found no
file, or a file with no tables. And SQLite deletes a WAL by path when a file's last connection
closes, so a connection left open on the old file would delete the new file's WAL.

## Decision

**Each clear moves the cache to a new generation, and each generation has a path of its own**:
`<cacheID>.g<generation>.db`. No generation is ever given another's path. A slow connection of
a cleared file can only ever reach its own path.

- **The highest generation with a main file on disk is current.** The first touch of a cache in a
  process lists its files, takes that generation, and deletes every other path. With no main file,
  the current generation is numbered above every path on disk, sidecars included, so a WAL a
  delete left never shares a path with a new file. There is no pointer file to keep in step.
- **A `Store` is bound to one generation for life.** A clear ends it with `ErrCleared`, a remove
  with `ErrRemoved`, the manager's `Close` with `ErrClosed`, and its subscriptions end. A store
  that followed the clear would re-read an empty file under a reader that held a full one, and a
  collection watch would report a `Deleted` for every row. The sync session claims the new
  generation after the clear, and the cached-data readers end and bind again, as they already did
  for a teardown.
- **Each cache has its own lock, and a clear holds it only for the switch.** The old file's close
  and delete run under no lock. A file stays listed as retired until its close succeeds, and no
  delete reaches a retired file's paths, so a `Remove` or a second clear beside a slow one never
  deletes a file still closing. The manager's own lock guards only its map of caches.
- **An idle cache's file is closed and opened again at the same path.** That is the one path ever
  opened twice. A close that runs out of budget keeps the file, and the next open of that cache
  waits its pools out first.
- **`Close` is final for opens.** An open after it answers `ErrClosed`; a remove, clear, `Stats`
  or release still runs, so a teardown after a shutdown can finish.

A watch ends cleanly on `ErrCleared` as it does on `ErrRemoved` and `ErrClosed`
([the cached-data read loop](2026-08-26-cached-data-read-loop.md)).

**Released builds' `<cacheID>.db` files are abandoned, by the maintainer's decision.** The
releases that wrote them (`desktop/v0.1.0` to `v0.1.2`) have no users whose caches need keeping,
and a cache is a mirror the next sync refills. No migration ships; the old file is left on disk.

What the old ADR decided and this keeps: one file per cache with its own migrations, a
refcounted manager that is the only way to a store, `OpenExisting` as the door that never creates
a file, `Stats` measuring the sidecars beside the main file without a claim, and `Remove`
tombstoning the id for good.

## Alternatives considered

**Keep one path and make every caller wait.** The waits were the bug.

**A pointer file naming the current generation.** It is a second write that has to agree with
the directory, and a crash between the two leaves them disagreeing. The listing is the truth
already.

**Migrate `<cacheID>.db` to generation 0.** It costs a code path every later release carries, for
caches nobody needs to keep.

## Consequences

A clear's slow half delays no other cache and no new claim on its own cache. A store held across
a clear fails every call, so its holder must claim again: the sync session does so after
`RunWithCacheSyncStopped`, and the one-shot callers release and reopen.

**A clear is atomic across a restart.** A clear of a cache that had a file makes the new
generation's file, empty and migrated, under a temporary name no listing takes as a cache's file.
It checkpoints that file, so the file alone holds the schema, renames it into place and syncs the
directory, all before it retires anything. From then on that file is the highest on disk, so a
crash, a power loss, or a close or delete that fails never brings the cleared rows back. A create
that fails is a clear that never happened: the claims keep their file, and a restart serves it.
A clear whose directory sync fails has still cleared the cache, and reports the failure, since a
power loss may undo it. Windows cannot sync a directory, so there a power loss can still undo a
clear.

A directory or link under a cache's name is never opened or deleted, but its generation is never
used again. A clear at the last generation is refused rather than wrapped to 0.

A path that will not delete is logged and left, and the next clear or remove tries it again.

## Revisit when

The first touch of each cache lists the whole caches directory, so a process with many caches
lists it many times at startup. If that shows up, list once per manager and hand each cache its
paths.
