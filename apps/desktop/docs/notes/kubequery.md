# KubeQuery

A note, not a spec: what KubeQuery is. It is built: the views, the guard, the result and the
record are what the code does, and `sidecar/CLAUDE.md` states them.

## Goal

The agent reaches the cluster through `kubectl` in Bash. KubeQuery adds what kubectl cannot:
read-only SQL over Kubetail's cache of the chat's cluster. It takes no cluster or context, so it
reads only the chat's own. → [ADR: the cluster is kubectl in Bash, and KubeQuery over the
mirror](../adr/2026-09-27-the-cluster-is-kubectl-in-bash-and-kubequery.md).

## What the cache adds

Every object of every kind the cluster serves is already in one SQLite file per cache
(`kubestore`). Owner references and labels are rows. Events sit beside them with their text
indexed, and each change the cache sees to an object's phase, its conditions and its
containers' states is kept. So KubeQuery can do what `kubectl`
cannot:

- **Join across kinds.** Owner chains in both directions. Selectors resolved: a Service's Pods, the
  PodDisruptionBudgets and NetworkPolicies over a Pod. References in both directions: the Pods that
  mount a ConfigMap, and the Secret a Pod names that does not exist.
- **Aggregate.** Counts and sums by namespace, node, owner, image, phase or condition.
- **Look back.** When the cache saw an object's phase, a condition or a container's state
  change, for 30 days and about 100 changes of each while the object is cached, and what changed
  lately.
- **Answer from one snapshot.** A query is one statement, which SQLite runs in one read
  transaction, so its parts agree.
- **Cost the cluster nothing, and answer while it is down.** A cache read makes no request. When
  the cluster is unreachable it answers `last-known`, with when the app last saw it live.

## The tool

Its schema is [`kubequery/prompts/schema.json`](../../sidecar/internal/tools/kubequery/prompts/schema.json).
It takes `sql`, one SQLite query in which a `;` may only come last, and is dropped; `limit`, 200 unless given,
at most 2000; and `description`, what the query answers, which the transcript draws. It runs
without asking, under a 10-second bound.

A result is JSON: `cluster`, `freshness`, `columns`, `more`, then `rows`, one to a line, so a
preview of a saved result shows the verdict and the columns, and `Read` can page it by line. A
cell holding a JSON object or array (a `body`, a `json_extract` of an object) is nested rather
than escaped. Every text cell is redacted first, as a command's output is: a JSON cell by its
structure, each string in it read line by line, and any other through `safe.Redact`. A result
past 30,000 bytes is saved to the chat's results with a preview, as bash's is, and cut only
between rows. `Read` cuts a line at 2,000 characters, so a query selects fields rather than
whole bodies.

## Freshness

Every result carries `cluster`, the cluster's display name or else its kube-context, and
`freshness`, the card's freshness section. A query's text does not say which kinds it read, so
`freshness` names every kind that is not `watching`. Its `status` is `watching`, `syncing`,
`paused`, `last-known` with `since`, `unknown` with a `reason`, or `partial` with `notWatching`
naming the kinds behind. `since` is the cache-wide stamp the card carries: when every kind was last
seen live. Under `syncing` and `unknown` the rows are withheld and only the verdict goes: a count
over a store the app does not trust is a false answer with a number on it. A `Connecting` cache
answers from the kinds that listed in an earlier session, as `last-known` or `partial` with reason
`Connecting`; `syncing` names the kinds never listed whose list runs, `unknown` those whose cannot.
The verdict is read off the cluster's health, and the query runs inside the same `ReadActive`
reading, so the rows and the verdict describe one cache. Under `Connecting` the cookies are a third
read between them, which the ADR accepts.

## KubeQuery's views

The views are the contract. They are created as `TEMP` views on the query connection, so they
shadow the store's tables of the same name, and the tables below them can change without the prompt
changing. Times are Unix milliseconds; `datetime(at / 1000, 'unixepoch')` renders one. `api_group`
is `''` for the core group.

