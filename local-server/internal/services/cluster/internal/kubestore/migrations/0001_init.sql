-- Copyright 2024 The Kubetail Authors
--
-- Licensed under the Apache License, Version 2.0 (the "License");
-- you may not use this file except in compliance with the License.
-- You may obtain a copy of the License at
--
--     http://www.apache.org/licenses/LICENSE-2.0
--
-- Unless required by applicable law or agreed to in writing, software
-- distributed under the License is distributed on an "AS IS" BASIS,
-- WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
-- See the License for the specific language governing permissions and
-- limitations under the License.

-- A cluster's cache: one SQLite file per cluster, owned by kubestore. Every
-- Kubernetes object the cluster serves lands in one table under one shape, with
-- its owner refs and labels as rows a query can join, its events beside it, and
-- the full body kept for deep questions. Timestamps are unix millis. Every name
-- follows docs/schema-naming.md.
--
-- uid is only ever a row's own id. A column that points at an object is named for what it
-- points at: object_uid for any object, or its role where one applies (pod_uid, owner_uid,
-- child_uid, involved_uid, deleted_uid).
--
-- auto_vacuum=INCREMENTAL, which the janitor's PRAGMA incremental_vacuum needs to
-- return freed pages to the OS, cannot be set here: it must run before any table
-- exists, the migration runner's own schema_migrations included, and SQLite
-- silently ignores it from inside a migration. It is on the writer pool's DSN
-- (sqlitemigrate.OpenPool).

-- cluster_seq: the file's write counter, one row seeded here so nothing initializes
-- it at open. Every write transaction takes the next number and stamps what it writes
-- with it.
CREATE TABLE cluster_seq (
    id  INTEGER PRIMARY KEY CHECK (id = 1),
    seq INTEGER NOT NULL
) STRICT;

INSERT INTO cluster_seq (id, seq) VALUES (1, 0);

-- kind_cookies: each kind's watch resourceVersion, the position its sync resumes from.
-- A row says the kind has listed: a relist's first page removes it and its commit
-- writes it back. Kept apart from kind_catalog because the two live differently: a
-- sweep rewrites the catalog, and clearing a kind takes its cookie and keeps its
-- catalog row.
CREATE TABLE kind_cookies (
    api_version      TEXT NOT NULL,
    resource         TEXT NOT NULL,
    resource_version TEXT NOT NULL,
    PRIMARY KEY (api_version, resource)
) STRICT, WITHOUT ROWID;

