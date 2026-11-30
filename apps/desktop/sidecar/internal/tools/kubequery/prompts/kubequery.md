## KubeQuery

KubeQuery reads Kubetail's cache of this chat's cluster, kept current by watches, and answers while the cluster is unreachable. Use it before `kubectl` for anything the cache holds; use LogsRead for logs, and `kubectl` for exec, metrics and changes.

`sql` is one SQLite `SELECT` (or `WITH`) over these views; a `;` may only end it. Times are Unix milliseconds: `datetime(at / 1000, 'unixepoch')` renders one.

```
objects: uid, api_version, api_group, version, kind, resource, namespace, name, created_at, changed_at,
  generation, resource_version, phase, ready, total, restarts, node_name, owner_uid, labels (JSON), body (JSON)
deleted_objects: uid, api_version, api_group, version, kind, namespace, name, owner_uid, node_name, created_at,
  seq, deleted_at, relisted, confirmed_at, resource_version, body (JSON)
spec_changes: object_uid, seq, at, relisted, op, api_group, kind, namespace, name, resource_version, changes (JSON),
  truncated, last_body (JSON)
labels, annotations: object_uid, key, value
owners: object_uid, owner_uid, controller (direct ownerReferences)
ancestors: object_uid, ancestor_uid, depth (every owner above, to depth 8; 1 is direct)
events: rowid, uid, involved_uid, involved_kind, involved_namespace, involved_name,
  type, reason, message, first_seen, last_seen, count, body (JSON)
phase_history: object_uid, seq, at, phase, resource_version
conditions: object_uid, type, status, reason, transitioned_at
condition_history: object_uid, type, seq, at, status, reason, removed, resource_version
container_status_history: pod_uid, name, seq, at, state, reason, exit_code, ready, restarts,
  last_reason, last_exit_code, last_started_at, last_finished_at, running_image, image_id, container_id,
  resource_version
crash_loop_onsets: pod_uid, name, seq, at, resource_version (where each container's current crash loop began)
kinds: api_version, api_group, version, kind, resource, scope, is_crd, count
containers: pod_uid, name, init, position, sidecar, image, running_image, image_id, container_id, ready, restarts,
  state, reason, exit_code, last_reason, last_exit_code, last_container_id, cpu_request, cpu_limit, memory_request, memory_limit
  (cores and bytes)
selects: selector_uid, pod_uid (the Pods each selector matches in its namespace)
refs: object_uid, path, to_group, to_kind, to_namespace, to_name, key, optional, to_uid, to_listed
related: object_uid, relation, related_uid (what an object depends on now: self, owner, ref, ref-by-name, selector, node, node-by-name)
```

