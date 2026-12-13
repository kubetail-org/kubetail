-- KubeQuery's views: the contract the tool's prompt states, created as TEMP views on each
-- query connection so an unqualified name reads the view and main.<table> the table. The
-- tables may change under them; the views may not without the prompt changing too.
-- Each is a plain SELECT SQLite flattens into the query, so a column the query does not
-- read is never computed: a query that never names body decompresses nothing.

CREATE TEMP VIEW objects AS
SELECT o.uid,
       o.api_version,
       CASE WHEN instr(o.api_version, '/') = 0 THEN ''
            ELSE substr(o.api_version, 1, instr(o.api_version, '/') - 1) END AS api_group,
       substr(o.api_version, instr(o.api_version, '/') + 1) AS version,
       o.kind,
       k.resource,
       o.namespace,
       o.name,
       nullif(o.created_at, 0) AS created_at,
       o.changed_at,
       o.generation,
       o.resource_version,
       o.phase,
       o.ready_count,
       o.total_count,
       o.restart_count,
       o.node_name,
       o.owner_uid,
       o.status_label,
       o.status_verdict,
       o.status_first_seen_at,
       o.status_cluster_at,
       o.status_expires_at,
       (SELECT json_group_object(l.key, l.value) FROM main.labels l WHERE l.object_uid = o.uid) AS labels,
       body(o.raw_json) AS body
FROM main.objects o
LEFT JOIN main.kind_catalog k ON k.api_version = o.api_version AND k.kind = o.kind;

-- One row per object the cache saw deleted, kept after its live row went. body is the last
-- body of an object with no controller owner, and null otherwise.
CREATE TEMP VIEW deleted_objects AS
SELECT d.uid,
       d.api_version,
       CASE WHEN instr(d.api_version, '/') = 0 THEN ''
            ELSE substr(d.api_version, 1, instr(d.api_version, '/') - 1) END AS api_group,
       substr(d.api_version, instr(d.api_version, '/') + 1) AS version,
       d.kind,
       d.namespace,
       d.name,
       d.owner_uid,
       d.node_name,
       nullif(d.created_at, 0) AS created_at,
       d.seq,
       d.deleted_at,
       d.is_relisted,
       d.confirmed_at,
       d.resource_version,
       body(d.raw_json) AS body
FROM main.deleted_objects d;

-- One row per change the cache saw to an object's spec, labels or annotations, named from
-- objects or, once the object is gone, from deleted_objects; and one per deleted object with no
-- controller owner, its delete, with its last body when it was kept. A controlled object's
-- delete is in deleted_objects alone: most are a controller replacing its own objects. A
-- delete a relist found first stays relisted once the watch confirms it: the cache saw it gone
-- after a gap, so its order against another change is unknown.
CREATE TEMP VIEW spec_changes AS
SELECT c.object_uid,
       c.seq,
       c.at,
       c.is_relisted,
       'update' AS operation,
       api_group(coalesce(o.api_version, d.api_version)) AS api_group,
       coalesce(o.kind, d.kind) AS kind,
       coalesce(o.namespace, d.namespace) AS namespace,
       coalesce(o.name, d.name) AS name,
       c.resource_version,
       c.changes_json,
       c.is_truncated,
       NULL AS last_body
FROM main.spec_changes c
LEFT JOIN main.objects o ON o.uid = c.object_uid
LEFT JOIN main.deleted_objects d ON d.uid = c.object_uid
UNION ALL
SELECT d.uid,
       d.seq,
       d.deleted_at,
       d.is_relisted OR d.confirmed_at IS NOT NULL,
       CASE d.is_relisted WHEN 1 THEN 'left-cache' ELSE 'delete' END,
       api_group(d.api_version),
       d.kind,
       d.namespace,
       d.name,
       d.resource_version,
       NULL,
       NULL,
       body(d.raw_json)
FROM main.deleted_objects d
WHERE d.owner_uid IS NULL;

-- A deleted object keeps its labels, refs and owners as they stood when it went.
CREATE TEMP VIEW labels AS
SELECT object_uid, key, value FROM main.labels;