-- objects: one row per Kubernetes object, built-in or CRD — the one entry point for
-- "any object".
--
-- created_at is the object's creationTimestamp; updated_at is the last sync write.
-- write_seq is the position of the last write that changed the object, off the
-- file's counter: it moves only when the body or what is derived from it does (see
-- body_hash), so a relist that rewrites a kind unchanged leaves every stamp alone. changed_at is the
-- time the body last moved; the first list counts as a change, so an object
-- unchanged since the mirror first listed it reads that list's time. A delete takes the row with
-- it; the deletes table keeps the uid, and deleted_objects what the object was.
--
-- body_hash is raw_json's SHA-256 before compression, fingerprints included, so a body
-- fingerprinted under a new key is a change. A write whose body hashes the same
-- touches only updated_at, which the relist prune reads, unless an older build derived the
-- row: writer_version is the build's version of what a write derives from a body, these
-- columns and the side tables. A NULL body_hash never matches.
--
-- phase, ready_count, total_count, restart_count and node_name are columns kubestore
-- materializes at write time (objectfacts.go) so the cache is queryable in SQL — "which
-- pods in this namespace are not ready" — without unpacking a body per row. The webview
-- derives its cells from raw_json, which is why the body is served verbatim. Each is
-- nullable, and a kind with no meaningful count stores NULL rather than a zero that would
-- read as "none ready".
--
-- phase is status.phase as the object has it, for every kind. The others, per kind:
--
--   Pod         ready_count/total_count: ready vs total containers
--               restart_count: sum across containers, init containers included
--               node_name: spec.nodeName
--   Deployment  ready_count/total_count: readyReplicas / spec.replicas
--   StatefulSet same as Deployment
--   ReplicaSet  same as Deployment
--   DaemonSet   ready_count/total_count: numberReady / desiredNumberScheduled
--   Node        ready_count: 1 if Ready=True else 0, of 1
--   PVC         ready_count: 1 if Bound else 0, of 1
--   Job         ready_count: 1 if Complete=True else 0, of 1
--
-- status_verdict, status_label, status_first_seen_at and status_cluster_at are a write-time
-- judgement of an object's status, which the dashboard draws (objectstatus.go): what the status
-- amounts to (ok, pending, failing or paused); the dashboard's label for it, display text that
-- often uses kubectl's word; the cache's clock at the first write that showed the verdict; and the
-- cluster's own time on the fact the status came from, NULL when that fact carries none. Times
-- are milliseconds. KubeQuery's objects view shows them. NULL for a kind with no reader, and for
-- an object with no status yet.
--
-- status_expires_at is when the stored status stops being true if nothing else happens, by the
-- cache's clock: the earliest of a Pod's containers', one of which reads Recovering · Starting
-- or Recovering · Running (podrecovery.go), and the janitor rereads the Pod then. NULL for
-- every status that holds until the object's next update.
--
-- deletion_first_seen_at is the cache's clock at the first write whose body carried a
-- metadata.deletionTimestamp, NULL while none has. The monitor measures how long an object has
-- been deleting by it: the deletionTimestamp is the cluster's clock, and status_first_seen_at
-- runs on through a move from another pending status into Terminating.
--
-- owner_uid is the object's controller owner, from its own metadata.ownerReferences, NULL for
-- none, and deleted_objects keeps it when the object goes.
--
-- spec_hash is the SHA-256 of the tracked part of the body, what a spec change is recorded
-- for (see spec_changes): a write reads the stored body to diff only when it moved. NULL for
-- a kind that is not tracked.
--
-- raw_json is the full object, zlib-compressed (kubestore's compressRaw /
-- decompressRaw), so a BLOB. The format is self-identifying — a zlib stream begins
-- with 0x78, plain JSON with '{' — so it carries no version prefix; one can be
-- added without a migration.
--
-- A rowid table, unlike the key-only tables here: WITHOUT ROWID wants small rows,
-- and raw_json sitting in overflow pages the identity read never touches is what
-- keeps the objects watch's per-ping read cheap.
CREATE TABLE objects (
    uid                    TEXT PRIMARY KEY,
    api_version            TEXT NOT NULL,
    kind                   TEXT NOT NULL,
    namespace              TEXT NOT NULL DEFAULT '',
    name                   TEXT NOT NULL,
    resource_version       TEXT NOT NULL,
    generation             INTEGER NOT NULL DEFAULT 0,
    created_at             INTEGER NOT NULL,
    updated_at             INTEGER NOT NULL,
    write_seq              INTEGER NOT NULL,
    changed_at             INTEGER NOT NULL,
    writer_version         INTEGER NOT NULL DEFAULT 0,
    body_hash              BLOB,
    phase                  TEXT,
    ready_count            INTEGER,
    total_count            INTEGER,
    restart_count          INTEGER,
    node_name              TEXT,
    owner_uid              TEXT,
    spec_hash              BLOB,
    status_verdict         TEXT,
    status_label           TEXT,
    status_first_seen_at   INTEGER,
    status_cluster_at      INTEGER,
    status_expires_at      INTEGER,
    deletion_first_seen_at INTEGER,
    raw_json               BLOB NOT NULL
) STRICT;
CREATE INDEX objects_kind_namespace_name ON objects(api_version, kind, namespace, name);
-- Only Pods have a node_name.
CREATE INDEX objects_kind_node_name      ON objects(api_version, kind, node_name) WHERE node_name IS NOT NULL;
-- Few kinds have a phase, so the index holds only the objects that do.
CREATE INDEX objects_kind_phase          ON objects(api_version, kind, phase) WHERE phase IS NOT NULL;
CREATE INDEX objects_namespace_kind      ON objects(namespace, api_version, kind);
-- "What moved in this kind past position X" as a range scan, not a scan of the kind.
CREATE INDEX objects_kind_seq            ON objects(api_version, kind, write_seq);
-- The dashboard overview's pod counts, off the index alone, and its problem pods.
CREATE INDEX objects_kind_verdict        ON objects(api_version, kind, status_verdict, namespace, status_first_seen_at, phase)
    WHERE status_verdict IS NOT NULL;
-- The janitor's read of the statuses it rereads, and of the next one to expire.
CREATE INDEX objects_status_expires_at   ON objects(status_expires_at) WHERE status_expires_at IS NOT NULL;