```
objects         uid, api_version, api_group, version, kind, resource, namespace, name,
                created_at, changed_at, generation, resource_version,
                phase, ready, total, restarts, node_name, owner_uid, labels, body
                -- labels and body are JSON text; body is the whole object, as the cache keeps it
deleted_objects uid, api_version, api_group, version, kind, namespace, name, owner_uid,
                node_name, created_at, seq, deleted_at, relisted, confirmed_at, resource_version, body
                -- an object the cache saw deleted; body only for one with no controller owner
spec_changes    uid, seq, at, relisted, op, api_group, kind, namespace, name,
                resource_version, changes, truncated, last_body
                -- op 'update': one change to an object's spec, labels or annotations, changes its
                -- diff; op 'delete': an object with no controller owner the cluster deleted, its
                -- last body; op 'left-cache': one a relist found missing, which may still exist
related         uid, relation, related_uid
                -- what an object depends on now: self, owner, ref, ref-by-name, selector, node, node-by-name
labels          uid, key, value
annotations     uid, key, value
owners          uid, owner_uid, controller           -- direct ownerReferences
ancestors       uid, ancestor_uid, depth             -- every owner above, to depth 8; 1 is direct
events          rowid, uid, involved_uid, involved_kind, involved_namespace, involved_name,
                type, reason, message, first_seen, last_seen, count, body
phase_history   uid, seq, at, phase, resource_version
conditions      uid, type, status, reason, transitioned_at
condition_history uid, type, seq, at, status, reason, removed, resource_version
container_status_history
                pod_uid, name, seq, at, state, reason, exit_code, ready, restarts,
                last_reason, last_exit_code, last_started_at, last_finished_at, running_image,
                image_id, container_id, resource_version
                -- a history row is one change the cache saw, ordered by seq; at is when the
                -- cache saw it; the oldest row shows only what held then, not when it began;
                -- resource_version is the write's, etcd's revision on most clusters
crash_loop_onsets pod_uid, name, seq, at, resource_version -- where each container's current crash loop began
kinds           api_version, api_group, version, kind, resource, scope, is_crd, count
containers      pod_uid, name, init, position, sidecar, image, image_id, ready, restarts, state,
                reason, exit_code, last_reason, last_exit_code,
                cpu_request, cpu_limit, memory_request, memory_limit   -- cores and bytes
selects         selector_uid, uid                    -- the Pods each selector matches in its namespace
refs            uid, path, to_group, to_kind, to_namespace, to_name, key, optional, to_uid, to_listed
                -- to_uid null with to_listed 1: a missing target; to_listed 0: the cache cannot tell
```

A deleted object leaves a `deleted_objects` row, and its history stays under its uid until the
row goes: at the first history sweep past 30 days, or once the newest 13,000 have passed it. The
history sweep runs when the cache opens and hourly while it is open. `deleted_at` is when the object
left the cache. `relisted` 1 is an object a relist found missing, at some time since the kind was
last listed, or one whose body the cache could not read, so the cluster may still have it. A watch
delete that follows sets it to 0 and keeps `deleted_at`, so the cluster's delete can come after it.
`owner_uid`, in both views, is the object's controller read off its own row, so a Pod still names a
ReplicaSet deleted before it. A deleted object keeps its `labels`, `refs`, `owners` and `ancestors`
rows as they stood, and `selects` pairs only a live selector with a live Pod. Only an object with no
controller owner keeps its last `body`, and the oldest are dropped past a 64 MiB budget.