CREATE TEMP VIEW containers AS
SELECT pod_uid, name, is_init, position, is_sidecar, image, running_image, image_id, container_id, is_ready,
       restart_count, state, reason, exit_code, last_reason, last_exit_code, last_container_id,
       cpu_request, cpu_limit, memory_request, memory_limit, status_label, status_verdict, status_expires_at
FROM main.containers;

-- Each live selector beside each live Pod of its namespace for which no term fails: a deleted
-- object's selector is kept, and selects nothing now. A NotIn or DoesNotExist term passes a
-- Pod without the key, as apimachinery's does.
CREATE TEMP VIEW selects AS
SELECT s.object_uid AS selector_uid, p.uid AS pod_uid
FROM main.selectors s
JOIN main.objects p
  ON p.namespace = s.namespace AND p.api_version = 'v1' AND p.kind = 'Pod'
WHERE EXISTS (SELECT 1 FROM main.objects o WHERE o.uid = s.object_uid)
  AND NOT EXISTS (
  SELECT 1 FROM main.selector_terms t
  WHERE t.object_uid = s.object_uid
    AND CASE t.operator
      WHEN 'In'           THEN NOT EXISTS (SELECT 1 FROM main.labels l WHERE l.object_uid = p.uid AND l.key = t.key
                                             AND l.value IN (SELECT value FROM json_each(t.values_json)))
      WHEN 'NotIn'        THEN EXISTS (SELECT 1 FROM main.labels l WHERE l.object_uid = p.uid AND l.key = t.key
                                         AND l.value IN (SELECT value FROM json_each(t.values_json)))
      WHEN 'Exists'       THEN NOT EXISTS (SELECT 1 FROM main.labels l WHERE l.object_uid = p.uid AND l.key = t.key)
      WHEN 'DoesNotExist' THEN EXISTS (SELECT 1 FROM main.labels l WHERE l.object_uid = p.uid AND l.key = t.key)
    END);

-- Each reference beside the object it names, when the cache holds it, and whether the cache
-- has a completed list of the target's kind: a kind's cookie is on disk exactly then, cleared
-- by a relist's first page and written by its commit. Scalar subqueries, so a row stays single
-- when the catalog holds the target's kind at two versions. CROSS JOIN keeps the catalog the
-- outer loop, so objects_kind_namespace_name answers with every column known; left to itself the
-- planner walks every object of the namespace instead.
CREATE TEMP VIEW refs AS
SELECT r.object_uid, r.path, r.to_api_group, r.to_kind, r.to_namespace, r.to_name, r.key, r.is_optional,
       (SELECT o.uid
        FROM main.kind_catalog k
        CROSS JOIN main.objects o
          ON o.api_version = k.api_version AND o.kind = k.kind
         AND o.namespace = r.to_namespace AND o.name = r.to_name
        WHERE k.kind = r.to_kind
          AND CASE WHEN instr(k.api_version, '/') = 0 THEN ''
                   ELSE substr(k.api_version, 1, instr(k.api_version, '/') - 1) END = r.to_api_group
        LIMIT 1) AS to_uid,
       EXISTS (
        SELECT 1
        FROM main.kind_catalog k
        JOIN main.kind_cookies c ON c.api_version = k.api_version AND c.resource = k.resource
        WHERE k.kind = r.to_kind
          AND CASE WHEN instr(k.api_version, '/') = 0 THEN ''
                   ELSE substr(k.api_version, 1, instr(k.api_version, '/') - 1) END = r.to_api_group
       ) AS is_to_kind_listed
FROM main.refs r;

CREATE TEMP VIEW annotations AS
SELECT o.uid AS object_uid, a.key, a.value
FROM main.objects o, json_each(body(o.raw_json), '$.metadata.annotations') a;

CREATE TEMP VIEW owners AS
SELECT child_uid AS object_uid, owner_uid, is_controller, owner_api_group, owner_kind FROM main.owner_refs;