-- owner_refs: the ownership graph (Deployment → ReplicaSet → Pod, Job → Pod,
-- CRD → CRD), extracted from metadata.ownerReferences so a JOIN replaces JSON
-- parsing.
--
-- owner_api_group and owner_kind are the owner's group and kind as the reference names them, so
-- a query can tell a CronJob's Job from a standalone one when the cache does not hold the
-- CronJob. A kind's name is unique only within its group. The group is the reference's
-- apiVersion without its version, empty for the core group, as refs.to_api_group is.
--
-- WITHOUT ROWID: the row is its key plus a flag, a group and a kind, and ordering rows by
-- that key puts one child's refs contiguous, so the write path's WHERE child_uid = ? is a
-- single descent of the table rather than an autoindex probe and a rowid fetch per row.
-- owner_refs_owner pays part of it back, carrying the full key where a rowid table
-- would carry 8 bytes; a wide index here is what would turn the trade.
CREATE TABLE owner_refs (
    child_uid       TEXT NOT NULL,
    owner_uid       TEXT NOT NULL,
    is_controller   INTEGER NOT NULL DEFAULT 0 CHECK (is_controller IN (0, 1)),
    owner_api_group TEXT NOT NULL,
    owner_kind      TEXT NOT NULL,
    PRIMARY KEY (child_uid, owner_uid)
) STRICT, WITHOUT ROWID;
CREATE INDEX owner_refs_owner ON owner_refs(owner_uid);

-- labels: one row per (object, key), so Service-selector resolution — "which Pods
-- match these key/value pairs?" — is a JOIN.
--
-- WITHOUT ROWID, for the reason owner_refs is: a small row keyed by an object_uid prefix,
-- so rewriting one object's labels is one contiguous descent. labels_key_value carries
-- (key, value, object_uid) where a rowid table's would carry (key, value, rowid).
CREATE TABLE labels (
    object_uid TEXT NOT NULL,
    key        TEXT NOT NULL,
    value      TEXT NOT NULL,
    PRIMARY KEY (object_uid, key)
) STRICT, WITHOUT ROWID;
CREATE INDEX labels_key_value ON labels(key, value);

-- containers: one row per container of a core Pod, init containers included, its spec and
-- its containerStatuses entry joined by name, written with the Pod as its labels are. The
-- quantities are parsed: cores for CPU, bytes for memory. container_id is the runtime's id of the instance
-- the state describes, NULL while it waits, and last_container_id that of the one before it:
-- each names one log. last_started_at and last_finished_at are when the one before it ran, in
-- millis by the kubelet's clock, from lastState.terminated, NULL where the kubelet reports no
-- time or the epoch. running_image is the image the instance runs, as the kubelet reports it;
-- the spec's image can be ahead of it until the next instance starts.
-- Read from the sanitized body, so the table holds nothing the stored body does not.
--
-- status_label, status_verdict and status_expires_at are the container's own status, read as
-- the objects columns of those names are and in the same words (containerstatus.go): a retry's
-- is resolved against the row it replaces (podrecovery.go), and status_expires_at is when that
-- status ends. A Pod's status is read from them. NULL for a container with no status yet.
-- retry_first_seen_at is when the cache first saw the run's retry, by its clock, kept for the
-- run: the retry counts from the kubelet's start unless that clock puts it later, so its
-- deadlines never move. NULL for a container whose retry is settled or not on one.
--
-- A rowid table, as objects is: a row is about 250 bytes, past the size WITHOUT ROWID
-- suits, and a column added later only widens it.
CREATE TABLE containers (
    pod_uid             TEXT NOT NULL,
    is_init             INTEGER NOT NULL CHECK (is_init IN (0, 1)),
    position            INTEGER NOT NULL,
    name                TEXT NOT NULL,
    is_sidecar          INTEGER NOT NULL CHECK (is_sidecar IN (0, 1)),
    image               TEXT,
    running_image       TEXT,
    image_id            TEXT,
    container_id        TEXT,
    is_ready            INTEGER CHECK (is_ready IN (0, 1)),
    restart_count       INTEGER,
    state               TEXT,
    reason              TEXT,
    exit_code           INTEGER,
    last_reason         TEXT,
    last_exit_code      INTEGER,
    last_container_id   TEXT,
    last_started_at     INTEGER,
    last_finished_at    INTEGER,
    cpu_request         REAL,
    cpu_limit           REAL,
    memory_request      REAL,
    memory_limit        REAL,
    status_label        TEXT,
    status_verdict      TEXT,
    status_expires_at   INTEGER,
    retry_first_seen_at INTEGER,
    PRIMARY KEY (pod_uid, is_init, position)
) STRICT;

-- refs: one row per by-name reference an object makes — a Pod's volumes and env, an
-- Ingress's backends, a binding's role — written with the object as its labels are, read
-- from the sanitized body by refs.go's table. path is where the reference was found, indices
-- included; to_namespace is empty for a cluster-scoped target; key is a key reference's key.
--
-- WITHOUT ROWID, for the reason labels is: a small row keyed by an object_uid prefix. refs_to is the
-- reverse question, "who names this object".
CREATE TABLE refs (
    object_uid   TEXT NOT NULL,
    path         TEXT NOT NULL,
    to_api_group TEXT NOT NULL,
    to_kind      TEXT NOT NULL,
    to_namespace TEXT NOT NULL,
    to_name      TEXT NOT NULL,
    key          TEXT,
    is_optional  INTEGER NOT NULL CHECK (is_optional IN (0, 1)),
    PRIMARY KEY (object_uid, path)
) STRICT, WITHOUT ROWID;
CREATE INDEX refs_to ON refs(to_api_group, to_kind, to_namespace, to_name);

