# Record each spec change as a diff

Step 2 of [object history](README.md). Answers [#1723](https://github.com/kubetail-org/kubetail/issues/1723). Built after step 1.

## Summary

The cache records when an object's phase, conditions and container states changed. It does not record when an object's spec changed, or what changed in it.

So the chat model's SQL tool, KubeQuery, can find when a problem began, but not the question that follows: **which spec change caused it?**

This step adds a `spec_changes` table. Each row is one change the cache saw to one object: when, and a diff holding the old and new value of each field that changed.

It also adds a KubeQuery view, `related`, that lists the objects one object depends on. With the two, a pair of queries lists the suspects: the changes to an object, to what it depends on and to its namespace, that the cache saw before or soon after it recorded the problem. They are suspects, not an answer: the cache's order of writes is not always the order things happened.

## A change to the issue

The issue asks for a `generation_history(uid, at, generation, initial)` table, and puts *what* changed out of scope. This step replaces that table with `spec_changes` and puts the diff in scope:

- `generation` says a spec changed, not what changed. The model would have to compare bodies it no longer has.
- ReplicaSets and ControllerRevisions hold old Pod templates only. A Service's selector, an Ingress, a NetworkPolicy, a ConfigMap and a custom resource have no such record.
- ConfigMaps, Secrets and RBAC objects have no generation. A diff covers them with no special case, which answers the issue's item 4.

## What is recorded

### The tracked part

A change is recorded when an object's **tracked part** changes. The tracked part is the stored body, which is already sanitized, without:

- `status`;
- `apiVersion` and `kind`;
- every key of `metadata` but `labels` and `annotations`.

Everything else at the top level is tracked, so the rule needs no list of kinds: a ConfigMap's `data`, a Role's `rules`, a StorageClass's `parameters` and a custom resource's `spec` are all covered.

Labels and annotations are tracked because other objects act on them: a selector matches labels, and an ingress controller reads annotations.

One kind is left out, in a table in the code like `notMirrored`: `discovery.k8s.io` `EndpointSlice`. Its top-level `endpoints` is state its controller derives from Pod readiness, not a spec.

### The diff

A row's `changes` is a JSON array with one entry per field that changed:

```json
[{"path": "$.spec.template.spec.containers[name=app].image", "old": "shop/api:1.4.1", "new": "shop/api:1.5.0"}]
```

- **A map** is compared key by key, down to the values that differ.
- **A list is compared by name** when every item, old and new, is a map with a string `name` unique in its list: containers, env vars, volumes. The path names the item: `containers[name=app]`.
- **A reorder of a named list is an entry of its own.** Order can matter: init containers run in it. When the names in both lists are not in the same relative order, one entry at the list's path holds `old_order` and `new_order`, each the list's names. An item added or removed does not change the relative order of the rest, so a container inserted at the front is one addition and no reorder.
- **Any other list** is compared by index when the two have the same length (`rules[0].verbs`), and is one entry holding both whole lists when they do not.
- **A field that was added** has no `old`. **A field that was removed** has no `new`. Either holds its whole subtree.
- **A path** is written as SQLite writes a JSON path: `$.metadata.annotations."kubectl.kubernetes.io/restartedAt"`. A key that is not a plain name is quoted with JSON's escapes, which SQLite reads back, so a path with no `[name=…]` segment can be passed to `body ->> path`. In a `[name=…]` segment, a `\` or `]` in the name has a `\` before it.

Three limits keep a row small. The numbers are constants, and task 6 measures them.

- A value whose JSON is longer than 1024 bytes is left out. The entry has `old_bytes` or `new_bytes` in its place, the length of what was left out. `old_order` and `new_order` are values too, with `old_order_bytes` and `new_order_bytes`.
- A row holds at most 64 entries.
- A row's `changes` is at most 16 KiB of JSON, paths included.

The limits are applied after masking (*Credentials in a diff*), so a byte count is of what is stored. The walk stops at the first entry that would pass the second or third limit: it and every entry after it are dropped, a smaller one that would still fit included, and the row's `truncated` is 1. A diff can lose every entry this way, when its first path alone passes the row's limit: the row is still written, with `changes` `[]` and `truncated` 1, so the change is not lost. Which ones are kept is fixed: the differ walks a map's keys in sorted order. For a list it emits the reorder entry first, then the items removed, in the old list's order, then the items of the new list in its order. The same two bodies always give the same row.

### Credentials in a diff

KubeQuery masks a credential in a body by its context: a value under a key named like a credential, or beside `"name": "DB_PASSWORD"` in the same object (`safe.RedactJSON`). A diff entry moves that context into `path` and leaves the values under `old` and `new`, where the renderer has nothing to go on.

So the differ masks them when it writes the row, by the renderer's own rules, applied where each value sat in its body.

- **The differ compares the original values**, so a changed credential is still found and its entry still written.
- **Before a value or a subtree is emitted, it is masked as the renderer would mask it in place.** A value is a credential when a key on its way from the root is named like one (`$.data.password`), or when it is the `value` of an object, anywhere on that way, whose `name` is named like one. That object need not be a list item: a custom resource's `spec.setting = {"name": "DB_PASSWORD", "value": …}` counts, at the path `$.spec.setting.value`. So does an item of a list compared by index.
- **A change under a credential is one entry, at the credential.** When the walk reaches a value the rules mask, it does not go further in. It compares the two values whole and, if they differ, emits one entry at that path with `old` and `new` as `[redacted]`. So nothing below a credential is ever copied out: not into a `[name=…]` path segment, and not into `old_order` or `new_order`. A custom resource's `spec.password`, holding a list of named objects, gives one entry at `$.spec.password` whether an item was edited or the list was reordered.
- **A subtree is masked all the way down before it is stored.** An added container is stored with its `DB_PASSWORD` env value already `[redacted]`. A query that selects one scalar out of the subtree, where the renderer sees no keys, finds nothing to leak.
- **The rules have one implementation.** `safe` exports the structural half of `RedactJSON` over a decoded value and its context, and both the renderer and the differ call it. The differ does not restate them.
- **A value that only looks like a credential**, under a name that is not one, is caught as it is in a body: by `safe.Redact`'s patterns when KubeQuery renders the cell.

The cache file holds cluster data in the clear by decision, and a diff entry masked at write time is an exception to it: nothing else reads the table, and a masked value cannot leak through a new reader.

### Secrets

A Secret's values are stored as `[redacted]`, so a changed value shows in no diff. The cache still records that it happened.

When a core Secret is written with a new `metadata.resourceVersion` and an unchanged tracked part, the change may have been to a value, which the cache does not store. A row is written with one entry: `{"path": "$.data", "redacted": true}`.

This can be wrong in both directions. A write that changes only untracked metadata, such as `managedFields`, finalizers or owners, reads the same. A write that changes a value and a label or annotation together shows the label or annotation alone. The prompt says a redacted entry means the values *may* have changed.

It applies to core Secrets only. Other kinds with a redacted field have a status, whose updates move the `resourceVersion` all the time.

No digest of a Secret's value is stored. The cache file holds nothing derived from a credential.

### Creates and deletes

Neither adds a row to the table.

- **A created object** has `objects.created_at`, the server's own time of creation, which is better than any time the cache could record.
- **A deleted object** has step 1's `deleted_objects` row, with its last body if it was a top-level object. Its `spec_changes` rows stay until that row goes, or until its kind is cleared.

The `spec_changes` view shows a top-level object's delete as a row of its own, so one query reads both.

## The rules of a row

**1. One row is one write that changed the tracked part.** A status update adds none. A relist that rewrites an object unchanged adds none.

**2. `seq` is the order the cache wrote the rows, and no more.** It is the write's position, from the same counter as `objects.write_seq`, the status histories and `deleted_objects.seq`. It orders the rows of one object. Across objects it is not the order things happened: each kind has its own stream, and two streams deliver in no set order. A Pod's failure can be written before the ConfigMap change that caused it, whether a relist or a watch brought the change.

**3. `relisted` says how wide the gap can be.** A row a relist wrote has `relisted = 1`: the change happened at some time since the cache last listed that kind, which can be days. A row the watch wrote has `relisted = 0`: it is usually seconds old, but a watch that resumes from its position after a reconnect delivers what it missed, so it can be older.

**4. `at` is when the cache saw the change, not when it happened.** After a gap the diff is still right, because the old body was stored, but `at` is the catch-up time. Several changes made during the gap are one row.

**5. `written_at` is a hint.** It is the newest `time` in `metadata.managedFields` among the entries whose `subresource` is not `status`. It is often when the spec was last written. It is not a bound on the change: the server merges and drops entries, and a later write that is not a status write moves it. Nothing filters or orders by it. It is NULL when the object has no such entry.

**6. A row's uid is in `objects` or in `deleted_objects`**, as step 1 requires of every history.

**7. An identity change adds no row.** When an object's `api_version` or `kind` moves, the server converted it. Nobody changed it.

## The schema

One column is added to `objects`, before `raw_json`:

```sql
    spec_hash  BLOB,   -- SHA-256 of the tracked part; NULL for a kind that is not tracked
```

One table is added:

```sql
CREATE TABLE spec_changes (
    uid        TEXT NOT NULL,
    seq        INTEGER NOT NULL,
    at         INTEGER NOT NULL,
    written_at INTEGER,
    relisted   INTEGER NOT NULL,
    changes    TEXT NOT NULL,      -- the diff, a JSON array
    truncated  INTEGER NOT NULL
) STRICT;
CREATE INDEX spec_changes_uid_seq ON spec_changes(uid, seq);
CREATE INDEX spec_changes_at      ON spec_changes(at);
```

The table has no key: rows are only appended and trimmed.

## Writing an object

`insertObjectRow` first checks whether the stored body is the same, and stops if it is. That does not change. A write that gets past it does one more thing, before the object row is written:

1. Take the new tracked part's hash, computed with the body.
2. Read the stored body, but only if the stored `spec_hash` differs or the object is a core Secret:

   ```sql
   -- stmtStoredBodyOfChangedSpec: ?1 uid, ?2 the new spec_hash, ?3 1 for a core Secret
   SELECT raw_json, api_version, kind, writer_version FROM objects
   WHERE uid = ?1 AND (spec_hash IS NOT ?2 OR ?3)
   ```

3. No row back: the object is new, or its tracked part did not move. Record nothing.
4. A row back: if the identity moved, or an older build wrote the row (its `writer_version` is not this build's), record nothing: an older build can derive a different body from the same object, and a `writerVersion` bump rewrites every object. Otherwise diff the stored body's tracked part against the new one, and insert a `spec_changes` row if the diff found a change.

The hash is only a shortcut. A row is written when the diff found a change, never because the hash differs. A diff that found one and lost every entry to the size limits still writes its row.

`relisted` is 1 when the write comes from a relist (`ReplaceSession`) and 0 when it comes from the watch (`ApplyChange`).

`stmtStoredBodyOfChangedSpec` is a read the writer runs inside its own transaction, since it must see the row the same transaction is about to replace. `TestEveryStatementDeclaresWhatItDoes` expects every `SELECT` on the reader. Task 3 gives that test a list of such statements, each with its reason, and this is its one entry.

Most writes are status updates. They pay for one hash and one lookup by primary key that returns no row and never opens the stored body.

Notes for whoever builds it:

- **The hash is taken in `projectObject` as the body is marshalled** (`marshalBody`): each tracked member's JSON goes into the hash as it is written into the body, so tracking costs no buffer of the tracked part, and a second marshal of only the labels and annotations. A relist of unchanged objects pays for the hash, which costs less than the copy it replaces.
- **`written_at` is read from the original body in `projectObject`**, since `sanitize` strips `managedFields`. It reads each entry's `subresource` and `time` alone: `GetManagedFields` converts every entry's `fieldsV1` tree.
- **The diff is a pure function** in a file of its own, `specdiff.go`: two tracked parts in, the entries and `truncated` out, masked as *Credentials in a diff* says. The tracked part and its hash are in `spec.go`.
- **A kind that is not tracked** has a NULL `spec_hash` and skips the lookup.
- **Declare every new statement on the writer** in `statements.go`.

## Cleaning up

The table follows step 1's rules for a history. It is an entry in `historyTables` (`history.go`), the one list of history tables, and every clear and limit reaches it from there.

- **A delete leaves its rows.** The table has no entry in `cascadeTables`.
- **`ClearKind`** runs the entry's `stmtClearSpecChangesOfKind`, which deletes the rows of the kind's live and deleted objects (`uidsOfKind`), before the kind's `objects` and `deleted_objects` rows go.
- **The janitor's cascade** runs the entry's by-uid-list delete, `stmtDeleteSpecChangesOfObjects`, on the uids of each batch of `deleted_objects` rows it trims.
- **A revival** of a uid written again after it was deleted, however it went, deletes its rows with its other histories (step 1's rule 7), so a diff from before the gap is not left on an object written as new. The write finds no stored body, so it adds no row.

| Limit | What it does here |
| --- | --- |
| `HistoryTTL` (30 days) | Removes every row older than this, by its own statement, `stmtTrimSpecChangesByAge`: unlike the status histories' `historyAgeLimit`, it keeps no newest row. The current spec is in `objects`, and a deleted object's last body in `deleted_objects`. |
| `HistoryMaxRows` (100) | Keeps each object's newest 100 rows, by `seq` (`historyRowLimit`). |

The row limit is what bounds an object whose tracked part is rewritten without end, such as a Deployment an autoscaler scales every minute, or a ConfigMap a controller uses as a status board.

The entry has no end limit (`ends` false): a spec change is not a thing that goes away.

## KubeQuery

### The `spec_changes` view

One row per change, and one per deleted top-level object.

| Column | |
| --- | --- |
| `uid`, `seq`, `at`, `written_at`, `relisted` | as stored. For a delete, `seq`, `at` and `relisted` are the `deleted_objects` row's, and `written_at` is null |
| `op` | `update`; `delete` for a top-level object the cluster deleted (`relisted` 0); `left-cache` for one a relist found missing or could not read (`relisted` 1), which the cluster may still have. A `left-cache` row becomes `delete` when the watch later reports the delete |
| `api_group`, `kind`, `namespace`, `name` | from `objects`, or from `deleted_objects` when the object is gone |
| `changes`, `truncated` | an update's diff. Null for a delete |
| `last_body` | a delete's last body. Null for an update |

A delete row is a `deleted_objects` row whose `owner_uid` is NULL. It is chosen by that and not by its body: a top-level delete whose body was too large, or was dropped by the body budget, is still a row, with a null `last_body`. A controlled object's delete is not a row here, and it is in `deleted_objects`. Most are a controller replacing its own objects, thousands a day, which would bury the rest. Some are not: a Pod can be evicted or deleted by hand while its owner is unchanged. The model reads those from `deleted_objects` and the Pod's events.

### The `related` view

One row per object that a given object depends on **now**. It reads the links the cache holds today. It does not know what an object depended on at a past time. Its rows are distinct, but for an owner cycle, where the object is also its own `owner`.

| Column | |
| --- | --- |
| `uid` | the object asked about |
| `relation` | see below |
| `related_uid` | the object it depends on, live or deleted |

| Relation | Source |
| --- | --- |
| `self` | the object |
| `owner` | each object up its owner chains. A step up from a live object reads its `owner_refs`, every ownerReference, and its `owner_uid`, which outlives the owner's delete; from a deleted object, its `owner_uid` alone. A chain ends at the first owner in neither `objects` nor `deleted_objects`, or at depth 8, the bound `ancestors` has, so an owner cycle ends |
| `ref` | each live object that it, or a live object up its owner chain, names: a ConfigMap, a Secret, a PVC, a ServiceAccount (`refs`) |
| `ref-by-name` | each deleted object with the API group, kind, namespace and name of a reference above |
| `selector` | for a live Pod, each object whose selector selects it (`selects`): a Service, a NetworkPolicy, a PodDisruptionBudget, and a workload such as a Deployment or ReplicaSet, whether or not it owns the Pod |
| `node` | for a Pod, live or deleted, the one Node of its node name whose life overlaps the Pod's |
| `node-by-name` | each such Node, when there are several, or when the one's overlap with the Pod is not certain |

The owner walk is the `owner_chain` view, one row per step with its `depth`. The model can read it, and the prompt does not name it.

**A `ref-by-name` row is a candidate.** It matches a name, and a name is reused: the deleted object may be an earlier one of that name that this object never read. The match is on the API group too, so a deleted object of another group with the same kind and name is not returned.

**A Pod's node is matched by name and by life.** A Pod names its node only by name, and a name is given to a new Node once the old one is deleted: EKS names a Node after its IP address. A life runs from `created_at` to the `at` of the object's `deleted_objects` row, or to now. A row with `relisted` 1 has no known end: a relist found the object missing, and the cluster may still have it. A row the watch then confirmed ends by its `confirmed_at`: the cluster deleted the object between `at` and then. A Node counts when its life may overlap the Pod's. It is `node` when it is the only one and the two lives surely overlap, each read up to the `at` it was last seen; otherwise each is `node-by-name`, a candidate.

**What the view cannot find.** Each is a real cause, and each is why the namespace query below is always run.

- **A selector that stopped matching.** When a Service's selector changes and no longer selects a Pod, the change that broke it also removed the link.
- **A deleted object's selector.** A deleted NetworkPolicy keeps no selector, so it is not related to the Pods it selected.
- **A deleted subject's own links.** A deleted Pod keeps no `refs` and no labels. It has `self`, its node, and its owner chain as far as the rows last: a deleted owner counts while its `deleted_objects` row is kept, and the chain ends where a row has been trimmed. It has the references of the owners on that chain that are still live.
- **A reference the `refs` table does not hold**, such as a custom resource's.

### The queries

Finding what caused a problem takes two queries, always both. KubeQuery sends one SQL text and binds nothing, so each is written whole, with the object's uid in it and the onset read by a CTE.

**1. Changes to what the object depends on.** Here for a Pod whose container `app` is crash-looping. `onset` is where that container's current loop began: the latest `CrashLoopBackOff` row that follows an instance that ran ten minutes, or that comes over fifteen minutes after the one before it. An instance's run is measured by its `container_id`, from its first `running` row to the row after its last, since a change of readiness splits one run into rows. The kubelet waits at most five minutes before a restart, and starts its wait over once a container has run ten minutes. A run of ten minutes in the history therefore ends a loop, however short the wait before it and however many rows it took. Without one, two rows of one loop are at most a ten-minute run and a five-minute wait apart, so the fifteen minutes catch a run the cache did not see. An earlier loop, or another container's, does not set the onset. A container that runs over ten minutes before each crash starts a new loop at each, as the kubelet's wait does: the onset is its latest crash. It may be later than when the loop began: the history's oldest rows are trimmed, and a gap in syncing reads as a new loop. A later onset admits more rows before it, so it misses no cause, but a change between the loop's start and the onset reads as before it.

```sql
WITH h AS (
  SELECT seq, at, state, reason, container_id, lead(at) OVER (ORDER BY seq) AS next_at
  FROM container_status_history WHERE pod_uid = '0c6a…' AND name = 'app'),
run AS (
  SELECT min(seq) AS seq, max(next_at) - min(at) AS ran FROM h
  WHERE state = 'running' GROUP BY coalesce(container_id, seq)),
loop AS (
  SELECT seq, at, at - lag(at) OVER (ORDER BY seq) AS gap, lag(seq) OVER (ORDER BY seq) AS prev_seq
  FROM h WHERE reason = 'CrashLoopBackOff'),
onset AS (
  SELECT seq, at FROM loop
  WHERE gap IS NULL OR gap > 900000 OR EXISTS (
    SELECT 1 FROM run WHERE run.seq > loop.prev_seq AND run.seq < loop.seq AND run.ran >= 600000)
  ORDER BY seq DESC LIMIT 1),
rel AS MATERIALIZED (
  SELECT related_uid, min(relation) AS relation FROM related
  WHERE uid = '0c6a…' GROUP BY related_uid),
found AS MATERIALIZED (
  SELECT c.uid, c.seq, c.op, c.seq > onset.seq AS after_onset
  FROM onset, spec_changes c
  WHERE c.uid IN (SELECT related_uid FROM rel)
    AND (c.seq <= onset.seq OR c.at <= onset.at + 600000)),
picked AS MATERIALIZED (
  SELECT * FROM (SELECT * FROM found WHERE NOT after_onset ORDER BY seq DESC, uid DESC LIMIT 15)
  UNION ALL
  SELECT * FROM (SELECT * FROM found WHERE after_onset ORDER BY seq, uid LIMIT 5))
SELECT (SELECT relation FROM rel WHERE related_uid = c.uid) AS relation, c.uid, c.kind, c.namespace, c.name, c.op, c.seq, c.at, c.relisted,
       c.seq > (SELECT seq FROM onset) AS after_onset, c.changes, c.truncated
FROM spec_changes c
WHERE c.uid IN (SELECT uid FROM picked) AND (c.uid, c.seq, c.op) IN (SELECT uid, seq, op FROM picked)
ORDER BY c.seq DESC, c.uid DESC
```

`rel` names each related object once. `found` keeps each change's key alone, and the last step reads the 20 it picked by `uid`, so no other change's payload is copied. The changes are filtered by `IN`, not joined: SQLite pushes the `IN` into both arms of the `spec_changes` view, where a join to it materializes the whole view. A ConfigMap that a Pod, its ReplicaSet and its Deployment all name is one row, so one change does not take three of the twenty places.

**2. Changes in the object's namespace and in cluster-scoped objects**, for what the first cannot find:

```sql
WITH h AS (
  SELECT seq, at, state, reason, container_id, lead(at) OVER (ORDER BY seq) AS next_at
  FROM container_status_history WHERE pod_uid = '0c6a…' AND name = 'app'),
run AS (
  SELECT min(seq) AS seq, max(next_at) - min(at) AS ran FROM h
  WHERE state = 'running' GROUP BY coalesce(container_id, seq)),
loop AS (
  SELECT seq, at, at - lag(at) OVER (ORDER BY seq) AS gap, lag(seq) OVER (ORDER BY seq) AS prev_seq
  FROM h WHERE reason = 'CrashLoopBackOff'),
onset AS (
  SELECT seq, at FROM loop
  WHERE gap IS NULL OR gap > 900000 OR EXISTS (
    SELECT 1 FROM run WHERE run.seq > loop.prev_seq AND run.seq < loop.seq AND run.ran >= 600000)
  ORDER BY seq DESC LIMIT 1),
found AS MATERIALIZED (
  SELECT c.uid, c.seq, c.op, c.seq > onset.seq AS after_onset
  FROM onset, spec_changes c
  WHERE c.namespace IN ('shop', '')
    AND (c.seq <= onset.seq OR c.at <= onset.at + 600000)),
picked AS MATERIALIZED (
  SELECT * FROM (SELECT * FROM found WHERE NOT after_onset ORDER BY seq DESC, uid DESC LIMIT 15)
  UNION ALL
  SELECT * FROM (SELECT * FROM found WHERE after_onset ORDER BY seq, uid LIMIT 5))
SELECT c.uid, c.kind, c.namespace, c.name, c.op, c.seq, c.at, c.relisted,
       c.seq > (SELECT seq FROM onset) AS after_onset, c.changes, c.truncated
FROM spec_changes c
WHERE c.uid IN (SELECT uid FROM picked) AND (c.uid, c.seq, c.op) IN (SELECT uid, seq, op FROM picked)
ORDER BY c.seq DESC, c.uid DESC
```

**The second arm of the `WHERE` is the catch-up rule.** A row written after the cache recorded the onset can still be its cause (rule 2), whichever way it was delivered. The query admits any row the cache saw up to ten minutes after the onset. Such a row has `after_onset` 1, and its order against the onset is unknown. Ten minutes is a search default, not a bound: a cause the cache saw later is missed, and the model can widen the window.

**The namespace query reads `spec_changes` whole.** A change's namespace is its object's, so no index of the table can select it. It keeps each match's key alone, reads the payloads of the 20 it picks, and reaches each object by its key, and takes 20 ms on a cache of 10,000 Pods with two changes each.

**Each side of the onset has its own places.** A query returns the 15 changes nearest before the onset and the 5 nearest after it, so a burst of writes after the onset cannot push the change just before it out of the result. Each side is ordered by `seq`, then `uid`: a relist writes a page of changes under one `seq`. When 15 come back from before, the model pages back with `AND (c.seq, c.uid) < (…)` of the oldest row returned; when 5 come back from after, it pages forward with `AND (c.seq, c.uid) > (…)` of the newest. Both queries return `truncated`, since a diff whose first entry passed the byte limit is `[]`, which reads as no change without it.

### Prompt

List the two views. The prompt must tell the model the following, and must not promise more than the cache knows.

- A `spec_changes` row is one change the cache saw to an object's spec, labels or annotations. `changes` lists each field's `old` and `new`. A field with only `new` was added, and one with only `old` was removed. An entry with `old_order` and `new_order` is a list whose items changed order.
- To find what caused a problem, find the row where it began in the status histories, then run both queries above: the object's `related` rows, and its namespace. `related` reads today's links, so a cause that removed its own link, such as a Service selector that stopped matching, is only in the namespace query.
- A change before a failure is a suspect, not a proof. Check it against events and logs.
- `seq` is the order the cache wrote rows. It orders the rows of one object. Across objects it does not say which happened first.
- A row with `after_onset` 1 was written after the cache recorded the onset and may still have caused it. Report it as a suspect whose order is unknown, and never rule it out because it comes later.
- The queries look ten minutes past the onset. A cause the cache saw later than that is missed: widen the window when nothing fits.
- `relisted` 1 means the cache found the change after a gap, when the app was closed or the connection was lost, and it can be much older than its `at`. `relisted` 0 is usually seconds old, but not always.
- `at` is when the cache saw the change. `written_at` is a hint of when the object was last written, and may be wrong: never rule a change in or out by it.
- `ref-by-name` in `related` matched a deleted object by name only. It may be an earlier object of that name. Say so. `node-by-name` is a Node of the Pod's node name that may have run it, one of several or the only one when the overlap is not certain: say which may have.
- Take the onset from the history that matches the failure. With no onset row, both queries return nothing, which says nothing about what changed.
- A container that runs over ten minutes before each crash starts a new loop at each, so the onset is its latest crash: page back for the changes before the first.
- `op` `delete` is an object with no controller owner that the cluster deleted. `op` `left-cache` is one a relist found missing or could not read: the cluster may still have it, so it is not a change in the cluster and may be a read failure. It becomes `delete` if the watch later reports the delete. A deleted Pod of a workload is not here: read `deleted_objects` for a Pod that was evicted or deleted by hand. Its last body is in `last_body` when it was kept, and null when it was too large or has been dropped.
- A new object has no row. Read `objects.created_at`.
- An entry with `old_bytes` or `new_bytes` had a value too long to keep. `truncated` 1 means the row lacks some entries, so `changes` `[]` there is not an empty diff.
- Each side of the onset pages by `(seq, uid)`: back from the oldest row returned, forward from the newest.
- `[redacted]` in an entry's `old` or `new`, or inside one, is a credential's value. The entry still means the field changed. `{"path": "$.data", "redacted": true}` on a Secret means its values may have changed. A Secret change without that entry does not mean its values stayed the same. The values are never shown.
- Rows are kept 30 days, and about 100 per object.

## Tasks

Build these in order. After each one, the checks must pass.

1. **The tracked part and its hash.** Add `spec.go`: the tracked part of a body, its hash, and the table of kinds left out. Add `objects.spec_hash` and write it in the upsert. Nothing reads the hash yet.
2. **The diff.** Export from `safe` the structural rules of `RedactJSON` over a decoded value, and move `RedactJSON` onto them. Add `specdiff.go`, with its tests: the list rules, the reorder entry, the three limits, the fixed order and the masking.
3. **Record changes.** Add the `spec_changes` table, `stmtStoredBodyOfChangedSpec`, the insert, `relisted`, `written_at` and the Secret rule. Add the statement's entry to `TestEveryStatementDeclaresWhatItDoes`. Add the table's `historyTables` entry: `stmtDeleteSpecChangesOfObjects`, `stmtClearSpecChangesOfKind`, `stmtTrimSpecChangesByAge` and its row limit. Extend `requireHistoryReachable`, the test helper for step 1's rule 3, to this table.
4. **The `spec_changes` view**, with the prompt, its copies and the notes.
5. **The `related` view**, with the prompt's two queries, each run on the store's query connection as the prompt writes it. Check with `EXPLAIN QUERY PLAN` that `WHERE uid = ?` reaches each branch as a search, not a scan of `objects`. If the `owner` or `selector` branch cannot be made to, raise it on the `wip/object-history` PR.
6. **Measure and document.**
   - Run `BenchmarkWriteAPodPage` on the branch before and after this step. Its page is status updates, the common write. If a page takes more than 10% longer, stop and raise it on the `wip/object-history` PR.
   - Add a benchmark of a page where every object's spec changed.
   - Add a benchmark of each of the two queries on a cache of 10,000 Pods. The namespace query has no index of its own: it reads the table whole (*The queries*).
   - Measure the size of a row on disk, and how often the value and entry limits are hit on a real cluster's objects.
   - Write the numbers, the new views and example queries in `apps/desktop/docs/notes/kubequery.md`.

## Done when

**The tracked part**

- A change to a Deployment's `spec`, a ConfigMap's `data`, a Role's `rules`, a custom resource's `spec`, a label and an annotation each adds one row.
- A status-only update, a change to `metadata.resourceVersion` or `metadata.generation` alone, and an unchanged relist add none.
- A new object adds none.
- An EndpointSlice whose `endpoints` change adds none.
- An object whose `api_version` moved adds no row.

**The diff**

- A changed image in a container is one entry, at a path that names the container.
- A container added at the front of the list is one entry, with no reorder entry, and the containers after it have none.
- Two init containers that swap places, with nothing else changed, add one row with one entry holding `old_order` and `new_order`.
- A list of the same length without names is compared by index. A list whose length changed is one entry.
- An added field has no `old`, and a removed one no `new`.
- A key with a `.`, a `"` or a `\` in it is quoted in the path, and the path reads the value back from the body with `->>`. An item name with a `]` is escaped in its `[name=…]` segment.
- A key or an item name that reads as a credential's line alone, such as `password: alpha`, is redacted in the path. Only an emitted entry's path is written and redacted, so a page of 500 Pods whose labels change writes as fast as before redaction. A path is written root first into one buffer and stops at the step that passes what the row has left, so a long key near the root is not copied at every level.
- A value over the size limit is left out, with its length in `old_bytes` or `new_bytes`.
- A diff over the entry limit keeps the limit's worth and sets `truncated`.
- A named list loses three items with one place left under the entry limit. The entry kept is the removal of the item that came first in the old list.
- A reorder of a list whose names pass the value limit has `old_order_bytes` and `new_order_bytes` and no names.
- A diff whose paths alone pass the row's byte limit is cut at it, with `truncated` set.
- A change whose first path alone passes the row's byte limit, written through `insertObjectRow`, leaves a row with `changes` `[]` and `truncated` 1.
- The same two bodies, diffed twice with their maps built in different orders, give the same entries in the same order, cut at the same place.

**Credentials**

Each case checks that the stored row, read from the table itself, holds neither value, and that no query over the view returns either. One test runs such rows of a Deployment, a ConfigMap and a Secret through the KubeQuery tool, which returns neither.

- A Pod template's env var named `DB_PASSWORD` changes value from one plain word to another. Both are `[redacted]`, and the entry is there.
- A ConfigMap's `data.password` changes.
- A custom resource's `spec.setting`, the object `{"name": "DB_PASSWORD", "value": …}` outside any list, changes its value.
- A list with two items of the same name, so compared by index, has an item named `DB_PASSWORD` whose value changes.
- A container is added with a `DB_PASSWORD` env var. `SELECT changes` does not return the value, and neither does a query that selects that one scalar out of the entry's `new`.
- A custom resource's `spec.password` holds a list of objects with string names. One item's field is edited: the row has one entry, at `$.spec.password`, and no item's name is anywhere in the stored `changes` text. The list is reordered: the same, with no `old_order` or `new_order`.
- A value is left out for size by its masked length, not its original one.
- An env var named `LOG_LEVEL` keeps its `old` and `new`.
- `safe.RedactJSON`'s own tests pass unchanged on the shared rules.

**Secrets**

- A Secret whose value alone changed adds one row with the redacted entry, and no part of either value.
- A Secret with a key added adds a row naming the key, with `[redacted]` as its value.
- A Secret relisted unchanged adds none.
- A Secret whose owners alone changed adds the redacted entry, since its values may have changed in the same write.
- A row an older build wrote, rewritten unchanged after a `writerVersion` bump, adds none, a Secret's included.
- A Secret whose `resourceVersion` is missing or not a string has an unknown one: a write of it adds the redacted entry, and nothing panics.
- A stored body that is not zlib, not JSON, `null` or an object with more after it records no change and fails nothing; the next change is diffed against the body the write stored.

**Deletes**

- Deleting an object leaves its rows, and adds none.
- `ClearKind` removes the rows of the kind's live and deleted objects.
- Trimming a `deleted_objects` row removes its uid's rows.
- An object with a `spec_changes` row is pruned and then written again. The old row is gone, though the uid is live.
- An object with a `spec_changes` row is deleted by the watch and then written again. The old row is gone, and the write adds none.

**Times and order**

- `written_at` is the newest non-status `managedFields` time, and NULL for an object with none.
- A row the watch wrote has `relisted = 0`, and one a relist wrote has 1.
- A spec change and a container state change in the same write share a `seq`. Two spec changes to one object come back in order by `seq`, with the clock set back between them.

**Limits**

- The sweep removes rows older than `HistoryTTL`, an object's only row included.
- An object with more than `HistoryMaxRows` rows keeps its newest. Other objects are not touched.

**KubeQuery**

- The `spec_changes` view names a deleted object's rows from `deleted_objects`, shows a deleted ConfigMap as a `delete` row with its last body, and shows no `delete` row for a deleted Pod of a ReplicaSet.
- A deleted ConfigMap whose body the budget dropped is still a `delete` row, with its uid, `op`, `seq` and a null `last_body`.
- A top-level ConfigMap a relist pruned is a `left-cache` row with `relisted` 1.
- Twenty changes after the onset leave the change just before it in both queries' results.
- Each query below is the prompt's text, with a uid and a namespace written in, run on the store's query connection.
- The first query, run for a Pod, returns a change to its Deployment, to a ConfigMap it mounts, to a Service that selects it and to its node.
- A ConfigMap that the Pod, its ReplicaSet and its Deployment all name is one row of the result per change.
- **The catch-up case, by relist.** A ConfigMap changes while the cache is not syncing, and a Pod that mounts it then fails. On reconnect the Pod's relist is written first, then the ConfigMap's. The first query returns the ConfigMap's change with `relisted` 1 and `after_onset` 1.
- An earlier crash loop of the same container, an hour before, does not set the onset: a change between the two loops is returned as before it. Back-off rows fourteen minutes apart, a nine-minute run and a five-minute wait, are one loop. Rows sixteen minutes apart, after an eleven-minute run, are two. So are rows twelve and a half minutes apart, a thirty-second wait and a twelve-minute `running` row, and the same run when the container turned ready halfway, which leaves two six-minute rows of one instance.
- A relist that changes twenty ConfigMaps writes them under one `seq`: the namespace query returns 15, and paging back from the oldest returns the other 5.
- Six changes after the onset: the first query returns 5, and paging forward from the newest returns the sixth.
- A diff cut to `[]` comes back from both queries with `truncated` 1.
- For a deleted Pod, a Node created under its node name after the Pod went is not related; two Nodes of the name whose lives overlap the Pod's are each `node-by-name`.
- A Node a relist found missing is `node-by-name` for a Pod created on its name after it went, and stays so once the watch confirms the delete after the Pod started. A Node pruned after the Pod started is still its `node`. A Pod a relist found missing, and the only Node of its name created after it went, give `node-by-name`.
- A confirmed prune keeps its `at` and records `confirmed_at`, the watch delete's time.
- A live Pod's ownerReference that is not its controller is an `owner` in `related`.
- **The catch-up case, by watch.** The Pod's failure is written, and the ConfigMap's change then arrives on its resumed watch. The first query returns it with `relisted` 0 and `after_onset` 1. The namespace query returns it too.
- A row the cache saw more than ten minutes after the onset is not returned.
- The namespace query does not return a row of another namespace that is otherwise within the window.
- An owner cycle among deleted objects ends the `owner` walk at depth 8.
- A Pod names a ConfigMap that was deleted. `related` returns it as `ref-by-name`. A deleted object of the same kind and name in another API group is not returned.
- A Service's selector changes and stops selecting a Pod. The first query does not return the change, and the namespace query does.
- For a deleted Pod whose ReplicaSet is deleted too and whose Deployment lives, `related` returns both owners, the ConfigMap the Deployment's template names, and the node. With the ReplicaSet's `deleted_objects` row trimmed, it returns `self` and the node.
- A test checks that the two queries and the age limit use their indexes, and that the namespace query scans no table but `spec_changes`.
- KubeQuery's views, prompt, prompt copies and notes describe the two views.

**Checks**

- `make lint-desktop vet-desktop test-desktop` passes.
- `make cover-desktop` reports no uncovered changed line.

## Risks

- **A desktop app is often closed when the change happens.** The diff survives, but its order against the failure does not. The queries admit a row seen soon after the onset and mark it, and the model can only call it a suspect. The server's own times (`conditions.transitioned_at`, a new ReplicaSet's `created_at`) may help order them.
- **The ten-minute window is a search default.** A kind whose stream alone was down for longer delivers its change later, past the window. The prompt says the search can miss it.
- **The window also admits changes that came after the failure** and did not cause it. They are marked, not removed.
- **The status histories have no `relisted`.** The model cannot tell whether the onset itself was found after a gap. Adding the flag there is work of its own.
- **`written_at` can be wrong.** It is a hint, and nothing filters by it.
- **Masking by name misses a credential under a plain name**, as it does in a body. `safe.Redact`'s patterns at the render are the second line.
- **A reader of the table that is not KubeQuery** gets the structural masking and not the patterns. There is none today.
- **A Secret's redacted entry can be a false alarm.** See *Secrets*.
- **A Secret's value change can go unseen.** A controller that rotates `data.password` and sets a rotation annotation in one write leaves a diff of the annotation alone: the value is stored as `[redacted]` either way, and the redacted entry is written only when nothing else changed. The prompt says a Secret change without a redacted entry does not mean its values stayed the same. Keyed tags of redacted values (#1739) close it.
- **Writes may get slower.** Task 6 measures it and stops the work if it is too slow.
- **Every Pod adds a row or two**, when it is scheduled and when its network plugin annotates it. They are kept with the deleted Pod. With both, a deleted Pod takes about 8,660 bytes, against step 1's 8,090, and 14,000 deleted objects of step 1's mix take about 113 MB. That is over 5% of `SizeLimit`, about 107 MB, so `DeletedObjectsMax` is 13,000, about 105 MB.
- **An object rewritten without end** adds a row per write. The next history sweep trims it to its newest 100.
- **A kind a controller rewrites on a timer** adds a row per rewrite: a status ConfigMap such as `cluster-autoscaler-status`, or annotation-based leader election. Only EndpointSlice is untracked, so such rows can push a real change out of the 15 places the queries give the changes before the onset, and out of the object's 100 rows.
- **A change to a value `sanitize` redacts in a kind other than a core Secret adds no row**: a cert-manager keystore password, a Grafana datasource's `secureJsonData` or a dashboard's `accessToken`. The redacted entry is written for core Secrets alone.
- **A Node's life is read off two clocks.** `created_at` is the server's and a deleted row's `at` is the desktop's, so a skewed clock can drop the right Node or admit a replacement. It needs a skew larger than the gap between one Node's delete and the next one's creation under its name.
- **A container that runs over ten minutes before each crash reads as a new loop at each crash.** The onset is its latest crash, so the 15 places before it can fill with changes since the first, and the model pages back.
- **A crash loop the cache saw only in part can read as two.** A gap in syncing of over fifteen minutes inside one loop sets the onset after the gap, so a change in the gap reads as before the onset.
- **An empty onset empties both queries.** A Pod failing with `ImagePullBackOff` or `OOMKilled` has no `CrashLoopBackOff` row: the prompt says to take the onset from the history that matches the failure, and that no onset row says nothing about what changed.
- **A preferred-version change loses spec changes.** Step 1's version change loses the old version's deleted objects, and their `spec_changes` rows go with them. While both versions sync, a write by one version over a body the other stored is an identity change (rule 7), so a change made in that overlap may not be recorded.
- **A change made in the same write as a `writerVersion` bump is not recorded**, since the stored body cannot be compared.
- **The diff of a list compared by index is noisy** when an item is inserted in the middle of a list of the same length. That needs an add and a remove in one write, and is rare.

## Related work

- [#1721](https://github.com/kubetail-org/kubetail/issues/1721) sets one rule for naming the columns that point at an object. This step follows today's names. Whichever lands second takes the other's.
- The monitor (`internal/agent/monitor/kubesignals`) does not read the table. A signal that names a suspect change is work of its own.

## Not in scope

- Diffing `status`. The three status histories record it.
- Rebuilding an object's whole spec as it was at a past time.
- A row for a created object.
- Showing changes in the dashboard.
- A digest of a Secret's values.
- Using `managedFields` to say which manager made a change, or when each field was written.
- What an object depended on at a past time. `related` reads today's links.
- A `relisted` flag on the status histories.

## When it lands

The landing PR does the following for this step.

- **Writes a new ADR** in `apps/desktop/docs/adr/`. It records why a spec change is saved as a diff and not as a snapshot or a generation, what the tracked part is and why labels and annotations are in it, why a list is compared by name, why no create or delete row is written, how a Secret's change is found without a digest, why a diff's values are masked when they are written though the cache otherwise holds cluster data in the clear, why `seq` does not order rows across objects and the queries admit a row past the onset, what `relisted` marks, why `written_at` is only a hint, why `related` reads today's links, and why the table has no newest-row rule.
- **Updates `apps/desktop/sidecar/internal/services/cluster/CLAUDE.md`**, in *The store*: a spec change is recorded before the object row is written, and a diff's values are masked there by `safe`'s rules. If the guide goes over its byte budget, raise the budget and say why in the commit.
- **Updates the security model** (`apps/desktop/docs/security-model/`): the row for what KubeQuery shows the model gains the diff's masking and the test that pins it, and a review record goes in `apps/desktop/docs/security/`.
- **Updates `apps/desktop/sidecar/internal/tools/CLAUDE.md`** if it states how KubeQuery's cells are redacted: a diff entry is masked at write time.
- **Updates `apps/desktop/docs/persisted-data.md`**: the cluster cache's row names the tests that pin `spec_changes`.
- **Updates `apps/desktop/docs/notes/kubequery.md`**: the views, the example queries and the measurements.
- **Updates the comments in `0001_init.sql`**: `objects.spec_hash` and the new table.
- **Deletes this spec**, removes its row from the sequence's README, and closes #1723.
