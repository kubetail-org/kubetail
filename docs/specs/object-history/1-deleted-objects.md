# Keep deleted objects and their history

Step 1 of [object history](README.md). Answers [#1722](https://github.com/kubetail-org/kubetail/issues/1722).

## Summary

When an object is deleted, the cache deletes its history with it. That loses the history most worth asking about: the crash-looping Pod a rollout replaced, the Pod evicted from a node, the Pod of a failed Job.

This step keeps it. A deleted object leaves one row in a new `deleted_objects` table: what it was and when the cache saw it go. Its history rows stay, and they go when that row goes.

The chat model's SQL tool, KubeQuery, can then answer "what happened to the Pod that was here an hour ago?".

## How it works

**1. Every row deleted from `objects` leaves a row.** The row holds its uid, kind, namespace, name, controller owner, node, creation time, and the position and time of the delete. Core Events are not in `objects`: they have their own table and delete paths, and leave nothing.

**2. The histories are not deleted with the object.** They stay, keyed by the same uid.

**3. A history row's uid is always in `objects` or in `deleted_objects`.** Nothing else keeps a history row reachable, so this is the invariant every writer and the janitor hold.

**4. A deleted object's history lives as long as its row.** When the janitor trims a `deleted_objects` row, it deletes that uid's history in the same transaction.

**5. The last body is kept for a top-level object only.** A top-level object has no controller owner: a Deployment, a ConfigMap, a NetworkPolicy, a bare Pod. Its body exists nowhere else. The body of a controlled object, such as a ReplicaSet's Pod, is not kept: a busy cluster deletes thousands a day. Its owner's template is the closest record of its spec. The template lacks what was added to the Pod itself, such as a container an admission webhook injected or the node it ran on. A body larger than 64 KiB compressed is not kept either.

**6. `at` is when the cache saw the object go, and `relisted` says how.** A delete the watch delivered has `relisted = 0`. One a relist found, because the object was missing from the list, has `relisted = 1`: the object went at some time since the cache last listed its kind, and `seq` does not order it against rows of other kinds. A relist also prunes an object whose body it could not read, so with `relisted = 1` the cluster may still have the object. A watch delete of an object a relist pruned finds no row in `objects` to record. It sets the prune's row to `relisted = 0` and leaves its `seq`, `at`, body and history.

**7. A uid that comes back starts again.** A relist can prune an object the cluster still has: the relist writer skips a body it cannot project, and the sweep that follows prunes the row it held. A later list can return it. An etcd restore can bring back an object the watch deleted, by the watch or by a relist. Writing such an object deletes its `deleted_objects` row and the history kept under its uid, and then writes it as a new object. The delete the cache recorded was wrong, so what happened in between cannot be described: a condition that went away in the gap would have no row to say so. Its histories then hold what a new object's hold.

No write of a uid is stale, so the rule needs no order. The store's one writer, `kubesync`, runs a kind's list and its watch in turn, never at once (`kinds.go`: `open`, `coldList`, `openWatch`), and commits the cookie with each row, so a resumed watch starts past any delete it applied. A second writer of a kind would break this, and the history with it.

### What is not kept

The tables that hold an object's current state are still deleted with it: `labels`, `containers`, `conditions`, `refs`, `selectors`, `selector_terms` and `owner_refs`. A deleted object has no current state.

### Answers to the issue's questions

1. **What is kept?** The columns in rule 1, and the last body of a top-level object (rule 5).
2. **Where?** A table of its own. A mark on the `objects` row would change every statement that reads `objects`, and the `kind_counts` triggers.
3. **How long?** Until the first history sweep past `HistoryTTL` from the delete, 30 days, or until the count limit trims it. The history sweep runs when the cache opens and once per `HistorySweepInterval`, an hour, while it is open. A cache the app has not opened is swept by no one, so a row outlives either while it stays closed. Its history ages out in full with it (rule 4). Until then a history keeps its newest row, as a live object's does, with the exception a live object's has: a history that ends in a removed phase or condition older than `HistoryTTL` goes whole.
4. **How much can it grow?** Each history sweep trims the table to `DeletedObjectsMax` rows, 14,000, so between two sweeps a burst of deletes can pass it. `HistoryMaxRows` bounds each history, and one object has several: a Pod has one for its phase, one per condition type and one per container. So a deleted Pod with five conditions and three containers can hold 900 history rows, though a healthy one holds a few dozen. Kept bodies have a budget of their own, `DeletedBodiesMaxBytes`, 64 MiB: without one, 15,000 bodies of 64 KiB would take 940 MiB of the cache's 2 GiB limit alone. `Retention.SizeLimit` counts all of it as it counts everything in the file. Task 4 measured the sizes and set the count from them.
5. **`ClearKind` and a cache clear?** `ClearKind` removes everything the cache holds of the kind: its live objects, its `deleted_objects` rows, and the history of both. It writes no `deleted_objects` rows, since clearing is not a deletion in the cluster. It has two callers, the user's clear of a kind and the teardown of a kind that is no longer mirrored, and it does the same for both: after a user's clear, no body or history of that kind can be read. Its scope stays one `(api_version, kind)`, so tearing down a version that is no longer served leaves the rows already written under the new one. It also takes the deleted objects recorded under the old version, with their history: a preferred-version change loses them. A cache clear removes the file. A clear of a kind with no rows, beside 15,000 deleted objects of others, takes 7 ms (`BenchmarkClearAKindBesideDeletedObjects`): its lookups of the kind's deleted objects scan the table, and an index on `(api_version, kind)` would cost every delete a write for a rare operation.
6. **How does KubeQuery show it?** A `deleted_objects` view. The history views include a deleted object's rows. The prompt says a deleted object is not live.
7. **Redaction.** The body kept is the stored body, copied as it is. It was redacted when it was written.

## The schema

One column is added to `objects`:

```sql
    owner_uid  TEXT,   -- its controller owner, from its own metadata.ownerReferences; NULL for none
```

The upsert writes it with the row, and `deleted_objects` keeps it, so a deleted object's controller reads off its own row.

```sql
CREATE TABLE deleted_objects (
    uid         TEXT PRIMARY KEY,
    api_version TEXT NOT NULL,
    kind        TEXT NOT NULL,
    namespace   TEXT NOT NULL,
    name        TEXT NOT NULL,
    owner_uid   TEXT,               -- its controller owner; NULL for a top-level object
    node_name   TEXT,               -- a Pod's node
    created_at  INTEGER NOT NULL,
    seq         INTEGER NOT NULL,   -- the delete's write position
    at          INTEGER NOT NULL,   -- when the cache saw it go
    relisted    INTEGER NOT NULL,   -- 1 when a relist found it missing; see rule 6
    raw_json    BLOB                -- the last body, as objects.raw_json held it; see rule 5
) STRICT;
CREATE INDEX deleted_objects_ns_kind_name ON deleted_objects(namespace, kind, name);
CREATE INDEX deleted_objects_seq          ON deleted_objects(seq, uid);
CREATE INDEX deleted_objects_at           ON deleted_objects(at);
```

`seq` is from the same counter as `objects.write_seq` and the histories. It is the order the cache wrote things: a delete with a higher `seq` than a status change was written after the cache recorded that change, which is not always the order they happened.

KubeQuery's `objects` view reads its `owner_uid` from the new column, not from `owner_refs`, so the view and the delete statements give one answer for an object's controller. The `owners` and `ancestors` views, the monitor's walk and the log resolution keep reading `owner_refs`. Those are the edges the cache holds, and an edge can name an owner the cache does not hold: the views return it as it is, and the monitor checks that its target is live.

## Deleting an object

Each delete path already copies the doomed rows into `deletes` before it deletes them (`logDeletes`). The `deleted_objects` row is written beside it, in one statement per path that carries the path's own predicate. It reads the object's own row and nothing else, so it does not matter what was deleted before it.

```sql
-- stmtRecordDeletedObject: ?1 seq, ?2 at, ?3 uid
INSERT OR REPLACE INTO deleted_objects (
  uid, api_version, kind, namespace, name, owner_uid, node_name, created_at, seq, at, relisted, raw_json)
SELECT uid, api_version, kind, namespace, name, owner_uid, node_name, created_at, ?1, ?2, 0,
       CASE WHEN owner_uid IS NULL AND length(raw_json) <= 65536 THEN raw_json END
FROM objects WHERE uid = ?3
```

Both paths' statements are built by one function, `recordDeleted(relisted, where)`, so the columns and the body rule are written once.

- **`deleteObjectRow`** runs it for a watch delete.
- **`sweepObjects`** runs its own, `stmtRecordSweptObjects`, with the relist prune's predicate and `relisted = 1`. It runs first, and is the only statement of the prune that evaluates the predicate: the deletes log and the objects delete read the rows it wrote, by the write's `seq` through `deleted_objects_seq`. No other statement writes a row with `relisted = 1`, and a transaction prunes one kind once.
- **`ClearKind`** runs neither. Its history statements, `stmtClearPhaseHistoryOfKind`, `stmtClearConditionHistoryOfKind` and `stmtClearContainerStatusHistoryOfKind`, clear the uids of the kind in `objects` and in `deleted_objects`, and `stmtClearDeletedObjectsOfKind` then deletes the kind's `deleted_objects` rows.
- **`at` is `stamp.wall`**, the clock as read, as in the histories.

`cascadeTables` loses its three history entries, and its link tables: `labels`, `refs`, `selectors`, `selector_terms` and `owner_refs`, both an object's edges out and the edges into it. It keeps `containers` and `conditions`, what an object is now. A deleted object keeps its links as they stood (`linkTables`), and they go with its `deleted_objects` row, as its history does: in the janitor (rule 4), a revival and `ClearKind`. An edge into an owner is its child's, and goes only with the child's rows.

`insertObjectRow` gets one statement on its full-write path, `stmtReviveObject`: `DELETE FROM deleted_objects WHERE uid = ?` (rule 7). When it deletes a row, the uid's history is deleted by the by-uid-list statements before `recordHistory` runs. The unchanged-body path reads nothing. When `stmtRecordDeletedObject` copies no row, the object is not live: a replayed delete, or the watch delete of a pruned object. `deleteObjectRow` then runs only `stmtConfirmDeletedObject`, `UPDATE deleted_objects SET relisted = 0 WHERE uid = ? AND relisted = 1` (rule 6), and no cascade, so a live child's edge to the uid stays.

## Limits

Two settings are added to `Retention`, and `HistoryTTL`, which the histories already use, also limits `deleted_objects`.

| Setting | Default | What it does |
| --- | --- | --- |
| `HistoryTTL` | 30 days | Already the histories' age limit. A `deleted_objects` row older than this is removed too. |
| `DeletedObjectsMax` | 14,000 | Each history sweep trims the table to this many rows, newest by `seq`, `uid` breaking a tie. Zero keeps all. |
| `DeletedBodiesMaxBytes` | 64 MiB | The kept bodies sum to at most this, by `length(raw_json)`, the compressed size. Past it the oldest bodies by `seq`, `uid` breaking a tie, are set to NULL, and their rows stay: a prune records its objects at one `seq`, and the budget keeps those of them that fit. Zero keeps all. It holds after a run of the limits: between runs the sum can pass it, and the file also holds SQLite's own overhead. It drops at most 1,000 bodies a statement, so a budget far exceeded never holds the writer for one long `UPDATE`. |

All three run with the history limits, once per `HistorySweepInterval`. The first two remove rows in batches, and one batch is one transaction: delete the `deleted_objects` rows, take their uids from `RETURNING`, and run each history's by-uid-list delete on them. Each batch of the count limit finds its cutoff, the `(seq, uid)` of the newest row it removes, in its own transaction, by stepping over the newest rows in `deleted_objects_seq`. A row a `ClearKind` between two batches made room for is kept.

Each history table is one entry of `historyTables`, with its by-uid-list delete, its clear-of-kind statement and its limits. `ClearKind`, a revival and the janitor reach every history from there.

The existing history limits do not change, and apply to a deleted object's histories as to a live one's. The age limit keeps the newest row of each history, so a deleted object's last known state stays readable until its `deleted_objects` row goes. The end limit still removes a history whose newest row records a removed phase or condition older than `HistoryTTL`.

## KubeQuery

### The `deleted_objects` view

| Column | |
| --- | --- |
| `uid`, `kind`, `namespace`, `name`, `owner_uid`, `node_name`, `created_at` | as stored |
| `api_version`, `api_group`, `version` | split as in `objects` |
| `seq` | the delete's position |
| `deleted_at` | the stored `at` |
| `relisted` | as stored |
| `body` | `body(raw_json)`; null for a controlled object |

The history views do not change. They now return a deleted object's rows too.

### Prompt

The prompt must tell the model the following.

- A deleted object is in `deleted_objects`, not in `objects`. It is not live: never report it as running.
- A history row's `uid` is in one of the two. Join `deleted_objects` to read the history of an object that is gone.
- A deleted object's history ends at its last row. `deleted_at` is when it left the cache. With `relisted` 0 the cluster deleted it, by then or, for one a relist pruned first, after. With `relisted` 1 the cache found it missing after a gap, or could not read it: the cluster may still have it, and when it went, and whether that was before or after a change to another kind, is unknown.
- `events` names an object by `involved_uid`, which matches `deleted_objects.uid`.
- `body` is kept only for an object with no controller owner, and the oldest are dropped when they pass a size budget, so it can be null for any row. For a deleted Pod, its owner's template is the closest record of its spec. It lacks what was added to the Pod itself, such as an injected container. `container_status_history` names the containers the Pod really had, and their images.
- A deleted object keeps its rows in `labels`, `refs`, `owners` and `ancestors`, and has none in `containers` or `conditions`. `selects` pairs only a live selector with a live Pod. Its `owner_uid` is its controller, which may itself be in `deleted_objects`.
- The line that says a history goes with its object is replaced: a deleted object's history stays until its `deleted_objects` row goes.
- Deleted objects are trimmed at each history sweep, when the cache opens and hourly while it is open: past 30 days, and past the newest 14,000. Each of an object's histories keeps about 100 rows: one per condition type and one per container, so an object can have several hundred.

## Tasks

Build these in order. After each one, the checks must pass.

1. **Keep the row and the history.** Add `objects.owner_uid` and the table, `stmtRecordDeletedObject`, `stmtRecordSweptObjects`, `stmtConfirmDeletedObject`, `stmtReviveObject` and `stmtClearDeletedObjectsOfKind`. Remove the history entries from `cascadeTables`, and widen `ClearKind`'s history statements to the kind's deleted objects. Add a test helper that asserts rule 3, and call it from the delete, prune and `ClearKind` tests. These land together: a history row with no `deleted_objects` row is unreachable.
2. **Limits.** Add `Retention.DeletedObjectsMax` and `DeletedBodiesMaxBytes`, the age, count and body statements, and the history cascade.
3. **The view**, with the prompt, its copies and the notes. Point the `objects` view's `owner_uid` at the column.
4. **Measure and document.**
   - Run `BenchmarkWriteAPodPage` on `main` and on the branch, for the cost of `stmtReviveObject`. If a page takes more than 5% longer, stop and raise it on the `wip/object-history` PR.
   - Add a benchmark of a relist prune that deletes a page of Pods.
   - Add a benchmark of one limits run on a cache with `DeletedObjectsMax` deleted objects and nothing to trim, and one of a run that trims a full batch with its history. Both hold the cache's one writer: state how long.
   - Measure, on a real cluster's objects, the bytes a deleted Pod and its history hold on disk, and the bytes a mixed sample holds: Pods with no body beside top-level objects with theirs. If `DeletedObjectsMax` deleted objects of that mix pass 5% of `SizeLimit`, lower the defaults and say so in the PR. No cluster was reachable when this was built: the mix was built from the test fixtures with 36-character uids, nine Pods to one top-level object, and, with each deleted object's links kept, 15,000 of it came to about 113 MB, so the count is 14,000, about 105 MB. The deletes log, which the janitor empties within the hour, is not counted.
   - Write the numbers, the view and example queries in `apps/desktop/docs/notes/kubequery.md`.

## Done when

**The row**

- A watch delete and a relist prune each leave one row, with the object's identity, node, creation time and controller owner.
- **Parent first.** A ReplicaSet is deleted in one transaction and its Pod in a later one. The Pod's row has the ReplicaSet as `owner_uid` and no body. The same holds when a relist prune takes the ReplicaSet's kind before the Pod's.
- Between the two deletes, while the Pod is still live, KubeQuery's `objects` view returns the ReplicaSet's uid as the Pod's `owner_uid`.
- A deleted core Event leaves no row.
- A top-level object's row has its last body. A controlled object's row and an oversized body's row have none.
- A Secret's kept body has `[redacted]` for every value.
- A watch delete's row has `relisted = 0`, and a relist prune's has 1.
- `ClearKind` leaves no row for the objects it clears.
- An object whose `api_version` moved leaves no row.

**The history**

- After a watch delete and after a relist prune, the object's rows in each history remain, and its rows in `labels`, `containers`, `conditions`, `refs` and `owner_refs` are gone.
- After `ClearKind`, nothing of the kind can be read: its live objects, the `deleted_objects` rows and kept bodies of objects of that kind deleted earlier, and the history of both are gone. Another kind's rows are not touched.
- The same holds through each caller: the user's clear of a kind (`CachedKinds().Clear`) and the teardown of a kind that is no longer mirrored.
- After every test that deletes, each history row's uid is in `objects` or `deleted_objects`.

**Coming back**

- An object pruned and then written again unchanged has no `deleted_objects` row, and each history holds exactly the rows a new object's holds: one per thing present, at the write's `seq`, and none from before the prune.
- An object that had a condition before the prune and comes back without it has no row for that condition.
- An object the watch deleted and then written again, by the watch or by a relist, starts again as a pruned one does.
- A watch delete of an object a relist pruned sets its row to `relisted = 0` and keeps its `seq`, `at`, body and history.
- A replayed delete of a ReplicaSet leaves the edge of a Pod written after it went.
- A `ClearKind` between two batches of the count limit makes room for rows the limit would have removed.

**Limits**

- A row older than `HistoryTTL` is removed with every history row of its uid. A newer one is not touched.
- Past `DeletedObjectsMax`, the oldest rows by `seq` go, with their history.
- A zero `HistoryTTL` removes none by age. A zero `DeletedObjectsMax` removes none by count.
- Neither runs on a sweep that a write started, or within `HistorySweepInterval` of its last run.
- A deleted object's histories keep their newest row past `HistoryTTL` until its `deleted_objects` row goes, but one whose newest row records a removed phase or condition older than `HistoryTTL` goes whole.
- Past `DeletedBodiesMaxBytes`, the oldest bodies are NULL and their rows and history remain, over as many batches as it takes. Of the bodies a prune recorded at one `seq`, those that fit keep theirs. A zero keeps every body.

**KubeQuery**

- A query joins `deleted_objects` to `container_status_history` and to `events`, and reads a deleted Pod's last container states and its events.
- KubeQuery's views, prompt, prompt copies and notes describe the view.

**Checks**

- `make lint-desktop vet-desktop test-desktop` passes.
- `make cover-desktop` reports no uncovered changed line.

## Risks

- **A preferred-version change loses the deleted objects of the old version.** Discovery creates the new version's record before it tears down the old one, and the teardown is the old version's `ClearKind`, which takes its deleted objects and their history (rule 5). While both versions sync, a uid the old version records as deleted and the new version writes starts over (rule 7), losing its history a little sooner. Keeping deleted objects across a version change would mean the teardown moving them to the new version.
- **The cache grows.** The count limit bounds the deleted objects, not their history rows: a deleted Pod has a history per condition type and per container, each of up to 100 rows. Task 4 measures the usual case and sets the default from it.
- **A cache over `SizeLimit` pauses its sync.** Nothing evicts history to make room. If measurement shows deleted objects can fill the file, that eviction is work of its own.
- **A revived object loses its earlier history.** Rule 7 says why and when: a relist skipped a body it could not project, and a later one could.
- **A deleted controlled object's spec is not kept.** Its owner's template is the closest record. It lacks what was added to the Pod itself, and the owner may have changed since. Step 2 records how the owner changed.
- **The janitor's limits hold the writer longer.** Batches bound each hold.

## Related work

- [#1721](https://github.com/kubetail-org/kubetail/issues/1721) sets one rule for naming the columns that point at an object. This step follows today's names.
- The `deletes` log does not change. It serves the watch cursors and is kept for an hour.

## Not in scope

- Showing deleted objects in the dashboard.
- Keeping a deleted object's labels, containers or references.
- Keeping a controlled object's last body.
- Evicting history when the cache is over its size limit.

## When it lands

The landing PR does the following for this step.

- **Writes a new ADR** in `apps/desktop/docs/adr/`. It records why a deleted object is a row of its own table and not a mark on `objects`, why its history lives as long as that row, why only a top-level object keeps its body and what its owner's template cannot say, why `ClearKind` removes a kind's deleted objects too, what `relisted` marks, why a deleted object keeps its links and not what it is now, why an object's controller is a column of its own row, why a uid that comes back starts again, and how the count and body limits were chosen.
- **Updates `apps/desktop/sidecar/internal/services/cluster/CLAUDE.md`**, in *The store*: every delete writes `deleted_objects` before the cascade; a history row's uid is in `objects` or `deleted_objects`; a deleted object keeps its history and its links until its `deleted_objects` row goes, and `cascadeTables` clears only what it is now; a new side table joins one of the three lists and `ClearKind`, for the kind's live and deleted objects. If the guide goes over its byte budget, raise the budget and say why in the commit.
- **Updates `apps/desktop/docs/persisted-data.md`**: the cluster cache's row cites `TestConditionsAndHistoryGoWithTheirObject`, which this step replaces. Name the tests that pin the new rule.
- **Updates `apps/desktop/docs/security-model.md`**: a deleted object's last body stays in the cache file until a history sweep drops it, redacted as a live one is.
- **Updates `apps/desktop/docs/notes/kubequery.md`**: the view, the example queries and the measurements.
- **Updates the comments in `0001_init.sql`**: the objects comment says a delete takes the row with it and the deletes table keeps the uid; it now also names `deleted_objects`. The histories' comment says a deleted object's history stays until its `deleted_objects` row goes.
- **Deletes this spec**, removes its row from the sequence's README, and closes #1722.