-- selectors and selector_terms: the Pod selector an object carries — a Service's, a
-- workload's, a PodDisruptionBudget's, a NetworkPolicy's — as apimachinery reads it, written
-- with the object by selectors.go. A selector is its namespace and every requirement a Pod
-- must meet, one term each: operator is In, NotIn, Exists or DoesNotExist, and values_json a JSON array.
-- A selector with no terms matches every Pod in its namespace; one that selects nothing has
-- no row.
--
-- WITHOUT ROWID, for the reason labels is. selectors_namespace finds the selectors in one Pod's
-- namespace.
CREATE TABLE selectors (
    object_uid TEXT PRIMARY KEY,
    namespace  TEXT NOT NULL
) STRICT, WITHOUT ROWID;
CREATE INDEX selectors_namespace ON selectors(namespace);

CREATE TABLE selector_terms (
    object_uid  TEXT NOT NULL,
    position    INTEGER NOT NULL,
    key         TEXT NOT NULL,
    operator    TEXT NOT NULL,
    values_json TEXT NOT NULL,
    PRIMARY KEY (object_uid, position)
) STRICT, WITHOUT ROWID;

-- conditions: each object's current status.conditions, of any kind, written with the object
-- as its labels are, off the sanitized body. A condition is an entry with a non-empty string
-- type, the last of a repeated one; a status or reason that is not a string is NULL.
-- transitioned_at is lastTransitionTime.
--
-- WITHOUT ROWID, for the reason labels is: a small row keyed by an object_uid prefix. No index on
-- type: every object write rewrites its rows, and "which objects are DiskPressure=True"
-- reads the table whole in a few milliseconds.
CREATE TABLE conditions (
    object_uid      TEXT NOT NULL,
    type            TEXT NOT NULL,
    status          TEXT,
    reason          TEXT,
    transitioned_at INTEGER,
    PRIMARY KEY (object_uid, type)
) STRICT, WITHOUT ROWID;

-- events: apart from objects because an event has its own columns (first_seen_at,
-- last_seen_at, count) and its own access pattern — filtered by involved_uid and time
-- range, at high volume. Core v1 and events.k8s.io/v1 events land in this one row
-- shape, so the row carries no api_version of its own.
--
-- Unlike an object's, an event's write_seq moves only when its resource_version
-- does. involved_uid is nullable: an event can name its object before that object's
-- UID has been observed. involved_api_group is the involved object's group, from the
-- reference's apiVersion without its version: empty for the core group, as
-- refs.to_api_group is, and NULL for a reference that names no apiVersion, whose group
-- is unknown. type is Normal or Warning.
-- raw_json is the zlib-compressed event, like an object's. A rowid table, as objects is.
CREATE TABLE events (
    uid                  TEXT PRIMARY KEY,
    resource_version     TEXT NOT NULL,
    write_seq            INTEGER NOT NULL,
    name                 TEXT,
    involved_uid         TEXT,
    involved_api_group   TEXT,
    involved_kind        TEXT,
    involved_namespace   TEXT,
    involved_name        TEXT,
    type                 TEXT,
    reason               TEXT,
    message              TEXT,
    first_seen_at        INTEGER,
    last_seen_at         INTEGER,
    count                INTEGER,
    reporting_controller TEXT,
    reporting_instance   TEXT,
    raw_json             BLOB NOT NULL,
    updated_at           INTEGER NOT NULL
) STRICT;
CREATE INDEX events_involved            ON events(involved_uid, last_seen_at DESC);
-- One object's events, newest first. A lookup that names the group too checks it on the few rows
-- of the kind, namespace and name, so the group earns no index of its own.
CREATE INDEX events_kind_namespace_name ON events(involved_kind, involved_namespace, involved_name, last_seen_at DESC);
-- The events snapshot's whole order, tiebreak included and in the same direction:
-- the read is unbounded by design, and an index that stops at last_seen_at leaves the
-- uid term to a temp b-tree — a full sort of the table on every snapshot.
CREATE INDEX events_last_seen_at        ON events(last_seen_at DESC, uid DESC);
CREATE INDEX events_seq                 ON events(write_seq);
-- The namespace scope counts the events about a namespace's objects off this index alone,
-- and the dashboard overview reads a namespace's warnings from it: the count within the hour
-- off the index alone, and the newest few in the snapshot's order. events_kind_namespace_name
-- holds involved_namespace too, but behind involved_kind.
CREATE INDEX events_involved_namespace  ON events(involved_namespace, type, last_seen_at DESC, uid DESC);
-- The dashboard overview's warnings in every namespace, as above.
CREATE INDEX events_warning             ON events(last_seen_at DESC, uid DESC) WHERE type = 'Warning';

