# Keep events in the cache after the cluster expires them

Answers [#1796](https://github.com/kubetail-org/kubetail/issues/1796).

## Goal

The desktop's cluster cache keeps a deleted object and its history for 30 days. Its events go
when the API server drops them, an hour after each last recurred. KubeQuery then joins
`deleted_objects` to `events` and finds nothing.

After this work the cache keeps an event that leaves `events`, in `deleted_events`. KubeQuery's
`events` view reads both tables, and full-text search covers both. The dashboard's event list
keeps showing what the cluster has now.

A **deleted event** is one that left the live cache: a watch delete or a relist's prune took it
from `events`. Nearly every one is the server's TTL. A deleted namespace or a
`kubectl delete event` reads the same, and a relist can prune an event the cluster still has. The
cache cannot tell these apart, so the table is named for what the cache did.

## Read contract

This adds no desktop read and changes none. `EventsWithCursor` and `EventChanges` read `events`
as they do now. KubeQuery reads `Store.Query` through its views, which is the tool prompt's
contract and changes with it (task 4).

## Design

All of it is in `apps/desktop/sidecar/internal/services/cluster/internal/kubestore/` unless a
path says otherwise. `desktop/v0.1.0` has not shipped, so the schema change edits
`migrations/0001_init.sql` and its checksum in `schema_test.go`.

### 1. Where a deleted event lives

A table of its own, `deleted_events`. `events` stays "what the cluster has now" for the dashboard
snapshot, the cached-data watch, the relist's prune, `KindsIn` and the `kind_counts` triggers,
none of which gains a filter.

```sql
CREATE TABLE deleted_events (
    id                   INTEGER PRIMARY KEY,  -- the events row's id
    uid                  TEXT NOT NULL UNIQUE,
    name                 TEXT,
    involved_uid         TEXT,
    involved_kind        TEXT,
    involved_ns          TEXT,
    involved_name        TEXT,
    type                 TEXT,
    reason               TEXT,
    message              TEXT,
    first_seen           INTEGER,
    last_seen            INTEGER,
    count                INTEGER,
    reporting_controller TEXT,
    reporting_instance   TEXT,
    seq                  INTEGER NOT NULL,     -- the position of the write that deleted it
    at                   INTEGER NOT NULL      -- when the cache saw it go
) STRICT;
```

It has no `raw_json`, `resource_version`, `write_seq` or `updated_at`, and no `relisted` or
`confirmed_at`: the server dropped a record, and nothing happened in the cluster to confirm.

Indexes follow the reads: `(involved_uid, last_seen DESC)`,
`(involved_kind, involved_ns, involved_name, last_seen DESC)`, `(last_seen DESC)`, `(at)`
for the age limit, and two partial indexes for the row caps: `(seq)` on `type = 'Warning'`, and
`(seq, id, type)` on `type IS NOT 'Warning'`. SQLite counts only an equality in an index's
`WHERE` as covered, so the second holds `type` itself, after `id` to keep the `(seq, id)` order;
without it the cap reads a row for each entry it steps over.

### 2. One id for an event's whole life

`events` gains `id INTEGER PRIMARY KEY AUTOINCREMENT`, and `uid` becomes `TEXT NOT NULL UNIQUE`.
The `id` survives the move: a `deleted_events` row has the `id` its `events` row had.
`AUTOINCREMENT` is what makes that safe: without it SQLite gives the next insert the id of the
newest row once that row has been deleted. An id is never used twice, in either table.

Its cost: every upsert writes `sqlite_sequence`, an update included, which also uses up an id. In
memory that made an event update about 27% slower. Task 2 says whether it is worth avoiding, by
running an `UPDATE` before the insert.

### 3. Full-text search

`events_fts` stays the one index, keyed by `id`, over both tables. Its content becomes a view:

```sql
CREATE VIEW events_text AS
SELECT id, reason, message FROM events
UNION ALL
SELECT id, reason, message FROM deleted_events;

CREATE VIRTUAL TABLE events_fts USING fts5(
    reason, message, content='events_text', content_rowid='id'
);
```

- **A kept delete writes nothing to the index.** `events_fts_delete` fires only
  `WHEN NOT EXISTS (SELECT 1 FROM deleted_events WHERE id = old.id)`. The delete writes the
  `deleted_events` row first, so the entry stays as it is.
- **A trimmed or cleared deleted event leaves the index** by an `AFTER DELETE ON deleted_events`
  trigger.
- The prompt's pattern, `rowid IN (SELECT rowid FROM events_fts(…))`, is unchanged.

### 4. Which deletes keep the event

| Path | Keeps it |
| --- | --- |
| Watch delete (`ApplyChange`) | yes |
| Relist prune (`ReplaceSession`) | yes |
| `ClearKind` of core Events | no, and it deletes `deleted_events` too |
| Clearing or removing the cache | no: the file goes |

Each keeping path runs, in one transaction: copy the rows into `deleted_events` with the write's
`seq` and `at`, log them to `deletes`, delete them from `events`. The copy's `SELECT` carries the
delete's own predicate, as the `deletes` statements do. The `deletes` log is unchanged.

**A uid that comes back is live again, under a new id.** An event the relist could not read is
pruned while the cluster still has it. Its next write is an insert, which takes a fresh `id`, and
`AFTER INSERT ON events` deletes the `deleted_events` row of the same uid. That delete takes the
old id's index entry, and the insert writes the new one, so the view shows the event once and
search finds only what it says now. The upsert's update path fires no insert trigger, so only a
new event pays the lookup.

### 5. Events of a deleted object

A deleted event is kept by its own limits alone. It does not go with its involved object's
`deleted_objects` row, and that row does not hold it past its limits. An event's
`involved_uid` may name an object in `objects`, in `deleted_objects` or in neither, as it may
today: it is not in `historyTables` or `linkTables`, and `deleteKeptRows` does not touch it.
`ClearKind` of another kind leaves the events about its objects, live and deleted.

### 6. The budget

Three limits, applied by the janitor at each history sweep, after the deleted objects' limits:

| Limit | `Retention` field | Default |
| --- | --- | --- |
| Age, from `at` | `HistoryTTL` | 30 days |
| `Warning` events, newest by `(seq, id)` | `DeletedWarningEventsMax` | 50,000, provisional |
| Other events, newest by `(seq, id)` | `DeletedOtherEventsMax` | 100,000, provisional |

- **No body.** The columns hold what a question reads. The body would be over 40% of a kept row.
- **Two caps**, so a burst of `Normal` events cannot push out the `Warning` ones. An event with
  no `type` counts as other.
- **A cap orders by `(seq, id)`.** A prune gives every event it removes one `seq`, so `seq`
  alone does not say which of them a cap keeps, and a cutoff on it could take the whole prune.
  The cutoff is the `(seq, id)` of the row at the cap's offset, as `stmtTrimDeletedObjectsByCount`
  uses `(seq, uid)`. A cap leaves exactly its number of rows. Within one prune it keeps the
  highest `id`, the events the cache wrote last: a prune does not say which went first.
- **Age runs from `at`**, the cache's own clock. `last_seen` is the cluster's text and
  may be missing or in the future.
- Each limit deletes in batches of 1,000, a statement each, until a batch comes back short. Each
  row also deletes its index entry. *Measurements* has the cost.
- A zero field keeps every row, as the other `Retention` fields do.

`SizeLimit` still bounds the whole file.

### 7. What KubeQuery sees

The `events` view becomes both tables, `UNION ALL`:

```
events: rowid, uid, involved_uid, involved_kind, involved_namespace, involved_name,
  type, reason, message, first_seen, last_seen, count, reporting_controller,
  reporting_instance, deleted_at, body (JSON)
```

- `rowid` is `id`.
- `deleted_at` is null for a row of the live `events` table, and `deleted_events.at` for one of
  `deleted_events`, as the `deleted_objects` view names its `at`. The live arm's null is cast to
  an integer: SQLite merges the two arms' indexes only while each column has one affinity in both.
- `body` is null for a deleted event. It is looked up by `rowid` outside the union. A query that
  selects it can still inflate rows its `LIMIT` drops, every live row when it sorts, so the
  prompt picks the rows first and reads their bodies by `rowid`.
- `reporting_controller` and `reporting_instance` are new to the view. They say which component
  and node reported an event, which the body said until now.
- A filter on `rowid`, `uid`, `involved_uid`, kind, namespace and name, or a `last_seen` range
  reaches an index on each table, and so does a join from one deleted object. An `ORDER BY
  last_seen` merges the two `last_seen` indexes when the query selects `last_seen`. An order no
  index holds, or a join on `involved_uid` from many rows of another table, reads both tables
  whole. The prompt names those shapes.

The prompt (`internal/tools/kubequery/prompts/kubequery.md`) gains, in its own words:

> `events` holds the events in the cache now and the ones that have left it. One that has left
> has `deleted_at`, when the cache saw it go, and a null `body`. `deleted_at` says only when it
> left the cache, never why, and after a gap it can be long after: the cluster deletes an event
> once it has gone unreported for its TTL, one hour by default, and a relist removes one the
> cache could not read, which the cluster may still have. So a delete does not say anything
> happened, and `kubectl get events` will usually not show the event. When the event was last
> reported is `last_seen`, which can be null. Each hourly history sweep removes the deleted
> events 30 days past `deleted_at` and all but the newest 50,000 `Warning` events and 100,000
> others, so between sweeps there can be older and more, and on a busy cluster they may reach
> back only hours: no event does not prove nothing happened. A filter on an indexed column, such
> as `rowid`, `uid`, `involved_uid`, the object or a `last_seen` range, reads only the events it
> matches. An order no index holds reads every event: by `first_seen`, `count` or an
> expression, or by `last_seen` when the query does not select it. A query that selects `body`
> inflates it for rows its `LIMIT` drops, so pick the rows first and read `body` by `rowid`:
> `WITH latest AS MATERIALIZED (SELECT rowid, last_seen FROM events ORDER BY last_seen DESC
> LIMIT 5) SELECT uid, last_seen, body FROM events WHERE rowid IN (SELECT rowid FROM latest)
> ORDER BY last_seen DESC`.

`MATERIALIZED` keeps `last_seen` in the query that picks the rows: flattened, SQLite drops it
and sorts both tables whole.

The `deleted_objects` line no longer advises joining `events` on `involved_uid`. It reads the
events of many deleted objects with `involved_uid IN (SELECT uid FROM deleted_objects WHERE …)`,
which reaches both indexes, where a join from many objects reads every event.

## Measurements

**Row size, measured.** 100,000 synthetic events, 85% `Normal` and 15% `Warning`, with kubelet,
scheduler and controller messages, in a file with this schema (SQLite 3.46, sizes from `dbstat`):

| | Bytes per event |
| --- | --- |
| A live event, with its body, indexes and index entry | 1,276 |
| A deleted event as designed | 675 |
| A deleted event that kept its body | 1,180 |

Of the 675: 368 the row, 230 its seven indexes, 77 its `events_fts` entry. So 150,000 deleted
events take about 100 MB, 5% of the 2 GiB `SizeLimit`, the share the deleted objects were given.

The same run confirmed the design: a query on the unioned view by `involved_uid`, by kind,
namespace and name, by a `last_seen` range and by `rowid IN (… events_fts(…))` searches an index
on each table, and `events_fts`'s `integrity-check` passes with a view as its content. SQLite
does not push a join's term from many rows into the union, so such a join reads both tables and
builds an automatic index. Task 4 found that it does merge the two `last_seen` indexes under an
`ORDER BY last_seen … LIMIT`, when the query selects `last_seen` and the arms' `deleted_at` share
one affinity.

**The limits' cost, measured.** `BenchmarkTrimDeletedEvents`, on linux/arm64, with the table at
both caps: a run with nothing to trim takes 3 ms, and one batch of 1,000 rows past a cap 16 ms.
A relist's prune of 20,000 events, which copies each into `deleted_events`, holds the writer
about 0.4 s. So a batch holds the one writer about a twentieth as long as one prune.

**Deletion rate, not yet measured.** What fills `deleted_events` is the events the cache sees
deleted an hour, `Warning` and other apart. No cluster was reachable when this was written, so
the caps are provisional, set from the size budget alone. How far back they would reach:

| Deletes an hour | `Warning` (15%) reaches back | Others reach back |
| --- | --- | --- |
| 1,000 | 14 days | 5 days |
| 10,000 | 33 hours | 12 hours |
| 50,000 | 7 hours | 2 hours |

Task 2 measures both on a busy cluster. The rates need no build: a watch of the cluster's own
event deletes counts them by type.

```sh
# Run for a known interval, at least a few hours, then count each type.
kubectl get events -A --watch-only --output-watch-events -o json |
  jq -r 'select(.type == "DELETED") | .object.type // "none"' > deleted-event-types.txt
sort deleted-event-types.txt | uniq -c
```

The bytes a deleted event takes need task 1's build, run against the same cluster with no limit
yet trimming:

```sql
-- The table, its indexes and the search index, on the cache file itself.
SELECT sum(pgsize) FROM dbstat
WHERE name LIKE 'deleted_events%' OR name LIKE 'events_fts%'
   OR name = 'sqlite_autoindex_deleted_events_1';
```

That sum counts the live events' search entries too, so read it when the deleted events far
outnumber the live ones. Task 2 records the cluster's size, the interval, the two rates and the
bytes per event here, and sets the caps. Task 3 is built on the provisional caps: settling them
changes two defaults and the prompt text.

#1796's *Done when* asks for the measured volume in the spec. Task 2 is where it is recorded,
and the caps stay provisional until then.

## Tasks

Built in this order, but for task 2, which waits on a reachable cluster. Each starts Planned.

1. **Keep a deleted event.** `events.id`, `deleted_events`, `events_text`, the triggers, the
   copy on a watch delete and on a prune, `ClearKind`. — Done, #1812
2. **Measure, and settle the caps.** Watch a busy cluster's event deletes and run task 1's build
   against it, as *Measurements* says. Write the results there and the caps into *The budget* and the prompt
   text, and say whether `AUTOINCREMENT`'s cost is worth avoiding. — Planned, waiting on a
   cluster
3. **Bound them.** The two `Retention` fields, the three limits in `trimHistory`, the batch
   size. Measure a batch and a 20,000-event prune under the one writer. — In review, #1815
4. **Show them to KubeQuery.** The `events` view and the prompt. — In review, #1817

## Acceptance cases

Task 1:

- A watch delete of an event leaves its `deleted_events` row with the event's `id`, columns,
  the write's `seq` and `at`, and its `deletes` entry.
- A relist's prune does the same for every event it removes, and for none it keeps.
- A watch delete of a uid the cache does not hold writes no row.
- A deleted event is found by `events_fts`, and its delete wrote nothing to the index.
- An event written after the newest one was deleted gets a new `id`.
- A uid written again leaves `deleted_events` and is in `events` once, under a new `id`.
- A deleted uid written again with another message: through `Store.Query`, a term only the old
  message had matches nothing, and a term only the new one has matches the live row alone.
- `ClearKind` of core Events empties both tables and the index. `ClearKind` of Pods leaves the
  events about Pods.
- The dashboard snapshot, `EventChanges`, `KindsIn` and the `v1`/`Event` count read no deleted
  event.
- An object's delete, revival and trim leave the events about it.

Task 3:

- The age limit takes a deleted event older than `HistoryTTL` and its index entry, and keeps a
  newer one.
- Each cap keeps its newest rows by `(seq, id)`, and a full `Normal` cap takes no `Warning`
  event.
- One prune of more events than a cap, trimmed over several batches, leaves exactly the cap's
  number of rows: those of the highest `id`.
- A zero field keeps every row.
- A limit that fails leaves the others to run.

Task 4:

- The view returns a live and a deleted event, with `deleted_at` and `body` null as stated.
- `rowid IN (SELECT rowid FROM events_fts(…))` finds both.
- A query by `uid`, by `involved_uid`, by kind, namespace and name, and by `last_seen` searches an
  index on each table (a plan test, as `TestTheRefsViewFindsATargetByItsIndex`).
- A `deleted_objects` row joins its deleted events on `involved_uid`, and a join from one
  `deleted_objects` uid searches an index on each table.
- The note's read of many deleted Pods' warnings, by `involved_uid IN (…)`, searches an index on
  each table.
- The latest events, `last_seen` selected and ordered by, merge the two `last_seen` indexes.
- The prompt's read of the latest bodies merges the two `last_seen` indexes, returns the rows
  newest first, and inflates only the live bodies returned, none when the newest event is a
  deleted one.

## When it lands

- **ADR**, new, in `apps/desktop/docs/adr/`: keep a deleted event in a table of its own. It
  records the table, the shared id and index, the dropped body, the two caps and the
  measurements, with the rejected `deleted_at` column on `events`, a second index and tying an
  event to its object's row.
- **`apps/desktop/docs/security-model/cluster-data.md`** and `not-protected.md`, DATA-11: events
  are now kept past the prune, bounded by age and two caps, so an event's message, which
  nothing redacts, stays on disk up to 30 days rather than about an hour. It moves from
  **By decision** to **Built**, citing the limits' tests.
- **`apps/desktop/docs/persisted-data.md`**, the cluster cache row: the new tests.
- **`janitor.go`**: `Retention`'s comment no longer says events are absent.
- Delete this spec and close #1796.

## Not in this spec

- The `deletes` log and the dashboard's event list, as the issue says.
- `involvedObject.fieldPath`, which names the container an event is about and goes with the
  body. A column for it is a change of its own.