-- Depth 8 bounds the walk, so an owner cycle ends.
CREATE TEMP VIEW ancestors AS
WITH RECURSIVE up(object_uid, ancestor_uid, depth) AS (
    SELECT child_uid, owner_uid, 1 FROM main.owner_refs
    UNION ALL
    SELECT up.object_uid, r.owner_uid, up.depth + 1
    FROM up JOIN main.owner_refs r ON r.child_uid = up.ancestor_uid
    WHERE up.depth < 8
)
SELECT object_uid, ancestor_uid, depth FROM up;

-- related's owner walk, which the prompt does not list. Each object, live or deleted, beside
-- itself (depth 0) and each owner up its chain, by the edges in owner_refs, which a deleted
-- object keeps. A chain ends at an owner the cache holds no edges of, or at depth 8, so an owner
-- cycle ends; an owner in neither objects nor deleted_objects is left out. The walk is a
-- correlated subquery, not a recursive view, so a query's object_uid reaches it: SQLite pushes no
-- filter into a recursive CTE, which would walk every object.
CREATE TEMP VIEW owner_chain AS
SELECT s.uid AS object_uid, c.value ->> 0 AS depth, c.value ->> 1 AS owner_uid
FROM (SELECT uid FROM main.objects UNION ALL SELECT uid FROM main.deleted_objects) s,
     json_each((
       WITH RECURSIVE up(uid, depth) AS (
         SELECT s.uid, 0
         UNION
         SELECT r.owner_uid, up.depth + 1
         FROM up JOIN main.owner_refs r ON r.child_uid = up.uid
         WHERE up.depth < 8)
       SELECT json_group_array(json_array(depth, uid)) FROM up
       WHERE depth = 0
          OR uid IN (SELECT uid FROM main.objects)
          OR uid IN (SELECT uid FROM main.deleted_objects))) c;

-- Each object an object depends on, by the links the cache holds, a deleted object's as they
-- stood when it went: itself, its owners, what it or an owner names (refs), a deleted object of
-- a name it names (ref-by-name: a candidate, since a name is reused), for a live Pod each live
-- selector that selects it, and for a Pod its node (node when both are live) or each Node of its
-- node name that may have run it (node-by-name). Distinct rows.
CREATE TEMP VIEW related AS
SELECT object_uid, CASE depth WHEN 0 THEN 'self' ELSE 'owner' END AS relation, owner_uid AS related_uid
FROM owner_chain
UNION
SELECT c.object_uid, 'ref', r.to_uid
FROM owner_chain c JOIN refs r ON r.object_uid = c.owner_uid
WHERE r.to_uid IS NOT NULL
UNION
SELECT c.object_uid, 'ref-by-name', d.uid
FROM owner_chain c
JOIN main.refs r ON r.object_uid = c.owner_uid
JOIN main.deleted_objects d
  ON d.namespace = r.to_namespace AND d.kind = r.to_kind AND d.name = r.to_name
WHERE api_group(d.api_version) = r.to_api_group
UNION
SELECT s.pod_uid, 'selector', s.selector_uid FROM selects s
UNION
-- A live Pod names a Node that exists now, and only one live Node has a name. Otherwise a Node
-- of the name is a candidate while its life may overlap the Pod's, since a name is given to a
-- new Node once the old one is deleted. A deleted life ends by its deleted_objects row's deleted_at, or
-- by its confirmed_at for a prune the watch then confirmed; a relist's prune alone leaves the end
-- unknown, since the cluster may still have the object.
SELECT p.uid,
       CASE WHEN EXISTS (SELECT 1 FROM main.objects WHERE uid = p.uid)
                 AND EXISTS (SELECT 1 FROM main.objects WHERE uid = n.uid)
            THEN 'node' ELSE 'node-by-name' END,
       n.uid
FROM (SELECT uid, api_version, kind, node_name, created_at FROM main.objects
      UNION ALL SELECT uid, api_version, kind, node_name, created_at FROM main.deleted_objects) p
JOIN (SELECT uid, api_version, kind, namespace, name, created_at FROM main.objects
      UNION ALL SELECT uid, api_version, kind, namespace, name, created_at FROM main.deleted_objects) n
  ON n.api_version = 'v1' AND n.kind = 'Node' AND n.namespace = '' AND n.name = p.node_name
