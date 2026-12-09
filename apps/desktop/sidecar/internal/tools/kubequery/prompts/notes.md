## status_label, status_first_seen_at, status_cluster_at, status_expires_at

`status_label` is the dashboard's text for the status, often kubectl's word (`CrashLoopBackOff`) but not always. `status_first_seen_at` is when the cache first saw the verdict: it has held at least that long. `status_cluster_at` is the cluster's own time on the fact behind the reading, null when that fact has none; it can predate the verdict. A container coming back from a crash reads `Recovering · Starting` (failing) until it proves itself, then `Recovering · Running` (pending); `status_expires_at` is when such a reading ends if nothing else changes. A Pod reads its worst container's status, unless the Pod itself decides (`Terminating`, `Evicted`, a finished phase), so it can differ from `kubectl get pods`. While a Pod waits for its init containers, it reads the one it waits on behind `Init:`.

## ready_count, total_count, owner_uid

`ready_count`, `total_count` and `restart_count` are Kubetail's counts, for the kinds that have them; a workload's count replicas. `owner_uid` is the controller owner. An owner with no row in `objects` or `deleted_objects` is one the cache does not hold, and `owners` gives its group and kind.

## secret

A whole `body` masks values under credential-like keys, so read fingerprints as cells: `SELECT o.name, d.key, d.value FROM objects o, json_each(o.body, '$.data') d WHERE o.kind = 'Secret' AND o.api_group = ''`. Different fingerprints usually mean different values.

## events

`events` holds the events in the cache now and the ones that have left it. One that has left has `deleted_at` and a null `body`. `deleted_at` says only when it left the cache, never why: the cluster deletes an event once it has gone unreported for its TTL, one hour by default, and a relist removes one the cache could not read, which the cluster may still have. Events that left are kept 30 days, and all are held to a count that on a busy cluster may reach back only hours. Search with `reason = 'BackOff'`, which matches the exact text and case, or `message LIKE '%PullBackOff%'`, which ignores the case of ASCII letters only: try another spelling before concluding no such event occurred. A `BackOff` event is a crash loop only if its message is about restarting a failed container, and does not date the loop. A filter on `uid`, `involved_uid`, the object or a `last_seen_at` range reads only the events it matches; an order by anything but a selected `last_seen_at` reads every event, and so does a join from many objects: use `involved_uid IN (SELECT …)`. A query that selects `body` inflates it for rows its `LIMIT` drops, so pick the rows first: `WITH latest AS MATERIALIZED (SELECT uid, last_seen_at FROM events ORDER BY last_seen_at DESC LIMIT 5) SELECT uid, last_seen_at, body FROM events WHERE uid IN (SELECT uid FROM latest) ORDER BY last_seen_at DESC`.

## containers

`containers` includes init containers (`is_init` 1); `is_sidecar` 1 is one that runs beside the others. Its `status_` columns are the container's own status, with no `Init:`. `last_reason` and `last_exit_code` are the run before, where an OOMKilled crash shows. `image` is the spec's; `running_image` is what the kubelet reports, behind `image` until the next instance starts. Join on `pod_uid` and `name`.

## phase_history, condition_history, container_status_history, crash_loop_onsets

Each row is one change the cache saw. `at` is when the cache saw it, so after a gap, changes hours apart can have `at` seconds apart. A null `phase` or `is_removed` 1 means it went away. A history lasts 30 days and about 100 rows: its oldest row shows what held then, not when it began. In `container_status_history`, `restart_count`, `last_reason` and `last_exit_code` are as they were then, and `running_image` and `image_id` show what ran only with a `container_id`. If `restart_count` jumps by more than one, rows are missing. A `restart_count` above 0 was a failure only if `last_reason` or `last_exit_code` says so (`Completed` with 0 is normal), and a `StartError` or `ContainerCannotRun` is an entrypoint that never ran. A run the cache did not see starts no loop, so a crash loop's onset can be early.

## deleted_objects

`deleted_objects` keeps the objects that left the cache for 30 days, the newest 13,000. `deleted_at` is when it left the cache. `is_relisted` 0: the cluster deleted it by then, or by `confirmed_at` for one a relist removed first. `is_relisted` 1: the cache found it missing after a gap, or could not read it, so the cluster may still have it: say it left the cache, not that it was deleted, and that when it went is unknown. It keeps its rows in `labels`, `refs`, `owners` and `ancestors` as they stood, and has none in `containers` or `conditions`. Its `body` is kept only when it had no controller owner, and can be null; its owner's template only approximates a deleted Pod's spec.

## spec_changes

An `update` row is one change the cache saw to an object's spec, labels or annotations. `changes_json` lists each field by `path`, with `old` and `new`: only `new` is an addition, only `old` a removal, and `old_order` with `new_order` a reorder. `old_bytes` or `new_bytes` stands in for a value too long to keep. `is_truncated` 1 means entries are missing, so `[]` there is not an empty diff. `[redacted]` is a credential's value, and the field still changed; `{"path": "$.data", "redacted": true}` on a Secret means its values may have changed. `delete` is an object with no controller owner that the cluster deleted; `left-cache` is one a relist found missing, which the cluster may still have. A controlled object's delete is only in `deleted_objects`, and a new object has no row: read its `created_at`. `seq` orders one object's changes; across objects, order by `seq`, then `object_uid`. `is_relisted` 1 is a change found after a gap: it can be much older than `at`. On most clusters `CAST(resource_version AS INTEGER)` orders writes across objects, the lower first; an aggregated API or a separate etcd counts on its own, so say when you rely on it.

## refs, related

`refs` holds the references by name in Pod specs and templates, StatefulSets, ServiceAccounts, Ingresses, PVCs, PVs, role bindings and HPAs. It is not every reference: others, custom resources' included, are only in `body`, so an object no `refs` row points at may still be in use. A null `to_uid` is a missing target only when `is_to_kind_listed` is 1. `is_optional` 1 is a reference the Pod starts without. A `*-by-name` relation in `related` is matched by name: say it may not be the object it used.
