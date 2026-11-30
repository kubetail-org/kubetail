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
       o.ready_count AS ready,
       o.total_count AS total,
       o.restart_count AS restarts,
       o.node_name,
       o.owner_uid,
       (SELECT json_group_object(l.key, l.value) FROM main.labels l WHERE l.uid = o.uid) AS labels,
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
       d.at AS deleted_at,
       d.relisted,
       d.confirmed_at,
       body(d.raw_json) AS body
FROM main.deleted_objects d;

-- One row per change the cache saw to an object's spec, labels or annotations, named from
-- objects or, once the object is gone, from deleted_objects; and one per deleted object with no
-- controller owner, its delete, with its last body when it was kept. A controlled object's
-- delete is in deleted_objects alone: most are a controller replacing its own objects.
CREATE TEMP VIEW spec_changes AS
SELECT c.uid,
       c.seq,
       c.at,
       c.written_at,
       c.relisted,
       'update' AS op,
       api_group(coalesce(o.api_version, d.api_version)) AS api_group,
       coalesce(o.kind, d.kind) AS kind,
       coalesce(o.namespace, d.namespace) AS namespace,
       coalesce(o.name, d.name) AS name,
       c.changes,
       c.truncated,
       NULL AS last_body
FROM main.spec_changes c
LEFT JOIN main.objects o ON o.uid = c.uid
LEFT JOIN main.deleted_objects d ON d.uid = c.uid
UNION ALL
SELECT d.uid,
       d.seq,
       d.at,
       NULL,
       d.relisted,
       CASE d.relisted WHEN 1 THEN 'left-cache' ELSE 'delete' END,
       api_group(d.api_version),
       d.kind,
       d.namespace,
       d.name,
       NULL,
       NULL,
       body(d.raw_json)
FROM main.deleted_objects d
WHERE d.owner_uid IS NULL;

-- A deleted object keeps its labels, refs and owners as they stood when it went.
CREATE TEMP VIEW labels AS
SELECT uid, key, value FROM main.labels;

CREATE TEMP VIEW containers AS
SELECT pod_uid, name, init, position, sidecar, image, image_id, container_id, ready, restarts, state,
       reason, exit_code, last_reason, last_exit_code, last_container_id,
       cpu_request, cpu_limit, memory_request, memory_limit
FROM main.containers;

-- Each live selector beside each live Pod of its namespace for which no term fails: a deleted
-- object's selector is kept, and selects nothing now. A NotIn or DoesNotExist term passes a
-- Pod without the key, as apimachinery's does.
CREATE TEMP VIEW selects AS
SELECT s.uid AS selector_uid, p.uid
FROM main.selectors s
JOIN main.objects p
  ON p.namespace = s.namespace AND p.api_version = 'v1' AND p.kind = 'Pod'
WHERE EXISTS (SELECT 1 FROM main.objects o WHERE o.uid = s.uid)
  AND NOT EXISTS (
  SELECT 1 FROM main.selector_terms t
  WHERE t.uid = s.uid
    AND CASE t.op
      WHEN 'In'           THEN NOT EXISTS (SELECT 1 FROM main.labels l WHERE l.uid = p.uid AND l.key = t.key
                                             AND l.value IN (SELECT value FROM json_each(t.vals)))
      WHEN 'NotIn'        THEN EXISTS (SELECT 1 FROM main.labels l WHERE l.uid = p.uid AND l.key = t.key
                                         AND l.value IN (SELECT value FROM json_each(t.vals)))
      WHEN 'Exists'       THEN NOT EXISTS (SELECT 1 FROM main.labels l WHERE l.uid = p.uid AND l.key = t.key)
      WHEN 'DoesNotExist' THEN EXISTS (SELECT 1 FROM main.labels l WHERE l.uid = p.uid AND l.key = t.key)
    END);