A `spec_changes` row is one write that changed an object's tracked part: its body without
`status`, `apiVersion`, `kind` and every `metadata` key but `labels` and `annotations`.
EndpointSlices are not tracked. `changes` holds an entry per field that changed, its `path`
written as SQLite writes one (a quoted key takes JSON's escapes; a `\` or `]` in a `[name=…]`
item has a `\` before it) and its `old` and `new` values: a map is compared key by key, a list
whose items all have a unique `name` by name (`containers[name=app]`, with a reorder an entry of
its own), any other list by index or whole. A value over 1 KiB leaves its length, a row keeps 64
entries and 16 KiB, and a credential's values are `[redacted]`, masked when the row is written by
the rules `safe.RedactJSON` reads a body by. A Secret written with a new
`resourceVersion` and an unchanged tracked part gets one entry, `{"path": "$.data", "redacted": true}`. A row an older build
wrote is rewritten with no entry: its body may be derived differently. `seq` orders one
object's rows and no more: each kind has its own stream. `relisted` 1 is a change a relist found
after a gap. Rows are kept 30 days and 100 per object, and a deleted object's until its
`deleted_objects` row goes.

`related` reads the links the cache holds, a deleted object's as they stood when it went: the owner
chains through every ownerReference, to depth 8; what the object or an owner names in `refs`; a
deleted object with a referenced group, kind, namespace and name (`ref-by-name`, a candidate); for a
live Pod each live selector that selects it, a workload's included; and a Pod's node, `node` when
both are live, or each Node of its node name whose life may overlap the Pod's as `node-by-name`: a
life a relist ended has no known end, and one the watch then confirmed ends by `confirmed_at`. It
cannot see a selector that stopped matching, or one of a deleted object, so the history notes tell
the model to read the namespace's changes too. `crash_loop_onsets` gives each container's first
`CrashLoopBackOff` at or after the latest row whose last run, `last_finished_at` minus
`last_started_at` by the kubelet's clock, lasted ten minutes, so an earlier loop does not set it:
the kubelet starts its wait over once a container has run ten. The notes give no query: they state
the rules one needs, and the model writes it. A read of an object's changes by `uid IN (SELECT
related_uid FROM related WHERE uid = …)` reaches them by `spec_changes_uid_seq`.

`changed_at` is when the cache last saw the object change: the store keeps it with the write
position, and a relist that finds the object unchanged leaves it. An object unchanged since the
cache first listed it reads that list's time. `events_fts`, the store's full-text index over
`reason` and `message`, is reached through `events.rowid`:
`SELECT * FROM events WHERE rowid IN (SELECT rowid FROM events_fts('ImagePullBackOff'))`.

One function: `quantity(text)`, a quantity as a number (`quantity('250m')` is 0.25,
`quantity('1Gi')` is 1073741824). What a view reads from bodies, the store reads when it writes
the object, as it writes `labels`: a Pod's containers, an object's references and its selector's
terms. A view is then plain SQL over rows, and no function a statement can
call parses a body.

```sql
-- CPU requested per node against what it can allocate. A Pod asks for the larger of its
-- containers and sidecars summed and, for each other init container, its request plus the
-- sidecars started before it, then its overhead. A Pod that sets its own asks that.
-- Filter on the phase: a Pod in CrashLoopBackOff is still Running and holds its request.
WITH c AS (
  SELECT pod_uid, init, sidecar, coalesce(cpu_request, 0) AS cpu,
         coalesce(sum(cpu_request) FILTER (WHERE sidecar = 1)
                    OVER (PARTITION BY pod_uid, init ORDER BY position), 0) AS sidecars_before
  FROM containers
),
pod AS (
  SELECT pod_uid,
         max(sum(cpu) FILTER (WHERE init = 0 OR sidecar = 1),
             coalesce(max(cpu + sidecars_before) FILTER (WHERE init = 1 AND sidecar = 0), 0)) AS cpu
  FROM c
  GROUP BY pod_uid
)
SELECT p.node_name,
       round(sum(coalesce(quantity(p.body ->> '$.spec.resources.requests.cpu'), pod.cpu)
                 + coalesce(quantity(p.body ->> '$.spec.overhead.cpu'), 0)), 2) AS cpu_requested,
       quantity(n.body ->> '$.status.allocatable.cpu') AS cpu_allocatable
FROM objects p
JOIN pod ON pod.pod_uid = p.uid
JOIN objects n ON n.kind = 'Node' AND n.name = p.node_name
WHERE p.kind = 'Pod' AND p.node_name IS NOT NULL
  AND p.phase NOT IN ('Succeeded', 'Failed')
GROUP BY p.node_name
ORDER BY cpu_requested DESC;

-- Services whose selector matches no ready Pod
SELECT s.namespace, s.name
FROM objects s
WHERE s.kind = 'Service' AND json_extract(s.body, '$.spec.selector') IS NOT NULL
  AND NOT EXISTS (
    SELECT 1 FROM selects x JOIN objects p ON p.uid = x.uid
    WHERE x.selector_uid = s.uid AND p.total > 0 AND p.ready = p.total);

-- What changed in the last 30 minutes, leaving out what changes every few seconds
SELECT kind, namespace, name, datetime(changed_at / 1000, 'unixepoch') AS at
FROM objects
WHERE changed_at > (unixepoch() - 1800) * 1000
  AND kind NOT IN ('Pod', 'Lease', 'Node', 'EndpointSlice', 'Endpoints')
ORDER BY changed_at DESC;

-- Each container now in CrashLoopBackOff, and the earliest its history holds it waiting on
-- it, picked by seq since a clock set back can make a later row's at the smaller. The loop
-- began by then; how long before, the cache cannot say, and an older row may be an earlier
-- loop the container recovered from.
SELECT p.namespace, p.name AS pod, c.name AS container,
       datetime(h.at / 1000, 'unixepoch') AS earliest_seen
FROM containers c
JOIN objects p ON p.uid = c.pod_uid
JOIN container_status_history h ON h.pod_uid = c.pod_uid AND h.name = c.name
WHERE c.reason = 'CrashLoopBackOff'
  AND h.seq = (SELECT min(x.seq) FROM container_status_history x
               WHERE x.pod_uid = c.pod_uid AND x.name = c.name AND x.reason = 'CrashLoopBackOff');

-- Nodes under DiskPressure now
SELECT o.name FROM conditions c JOIN objects o ON o.uid = c.uid
WHERE o.api_version = 'v1' AND o.kind = 'Node' AND c.type = 'DiskPressure' AND c.status = 'True';

-- The Pods gone from the cache in the last hour, and each container's last state the cache saw.
-- relisted 1 is one a relist found missing, which the cluster may still have.
SELECT d.namespace, d.name, d.deleted_at, d.relisted, h.name AS container, h.state, h.reason,
       h.restarts, h.last_reason
FROM deleted_objects d
JOIN container_status_history h ON h.pod_uid = d.uid
WHERE d.api_version = 'v1' AND d.kind = 'Pod' AND d.deleted_at > (unixepoch() - 3600) * 1000
  AND h.seq = (SELECT max(x.seq) FROM container_status_history x
               WHERE x.pod_uid = d.uid AND x.name = h.name)
ORDER BY d.deleted_at DESC, h.name;

-- The same Pods' warnings
SELECT d.namespace, d.name, e.last_seen, e.reason, e.message
FROM deleted_objects d
JOIN events e ON e.involved_uid = d.uid AND e.type = 'Warning'
WHERE d.api_version = 'v1' AND d.kind = 'Pod' AND d.deleted_at > (unixepoch() - 3600) * 1000
ORDER BY d.deleted_at DESC, e.last_seen;

-- Every change to one Deployment's spec, newest first
SELECT datetime(c.at / 1000, 'unixepoch') AS at, c.relisted, e.value ->> 'path' AS path,
       e.value ->> 'old' AS old, e.value ->> 'new' AS new
FROM spec_changes c, json_each(c.changes) e
WHERE c.kind = 'Deployment' AND c.namespace = 'shop' AND c.name = 'api' AND c.op = 'update'
ORDER BY c.seq DESC;

-- Every change to a Node's Ready condition in the last day, in order
SELECT o.name, datetime(h.at / 1000, 'unixepoch') AS at, h.status, h.reason, h.removed
FROM condition_history h JOIN objects o ON o.uid = h.uid
WHERE o.api_version = 'v1' AND o.kind = 'Node' AND h.type = 'Ready'
  AND h.at > (unixepoch() - 86400) * 1000
ORDER BY o.name, h.seq;
```

Measured on a synthetic cache of 10,000 objects (SQLite 3.53): opening a query
connection with its views, 1 ms; a scan of `objects` that reads no body, under 6 ms, and no body is
decompressed; one that reads every Pod's body, 56 ms; the whole `ancestors` closure, 24 ms;
`annotations` over every object, 87 ms.

The tables written with the object cost on the write (`BenchmarkWriteAPodPage`: a relist of 500
Pods the cache already holds, each about 6 KB with four containers and five conditions; the Linux
sandbox, arm64, 8 cores, SQLite 3.53). A page the cache holds unchanged takes 80 ms, and 64 ms as a
Pod of another group, which has no `containers` rows: an object whose body the cache holds moves
only its stamp. A page in which only each Pod's resourceVersion moved takes 254 ms, and one in
which each Pod's Ready condition and api container's readiness and state flip, so the condition
and container histories add a row each while the phase stays Running, 261 ms. Before the histories, the same pages took 191, 123, 192 and 197 ms: every write was
written whole.
A kind with neither references nor a selector writes no `refs`, `selectors` or `selector_terms`
rows.

A history row takes about 140 bytes on disk in `phase_history`, 170 in `condition_history` and
390 in `container_status_history`, over half of it the image reference, digest and container id,
its indexes included. One run of the history limits over an
aged cache of 300,000 histories, 100,000 per table, each one row older than the age limit so
nothing can go (`BenchmarkTrimHistory`): the age limit, 250 ms; the row limit, 490 ms. They run
once an hour.

A deleted object takes, with its history, its links and their indexes, about 8,660 bytes for a Pod
that was scheduled, annotated by its network plugin, ran and terminated, two spec changes among its
rows (`podLife`), 7,070 for one whose status flipped between running and waiting seven times, and
2,500 for a top-level Deployment with its body (`BenchmarkTrimDeletedObjects`, written through the
store's own paths, with 36-character uids as a cluster's are, and without the deletes log, which the
janitor empties within the hour). A mix of nine Pods to one top-level object is about 8,050 bytes,
so 14,000 would take 113 MB, over 5% of the 2 GiB `SizeLimit`; the default of 13,000 is about 105
MB. One run of the limits on deleted objects over 15,000 of them with nothing to trim takes 7 ms,
one that trims a batch of 1,000 with ten history rows each 40 ms, and one that drops 1,024 bodies of
64 KiB past the body budget, a batch of 1,000 to a statement, 32 ms. A relist prune of 500 Pods
(`BenchmarkPruneAPodPage`) takes 23 ms. A `ClearKind` of a kind with no rows beside 15,000 deleted
Pods takes 7 ms (`BenchmarkClearAKindBesideDeletedObjects`): it scans `deleted_objects` for the
kind, which an index would spare at the cost of a write on every delete.

Recording spec changes adds a hash and a lookup by key to every write past the unchanged-body
check. Measured together on the same machine, a page in which only the resourceVersion moved
takes 271 ms and one with the histories' flips 279 ms, against 263 and 271 ms without the
recording. A page in which every Pod's labels changed, so each write diffs its stored body and
adds a row (`BenchmarkWriteAPodPage`'s "new labels"), takes 481 ms. A row takes, with its indexes,
about 240 bytes for a Pod's network annotation, 410 for a Deployment's image and replicas, and 310
for a ConfigMap's data; none of these, written through the store's paths from fixtures, hit a size
limit, though any value over 1 KiB, such as a ConfigMap's file, leaves its length. No cluster was
measured.

`selects` and `refs` were measured on a synthetic cache of 10,000 Pods and 2,000 selectors of two terms in 50
namespaces, each Pod making five references to 2,000 ConfigMaps and Secrets of which half exist
(`BenchmarkSelects`, `BenchmarkRefs`; the same machine): every row of `selects`, 1.0 s; one
selector's Pods, 2 ms; one Pod's selectors, 1.4 ms; every reference whose target is missing,
120 ms. The last drives its lookup from the catalog: in the planner's own order it walked every
object of each namespace and took 2.7 s.

## The history notes

The tool's prompt section holds the view list and the rules every query needs. The rules for the
histories, `deleted_objects`, `spec_changes` and `related` are
[`prompts/history.md`](../../sidecar/internal/tools/kubequery/prompts/history.md), sent once a run:
in a `<notes name="history">` block in front of the first answer that reads one of those views.
The section says they arrive so, and keeps two guardrails inline: a `deleted_objects` row is not
running, and a spec change is a suspect, not a proof.

SQLite says which views a statement reads. While it compiles, an authorizer on the query
connection notes the innermost view behind each column read, so a view read in a CTE, a subquery
or through `related` counts, and a CTE named for a view does not. The authorizer refuses nothing
and is removed before the connection goes back to its pool.

A chat's turn starts with the notes its history's KubeQuery results carry (`tools.NewSentNotes`),
which a restart keeps; a turn that failed, whose results the model is not shown again, does not
count. A subagent and a monitor run start with none. An
error carries none. The transcript drops the block and draws the answer.

## The guard

The connection and the wrap are the guard, not the text:

- **Opened `mode=ro`**, so no pragma the statement runs can make it write.
- **`SQLITE_LIMIT_ATTACHED` set to 0** through `sqlite.Limit`, so no statement opens another file.
  `ATTACH` and `VACUUM INTO` both need one.
- **`SQLITE_LIMIT_LENGTH` set to 16 MiB**, so no statement builds a value past it.
- **One statement.** The tool refuses a `;` anywhere but at the end. SQLite separates statements
  with `;` alone, and `modernc` would otherwise run a whole script and answer its last statement.
- **Only a query, run whole in one step.** The statement runs as
  `WITH q AS MATERIALIZED (SELECT * FROM (<sql>) LIMIT n) SELECT * FROM q`. A subquery can only
  be a query, so no `PRAGMA` (some change every connection in the process, and SQLite applies
  them while preparing), `ATTACH` or DDL compiles; the wrap is prepared before anything else.
  The statement is then prepared alone too, which keeps a stray `)` or a trailing `/*` from
  breaking out. And
  SQLite builds `q` before answering the first row, the one step modernc's interrupt reaches:
  its `rows.Next` never looks at the context.
- **A connection of its own per query.** Each cache file owns a query pool that keeps no idle
  connection, so nothing one query leaves on its connection (a dropped view, a temp table, a
  pragma) reaches the next. The file cancels its queries when it closes, so a clear interrupts
  one rather than waiting it out, and waits for their connections to close before the file is
  deleted.
- **A driver of its own.** `body` and the other functions, and the hook that creates the views,
  are registered on a `sqlite.Driver` value `kubestore` owns, so they reach query connections
  alone.
- **Bounded.** The 10-second bound on the call interrupts the statement (modernc's
  `sqlite3_interrupt`), and a row cap and a byte cap bound the result, cut only between rows.
  The deadline cannot interrupt a Go callback, so each function bounds its own work whatever a
  statement hands it: `body()` inflates at most 16 MiB; `quantity` reads at most 64 bytes and an
  exponent of at most ±1,000, since parsing `1e-N` builds a power of ten of about N digits.
- **Nothing the views do not already show.** The store's tables stay reachable as `main.<table>`,
  which is no leak: they hold the same redacted bodies the views read. They are simply not a
  contract.

The residual: a sort over a large join, or a value built to the length limit, allocates memory or
temp disk until the deadline stops it. It is local, and bounded per call and per turn.

## Fingerprints

A redacted value is stored as a fingerprint, `[redacted-<12 hex digits>]`: a keyed hash of the value under
the install's key, or `[redacted]` with no key. Equal values get equal fingerprints in every cluster's cache.
→ [ADR](../adr/2026-11-30-store-a-keyed-fingerprint-of-each-redacted-value.md).

A whole body masks a fingerprint under a key named like a credential, so a query reads the fingerprints as cells,
from a core Secret's `data`. It compares fingerprints alone, since `[redacted]` and an empty value are the same everywhere. These are the core
Secrets that hold the same value as `shop/db`'s `password`:

```sql
WITH fingerprints AS (
  SELECT o.namespace, o.name, d.key, d.value AS fingerprint
  FROM objects o, json_each(o.body, '$.data') d
  WHERE o.kind = 'Secret' AND o.api_group = ''
    AND d.value GLOB '[[]redacted-*]'
)
SELECT other.namespace, other.name, other.key
FROM fingerprints this JOIN fingerprints other ON other.fingerprint = this.fingerprint
WHERE this.namespace = 'shop' AND this.name = 'db' AND this.key = 'password'
  AND NOT (other.namespace = this.namespace AND other.name = this.name)
```

What a fingerprint costs a relist, on linux/arm64 with 8 cores (`kubestore`'s benchmarks, the mean of four
runs of 20):

| Benchmark | Without a key | With a key |
| --- | ---: | ---: |
| `BenchmarkWriteASecretPage`, 500 Secrets of three short values, unchanged | 5.5 ms | 7.4 ms |
| `BenchmarkWriteAHelmReleasePage`, 10 Helm release Secrets of 1 MiB, unchanged | 0.2 ms | 20.8 ms |
| `BenchmarkFingerprintAHelmRelease`, one fingerprint of 1 MiB of base64 | — | 2.0 ms |

An unchanged Secret takes the touch with a key as without one; what a key adds is the hash of every
value, which a large value dominates. `BenchmarkWriteAPodPage` does not move: a Pod has nothing to
redact.

## Security

**A new class of data leaves the machine.** Object bodies go to the model provider on the model's
request, with no call-by-call approval. That is the line the
[first tool's record](../security/2026-09-14-list-objects-tool.md) drew: "a body read … gets its
own record before it lands". [KubeQuery reads the mirror](../security/2026-09-27-kubequery-reads-the-mirror.md)
is that record. What bounds it:

- A Secret's values are redacted at write time, each stored as its fingerprint, and `managedFields` and the last-applied annotation
  (which holds a Secret's data in the clear) are dropped. KubeQuery shows a Secret's type, keys and
  metadata.
- Every text cell is redacted as a command's output is, so KubeQuery is not a way around it. A
  JSON cell is redacted by its structure: `safe.Redact` reads each string in it decoded, line by
  line, and under a key named for a credential, in any case or spelling (`clientSecret`,
  `DB_PASSWORD`), every string and number goes. So does the `value` of an object whose `name`
  is a credential's, which is how a Pod's env var carries one. Over the compact text, the rules
  would cut the rest of a body after one match and miss a line inside an escaped string.
- The residual: env values under ordinary names (`DB_URL` with a password in it), ConfigMap
  data, annotations, and CRD fields the redaction table does not list go as they are, less what
  the rules' shapes catch. A body can carry the API server's URL, which the
  card keeps out.

**Injection steers only what is read.** A model that has read attacker-controlled cluster text can
pick which cached data reaches the provider, which already has the chat. KubeQuery reaches no other
host, file or cluster.

**Consent is the send**, as it is for the card. KubeQuery reads without asking, and the transcript
shows every query and its result. An off switch, a setting beside memory's, lands before a release
build ships.
