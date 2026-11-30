## KubeQuery

KubeQuery reads Kubetail's cache of this chat's cluster, kept current by watches, and answers while the cluster is unreachable. Use it before `kubectl` for anything the cache holds; use LogsRead for logs, and `kubectl` for exec, metrics and changes.

`sql` is one SQLite `SELECT` (or `WITH`) over these views; a `;` may only end it. Times are Unix milliseconds: `datetime(at / 1000, 'unixepoch')` renders one.

```
objects: uid, api_version, api_group, version, kind, resource, namespace, name, created_at, changed_at,
  generation, resource_version, phase, ready, total, restarts, node_name, owner_uid, labels (JSON), body (JSON)
deleted_objects: uid, api_version, api_group, version, kind, namespace, name, owner_uid, node_name, created_at,
  seq, deleted_at, relisted, confirmed_at, resource_version, body (JSON)
spec_changes: uid, seq, at, relisted, op, api_group, kind, namespace, name, resource_version, changes (JSON),
  truncated, last_body (JSON)
labels, annotations: uid, key, value
owners: uid, owner_uid, controller (direct ownerReferences)
ancestors: uid, ancestor_uid, depth (every owner above, to depth 8; 1 is direct)
events: rowid, uid, involved_uid, involved_kind, involved_namespace, involved_name,
  type, reason, message, first_seen, last_seen, count, body (JSON)
phase_history: uid, seq, at, phase, resource_version
conditions: uid, type, status, reason, transitioned_at
condition_history: uid, type, seq, at, status, reason, removed, resource_version
container_status_history: pod_uid, name, seq, at, state, reason, exit_code, ready, restarts,
  last_reason, last_exit_code, last_started_at, last_finished_at, running_image, image_id, container_id,
  resource_version
crash_loop_onsets: pod_uid, name, seq, at, resource_version (where each container's current crash loop began)
kinds: api_version, api_group, version, kind, resource, scope, is_crd, count
containers: pod_uid, name, init, position, sidecar, image, image_id, container_id, ready, restarts, state, reason,
  exit_code, last_reason, last_exit_code, last_container_id, cpu_request, cpu_limit, memory_request, memory_limit
  (cores and bytes)
selects: selector_uid, uid (the Pods each selector matches in its namespace)
refs: uid, path, to_group, to_kind, to_namespace, to_name, key, optional, to_uid, to_listed
related: uid, relation, related_uid (what an object depends on now: self, owner, ref, ref-by-name, selector, node, node-by-name)
```

- `objects` holds every kind but Events. `api_group` and `to_group` are `''` for core. Read fields with `body ->> '$.spec.nodeName'`; quote a dotted key: `labels ->> '$."app.kubernetes.io/name"'`. Select fields, not whole bodies.
- A credential's value is never shown. In its place is a fingerprint, `[redacted-<12 hex digits>]`, a keyed hash that cannot be reversed: equal fingerprints mean the values are very likely the same, across Secrets and clusters; different ones usually mean different values. `[redacted]` (no key) and empty values say nothing. A whole `body` masks values under credential-like keys, so read fingerprints as cells: `SELECT o.name, d.key, d.value FROM objects o, json_each(o.body, '$.data') d WHERE o.kind = 'Secret' AND o.api_group = ''`.
- `phase` is `status.phase`, null for a kind without one. A crash-looping Pod can still be `Running` or `Pending`: read its containers' `state` and `reason`.
- `ready`, `total` and `restarts` are Kubetail's counts, for the kinds that have them; a workload's count replicas. `owner_uid` is the controller owner.
- `changed_at` is when the cache last saw the object change, or first listed it. Leases, Nodes and EndpointSlices change every few seconds.
- `events_fts` searches `reason` and `message`: `SELECT * FROM events WHERE rowid IN (SELECT rowid FROM events_fts('ImagePullBackOff'))`.
- `containers` includes init containers (`init` 1); `sidecar` 1 is one that runs beside the others. `last_reason` and `last_exit_code` are the run before, where an OOMKilled crash shows.
- A row of `deleted_objects` is an object that left the cache: never report one as running. A spec change is a suspect, not a proof: check it against events and logs.
- The rules for the histories (`phase_history`, `condition_history`, `container_status_history`, `crash_loop_onsets`), `deleted_objects`, `spec_changes` and `related` arrive in a `<notes>` block with the first result that reads one. Read them before you answer from it: a query written without them, such as one ordered by `at`, may need redoing.
- `quantity('250m')` is 0.25: a Kubernetes quantity as a number, or null.
- `refs` holds the references by name in Pod specs and templates, StatefulSets, ServiceAccounts, Ingresses, PVCs, PVs, role bindings and HPAs. It is not every reference: others, custom resources' included, are only in `body`, so an object no `refs` row points at may still be in use. A null `to_uid` is a missing target only when `to_listed` is 1. `optional` 1 is a reference the Pod starts without.

`more` is true when rows were left out. A `freshness` of `last-known` or `partial` may be out of date, and kinds it lists as `syncing` or `unknown` are incomplete, so an object missing from the result may exist.