-- deleted_events: one row per event a watch delete or a relist's prune took from events, for
-- whatever reason. seq is the delete's write position; deleted_at is when the cache saw the event go.
CREATE TABLE deleted_events (
    uid                  TEXT PRIMARY KEY,
    name                 TEXT,
    involved_uid         TEXT,
    involved_api_group   TEXT,
    involved_kind        TEXT,
    involved_namespace   TEXT,
    involved_name        TEXT,
    type                 TEXT,
    reason               TEXT,
    message              TEXT,
    first_seen_at        INTEGER,
    last_seen_at         INTEGER,
    count                INTEGER,
    reporting_controller TEXT,
    reporting_instance   TEXT,
    seq                  INTEGER NOT NULL,
    deleted_at           INTEGER NOT NULL
) STRICT;
CREATE INDEX deleted_events_involved            ON deleted_events(involved_uid, last_seen_at DESC);
CREATE INDEX deleted_events_kind_namespace_name ON deleted_events(involved_kind, involved_namespace, involved_name, last_seen_at DESC);
CREATE INDEX deleted_events_involved_namespace  ON deleted_events(involved_namespace);
CREATE INDEX deleted_events_last_seen_at        ON deleted_events(last_seen_at DESC);
CREATE INDEX deleted_events_deleted_at          ON deleted_events(deleted_at);
-- Warning events and the rest, each in (seq, uid) order. The planner counts only an equality in
-- an index's WHERE as covered, so the other index holds type itself, after uid so as not to
-- break the order.
CREATE INDEX deleted_events_warning_seq         ON deleted_events(seq, uid) WHERE type = 'Warning';
CREATE INDEX deleted_events_other_seq           ON deleted_events(seq, uid, type) WHERE type IS NOT 'Warning';

-- A uid written again is live again: a relist prunes an event it could not read while the
-- cluster still has it. The upsert's update path fires no insert trigger, so only a new event
-- pays the lookup.
CREATE TRIGGER events_insert_takes_deleted AFTER INSERT ON events BEGIN
    DELETE FROM deleted_events WHERE uid = new.uid;
END;

-- phase_history, condition_history and container_status_history: one row per change the
-- writer saw to an object's phase, to one of its conditions, or to one of a Pod's containers.
-- A row is added only when the value differs from the stored one, so a relist that rewrites
-- an object unchanged adds none. at is when the cache saw the change, which may be long after
-- it happened; seq is the write's position, and is what orders a history, since at can go
-- backwards across a restart. A history's oldest row shows only what held when the cache
-- saw it: the cache first saw the object then, or the janitor trimmed what came before. No
-- key: rows are only appended and trimmed. A deleted object's history stays until its
-- deleted_objects row goes, so a history row's object_uid is always in objects or deleted_objects.
-- resource_version is the object's metadata.resourceVersion as the write carried it, NULL for
-- none. On an etcd-backed API server it is etcd's revision, one counter for every resource in
-- that etcd, so it orders writes across kinds where seq cannot; the API calls it opaque.
--
-- A NULL phase is a phase that went away.
CREATE TABLE phase_history (
    object_uid       TEXT NOT NULL,
    seq              INTEGER NOT NULL,
    at               INTEGER NOT NULL,
    phase            TEXT,
    resource_version TEXT
) STRICT;
CREATE INDEX phase_history_object_seq ON phase_history(object_uid, seq);
CREATE INDEX phase_history_at         ON phase_history(at);

-- is_removed marks a condition that went away, its status and reason NULL: a condition can be
-- present with neither.
CREATE TABLE condition_history (
    object_uid       TEXT NOT NULL,
    type             TEXT NOT NULL,
    seq              INTEGER NOT NULL,
    at               INTEGER NOT NULL,
    status           TEXT,
    reason           TEXT,
    is_removed       INTEGER NOT NULL CHECK (is_removed IN (0, 1)),
    resource_version TEXT
) STRICT;
CREATE INDEX condition_history_object_type_seq ON condition_history(object_uid, type, seq);
CREATE INDEX condition_history_at              ON condition_history(at);