WHERE p.api_version = 'v1' AND p.kind = 'Pod'
  AND n.created_at <= coalesce((SELECT CASE is_relisted WHEN 0 THEN coalesce(confirmed_at, deleted_at) END
                                FROM main.deleted_objects WHERE uid = p.uid), n.created_at)
  AND coalesce((SELECT CASE is_relisted WHEN 0 THEN coalesce(confirmed_at, deleted_at) END
                FROM main.deleted_objects WHERE uid = n.uid), p.created_at) >= p.created_at;

-- The events in the cache, then those that left it. A deleted event keeps no body. A filter
-- reaches each table's own index. ORDER BY last_seen_at merges the two tables' last_seen_at indexes
-- only when the query selects last_seen_at and each column has one affinity in both arms: hence the
-- CAST. An order no index holds, or a join from every row of another table, reads both tables
-- whole. body is looked up by uid outside the union. A query that selects it can still inflate
-- rows its LIMIT drops, so the prompt reads bodies by uid once the rows are picked.
CREATE TEMP VIEW events AS
SELECT u.*,
       (SELECT body(b.raw_json) FROM main.events b WHERE b.uid = u.uid) AS body
FROM (SELECT e.uid,
             e.involved_uid,
             e.involved_kind,
             e.involved_namespace,
             e.involved_name,
             e.type,
             e.reason,
             e.message,
             e.first_seen_at,
             e.last_seen_at,
             e.count,
             e.reporting_controller,
             e.reporting_instance,
             CAST(NULL AS INTEGER) AS deleted_at
      FROM main.events e
      UNION ALL
      SELECT d.uid,
             d.involved_uid,
             d.involved_kind,
             d.involved_namespace,
             d.involved_name,
             d.type,
             d.reason,
             d.message,
             d.first_seen_at,
             d.last_seen_at,
             d.count,
             d.reporting_controller,
             d.reporting_instance,
             d.deleted_at
      FROM main.deleted_events d) u;

CREATE TEMP VIEW phase_history AS
SELECT object_uid, seq, at, phase, resource_version FROM main.phase_history;

CREATE TEMP VIEW conditions AS
SELECT object_uid, type, status, reason, transitioned_at FROM main.conditions;

CREATE TEMP VIEW condition_history AS
SELECT object_uid, type, seq, at, status, reason, is_removed, resource_version FROM main.condition_history;

CREATE TEMP VIEW container_status_history AS
SELECT pod_uid, name, seq, at, state, reason, exit_code, is_ready, restart_count, last_reason,
       last_exit_code, last_started_at, last_finished_at, running_image, image_id, container_id,
       resource_version
FROM main.container_status_history;

-- Where each container's current crash loop began: its first CrashLoopBackOff row at or after
-- the latest row whose last run lasted ten minutes, by the kubelet's clock, since the kubelet
-- starts its back-off over after such a run. A run the cache did not see starts no loop, so an
-- onset can be early. A container with no CrashLoopBackOff row since has none. The bare at and
-- resource_version are the min(seq) row's, as SQLite gives them.
CREATE TEMP VIEW crash_loop_onsets AS
SELECT h.pod_uid, h.name, min(h.seq) AS seq, h.at, h.resource_version
FROM main.container_status_history h
WHERE h.reason = 'CrashLoopBackOff'
  AND h.seq >= coalesce((SELECT max(r.seq) FROM main.container_status_history r
                         WHERE r.pod_uid = h.pod_uid AND r.name = h.name
                           AND r.last_finished_at - r.last_started_at >= 600000), 0)
GROUP BY h.pod_uid, h.name;

CREATE TEMP VIEW kinds AS
SELECT k.api_version,
       CASE WHEN instr(k.api_version, '/') = 0 THEN ''
            ELSE substr(k.api_version, 1, instr(k.api_version, '/') - 1) END AS api_group,
       substr(k.api_version, instr(k.api_version, '/') + 1) AS version,
       k.kind,
       k.resource,
       k.scope,
       k.is_crd,
       coalesce(c.object_count, 0) AS object_count
FROM main.kind_catalog k
LEFT JOIN main.kind_counts c ON c.api_version = k.api_version AND c.kind = k.kind;
