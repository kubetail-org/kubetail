# Record phase, condition and container transitions in place of the status summary

Answers [#1719](https://github.com/kubetail-org/kubetail/issues/1719). Branch: `wip/status-transitions`.

## Summary

The desktop app keeps a local copy of each cluster's objects in a SQLite file, the cache. Each object row has a `status_summary` column, and every change to it is saved in a `status_history` table.

The summary is a different thing for each kind of object. For a Pod it is a phase or a container's failure reason. For a Deployment it is `Available 3/3`. For a Service it is its type and IP. So a query cannot rely on it, and its history is hard to read.

This spec removes the summary and its history. In their place, the cache saves three things that Kubernetes itself defines:

1. **The phase**: the object's `status.phase`, such as `Running` or `Pending`.
2. **The conditions**: the object's `status.conditions`, such as a Node's `Ready` or `DiskPressure`.
3. **The container states**: for a Pod, whether each container is running, waiting or terminated, and why.

The cache also keeps a history of each, so a user can ask "when did this change?".

Last, the spec renames the column that holds a Pod's node from `host` to `node_name`.

**Where the code is.** Paths are under `apps/desktop/sidecar/internal/services/cluster/internal/kubestore/` unless stated.

**No migration.** The app has not shipped, so `migrations/0001_init.sql` is edited directly.

**No new read contract.** KubeQuery's views change, but they are still read through `Store.Query`.

## A correction to the issue

The issue says only KubeQuery reads the summary. That is not so. The monitor reads it too: `internal/agent/monitor/kubesignals/statements.go` selects `status_summary` and `host` from the `objects` table. Task 5 changes the monitor to use the new columns.

## How the history works

There are three history tables: `phase_history`, `condition_history` and `container_status_history`. They follow the same seven rules.

**1. One row is one change.** A row is added only when the value differs from what the cache already holds. The cache rewrites every object each time it relists a kind. A rewrite that changes nothing adds no row.

**2. `at` is when the cache saw the change, not when it happened.** This is true of every row. While the cache is watching, the two are close. After the app was closed or lost its connection, `at` is when the cache caught up, and several changes may have happened in between. It is not Kubernetes' `lastTransitionTime`, which Kubernetes does not update when only a condition's reason changes.

**3. `seq` orders the writes.** It is the number of the write that added the row, from the same counter as `objects.write_seq`. One write can add many rows: a relist page writes hundreds of objects under one number, so rows of different histories can share a `seq`. Within one history, each write adds at most one row, so `seq` puts that history's rows in order. The counter is saved in the cache file, so it keeps rising after the app restarts. The clock does not: `at` can go backwards across a restart. Everything that needs "newest" or "in order" uses `seq`, never `at`.

**4. `removed` marks something that went away.** A row with `removed = 1` records that the phase, the condition or the container is no longer on the object. Its other values are NULL. A NULL value on a row with `removed = 0` means only that Kubernetes reported nothing for that field. If the thing comes back, it gets a new row with `removed = 0`.

**5. `initial` marks what the cache found when it first saw the object.** The cache cannot know how long the object had been in that state. So a row written at first sight has `initial = 1`, and the state is at least as old as its `at`.

**6. `revision` shows whether older rows were removed.** It counts a history's rows from 1: the first change the cache recorded is 1, the next is 2, and so on. The limits below delete old rows but never renumber. So if the oldest row of a history has a `revision` above 1, older rows were deleted, and the history does not reach back to its start. Without it, a trimmed history of a phase or a condition would look the same as a complete one.

**7. History is deleted with its object.** Deleting an object, or clearing its kind from the cache, deletes its history.

### What counts as present

- **A phase** is present when `status.phase` is a non-empty string.
- **A condition** is present when the entry in `status.conditions` has a non-empty string `type`. It need not have a status.
- **A container** is present when the Pod's spec lists it with a name. It need not have a status yet.

Something present always has at least one history row. An object with no phase and no conditions has none.

### What counts as a change

| Table | One history per | A row is added when |
| --- | --- | --- |
| `phase_history` | object | the phase appears, changes or is removed |
| `condition_history` | object and condition type | the condition appears, its `status` or `reason` changes, or it is removed |
| `container_status_history` | Pod and container name | the container appears, its `state`, `reason`, `ready` or `restarts` changes, or it is removed |

### Readiness

A row is added when a container's `ready` changes. A container that fails its readiness probe stays `running`, so its state alone does not show the problem. The Pod's `Ready` condition does change, but in a Pod with several containers it does not say which one failed.

### Exit code

A row whose state is `terminated` saves the run's `exit_code`, as the `containers` table does. This is the row a container that is not restarted ends on, such as a failed Job's. It is NULL in any other state.

### Restarts

Each `container_status_history` row also saves three values as they were at that moment: `restarts`, `last_reason` and `last_exit_code`. They are the same values the `containers` table holds: the restart count, and why and how the container's previous run ended.

A row is added when the restart count changes, even if the state does not. This matters because the cache often never sees a container as `terminated`. When a container dies, its status usually goes straight to `waiting` or back to `running`, and the reason it died is only in the previous run's fields. Saving them with each row keeps each termination the cache saw, such as an `OOMKilled` with exit code 137, not just the latest.

**The cache does not see every restart.** If the app was closed while a container restarted three times, the next row shows the count jump from 2 to 5. It holds the reason and exit code of the last of those runs only. The other two, and the time of each, are not known.

### An example

A Pod is running when the cache first sees it at 10:00. At 14:30 its container is killed for using too much memory, and it starts to crash-loop.

`container_status_history`:

| seq | at | revision | name | state | reason | ready | restarts | last_reason | last_exit_code | initial |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 812 | 10:00 | 1 | app | running | | 1 | 0 | | | 1 |
| 5140 | 14:30 | 2 | app | running | | 1 | 1 | OOMKilled | 137 | 0 |
| 5163 | 14:31 | 3 | app | waiting | CrashLoopBackOff | 0 | 1 | OOMKilled | 137 | 0 |
| 5190 | 14:32 | 4 | app | running | | 1 | 2 | OOMKilled | 137 | 0 |
| … | | | | | | | | | | |

Every row here has `removed = 0`. A day later the row limit has deleted the oldest rows, and the oldest one left has `revision` 300. That tells a reader the history no longer shows when the loop began.

The Pod's phase stays `Running` the whole time, so `phase_history` has one row, from 10:00. This is why container states are saved: a crash loop shows up nowhere else.

### Answers to the issue's questions

1. **How is something that goes away recorded?** As a row with `removed = 1` (rule 4).
2. **How is a container identified?** By its name. A name is unique within a Pod, and a query can read it without a join.
3. **One retention time, or one per table?** One for all three. Nothing sets the tables apart.
4. **Which indexes?** See *Indexes* below. `objects` does get an index on the phase.
5. **What is recorded on the first list?** A row marked `initial = 1` (rule 5).

## The schema

Changes to `objects`:

```sql
-- removed: status_summary
-- renamed: host -> node_name
-- added:   phase
    phase      TEXT,   -- status.phase as the object has it; NULL if it has none
    node_name  TEXT,   -- a Pod's spec.nodeName

-- renamed from objects_kind_host
CREATE INDEX objects_kind_node_name ON objects(api_version, kind, node_name);
CREATE INDEX objects_kind_phase     ON objects(api_version, kind, phase) WHERE phase IS NOT NULL;
```

`ready_count`, `total_count` and `restart_count` stay as they are.

The `status_history` table and its index are removed.

New tables. In each, `uid` is the uid of the object the row belongs to, as it is in `labels`, `refs` and `selectors`. `pod_uid` is the same for a Pod, as it is in `containers`. No row in these tables has an id of its own.

```sql
-- Each object's current conditions.
CREATE TABLE conditions (
    uid             TEXT NOT NULL,
    type            TEXT NOT NULL,
    status          TEXT,
    reason          TEXT,
    transitioned_at INTEGER,          -- lastTransitionTime, in Unix milliseconds
    PRIMARY KEY (uid, type)
) STRICT, WITHOUT ROWID;
CREATE INDEX conditions_type_status ON conditions(type, status);

CREATE TABLE phase_history (
    uid     TEXT NOT NULL,
    seq     INTEGER NOT NULL,
    at      INTEGER NOT NULL,
    revision INTEGER NOT NULL,
    phase   TEXT,
    initial INTEGER NOT NULL,
    removed INTEGER NOT NULL
) STRICT;
CREATE INDEX phase_history_uid_seq ON phase_history(uid, seq);
CREATE INDEX phase_history_at      ON phase_history(at);

CREATE TABLE condition_history (
    uid     TEXT NOT NULL,
    type    TEXT NOT NULL,
    seq     INTEGER NOT NULL,
    at      INTEGER NOT NULL,
    revision INTEGER NOT NULL,
    status  TEXT,
    reason  TEXT,
    initial INTEGER NOT NULL,
    removed INTEGER NOT NULL
) STRICT;
CREATE INDEX condition_history_uid_type_seq ON condition_history(uid, type, seq);
CREATE INDEX condition_history_at           ON condition_history(at);

CREATE TABLE container_status_history (
    pod_uid        TEXT NOT NULL,
    name           TEXT NOT NULL,
    seq            INTEGER NOT NULL,
    at             INTEGER NOT NULL,
    revision  INTEGER NOT NULL,
    state          TEXT,
    reason         TEXT,
    exit_code      INTEGER,
    ready          INTEGER,
    restarts       INTEGER,
    last_reason    TEXT,
    last_exit_code INTEGER,
    initial        INTEGER NOT NULL,
    removed        INTEGER NOT NULL
) STRICT;
CREATE INDEX container_status_history_pod_name_seq ON container_status_history(pod_uid, name, seq);
CREATE INDEX container_status_history_at           ON container_status_history(at);
```

The history tables have no unique key, as `status_history` has none today.

## Reading the values from an object

- **Phase.** Read `status.phase` from every object, of any kind, if it is a non-empty string. No per-kind code is needed. It goes in `statusReading`, next to the counts.
- **Conditions.** Read `status.conditions` from every object, of any kind. Read them from the sanitized body, as every side table is. Keep each entry that is a map with a non-empty string `type`. If a type appears twice, keep the last one, so the primary key holds. `status` and `reason` are read only when they are strings: some custom resources report a boolean `status`, which is stored as NULL. If `lastTransitionTime` is missing or cannot be parsed, `transitioned_at` is NULL.
- **Containers.** These are read as they are today. `container_status_history` uses the `name`, `state`, `reason`, `exit_code`, `ready`, `restarts`, `last_reason` and `last_exit_code` of the same `containerRow` values. Those include init containers and leave out ephemeral ones, so the history does too. A name is unique across a Pod's init and regular containers. `containerRow` gives a container with no name an empty `name`. The history statement skips such a row on both sides: it records neither an appearance nor a removal for it.

Changes to `status.go`:

- Keep the functions that fill a count: Pod, Node, PersistentVolumeClaim, Job, Deployment, StatefulSet, ReplicaSet and DaemonSet. Each now returns only counts.
- Remove the functions that only built a summary: Service, Namespace and CronJob.
- Remove `statusFromConditions`, `summaryOnly` and the `Summary` field.
- Rename the `Host` field to `NodeName`.

## Writing an object

`insertObjectRow` writes one object. It must do things in this order:

1. Add the history rows.
2. Write the object row.
3. Rewrite the object's side tables.

**The order matters.** A history statement finds a change by comparing the new values with the rows already stored. Steps 2 and 3 overwrite those rows. So step 1 must come first. This is where `recordStatusTransition` runs today.

Step 1 is one SQL statement per history table. Each runs on the writer, inside the caller's transaction. None of them reads the old object body.

```sql
-- stmtRecordPhase: ?1 uid, ?2 seq, ?3 at, ?4 phase
INSERT INTO phase_history (uid, seq, at, revision, phase, initial, removed)
SELECT ?1, ?2, ?3,
       1 + coalesce((SELECT h.revision FROM phase_history h
                     WHERE h.uid = ?1 ORDER BY h.seq DESC LIMIT 1), 0),
       ?4, NOT EXISTS (SELECT 1 FROM objects WHERE uid = ?1), ?4 IS NULL
WHERE ?4 IS NOT (SELECT phase FROM objects WHERE uid = ?1)

-- stmtRecordConditions: ?1 uid, ?2 seq, ?3 at, ?4 the conditions as a JSON array
INSERT INTO condition_history (uid, type, seq, at, revision, status, reason, initial, removed)
WITH new(type, status, reason) AS MATERIALIZED (
  SELECT value ->> 'type', value ->> 'status', value ->> 'reason' FROM json_each(?4)),
changed(type, status, reason, initial, removed) AS (
  -- conditions that are new or changed
  SELECT n.type, n.status, n.reason, NOT EXISTS (SELECT 1 FROM objects WHERE uid = ?1), 0
  FROM new n LEFT JOIN conditions c ON c.uid = ?1 AND c.type = n.type
  WHERE c.type IS NULL OR c.status IS NOT n.status OR c.reason IS NOT n.reason
  UNION ALL
  -- conditions that were removed
  SELECT c.type, NULL, NULL, 0, 1 FROM conditions c
  WHERE c.uid = ?1 AND c.type NOT IN (SELECT type FROM new))
SELECT ?1, type, ?2, ?3,
       1 + coalesce((SELECT h.revision FROM condition_history h
                     WHERE h.uid = ?1 AND h.type = changed.type ORDER BY h.seq DESC LIMIT 1), 0),
       status, reason, initial, removed
FROM changed

-- stmtRecordContainerStatuses: ?1 pod uid, ?2 seq, ?3 at, ?4 the containers as a JSON array
INSERT INTO container_status_history (
  pod_uid, name, seq, at, revision, state, reason, exit_code, ready, restarts,
  last_reason, last_exit_code, initial, removed)
WITH new(name, state, reason, exit_code, ready, restarts, last_reason, last_exit_code) AS MATERIALIZED (
  SELECT value ->> 'name', value ->> 'state', value ->> 'reason', value ->> 'exit_code', value ->> 'ready',
         value ->> 'restarts', value ->> 'last_reason', value ->> 'last_exit_code' FROM json_each(?4)
  WHERE value ->> 'name' <> ''),
changed(name, state, reason, exit_code, ready, restarts, last_reason, last_exit_code, initial, removed) AS (
  -- containers that are new or changed
  SELECT n.name, n.state, n.reason, n.exit_code, n.ready, n.restarts, n.last_reason, n.last_exit_code,
         NOT EXISTS (SELECT 1 FROM objects WHERE uid = ?1), 0
  FROM new n LEFT JOIN containers c ON c.pod_uid = ?1 AND c.name = n.name
  WHERE c.name IS NULL OR c.state IS NOT n.state OR c.reason IS NOT n.reason
     OR c.ready IS NOT n.ready OR c.restarts IS NOT n.restarts
  UNION ALL
  -- containers that were removed
  SELECT c.name, NULL, NULL, NULL, NULL, NULL, NULL, NULL, 0, 1 FROM containers c
  WHERE c.pod_uid = ?1 AND c.name <> '' AND c.name NOT IN (SELECT name FROM new))
SELECT ?1, name, ?2, ?3,
       1 + coalesce((SELECT h.revision FROM container_status_history h
                     WHERE h.pod_uid = ?1 AND h.name = changed.name ORDER BY h.seq DESC LIMIT 1), 0),
       state, reason, exit_code, ready, restarts, last_reason, last_exit_code, initial, removed
FROM changed
```

`seq` and `at` are the write's stamp: `stamp.seq` and `stamp.at`.

`revision` is one more than the number on the history's newest row. The limits always keep that row, so the count never restarts while the object lives. The lookup runs only for a row that is being added, not on every write.

The three statements were run in SQLite 3.46, through an appearance, an unchanged rewrite, a removal, a reappearance and an unnamed container. The lookups of `objects` and `conditions` use their primary keys. The lookup of `containers` searches by `pod_uid`, the start of its key, and reads that Pod's few rows to match the name. The `revision` lookup searches the history's own index.

Notes for whoever builds it:

- **Run the phase and conditions statements for every object.** An object with no conditions still needs the conditions statement. That is how a removed condition gets its row.
- **Pass `[]` for an empty list, never `null`.** `json_each('null')` returns one row of NULLs. The statement would then try to insert a row with no `type`, and fail.
- **Run the containers statement for core Pods only.** Pass it the same JSON that `stmtInsertContainers` gets.
- **Rewrite `conditions` the way `labels` is rewritten.** Delete the object's rows (`stmtDeleteConditionsOfObject`), then insert the new ones (`stmtInsertConditions`) if there are any.
- **Declare every new statement on the writer** in `statements.go`.

Each object write runs two or three more statements than today. Task 6 measures what that costs.

## Cleaning up

### When an object is deleted or its kind is cleared

Each of the four new tables needs:

- an entry in `cascadeTables`, so deleting an object deletes its rows;
- a statement that clears it for one kind, added to `ClearKind`'s list before `stmtClearObjectsOfKind`.

### Limits on the history

The janitor trims the history. Three settings in `Retention` control it.

| Setting | Default | What it does |
| --- | --- | --- |
| `HistoryTTL` | 30 days | Rows older than this are removed. Replaces `StatusHistoryTTL`, whose default was 7 days. |
| `HistoryMaxRows` | 100 | Each history keeps at most this many rows. |
| `HistorySweepInterval` | 1 hour | How often the two limits are applied. |

The default age goes from 7 days to 30. The row limit now bounds the histories that change often, so the age limit only bounds those that change seldom, and they are small. Update the comment on `Retention` in `janitor.go`, which says a week.

"Each history" means one row of the table in *What counts as a change*: one object's phase, one condition of one object, or one container of one Pod.

**"Newest" always means the highest `seq`.** Both limits use it, so they agree on which row is the current one, even when the clock went backwards across a restart.

**The age limit keeps the newest row.** The janitor never removes the newest row of a history, however old it is. So as long as an object exists, its current state stays in the history.

```sql
-- stmtTrimConditionHistoryByAge: ?1 the cutoff time.
-- The statements for the other two tables differ only in the key columns.
DELETE FROM condition_history AS h
WHERE h.at < ?1
  AND EXISTS (SELECT 1 FROM condition_history n
              WHERE n.uid = h.uid AND n.type = h.type AND n.seq > h.seq)
```

If `HistoryTTL` is zero, it does not run.

**The row limit stops a broken container from filling the cache.** A crash-looping container adds about 36 rows an hour. A user may leave the app running for weeks. Without a limit, one container would add thousands of rows a week. With it, the container keeps its newest 100.

```sql
-- stmtTrimContainerStatusHistoryByRows: ?1 the limit.
-- The statements for the other two tables differ only in the key columns.
DELETE FROM container_status_history WHERE rowid IN (
  SELECT rowid FROM (
    SELECT rowid, row_number() OVER (PARTITION BY pod_uid, name ORDER BY seq DESC) AS n
    FROM container_status_history)
  WHERE n > ?1)
```

If `HistoryMaxRows` is zero, it does not run.

**Both limits run once an hour, not on every sweep.** The janitor sweeps every five minutes, and also after every write, so on a busy cluster it sweeps almost without pause. Both statements are too slow for that, and they run on the cache's only write connection:

- The row limit reads a whole index.
- The age limit looks again at every old row it must keep. In a cache that has been open for months, that is one row for every quiet object, on every sweep.

So the six statements run:

- on the first sweep after the cache file is opened;
- then on the first five-minute sweep after `HistorySweepInterval` has passed;
- never on a sweep that a write started.

In a test with 200,000 histories of one old row each and nothing to delete, the age limit took 97 ms and the row limit 298 ms (SQLite 3.46, in memory). Task 6 measures both in the store.

Between runs a history can grow past the row limit. A crash-looping container reaches about 136 rows before it is cut back to 100.

**What the row limit costs.** 100 rows cover about three hours of a crash loop. After that, the history shows only the latest restarts, and no longer shows when the loop began. The Pod's `BackOff` event may help, but it does not settle it: the cluster decides how long an event is kept, and when an event has no first time the cache stores its last time as `first_seen`. So the start of a long crash loop can be unknown.

Each of the six statements logs its own warning if it fails, and the others still run.

## Indexes

Each query below was checked with `EXPLAIN QUERY PLAN` on the schema above.

| Query | How SQLite runs it |
| --- | --- |
| The history of one object, condition or container | searches the table's first index |
| When a container first waited on `CrashLoopBackOff` | searches `container_status_history_pod_name_seq` by Pod |
| Everything that changed since a given time | searches the table's `at` index |
| The age limit | searches the `at` index, then the first index for a newer row |
| The row limit | scans the first index |
| Which objects have a condition, such as `DiskPressure` = `True` | searches `conditions_type_status`, then looks up each object by `uid` |
| The monitor's list of Pending Pods | searches `objects_kind_phase` |
| A KubeQuery filter on `kind` and `phase`, without `api_version` | scans `objects_kind_phase` |

`objects_kind_phase` holds only objects that have a phase, as `objects_kind_ready` holds only objects that have a count. Few kinds have a phase, so the index is small.

## KubeQuery

### Views (`query_views.sql`)

| View | Columns |
| --- | --- |
| `objects` | removes `status`, adds `phase`, renames `node` to `node_name` |
| `phase_history` | `uid`, `seq`, `at`, `revision`, `phase`, `initial`, `removed` |
| `conditions` | `uid`, `type`, `status`, `reason`, `transitioned_at` |
| `condition_history` | `uid`, `type`, `seq`, `at`, `revision`, `status`, `reason`, `initial`, `removed` |
| `container_status_history` | `pod_uid`, `name`, `seq`, `at`, `revision`, `state`, `reason`, `exit_code`, `ready`, `restarts`, `last_reason`, `last_exit_code`, `initial`, `removed` |

The `status_history` view is removed. A query joins `container_status_history` to `containers` on `pod_uid` and `name`.

### Prompt (`internal/tools/kubequery/prompts/kubequery.md`)

List the new views. Replace the line about `status`, `ready`, `total`, `restarts` and `node` with text that tells the model the following. The prompt must not promise more than the cache knows.

About the columns:

- `phase` is the object's `status.phase`. It is null for a kind that has none.
- The phase does not show a crash loop. A Pod whose regular container crash-loops stays `Running`, and a Pod whose init container keeps failing stays `Pending`. In either phase, read the container's `state` and `reason` in `containers` and `container_status_history`.
- `ready`, `total` and `restarts` are Kubetail's counts, for the kinds that have them. `node_name` is a Pod's node.

About the history:

- A history row is one change the cache saw. Order rows by `seq`.
- `at` is when the cache saw the change, not when it happened. If the app was closed or disconnected, the change happened some time before `at`.
- `initial` 1 means the object was already in that state when the cache first saw it.
- `removed` 1 means the phase, condition or container went away.
- A `container_status_history` row has the restart count, and the reason and exit code of the run before, as they were then.
- When `restarts` rises by more than one between two rows, the cache missed restarts. Only the last one's reason and exit code are known.
- History is kept for 30 days, and about 100 rows per condition or container. The newest row is always kept.
- `revision` counts a history's rows from 1. If the oldest row of a history has a `revision` above 1, older rows were deleted, and when that history began is unknown. Say so.
- A `BackOff` event is evidence of a crash loop, but its times do not prove when the loop began.

After changing the prompt, regenerate the copies of it with `make generate-desktop-prompts`. It rewrites those under `internal/app` and `internal/agent/chat`.

## The monitor

In `internal/agent/monitor/kubesignals/statements.go`:

- Rename `host` to `node_name` everywhere.
- **Pending Pods.** `pendingCandidates` finds them with `phase = 'Pending'`, using the `objects_kind_phase` index. It still leaves out Pods that have a container held by a crash loop or an image pull. The phase test no longer opens a Pod's body: that is `pendingCandidates` itself, and the Pending Pods in `stmtWorkloads`' `hits`. `stmtPodPending` still opens each candidate's body, for the `PodScheduled` condition's reason and message, since the cache does not save a condition's message.
- **The reason shown for a Pending Pod.** It comes from the `PodScheduled` condition, as today. If there is none, it used to fall back to the summary. Now it falls back to the first container reason in `main.containers` that is not `Completed`. Init containers come first, and their reason is prefixed `Init:`. If there is no such reason, it is `Pending`.
- **Which container is first.** The order is the Pod spec's: init containers by position, then regular containers by position. The summary used the order of the status list, which can differ. When two containers have different reasons and the two orders differ, the monitor's answer changes. This is on purpose: the spec's order does not change between updates. Add a test Pod where the orders differ.

Apart from that one case, the monitor's signals give the same answers as before.

## Tasks

Build these in order. After each one, the checks must pass.

A task that edits `0001_init.sql` also updates the file's SHA-256 in `shippedMigrations` (`schema_test.go`). `TestAShippedMigrationIsNeverEdited` fails until it does.

A task that changes a view also changes, in the same task: the prompt, the prompt copies (`make generate-desktop-prompts`), and the tests that list views and columns (`query_test.go`, `kubequery_test.go`).

1. **Rename `host` to `node_name`.** Change the column, the index, the Go field, the upsert statement, the view column, the monitor's statements, the prompt and the comment in `0001_init.sql`.
2. **Add the phase.** Add `objects.phase`, the `objects_kind_phase` index, the `phase_history` table and `stmtRecordPhase`. Add its delete, clear and sweep statements. Replace `Retention.StatusHistoryTTL` with `HistoryTTL`, and add `HistoryMaxRows` and `HistorySweepInterval`. Add the views. Put the code that records history in a new `history.go`, with tests in `history_test.go`.
3. **Add the conditions.** Add the `conditions` and `condition_history` tables. Put the code that reads conditions in a new `conditions.go`, with tests in `conditions_test.go`. Add the statements and the views.
4. **Add the container status history.** Add the `container_status_history` table, `stmtRecordContainerStatuses`, its cleanup statements and its view.
5. **Remove the summary.** Remove `objects.status_summary`, the `status_history` table, their statements, `recordStatusTransition`, the `Summary` field and the summary-only functions. Change the monitor to use `phase`. Remove the `status` view column and the `status_history` view. Change `clustertest/store_test.go` to read `phase`.
6. **Measure and document.**
   - Give each Pod in `BenchmarkWriteAPodPage` a realistic set of conditions. Use this same Pod on `main` and on the branch.
   - Run the benchmark on both. It runs with no janitor, so it measures the write alone.
   - If writing a page takes more than 20% longer, stop and raise it on the `wip/status-transitions` PR before landing.
   - Add a benchmark of one history sweep on an aged cache: many histories whose only row is older than `HistoryTTL`, so nothing can be deleted. Time the age limit and the row limit.
   - Measure the size of a history row on disk.
   - Write the numbers, the new tables and new example queries in `apps/desktop/docs/notes/kubequery.md`.

## Done when

**The summary is gone**

- `objects` has no `status_summary` column, there is no `status_history` table, and `status.go` builds no summary.

**The phase**

- `phase` holds `status.phase` for a Pod, a PersistentVolume, a PersistentVolumeClaim, a Namespace, and a custom resource that reports only a phase.
- `phase` is NULL for a kind that has no phase.

**The history**, tested for each of the three tables

- Writing a new object adds one row with `initial = 1` for each thing present.
- Changing the value adds one row with `initial = 0`.
- Relisting the object unchanged adds no row.
- A history's rows are numbered 1, 2, 3 in `revision`. After either limit deletes its oldest rows, the rest keep their numbers, and the next row continues the count.
- Removing the thing adds one row with `removed = 1`. Bringing it back adds one row with `removed = 0`.
- A new object with no phase and no conditions adds no row to those two tables.
- Two changes to the same history, written one after the other in the same millisecond, come back in that order when ordered by `seq`. Rows of different histories written by one page may share a `seq`.

**Conditions**

- A condition whose `status` is a boolean is stored with a NULL `status`.
- A condition with a type and no status is present: it adds a row with `removed = 0` and a NULL `status`.
- A condition whose `reason` alone changes adds a history row.
- A condition whose `lastTransitionTime` alone changes adds no history row, and `conditions.transitioned_at` is updated.
- A Pod that lists the same condition type twice is written without error, and the last entry is kept.

**Crash loops**

- A test moves a Pod's container to `waiting` with reason `CrashLoopBackOff`, and finds the change in `container_status_history`.
- A container whose restart count goes up while its state stays `running` adds a row, with the previous run's reason and exit code.
- A restart count that jumps from 2 to 5 adds one row, with the last run's reason and exit code.
- A container in the spec with no status yet adds a row with a NULL `state`.
- A container with no name adds no row, and no removal row on the next write.
- A container that ends in `terminated` and is not restarted has its exit code on its last row.
- An init container that fails adds its rows to `container_status_history`, under its own name.
- A container whose `ready` changes while its state stays `running` adds a row.

**Cleanup**

- Deleting an object removes its rows from the four new tables. So does the relist prune, and so does `ClearKind`.
- The sweep removes rows older than `HistoryTTL`, but keeps the newest row of each history.
- A history with more than `HistoryMaxRows` rows keeps its newest ones. Other histories are not touched.
- After a reopen with the clock set back, a history holds `waiting` at time 100 and then `running` at time 90. A row limit of one keeps `running`, and so does the age limit.
- Neither limit runs on a sweep that a write started, or within `HistorySweepInterval` of its last run.
- A zero `HistoryTTL` removes nothing by age. A zero `HistoryMaxRows` removes nothing by count.
- If the sweep of one table fails, it is logged and the others still run.

**Indexes and statements**

- A test checks that the three age limits and the monitor's Pending query use their indexes.
- `statements_test.go` passes.

**Names**

- A Pod's node is called `node_name` in the schema, the Go code, the views, the prompt and the monitor. Nothing calls it `host` or `node`.

**The monitor and KubeQuery**

- The `kubesignals` tests pass with their expected results unchanged, and a new test pins the Pending reason for a Pod whose spec order and status order differ.
- The prompt says that `at` is when the cache saw a change, that restarts can be missed, and that a start can be unknown.
- KubeQuery's views, prompt, prompt copies and notes describe the new tables.

**Checks**

- `make lint-desktop vet-desktop test-desktop` passes.
- `make cover-desktop` reports no uncovered changed line.

## Risks

- **Writes may get slower.** Every object write runs more statements, and rewrites the object's `conditions` rows. Task 6 measures this and stops the work if it is too slow.
- **The start of a long crash loop can be unknown.** See *What the row limit costs*.
- **The history has gaps while the app is closed.** The cache records what it sees. Rule 2 and the prompt say so.

## Related work

- [#1674](https://github.com/kubetail-org/kubetail/issues/1674) plans to use `status_summary` for the Overview's counts. This spec removes that column. #1674's spec must build a Pod's status from `phase`, `conditions` and `containers`, or add a column of its own.
- `apps/desktop/docs/TODO.md` has an item, *A health verdict per object and per kind*. This spec does not build it. It saves what Kubernetes reports, and does not judge whether an object is healthy.
- [#1721](https://github.com/kubetail-org/kubetail/issues/1721) sets one rule for naming the columns that point at an object. This spec follows today's names. Whichever lands second takes the other's.
- [#1722](https://github.com/kubetail-org/kubetail/issues/1722) keeps the history of deleted objects. This spec deletes history with its object.
- [#1723](https://github.com/kubetail-org/kubetail/issues/1723) adds a history of spec changes, in the form this spec sets.

## Not in scope

- Judging whether an object is healthy, or counting problems.
- Changing what the dashboard shows. It still builds its cells from the raw object.
- A database migration.
- Saving a condition's `message`.
- Saving a container's `started`. The cache does not read it today, and the container's state and restarts show a failed startup probe.
- Keeping history for a deleted object.

## When it lands

The PR that lands this work on `main` also does the following.

- **Writes a new ADR** in `apps/desktop/docs/adr/`. It explains why the cache saves phases, conditions and container states and no summary of its own. It records these decisions: why rows are ordered by `seq` and not by time, what `removed`, `initial` and `revision` mean, what the history cannot know, why a container is known by its name, why the three tables share one age limit and why it went from 7 days to 30, why there is a row limit and what it costs, why the newest row is always kept, and why both limits run hourly.
- **Updates `apps/desktop/sidecar/internal/services/cluster/CLAUDE.md`**, in *The store*. Add two rules. History rows are written before the object row and its side tables. A new history table needs an entry in `cascadeTables`, in `ClearKind` and in the janitor's sweep. If the guide goes over its byte budget, raise the budget and say why in the commit.
- **Updates `apps/desktop/docs/notes/kubequery.md`**: the list of views, the example queries and the measurements.
- **Updates `apps/desktop/docs/TODO.md`** in two places. The paging item names `status_summary` and `host` as columns. The health-verdict item names `status_summary`. Name the columns that exist.
- **Updates the comments in `0001_init.sql`**: the comment on `objects` lists, per kind, only the counts.
- **Leaves two older ADRs as they are**: [`2026-09-02-kubestore-janitor.md`](../../apps/desktop/docs/adr/2026-09-02-kubestore-janitor.md) and [`2026-09-03-bound-the-cache-by-total-size.md`](../../apps/desktop/docs/adr/2026-09-03-bound-the-cache-by-total-size.md) mention `status_history`. ADRs are a record and are not edited. The new ADR says what the janitor trims now.
- **Deletes this spec** and closes #1719.