-- A container is known by its name, unique across a Pod's init and regular containers. None
-- goes away while its Pod lives: Kubernetes refuses a change to a Pod's containers.
-- running_image and image_id are the image and digest the instance runs, as the kubelet
-- reports them, so a tag that moved to a new build shows; the spec's image can be ahead of
-- them until the next instance starts. container_id is the instance the state describes,
-- as in containers. last_started_at and last_finished_at are when the last instance ran, in
-- millis by the kubelet's clock, from lastState.terminated.
CREATE TABLE container_status_history (
    pod_uid          TEXT NOT NULL,
    name             TEXT NOT NULL,
    seq              INTEGER NOT NULL,
    at               INTEGER NOT NULL,
    state            TEXT,
    reason           TEXT,
    exit_code        INTEGER,
    is_ready         INTEGER CHECK (is_ready IN (0, 1)),
    restart_count    INTEGER,
    last_reason      TEXT,
    last_exit_code   INTEGER,
    last_started_at  INTEGER,
    last_finished_at INTEGER,
    running_image    TEXT,
    image_id         TEXT,
    container_id     TEXT,
    resource_version TEXT
) STRICT;
CREATE INDEX container_status_history_pod_name_seq ON container_status_history(pod_uid, name, seq);
CREATE INDEX container_status_history_at           ON container_status_history(at);

-- spec_changes: one row per write that changed an object's tracked part — its body without
-- status, apiVersion, kind and every metadata key but labels and annotations (kubestore's
-- spec.go) — kept and trimmed as the histories are. changes_json is the diff, a JSON array of one
-- entry per field that changed, its values masked by safe's rules where they sat in the body;
-- is_truncated says entries past the row's limits were dropped. seq orders the rows of one
-- object, and across objects only the cache's writes: each kind has its own stream. is_relisted is
-- 1 for a change a relist found, which happened at some time since the kind's last list.
-- resource_version is the write's, as in the histories. A create or a delete adds no row. No
-- key: rows are only appended and trimmed.
CREATE TABLE spec_changes (
    object_uid       TEXT NOT NULL,
    seq              INTEGER NOT NULL,
    at               INTEGER NOT NULL,
    is_relisted      INTEGER NOT NULL CHECK (is_relisted IN (0, 1)),
    changes_json     TEXT NOT NULL,
    is_truncated     INTEGER NOT NULL CHECK (is_truncated IN (0, 1)),
    resource_version TEXT
) STRICT;
CREATE INDEX spec_changes_object_seq ON spec_changes(object_uid, seq);
CREATE INDEX spec_changes_at         ON spec_changes(at);

-- deleted_objects: one row per object deleted from objects, by a watch delete (is_relisted 0) or
-- a relist's prune (is_relisted 1, which found it missing at some time since the kind was last
-- listed). A cleared kind leaves none: clearing is not a deletion in the cluster. Events are
-- not in objects, so they leave none either. seq is the delete's write position, from the
-- counter the histories share; deleted_at is when the cache saw the object go. confirmed_at is when a
-- watch delete then confirmed a prune's row: the cluster deleted the object by then, and may
-- have before deleted_at. It is NULL for every other row. resource_version is the watch delete's, as
-- in the histories, and NULL for a prune that no watch delete confirmed. owner_uid and
-- node_name are the object's columns as they stood.
--
-- raw_json is the last body, as objects.raw_json held it, kept only for a top-level object, one
-- with no controller owner: a controlled object's spec is in its owner's template, and a busy
-- cluster deletes thousands a day. It is NULL past a size bound, and the janitor drops the
-- oldest when they pass a budget. The janitor trims the rows by age and count, and the
-- histories of each uid with them. A uid written again starts over, however it went: its row
-- and its history go before it is written as a new object.
CREATE TABLE deleted_objects (
    uid              TEXT PRIMARY KEY,
    api_version      TEXT NOT NULL,
    kind             TEXT NOT NULL,
    namespace        TEXT NOT NULL,
    name             TEXT NOT NULL,
    owner_uid        TEXT,
    node_name        TEXT,
    created_at       INTEGER NOT NULL,
    seq              INTEGER NOT NULL,
    deleted_at       INTEGER NOT NULL,
    is_relisted      INTEGER NOT NULL CHECK (is_relisted IN (0, 1)),
    confirmed_at     INTEGER,
    resource_version TEXT,
    raw_json         BLOB
) STRICT;
CREATE INDEX deleted_objects_namespace_kind_name ON deleted_objects(namespace, kind, name);
CREATE INDEX deleted_objects_seq                 ON deleted_objects(seq, uid);
CREATE INDEX deleted_objects_deleted_at          ON deleted_objects(deleted_at);
CREATE INDEX deleted_objects_kind_seq            ON deleted_objects(api_version, kind, seq);