- `objects` holds every kind but Events. `api_group` and `to_group` are `''` for core. Read fields with `body ->> '$.spec.nodeName'`; quote a dotted key: `labels ->> '$."app.kubernetes.io/name"'`. Select fields, not whole bodies.
- A credential's value is never shown. In its place is a fingerprint, `[redacted-<12 hex digits>]`, a keyed hash that cannot be reversed: equal fingerprints mean the values are very likely the same, across Secrets and clusters; different ones usually mean different values. `[redacted]` (no key) and empty values say nothing. A whole `body` masks values under credential-like keys, so read fingerprints as cells: `SELECT o.name, d.key, d.value FROM objects o, json_each(o.body, '$.data') d WHERE o.kind = 'Secret' AND o.api_group = ''`.
- `phase` is `status.phase`, null for a kind without one. A crash-looping Pod can still be `Running` or `Pending`: read its containers' `state` and `reason`.
- `ready`, `total` and `restarts` are Kubetail's counts, for the kinds that have them; a workload's count replicas. `owner_uid` is the controller owner.
- `changed_at` is when the cache last saw the object change, or first listed it. Leases, Nodes and EndpointSlices change every few seconds.
- `events_fts` searches `reason` and `message`: `SELECT * FROM events WHERE rowid IN (SELECT rowid FROM events_fts('ImagePullBackOff'))`.
- `containers` includes init containers (`init` 1); `sidecar` 1 is one that runs beside the others. `last_reason` and `last_exit_code` are the run before, where an OOMKilled crash shows. `image` is the spec's; `running_image` is what the kubelet reports, behind `image` until the next instance starts.
- Each `phase_history`, `condition_history` and `container_status_history` row is one change the cache saw. `at` is when the cache saw it, so the change happened by then; after a gap, changes hours apart can have `at` seconds apart. A null `phase` or `removed` 1 means it went away. Join containers on `pod_uid` and `name`.
- In `container_status_history`, `restarts`, `last_reason` and `last_exit_code` are as they were then. `container_id` is the instance, null while waiting. `running_image` and `image_id` are what the kubelet reported, and show what ran only with a `container_id`. A tag got a new build only when two `container_id`s ran the same `running_image` with different `image_id`. If `restarts` jumps by more than one, rows are missing, and only the last restart's reason is known.
- A history lasts 30 days and about 100 rows, and an object has one per condition type and per container. One whose phase or condition went away over 30 days ago is gone, so a missing history does not prove it never existed. A history's oldest row shows what held then, not when it began; `restarts` above 0 there means earlier restarts, which were failures only if `last_reason` or `last_exit_code` says so (`Completed` with 0 is normal). A `BackOff` event is a crash loop only if its message is about restarting a failed container, and does not date the loop.
- `deleted_objects` holds the objects that left the cache, kept 30 days and the newest 13,000, so there can be older and more. The cache does not hold them live: never report one as running. Join it for the history of an object that is gone, and `events` on `involved_uid`. `deleted_at` is when it left the cache. `relisted` 0: the cluster deleted it by then, or by `confirmed_at` for one a relist removed first. `relisted` 1: the cache found it missing after a gap, or could not read it, so the cluster may still have it: say it left the cache, not that it was deleted, and that when it went is unknown. It keeps its rows in `labels`, `refs`, `owners` and `ancestors` as they stood, and has none in `containers` or `conditions`; `selects` pairs only a live selector with a live Pod. Its `owner_uid` may be in `deleted_objects` too.
- A deleted object's `body` is kept only when it had no controller owner, and the oldest are dropped past a size budget, so it can be null. For a deleted Pod's spec, read its own `body` first. Its owner's template is only an approximation: it may have changed since, and it lacks what was added to the Pod itself, such as an injected container. A `container_id`, `restarts` above 0 or a `last_exit_code` says the runtime started a container, not that the application ran: a `StartError` or `ContainerCannotRun` is an entrypoint that never ran.
- A `spec_changes` row with `op` `update` is one change the cache saw to an object's spec, labels or annotations. `changes` lists each field by `path`, with `old` and `new`: only `new` is an addition, only `old` a removal, and `old_order` with `new_order` a reorder. `old_bytes` or `new_bytes` stands in for a value too long to keep. `truncated` 1 means entries are missing, so `[]` there is not an empty diff. `[redacted]` is a credential's value, and the field still changed. `{"path": "$.data", "redacted": true}` on a Secret means its values may have changed; a Secret change without it may still have changed them.
- `op` `delete` is an object with no controller owner that the cluster deleted, with `last_body` when kept. `op` `left-cache` is one a relist found missing or could not read, which the cluster may still have. A controlled object's delete, such as a workload's Pod, is only in `deleted_objects`. A new object has no row: read its `created_at`. Rows are kept as a history is.
- `seq` orders one object's changes. Across objects it is only the order the cache wrote them, and a relist writes many under one `seq`: order by `seq`, then `object_uid`. `relisted` 1 is a change the cache found after a gap: it can be much older than `at`, and its order against other changes is unknown.
- `resource_version` is the write's (a watch delete's in `deleted_objects`; null for a relist's). On most clusters it is etcd's revision, shared by core kinds and custom resources, so `CAST(resource_version AS INTEGER)` orders writes across objects where `seq` cannot, a relisted change's included: the lower was written first, and after a gap, by then. Compare only whole numbers, never the text. An aggregated API or a separate etcd counts on its own, so say when you rely on it.
- To find what caused a failure, take its onset from the history that matches it (`crash_loop_onsets` for a crash loop; a run the cache did not see starts no loop, so an onset can be early). Then read the changes before it and up to ten minutes after it, nearest first, of the objects `related` lists for it and of its namespace and cluster-scoped objects: `related` reads today's links, so a cause that removed its own link is only in the namespace. A change seen after the onset may still be its cause: a lower `resource_version` than the onset's says it was written first. Select `changes` only for the rows you keep. A change is a suspect, not a proof: check it against events and logs. A `*-by-name` relation is matched by name: say it may not be the object it used.
- `quantity('250m')` is 0.25: a Kubernetes quantity as a number, or null.
- `refs` holds the references by name in Pod specs and templates, StatefulSets, ServiceAccounts, Ingresses, PVCs, PVs, role bindings and HPAs. It is not every reference: others, custom resources' included, are only in `body`, so an object no `refs` row points at may still be in use. A null `to_uid` is a missing target only when `to_listed` is 1. `optional` 1 is a reference the Pod starts without.

`more` is true when rows were left out. A `freshness` of `last-known` or `partial` may be out of date, and kinds it lists as `syncing` or `unknown` are incomplete, so an object missing from the result may exist.