-- Each reference beside the object it names, when the cache holds it, and whether the cache
-- has a completed list of the target's kind: a kind's cookie is on disk exactly then, cleared
-- by a relist's first page and written by its commit. Scalar subqueries, so a row stays single
-- when the catalog holds the target's kind at two versions. CROSS JOIN keeps the catalog the
-- outer loop, so objects_kind_ns_name answers with every column known; left to itself the
-- planner walks every object of the namespace instead.
CREATE TEMP VIEW refs AS
SELECT r.uid, r.path, r.to_group, r.to_kind, r.to_namespace, r.to_name, r.key, r.optional,
       (SELECT o.uid
        FROM main.kind_catalog k
        CROSS JOIN main.objects o
          ON o.api_version = k.api_version AND o.kind = k.kind
         AND o.namespace = r.to_namespace AND o.name = r.to_name
        WHERE k.kind = r.to_kind
          AND CASE WHEN instr(k.api_version, '/') = 0 THEN ''
                   ELSE substr(k.api_version, 1, instr(k.api_version, '/') - 1) END = r.to_group
        LIMIT 1) AS to_uid,
       EXISTS (
        SELECT 1
        FROM main.kind_catalog k
        JOIN main.cluster_meta m ON m.key = 'cookie/' || k.api_version || '/' || k.resource
        WHERE k.kind = r.to_kind
          AND CASE WHEN instr(k.api_version, '/') = 0 THEN ''
                   ELSE substr(k.api_version, 1, instr(k.api_version, '/') - 1) END = r.to_group
       ) AS to_listed
FROM main.refs r;

CREATE TEMP VIEW annotations AS
SELECT o.uid, a.key, a.value
FROM main.objects o, json_each(body(o.raw_json), '$.metadata.annotations') a;

CREATE TEMP VIEW owners AS
SELECT child_uid AS uid, owner_uid, is_controller AS controller FROM main.owner_refs;

-- Depth 8 bounds the walk, so an owner cycle ends.
CREATE TEMP VIEW ancestors AS
WITH RECURSIVE up(uid, ancestor_uid, depth) AS (
    SELECT child_uid, owner_uid, 1 FROM main.owner_refs
    UNION ALL
    SELECT up.uid, r.owner_uid, up.depth + 1
    FROM up JOIN main.owner_refs r ON r.child_uid = up.ancestor_uid
    WHERE up.depth < 8
)
SELECT uid, ancestor_uid, depth FROM up;

-- related's owner walk, which the prompt does not list. Each object, live or deleted, beside
-- itself (depth 0) and each owner up its chain. A live object's owners are its ownerReferences
-- and its controller, which outlives the owner's delete; a deleted object keeps its controller
-- alone. A chain ends at the first owner in neither objects nor deleted_objects, or at depth 8,
-- so an owner cycle ends. The walk is a correlated subquery, not a recursive view, so a query's
-- uid reaches it: SQLite pushes no filter into a recursive CTE, which would walk every object.
CREATE TEMP VIEW owner_chain AS
SELECT s.uid, c.value ->> 0 AS depth, c.value ->> 1 AS owner_uid
FROM (SELECT uid FROM main.objects UNION ALL SELECT uid FROM main.deleted_objects) s,
     json_each((
       WITH RECURSIVE up(uid, depth) AS (
         SELECT s.uid, 0
         UNION
         SELECT r.owner_uid, up.depth + 1
         FROM up JOIN main.owner_refs r ON r.child_uid = up.uid
         WHERE up.depth < 8
         UNION
         SELECT o.owner_uid, up.depth + 1
         FROM up JOIN main.objects o ON o.uid = up.uid
         WHERE up.depth < 8 AND o.owner_uid IS NOT NULL
         UNION
         SELECT d.owner_uid, up.depth + 1
         FROM up JOIN main.deleted_objects d ON d.uid = up.uid
         WHERE up.depth < 8 AND d.owner_uid IS NOT NULL)
       SELECT json_group_array(json_array(depth, uid)) FROM up
       WHERE depth = 0
          OR uid IN (SELECT uid FROM main.objects)
          OR uid IN (SELECT uid FROM main.deleted_objects))) c;

-- Each object an object depends on now, by the links the cache holds today: itself, its
-- owners, what it or a live owner names (refs), a deleted object of a name it names
-- (ref-by-name: a candidate, since a name is reused), for a live Pod each selector that
-- selects it, and for a Pod its node, or each Node of its node name that may have run it when
-- that is not certain (node-by-name). Distinct rows.
CREATE TEMP VIEW related AS
SELECT uid, CASE depth WHEN 0 THEN 'self' ELSE 'owner' END AS relation, owner_uid AS related_uid
FROM owner_chain
UNION
SELECT c.uid, 'ref', r.to_uid
FROM owner_chain c JOIN refs r ON r.uid = c.owner_uid
WHERE r.to_uid IS NOT NULL
UNION
SELECT c.uid, 'ref-by-name', d.uid
FROM owner_chain c
JOIN main.refs r ON r.uid = c.owner_uid
JOIN main.deleted_objects d
  ON d.namespace = r.to_namespace AND d.kind = r.to_kind AND d.name = r.to_name