-- deletes: one entry per row a reader can no longer reach — a deleted object or
-- event, and an object whose identity moved out of the kind it was read under
-- (objects_identity_change). A write's position rides the row itself as write_seq,
-- but the row is gone by the time a reader learns of a delete, so its uid is kept
-- here, as deleted_uid. Identity only: the reader holds the row's last-known state and keys the
-- removal by uid. seq is the counter write_seq is stamped from; deleted_at is for the
-- retention sweep. An event logs under the fixed ('v1', 'Event') the count
-- triggers use, since the events table has no api_version of its own.
--
-- The janitor trims by age and records how far per kind in deletes_trimmed.
--
-- WITHOUT ROWID, keyed in the order a reader takes it: a cursor read is a range of the
-- key with the uid in it, and the trim's GROUP BY scans in key order. A uid is logged at
-- most once per kind and position, since each write transaction logs one kind off one
-- uid-keyed table.
CREATE TABLE deletes (
    seq          INTEGER NOT NULL,
    api_version  TEXT NOT NULL,
    kind         TEXT NOT NULL,
    deleted_uid  TEXT NOT NULL,
    deleted_at   INTEGER NOT NULL,
    PRIMARY KEY (api_version, kind, seq, deleted_uid)
) STRICT, WITHOUT ROWID;

-- deletes_trimmed: how far each kind's deletes have been trimmed, the highest position
-- no longer in the log. A cursor at or below it can no longer be trusted to have seen
-- every delete above it. Per kind because cursors are: a single position would have one
-- busy kind's deletes push every quiet kind's cursor past it within minutes. A kind
-- with no row has never been trimmed.
CREATE TABLE deletes_trimmed (
    api_version         TEXT NOT NULL,
    kind                TEXT NOT NULL,
    trimmed_through_seq INTEGER NOT NULL,
    PRIMARY KEY (api_version, kind)
) STRICT, WITHOUT ROWID;

-- kind_catalog: the kinds this cache holds, built-ins and CRDs. Each kind's sync
-- registers its row when its worker starts and removes it when the kind stops
-- being synced, so the catalog is "what is mirrored here", not "what the cluster
-- advertises". It answers "what kinds exist?" and "is there a CRD called
-- Application?" without another discovery, and carries a CRD's OpenAPI schema
-- when one is available.
--
-- The object reads depend on it: objects is keyed by kind, while a watch is opened
-- on the plural resource, and the reads resolve one to the other through this
-- table. A kind with rows and no catalog row reads as empty, under an empty Kind,
-- which tells a cursor-holding reader its identity is gone rather than that
-- nothing moved.
--
-- resource is the plural lowercase URL form ("pods"); scope is "Namespaced" or
-- "Cluster". schema_json is a CRD's OpenAPI v3 schema, NULL for a built-in.
-- printer_columns_json is a CRD's additionalPrinterColumns for this version, as the
-- JSON the webview renders from; NULL for a built-in and for a CRD declaring none.
--
-- A rowid table: schema_json holds a CRD's whole schema, the wide row WITHOUT ROWID
-- is wrong for.
CREATE TABLE kind_catalog (
    api_version          TEXT NOT NULL,
    kind                 TEXT NOT NULL,
    resource             TEXT NOT NULL,
    scope                TEXT NOT NULL,
    is_crd               INTEGER NOT NULL CHECK (is_crd IN (0, 1)),
    schema_json          TEXT,
    printer_columns_json TEXT,
    PRIMARY KEY (api_version, kind)
) STRICT;

-- The plural is the other direction of the same identity and must be unique too:
-- the object reads resolve (api_version, resource) back to a Kind through it, and
-- with two matching rows SQLite would answer with an arbitrary index-first one —
-- the kind's table then reads empty forever while its sync is perfectly healthy.
-- Within one api group-version a plural names exactly one Kind, so this is the
-- invariant: a CRD whose Kind is renamed while the Local Server is down would otherwise
-- leave the old row beside the new, since the in-process cleanup that drops it
-- needs the previous worker running to know what it was. The upsert clears the
-- loser as it writes (stmtResolveKindRename).
CREATE UNIQUE INDEX kind_catalog_resource ON kind_catalog(api_version, resource);
-- KubeQuery's refs view finds a target's versions by its kind.
CREATE INDEX kind_catalog_kind ON kind_catalog(kind);

-- kind_catalog_sync: one row, written by the sync that writes kind_catalog, in its
-- transaction, and absent until the first one. kinds_hash is the hash of the discovery
-- sweep's answer (the kinds it returned and whether it pruned), not of the table's
-- contents: a partial sweep upserts without pruning. It is a uint64's bits stored as a
-- signed integer, compared for equality only.
CREATE TABLE kind_catalog_sync (
    id         INTEGER PRIMARY KEY CHECK (id = 1),
    kinds_hash INTEGER NOT NULL
) STRICT;

