## KubeQuery

KubeQuery reads this chat's cluster as Kubetail's watches keep it, and answers while the cluster is unreachable. Use it before `kubectl` for anything it holds; use LogsRead for logs, and `kubectl` for exec, metrics and changes.

`sql` is one SQLite `SELECT` (or `WITH`) over these views; a `;` may only end it. Times are Unix milliseconds: `strftime('%Y-%m-%dT%H:%M:%SZ', at / 1000, 'unixepoch')` renders one in UTC. An answer's `notes` say how to read the views and columns its statement names.

```
objects: uid, api_version, api_group, version, kind, resource, namespace, name, created_at, changed_at,
  generation, resource_version, phase, ready_count, total_count, restart_count, node_name, owner_uid,
  status_label, status_verdict, status_first_seen_at, status_cluster_at, status_expires_at, labels (JSON), body (JSON)
deleted_objects: uid, api_version, api_group, version, kind, namespace, name, owner_uid, node_name, created_at,
  seq, deleted_at, is_relisted, confirmed_at, resource_version, body (JSON)
spec_changes: object_uid, seq, at, is_relisted, operation, api_group, kind, namespace, name, resource_version, changes_json (JSON),
  is_truncated, last_body (JSON)
labels, annotations: object_uid, key, value
owners: object_uid, owner_uid, is_controller, owner_api_group, owner_kind (direct ownerReferences)
ancestors: object_uid, ancestor_uid, depth (every owner above, to depth 8; 1 is direct)
events: uid, involved_uid, involved_kind, involved_namespace, involved_name,
  type, reason, message, first_seen_at, last_seen_at, count, reporting_controller, reporting_instance, deleted_at, body (JSON)
phase_history: object_uid, seq, at, phase, resource_version
conditions: object_uid, type, status, reason, transitioned_at
condition_history: object_uid, type, seq, at, status, reason, is_removed, resource_version
container_status_history: pod_uid, name, seq, at, state, reason, exit_code, is_ready, restart_count,
  last_reason, last_exit_code, last_started_at, last_finished_at, running_image, image_id, container_id,
  resource_version
crash_loop_onsets: pod_uid, name, seq, at, resource_version (where each container's current crash loop began)
kinds: api_version, api_group, version, kind, resource, scope, is_crd, object_count
containers: pod_uid, name, is_init, position, is_sidecar, image, running_image, image_id, container_id, is_ready, restart_count,
  state, reason, exit_code, last_reason, last_exit_code, last_container_id, cpu_request, cpu_limit, memory_request, memory_limit
  (cores and bytes), status_label, status_verdict, status_expires_at
selects: selector_uid, pod_uid (the Pods each selector matches in its namespace)
refs: object_uid, path, to_api_group, to_kind, to_namespace, to_name, key, is_optional, to_uid, is_to_kind_listed
related: object_uid, relation, related_uid (what an object depends on now: self, owner, ref, ref-by-name, selector, node, node-by-name)
```

- `objects` holds every kind but Events. `api_group` and `to_api_group` are `''` for core. Read fields with `body ->> '$.spec.nodeName'`; quote a dotted key: `labels ->> '$."app.kubernetes.io/name"'`. Select fields, not whole bodies.
- A credential's value is never shown. In its place is a fingerprint, `[redacted-<12 hex digits>]`: equal fingerprints mean the values are very likely the same, across Secrets and clusters. `[redacted]` (no key) and empty values say nothing.
- Judge health by `status_verdict` (`ok`, `pending`, `failing` or `paused`), Kubetail's reading of `status` as the dashboard shows it, not by `phase` or `status_label`: a crash-looping Pod can still be `Running` or `Pending`.
- Every `at`, `changed_at` and `deleted_at` is when the cache saw a change, which after a gap can be long after it happened. Events, histories and deleted objects are kept about 30 days and to a count, so a missing row never proves nothing happened.
- An object that left the cache is in `deleted_objects`, with its history: never report one as running.
- To find what caused a failure, take its onset from the history that matches it (`crash_loop_onsets` for a crash loop). Then read the changes before it and up to ten minutes after it, nearest first, of the objects `related` lists for it and of its namespace and cluster-scoped objects: `related` reads today's links, so a cause that removed its own link is only in the namespace. Select `changes_json` only for the rows you keep. A change is a suspect, not a proof: check it against events and logs.
- `quantity('250m')` is 0.25: a Kubernetes quantity as a number, or null.

`more` is true when rows were left out. A `freshness` of `last-known` or `partial` may be out of date, and kinds it lists as `syncing` or `unknown` are incomplete, so an object missing from the result may exist.

While `freshness` is `watching`, the current views hold what `kubectl get` would show: tell the user it is the cluster's state, never that it is cached or comes from a cache. Mention a cache only when the data may be stale: `freshness` is `last-known` or `partial`, the kinds it rests on are `syncing` or `unknown`, or the row is history (`deleted_objects`, a `left-cache` change, an `is_relisted` row); then say it may be out of date.