WHERE api_group(d.api_version) = r.to_group
UNION
SELECT s.uid, 'selector', s.selector_uid FROM selects s
UNION
-- A Node of the name is a candidate while its life may overlap the Pod's: a name is given to a
-- new Node once the old one is deleted. A deleted life ends by its deleted_objects row's at,
-- or by its confirmed_at for a prune the watch then confirmed; a relist's prune alone leaves
-- the end unknown, since the cluster may still have the object. A candidate is the Pod's node
-- when it is the only one and the two lives surely overlap, each read up to the at it was last
-- seen; otherwise each is node-by-name.
SELECT p.uid,
       CASE WHEN n.created_at <= coalesce((SELECT at FROM main.deleted_objects WHERE uid = p.uid),
                                          n.created_at)
                 AND coalesce((SELECT at FROM main.deleted_objects WHERE uid = n.uid),
                              p.created_at) >= p.created_at
                 AND (SELECT count(*) FROM (
                    SELECT uid, created_at FROM main.objects
                    WHERE api_version = 'v1' AND kind = 'Node' AND namespace = '' AND name = p.node_name
                    UNION ALL
                    SELECT uid, created_at FROM main.deleted_objects
                    WHERE api_version = 'v1' AND kind = 'Node' AND namespace = '' AND name = p.node_name) c
                  WHERE c.created_at <= coalesce((SELECT CASE relisted WHEN 0 THEN coalesce(confirmed_at, at) END
                                                  FROM main.deleted_objects WHERE uid = p.uid), c.created_at)
                    AND coalesce((SELECT CASE relisted WHEN 0 THEN coalesce(confirmed_at, at) END
                                  FROM main.deleted_objects WHERE uid = c.uid),
                                 p.created_at) >= p.created_at) = 1
            THEN 'node' ELSE 'node-by-name' END,
       n.uid
FROM (SELECT uid, api_version, kind, node_name, created_at FROM main.objects
      UNION ALL SELECT uid, api_version, kind, node_name, created_at FROM main.deleted_objects) p
JOIN (SELECT uid, api_version, kind, namespace, name, created_at FROM main.objects
      UNION ALL SELECT uid, api_version, kind, namespace, name, created_at FROM main.deleted_objects) n
  ON n.api_version = 'v1' AND n.kind = 'Node' AND n.namespace = '' AND n.name = p.node_name
WHERE p.api_version = 'v1' AND p.kind = 'Pod'
  AND n.created_at <= coalesce((SELECT CASE relisted WHEN 0 THEN coalesce(confirmed_at, at) END
                                FROM main.deleted_objects WHERE uid = p.uid), n.created_at)
  AND coalesce((SELECT CASE relisted WHEN 0 THEN coalesce(confirmed_at, at) END
                FROM main.deleted_objects WHERE uid = n.uid), p.created_at) >= p.created_at;

-- rowid is the table's, which events_fts is keyed by.
CREATE TEMP VIEW events AS
SELECT e.rowid AS rowid,
       e.uid,
       e.involved_uid,
       e.involved_kind,
       e.involved_ns AS involved_namespace,
       e.involved_name,
       e.type,
       e.reason,
       e.message,
       e.first_seen,
       e.last_seen,
       e.count,
       body(e.raw_json) AS body
FROM main.events e;

CREATE TEMP VIEW phase_history AS
SELECT uid, seq, at, phase FROM main.phase_history;

CREATE TEMP VIEW conditions AS
SELECT uid, type, status, reason, transitioned_at FROM main.conditions;

CREATE TEMP VIEW condition_history AS
SELECT uid, type, seq, at, status, reason, removed FROM main.condition_history;

CREATE TEMP VIEW container_status_history AS
SELECT pod_uid, name, seq, at, state, reason, exit_code, ready, restarts, last_reason,
       last_exit_code, running_image, image_id, container_id
FROM main.container_status_history;

CREATE TEMP VIEW kinds AS
SELECT k.api_version,
       CASE WHEN instr(k.api_version, '/') = 0 THEN ''
            ELSE substr(k.api_version, 1, instr(k.api_version, '/') - 1) END AS api_group,
       substr(k.api_version, instr(k.api_version, '/') + 1) AS version,
       k.kind,
       k.resource,
       k.scope,
       k.is_crd,
       coalesce(c.count, 0) AS count
FROM main.kind_catalog k
LEFT JOIN main.kind_counts c ON c.api_version = k.api_version AND c.kind = k.kind;