-- kind_counts: the object count per (api_version, kind), maintained by the
-- triggers below. The dashboard nav shows one per kind, and a grouped COUNT of
-- objects joined against kind_catalog would be O(objects) on every write ping;
-- this makes it O(kinds), a point join with no object scan.
--
-- It is kept apart from kind_catalog because the triggers must work whether or not
-- the kind has a catalog row at that moment: dropping a kind deletes its catalog
-- row in the same transaction as its objects, and the events triggers key on a
-- fixed ('v1', 'Event') that only the Event sync's own registration puts in the
-- catalog. Keyed on (api_version, kind) alone, it stays exactly consistent with
-- objects within each write transaction, whatever the catalog is doing.
--
-- WITHOUT ROWID: two key columns and a counter, one row per kind, and no secondary
-- index to pay the saving back.
CREATE TABLE kind_counts (
    api_version  TEXT NOT NULL,
    kind         TEXT NOT NULL,
    object_count INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (api_version, kind)
) STRICT, WITHOUT ROWID;

-- A new object bumps its kind's counter. An update of an existing object goes
-- through INSERT ... ON CONFLICT(uid) DO UPDATE, which fires the UPDATE trigger
-- and not this one, so only a genuinely new row counts.
CREATE TRIGGER objects_kind_count_insert AFTER INSERT ON objects BEGIN
    INSERT INTO kind_counts (api_version, kind, object_count)
    VALUES (new.api_version, new.kind, 1)
    ON CONFLICT(api_version, kind) DO UPDATE SET object_count = object_count + 1;
END;

-- A deleted object (watch delete, relist prune, or orphaned-kind eviction) takes
-- one off its kind's counter. The row is left at 0 rather than removed: a kind
-- still advertised but empty should read 0, and re-adding is cheaper than churning
-- the row.
CREATE TRIGGER objects_kind_count_delete AFTER DELETE ON objects BEGIN
    UPDATE kind_counts SET object_count = object_count - 1
    WHERE api_version = old.api_version AND kind = old.kind;
END;

-- An identity change is a departure from one kind and an arrival in another: a
-- group-version flip reaches the upsert before the old kind's ClearKind. One
-- trigger owns everything the departure owes, so the WHEN defining "identity
-- changed" is stated once. The count moves to the new kind, and a delete is logged
-- under the kind the row left — a reader takes a kind's rows and its deletes by
-- (api_version, kind), so without the entry the row would be in neither range: it
-- stops matching the old kind's rows, and nothing took it away. The position is
-- new.write_seq, which the upsert's CASE moves for exactly this case.
CREATE TRIGGER objects_identity_change AFTER UPDATE ON objects
WHEN old.api_version <> new.api_version OR old.kind <> new.kind BEGIN
    UPDATE kind_counts SET object_count = object_count - 1
    WHERE api_version = old.api_version AND kind = old.kind;
    INSERT INTO kind_counts (api_version, kind, object_count)
    VALUES (new.api_version, new.kind, 1)
    ON CONFLICT(api_version, kind) DO UPDATE SET object_count = object_count + 1;
    INSERT INTO deletes (seq, api_version, kind, deleted_uid, deleted_at)
    VALUES (new.write_seq, old.api_version, old.kind, old.uid, new.updated_at);
END;

-- Events live in their own table, so the objects triggers never count them and
-- the nav's Events kind would read 0 forever; these two keep its kind_counts row.
-- The key is the fixed ('v1', 'Event'): the events table holds core v1 and
-- events.k8s.io/v1 events in one row shape, and both the Event sync's kind_catalog
-- row and the webview's curated leaf join on core ('v1', 'Event'), so every cached
-- event rolls into that one key. That catalog row is what makes the count
-- reachable — Store.KindCatalog is a kind_catalog LEFT JOIN, so a count with no catalog
-- entry beside it is invisible. There is no UPDATE trigger: an event's kind never
-- changes, and a re-observed event upserts via ON CONFLICT(uid) DO UPDATE, which
-- fires no trigger here and leaves the count alone.
CREATE TRIGGER events_kind_count_insert AFTER INSERT ON events BEGIN
    INSERT INTO kind_counts (api_version, kind, object_count)
    VALUES ('v1', 'Event', 1)
    ON CONFLICT(api_version, kind) DO UPDATE SET object_count = object_count + 1;
END;

CREATE TRIGGER events_kind_count_delete AFTER DELETE ON events BEGIN
    UPDATE kind_counts SET object_count = object_count - 1
    WHERE api_version = 'v1' AND kind = 'Event';
END;
