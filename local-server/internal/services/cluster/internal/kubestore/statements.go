// Copyright 2024 The Kubetail Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Every statement the store issues, named once and prepared once per file
// (sqlstmt.Set). The text lives here and never at a call site.
package kubestore

import (
	"context"
	"strconv"
	"strings"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/sqlstmt"
)

// stmtID names one statement, indexing statements.
type stmtID int

const (
	stmtUpsertObject stmtID = iota
	stmtTouchUnchangedObject
	stmtReviveObject
	// One per history table, each run before the rows it compares against are rewritten.
	stmtRecordPhase
	stmtRecordConditions
	stmtRecordContainerStatuses
	// A spec change: the stored body to diff against, read on the writer, and the row.
	stmtStoredBodyOfChangedSpec
	stmtRecordSpecChange
	// A pod's retry (podrecovery.go): the status the row holds, read by the write that replaces
	// it, and the janitor's reread of the statuses that expired.
	stmtSelectStoredContainerStatuses
	stmtSelectNextStatusExpiry
	stmtSelectExpiredStatuses
	stmtRewriteStatus
	stmtRewriteContainerStatuses
	stmtDeleteObject
	stmtSweepObjects
	// What a deleted object leaves, one id per delete path, each off the path's own
	// predicate and run before it.
	stmtRecordDeletedObject
	stmtRecordSweptObjects
	stmtSelectSweepPage
	stmtConfirmDeletedObject
	// The deletes log, one id per delete path: each copies the doomed rows off the
	// delete's own predicate, and runs before it. Each reads one uid-keyed table for one
	// kind, so none logs a uid twice at its transaction's position, which the log's key
	// refuses.
	stmtLogDeleteObject
	stmtLogDeleteEvent
	stmtLogSweepObjects
	stmtLogPruneEvents
	stmtLogDeleteObjects
	stmtLogDeleteAllEvents
	// The per-object cascade: one point delete per side table.
	stmtDeleteLabelsOfObject
	stmtDeleteOwnerRefsOfChild
	// The same three over the uid list a sweep returned.
	stmtDeleteLabelsOfObjects
	stmtDeleteOwnerRefsOfChildren
	// Each history's rows of a uid list.
	stmtDeletePhaseHistoryOfObjects
	stmtDeleteConditionHistoryOfObjects
	stmtDeleteContainerStatusHistoryOfPods
	stmtDeleteSpecChangesOfObjects
	stmtUpsertOwnerRefs
	stmtUpsertLabels
	stmtDeleteContainersOfPod
	stmtDeleteContainersOfPods
	stmtInsertContainers
	stmtDeleteRefsOfObject
	stmtDeleteRefsOfObjects
	stmtInsertRefs
	stmtDeleteSelectorOfObject
	stmtDeleteSelectorsOfObjects
	stmtDeleteSelectorTermsOfObject
	stmtDeleteSelectorTermsOfObjects
	stmtInsertSelector
	stmtInsertSelectorTerms
	stmtDeleteConditionsOfObject
	stmtDeleteConditionsOfObjects
	stmtInsertConditions
	// A batch of one kind's objects, live and deleted, for a kind that has stopped being
	// synced: their uids, then the rows of that uid list.
	stmtSelectUIDsOfKind
	stmtDeleteObjects
	stmtDeleteDeletedObjects
	stmtDeleteKindCount
	stmtUpsertEvent
	stmtRecordDeletedEvent
	stmtRecordPrunedEvents
	stmtDeleteEvent
	stmtDeleteAllEvents
	stmtDeleteAllDeletedEvents
	stmtPruneEvents
	stmtUpsertCookie
	stmtDeleteCookie
	stmtRaiseTrimmedThrough
	stmtNextSeq
	stmtResolveKindRename
	stmtUpsertKindCatalog
	stmtDeleteAllKindCatalog
	stmtPruneKindCatalog
	stmtUpsertKindsHash
	// The two limits on each history table: by age, then by row count.
	stmtTrimPhaseHistoryByAge
	stmtTrimPhaseHistoryByRows
	stmtTrimConditionHistoryByAge
	stmtTrimConditionHistoryByRows
	stmtTrimEndedPhaseHistory
	stmtTrimEndedConditionHistory
	stmtTrimContainerStatusHistoryByAge
	stmtTrimContainerStatusHistoryByRows
	stmtTrimSpecChangesByAge
	stmtTrimSpecChangesByRows
	// The limits on deleted objects: by age and by count, each a batch of ?2 that names the
	// uids it took, and the body budget.
	stmtTrimDeletedObjectsByAge
	stmtTrimDeletedObjectsByCount
	stmtTrimDeletedBodies
	stmtTrimDeletedEventsByAge
	stmtTrimDeletedWarningEventsByCount
	stmtTrimDeletedOtherEventsByCount
	stmtTrimDeletes
	stmtSelectSeq
	stmtSelectCookie
	stmtSelectTrimmedThrough
	stmtCountKind
	stmtSelectKindCatalog
	stmtSelectKindCatalogIn
	stmtSelectKindsHash
	stmtSelectListedKinds
	stmtSelectEvents
	stmtSelectObjectBody
	stmtSelectObjectBodyWithStatus
	stmtSelectObject
	stmtSelectObjects
	// What moved past a cursor: one range per table plus the log, and the kind the
	// caller's plural names.
	stmtResolveKind
	stmtSelectObjectsSince
	stmtSelectObjectDeletesSince
	stmtSelectEventsSince
	stmtSelectEventDeletesSince
	stmtLiveBytes
	// The dashboard overview, every namespace then one (overview.go).
	stmtOverviewNodes
	stmtOverviewPodCounts
	stmtOverviewPodCountsIn
	stmtOverviewProblemPods
	stmtOverviewProblemPodsIn
	stmtOverviewNamespaces
	stmtOverviewNamespacesIn
	stmtOverviewWarningCount
	stmtOverviewWarningCountIn
	stmtOverviewWarnings
	stmtOverviewWarningsIn
	numStmts int = iota
)

// liveBytesSQL is the size of the pages a database has in use: every page but the free
// ones, the log's included. One statement, so the three counts are of one snapshot. A const
// because a closed cache is read through a per-call open that has no prepared set.
const liveBytesSQL = `SELECT (page_count - freelist_count) * page_size
	FROM pragma_page_count(), pragma_freelist_count(), pragma_page_size()`

// statements is the SQL each id stands for and the pool it is prepared on. The pool is
// declared by hand beside the text, so a write filed as a read is invisible until SQLite
// answers "attempt to write a readonly database"; the cross-check in statements_test.go
// is what catches it.
var statements = []sqlstmt.Statement{
	stmtUpsertObject: sqlstmt.OnWriter(`
		INSERT INTO objects (
			uid, api_version, kind, namespace, name,
			resource_version, generation, created_at, updated_at, raw_json,
			phase, ready_count, total_count, restart_count, node_name, write_seq, changed_at,
			writer_version, body_hash, owner_uid, spec_hash,
			status_label, status_verdict, status_first_seen_at, status_cluster_at, status_expires_at,
			deletion_first_seen_at
		-- An object with a verdict, ?23, is first seen at this write's clock, ?17, and one
		-- being deleted, ?26, is first seen deleting at it.
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?,
		          CASE WHEN ?23 IS NOT NULL THEN ?17 END, ?, ?, CASE WHEN ?26 THEN ?17 END)
		ON CONFLICT(uid) DO UPDATE SET
			api_version=excluded.api_version,
			kind=excluded.kind,
			namespace=excluded.namespace,
			name=excluded.name,
			resource_version=excluded.resource_version,
			-- The stamp moves only when the write was effective: the body changed, or the
			-- row moved kind. A relist of an unchanged body takes stmtTouchUnchangedObject
			-- instead, but one an older build derived lands here, and moving the stamp then
			-- would read as a change no reader can see. The body is compared, not the
			-- resourceVersion: it holds the version, and a CRD's conversion can change it
			-- under one. Identity is rewritten by this same SET list, so a uid that moved
			-- kind would sit below its new kind's readers — objects_identity_change logs the
			-- departure to the old kind at the position this CASE hands the row.
			--
			-- A status an older build did not derive is a change a reader can see: the
			-- position moves, so a watch past the row is sent it.
			write_seq=CASE WHEN excluded.body_hash = objects.body_hash
			                AND excluded.api_version = objects.api_version
			                AND excluded.kind = objects.kind
			                AND excluded.status_label IS objects.status_label
			                AND excluded.status_verdict IS objects.status_verdict
			                AND excluded.status_cluster_at IS objects.status_cluster_at
			               THEN objects.write_seq ELSE excluded.write_seq END,
			-- The object's own change alone: a status derived anew is not one.
			changed_at=CASE WHEN excluded.body_hash = objects.body_hash
			                 AND excluded.api_version = objects.api_version
			                 AND excluded.kind = objects.kind
			                THEN objects.changed_at ELSE excluded.changed_at END,
			generation=excluded.generation,
			-- creationTimestamp is immutable, so a body without it carries no news;
			-- projectObject leaves it 0, which would otherwise overwrite a good value
			-- with the epoch.
			created_at=CASE WHEN excluded.created_at > 0 THEN excluded.created_at ELSE created_at END,
			updated_at=excluded.updated_at,
			raw_json=excluded.raw_json,
			phase=excluded.phase,
			ready_count=excluded.ready_count,
			total_count=excluded.total_count,
			restart_count=excluded.restart_count,
			node_name=excluded.node_name,
			writer_version=excluded.writer_version,
			body_hash=excluded.body_hash,
			owner_uid=excluded.owner_uid,
			spec_hash=excluded.spec_hash,
			status_label=excluded.status_label,
			status_verdict=excluded.status_verdict,
			-- The first sight follows the verdict, never the label: a failing pod's label can
			-- flip between Error and CrashLoopBackOff every few minutes. It is the cache's
			-- clock alone; the cluster's own time on the status is status_cluster_at.
			status_first_seen_at=CASE WHEN excluded.status_verdict IS objects.status_verdict
			  THEN COALESCE(objects.status_first_seen_at, excluded.status_first_seen_at)
			  ELSE excluded.status_first_seen_at END,
			status_cluster_at=excluded.status_cluster_at,
			status_expires_at=excluded.status_expires_at,
			deletion_first_seen_at=CASE WHEN excluded.deletion_first_seen_at IS NOT NULL
			  THEN COALESCE(objects.deletion_first_seen_at, excluded.deletion_first_seen_at) END`),

	// The body is compared, not the resourceVersion: a CRD's conversion or defaults can
	// change what the server returns while the version stays.
	stmtTouchUnchangedObject: sqlstmt.OnWriter(`
		UPDATE objects SET updated_at = ?2
		WHERE uid = ?1 AND body_hash = ?3 AND api_version = ?4 AND kind = ?5 AND writer_version = ?6`),

	stmtReviveObject: sqlstmt.OnWriter(`DELETE FROM deleted_objects WHERE uid = ?`),

	// Each history statement takes ?1 the uid, ?2 the seq, ?3 the at and ?5 the write's
	// resourceVersion, NULL for none.
	//
	// A row only when the phase differs from the stored one; NULL is a phase that went away.
	stmtRecordPhase: sqlstmt.OnWriter(`
		INSERT INTO phase_history (object_uid, seq, at, phase, resource_version)
		SELECT ?1, ?2, ?3, ?4, ?5
		WHERE ?4 IS NOT (SELECT phase FROM objects WHERE uid = ?1)`),

	// ?4 is the conditions as stmtInsertConditions takes them, never null: json_each('null')
	// is one row of NULLs, which has no type. A condition changes on its status or reason;
	// one stored and not in ?4 went away.
	stmtRecordConditions: sqlstmt.OnWriter(`
		INSERT INTO condition_history (object_uid, type, seq, at, status, reason, is_removed, resource_version)
		WITH e(v) AS MATERIALIZED (SELECT value FROM json_each(?4)),
		new(type, status, reason) AS MATERIALIZED (
		  SELECT v ->> 'type', v ->> 'status', v ->> 'reason' FROM e)
		SELECT ?1, n.type, ?2, ?3, n.status, n.reason, 0, ?5
		FROM new n LEFT JOIN conditions c ON c.object_uid = ?1 AND c.type = n.type
		WHERE c.type IS NULL OR c.status IS NOT n.status OR c.reason IS NOT n.reason
		UNION ALL
		SELECT ?1, c.type, ?2, ?3, NULL, NULL, 1, ?5 FROM conditions c
		WHERE c.object_uid = ?1 AND c.type NOT IN (SELECT type FROM new)`),

	// ?4 is the Pod's containers as stmtInsertContainers takes them, never null. A container
	// with no name has no history. A container changes on its state, reason, readiness or
	// restart count, or on a new instance or digest, which a replacement with the same count
	// and state shows alone. A change to the spec's image shows once its instance starts.
	// The reported image is compared too: the kubelet can report it after the digest, or
	// correct it. A Pod an older build wrote has none stored, so its reported image is
	// compared only from ?6, the first writerVersion that stores it. None goes away:
	// Kubernetes refuses a change to a Pod's containers.
	stmtRecordContainerStatuses: sqlstmt.OnWriter(`
		INSERT INTO container_status_history (
		  pod_uid, name, seq, at, state, reason, exit_code, is_ready, restart_count,
		  last_reason, last_exit_code, last_started_at, last_finished_at, running_image, image_id,
		  container_id, resource_version)
		WITH e(v) AS MATERIALIZED (SELECT value FROM json_each(?4)),
		new(name, state, reason, exit_code, is_ready, restart_count, last_reason, last_exit_code,
		    last_started_at, last_finished_at, running_image, image_id, container_id) AS MATERIALIZED (
		  SELECT v ->> 'name', v ->> 'state', v ->> 'reason', v ->> 'exit_code', v ->> 'is_ready',
		         v ->> 'restart_count', v ->> 'last_reason', v ->> 'last_exit_code', v ->> 'last_started_at',
		         v ->> 'last_finished_at', v ->> 'running_image', v ->> 'image_id', v ->> 'container_id'
		  FROM e
		  WHERE v ->> 'name' <> '')
		SELECT ?1, n.name, ?2, ?3, n.state, n.reason, n.exit_code, n.is_ready, n.restart_count, n.last_reason,
		       n.last_exit_code, n.last_started_at, n.last_finished_at, n.running_image, n.image_id,
		       n.container_id, ?5
		FROM new n LEFT JOIN containers c ON c.pod_uid = ?1 AND c.name = n.name
		WHERE c.name IS NULL OR c.state IS NOT n.state OR c.reason IS NOT n.reason
		   OR c.is_ready IS NOT n.is_ready OR c.restart_count IS NOT n.restart_count
		   OR c.container_id IS NOT n.container_id OR c.image_id IS NOT n.image_id
		   OR (c.running_image IS NOT n.running_image
		       AND (SELECT writer_version FROM objects WHERE uid = ?1) >= ?6)`),

	// On the writer, though a read: it must see the row the same transaction is about to
	// replace. ?2 is the new spec_hash; ?3 is 1 for a core Secret, whose stored body is read
	// whatever its hash, since a change to its values moves only what the cache does not store.
	// ?4 is the new resourceVersion: under the stored one the server has not written the object,
	// so only the cache's projection of it moved, such as a fingerprint under a new key. An
	// empty one is unknown, and never the same.
	stmtStoredBodyOfChangedSpec: sqlstmt.OnWriter(`
		SELECT raw_json, api_version, kind, writer_version FROM objects
		WHERE uid = ?1 AND (spec_hash IS NOT ?2 OR ?3)
		  AND (resource_version != ?4 OR ?4 = '')`),
	stmtRecordSpecChange: sqlstmt.OnWriter(`
		INSERT INTO spec_changes (object_uid, seq, at, is_relisted, changes_json, is_truncated, resource_version)
		VALUES (?, ?, ?, ?, ?, ?, ?)`),

	// Each of pod ?1's containers rows, by name. On the writer, though a read: the write about
	// to replace the rows reads them.
	stmtSelectStoredContainerStatuses: sqlstmt.OnWriter(`
		SELECT name, is_init, position, COALESCE(status_label, ''), COALESCE(status_verdict, ''),
		       COALESCE(restart_count, 0), COALESCE(container_id, ''), COALESCE(status_expires_at, 0),
		       COALESCE(retry_first_seen_at, 0)
		FROM containers WHERE pod_uid = ?`),
	// When the next status expires, NULL for none. The predicate is the partial index's, which
	// SQLite uses only when the statement repeats it.
	stmtSelectNextStatusExpiry: sqlstmt.OnReader(`
		SELECT min(status_expires_at) FROM objects WHERE status_expires_at IS NOT NULL`),
	// The ?2 statuses that expired first by ?1, each with its row's status and body. On the
	// writer, though a read: it picks the rows the same transaction rewrites.
	stmtSelectExpiredStatuses: sqlstmt.OnWriter(`
		SELECT uid, COALESCE(status_label, ''), COALESCE(status_verdict, ''), COALESCE(status_cluster_at, 0),
		       raw_json
		FROM objects WHERE status_expires_at <= ?1 ORDER BY status_expires_at LIMIT ?2`),
	// ?2 the label, ?3 the verdict, ?5 the cluster's time and ?7 the expiry a reread gives row ?1.
	// A new verdict is first seen at ?4, and a changed status takes the write position ?6, as
	// stmtUpsertObject has them; so does a container's, which ?8 says moved.
	stmtRewriteStatus: sqlstmt.OnWriter(`
		UPDATE objects SET
		  status_first_seen_at = CASE WHEN status_verdict IS ?3 THEN status_first_seen_at ELSE ?4 END,
		  write_seq = CASE WHEN status_label IS ?2 AND status_verdict IS ?3 AND status_cluster_at IS ?5 AND NOT ?8
		                   THEN write_seq ELSE ?6 END,
		  status_label = ?2,
		  status_verdict = ?3,
		  status_cluster_at = ?5,
		  status_expires_at = ?7
		WHERE uid = ?1`),
	// ?2 is pod ?1's container statuses, each with its row's key, as a reread gives them.
	// Materialized, the statuses drive the join and each finds its row by the primary key;
	// otherwise SQLite scans them once per row of the pod.
	stmtRewriteContainerStatuses: sqlstmt.OnWriter(`
		UPDATE containers SET
		  status_label = n.v ->> 'status_label',
		  status_verdict = n.v ->> 'status_verdict',
		  status_expires_at = n.v ->> 'status_expires_at',
		  retry_first_seen_at = n.v ->> 'retry_first_seen_at'
		FROM (WITH e(is_init, position, v) AS MATERIALIZED (
		        SELECT value ->> 'is_init', value ->> 'position', value FROM json_each(?2))
		      SELECT * FROM e) AS n
		WHERE containers.pod_uid = ?1 AND containers.is_init = n.is_init AND containers.position = n.position`),

	stmtDeleteObject: sqlstmt.OnWriter(`DELETE FROM objects WHERE uid=?`),

	// ?3 the delete's resourceVersion, ?4 the uid.
	stmtRecordDeletedObject: recordDeleted(0, `uid = ?4`),
	// A watch delete of an object a relist pruned, which left no objects row to record: the
	// prune's record, its seq, deleted_at and body, stays, and now says the cluster deleted it by ?1,
	// at the delete's resourceVersion ?2. ?3 the uid.
	stmtConfirmDeletedObject: sqlstmt.OnWriter(`
		UPDATE deleted_objects SET is_relisted = 0, confirmed_at = ?1, resource_version = ?2
		WHERE uid = ?3 AND is_relisted = 1`),
	// The prune's predicate, evaluated here alone: the prune's log and delete read the rows
	// this writes. ?3 NULL, since a prune has no resourceVersion, ?4 api_version, ?5 kind, ?6
	// the relist's mark. It examines one page of the kind, past ?7 to ?9 through ?10 to ?12 in
	// objects_kind_namespace_name's order, the rowid breaking a tie, so a transaction's seq names its
	// own batch alone.
	stmtRecordSweptObjects: recordDeleted(1, `api_version = ?4 AND kind = ?5 AND updated_at < ?6
		AND (namespace, name) >= (?7, ?8) AND (namespace, name, rowid) > (?7, ?8, ?9)
		AND (namespace, name) <= (?10, ?11) AND (namespace, name, rowid) <= (?10, ?11, ?12)`),
	// The last of the next ?6 objects of the kind ?1, ?2 past ?3 to ?5, in the order
	// stmtRecordSweptObjects pages in, and how many there are: a page of the prune, read off the
	// index alone. On the writer, though a read: it bounds the batch the same transaction
	// records.
	stmtSelectSweepPage: sqlstmt.OnWriter(`
		WITH page AS MATERIALIZED (
		  SELECT namespace, name, rowid AS id FROM objects
		  WHERE api_version = ?1 AND kind = ?2
		    AND (namespace, name) >= (?3, ?4) AND (namespace, name, rowid) > (?3, ?4, ?5)
		  ORDER BY namespace, name, rowid LIMIT ?6)
		SELECT namespace, name, id, (SELECT COUNT(*) FROM page) FROM page
		ORDER BY namespace DESC, name DESC, id DESC LIMIT 1`),

	stmtLogDeleteObject: sqlstmt.OnWriter(`
		INSERT INTO deletes (seq, api_version, kind, deleted_uid, deleted_at)
		SELECT ?, api_version, kind, uid, ? FROM objects WHERE uid = ?`),
	stmtLogDeleteEvent: sqlstmt.OnWriter(`
		INSERT INTO deletes (seq, api_version, kind, deleted_uid, deleted_at)
		SELECT ?, 'v1', 'Event', uid, ? FROM events WHERE uid = ?`),
	stmtLogSweepObjects: sqlstmt.OnWriter(`
		INSERT INTO deletes (seq, api_version, kind, deleted_uid, deleted_at)
		SELECT ?1, api_version, kind, uid, ?2
		FROM deleted_objects WHERE seq = ?1 AND api_version = ?3 AND kind = ?4 AND is_relisted = 1`),
	stmtLogPruneEvents: sqlstmt.OnWriter(`
		INSERT INTO deletes (seq, api_version, kind, deleted_uid, deleted_at)
		SELECT ?, 'v1', 'Event', uid, ? FROM events WHERE updated_at < ?`),
	stmtLogDeleteObjects: sqlstmt.OnWriter(`
		INSERT INTO deletes (seq, api_version, kind, deleted_uid, deleted_at)
		SELECT ?, api_version, kind, uid, ? FROM objects WHERE uid IN (SELECT value FROM json_each(?))`),
	stmtLogDeleteAllEvents: sqlstmt.OnWriter(`
		INSERT INTO deletes (seq, api_version, kind, deleted_uid, deleted_at)
		SELECT ?, 'v1', 'Event', uid, ? FROM events`),

	// The objects stmtRecordSweptObjects recorded in this transaction, ?1 its seq: nothing else
	// writes a relisted row, and a transaction prunes one kind once.
	stmtSweepObjects: sqlstmt.OnWriter(`
		DELETE FROM objects WHERE uid IN (
		  SELECT uid FROM deleted_objects WHERE seq = ?1 AND api_version = ?2 AND kind = ?3 AND is_relisted = 1)
		RETURNING uid`),

	stmtDeleteLabelsOfObject:   sqlstmt.OnWriter(`DELETE FROM labels WHERE object_uid=?`),
	stmtDeleteOwnerRefsOfChild: sqlstmt.OnWriter(`DELETE FROM owner_refs WHERE child_uid=?`),

	stmtDeleteLabelsOfObjects:              sqlstmt.OnWriter(`DELETE FROM labels WHERE object_uid IN (SELECT value FROM json_each(?))`),
	stmtDeleteOwnerRefsOfChildren:          sqlstmt.OnWriter(`DELETE FROM owner_refs WHERE child_uid IN (SELECT value FROM json_each(?))`),
	stmtDeletePhaseHistoryOfObjects:        sqlstmt.OnWriter(`DELETE FROM phase_history WHERE object_uid IN (SELECT value FROM json_each(?))`),
	stmtDeleteConditionHistoryOfObjects:    sqlstmt.OnWriter(`DELETE FROM condition_history WHERE object_uid IN (SELECT value FROM json_each(?))`),
	stmtDeleteContainerStatusHistoryOfPods: sqlstmt.OnWriter(`DELETE FROM container_status_history WHERE pod_uid IN (SELECT value FROM json_each(?))`),
	stmtDeleteSpecChangesOfObjects:         sqlstmt.OnWriter(`DELETE FROM spec_changes WHERE object_uid IN (SELECT value FROM json_each(?))`),

	// WHERE true is required on both: without it SQLite parses ON CONFLICT as a join
	// constraint on the SELECT and the statement is a syntax error at DO.
	stmtUpsertOwnerRefs: sqlstmt.OnWriter(`
		INSERT INTO owner_refs (child_uid, owner_uid, is_controller, owner_api_group, owner_kind)
		SELECT ?1, value ->> 0, value ->> 1, value ->> 2, value ->> 3 FROM json_each(?2) WHERE true
		ON CONFLICT(child_uid, owner_uid) DO UPDATE SET
			is_controller=excluded.is_controller,
			owner_api_group=excluded.owner_api_group,
			owner_kind=excluded.owner_kind`),
	stmtUpsertLabels: sqlstmt.OnWriter(`
		INSERT INTO labels (object_uid, key, value)
		SELECT ?1, key, value FROM json_each(?2) WHERE true
		ON CONFLICT(object_uid, key) DO UPDATE SET value=excluded.value`),

	stmtDeleteContainersOfPod:  sqlstmt.OnWriter(`DELETE FROM containers WHERE pod_uid=?`),
	stmtDeleteContainersOfPods: sqlstmt.OnWriter(`DELETE FROM containers WHERE pod_uid IN (SELECT value FROM json_each(?))`),
	// Materialized, since json_each renders value again on every reference and a row reads
	// it twenty-six times. Read off one text, the extractions share SQLite's parse of it.
	stmtInsertContainers: sqlstmt.OnWriter(`
		INSERT INTO containers (
			pod_uid, is_init, position, name, is_sidecar, image, running_image, image_id, container_id,
			is_ready, restart_count, state, reason, exit_code, last_reason, last_exit_code, last_container_id,
			last_started_at, last_finished_at, cpu_request, cpu_limit, memory_request, memory_limit,
			status_label, status_verdict, status_expires_at, retry_first_seen_at
		)
		WITH c(v) AS MATERIALIZED (SELECT value FROM json_each(?2))
		SELECT ?1, v ->> 'is_init', v ->> 'position', v ->> 'name', v ->> 'is_sidecar',
			v ->> 'image', v ->> 'running_image', v ->> 'image_id', v ->> 'container_id', v ->> 'is_ready',
			v ->> 'restart_count', v ->> 'state', v ->> 'reason', v ->> 'exit_code', v ->> 'last_reason',
			v ->> 'last_exit_code', v ->> 'last_container_id', v ->> 'last_started_at', v ->> 'last_finished_at',
			v ->> 'cpu_request', v ->> 'cpu_limit', v ->> 'memory_request', v ->> 'memory_limit',
			v ->> 'status_label', v ->> 'status_verdict', v ->> 'status_expires_at', v ->> 'retry_first_seen_at'
		FROM c`),

	stmtDeleteRefsOfObject:  sqlstmt.OnWriter(`DELETE FROM refs WHERE object_uid=?`),
	stmtDeleteRefsOfObjects: sqlstmt.OnWriter(`DELETE FROM refs WHERE object_uid IN (SELECT value FROM json_each(?))`),
	// Materialized for the reason stmtInsertContainers is.
	stmtInsertRefs: sqlstmt.OnWriter(`
		INSERT INTO refs (object_uid, path, to_api_group, to_kind, to_namespace, to_name, key, is_optional)
		WITH r(v) AS MATERIALIZED (SELECT value FROM json_each(?2))
		SELECT ?1, v ->> 'path', v ->> 'to_api_group', v ->> 'to_kind', v ->> 'to_namespace',
			v ->> 'to_name', v ->> 'key', v ->> 'is_optional'
		FROM r`),

	stmtDeleteSelectorOfObject:       sqlstmt.OnWriter(`DELETE FROM selectors WHERE object_uid=?`),
	stmtDeleteSelectorsOfObjects:     sqlstmt.OnWriter(`DELETE FROM selectors WHERE object_uid IN (SELECT value FROM json_each(?))`),
	stmtDeleteSelectorTermsOfObject:  sqlstmt.OnWriter(`DELETE FROM selector_terms WHERE object_uid=?`),
	stmtDeleteSelectorTermsOfObjects: sqlstmt.OnWriter(`DELETE FROM selector_terms WHERE object_uid IN (SELECT value FROM json_each(?))`),
	stmtInsertSelector:               sqlstmt.OnWriter(`INSERT INTO selectors (object_uid, namespace) VALUES (?, ?)`),
	// A term's position is its index in the bound array; values_json comes out as the array's JSON text.
	stmtInsertSelectorTerms: sqlstmt.OnWriter(`
		INSERT INTO selector_terms (object_uid, position, key, operator, values_json)
		WITH t(i, v) AS MATERIALIZED (SELECT key, value FROM json_each(?2))
		SELECT ?1, i, v ->> 'key', v ->> 'operator', v ->> 'values_json' FROM t`),

	stmtDeleteConditionsOfObject:  sqlstmt.OnWriter(`DELETE FROM conditions WHERE object_uid=?`),
	stmtDeleteConditionsOfObjects: sqlstmt.OnWriter(`DELETE FROM conditions WHERE object_uid IN (SELECT value FROM json_each(?))`),
	// Materialized for the reason stmtInsertContainers is.
	stmtInsertConditions: sqlstmt.OnWriter(`
		INSERT INTO conditions (object_uid, type, status, reason, transitioned_at)
		WITH c(v) AS MATERIALIZED (SELECT value FROM json_each(?2))
		SELECT ?1, v ->> 'type', v ->> 'status', v ->> 'reason', v ->> 'transitioned_at' FROM c`),

	// Up to ?3 uids of the kind ?1, ?2 the cache holds a history or links for: its live
	// objects' and its deleted ones'. On the writer, though a read: it picks the batch the
	// same transaction deletes.
	stmtSelectUIDsOfKind: sqlstmt.OnWriter(`
		SELECT uid FROM objects WHERE api_version = ?1 AND kind = ?2
		UNION ALL SELECT uid FROM deleted_objects WHERE api_version = ?1 AND kind = ?2
		LIMIT ?3`),
	stmtDeleteObjects:        sqlstmt.OnWriter(`DELETE FROM objects WHERE uid IN (SELECT value FROM json_each(?))`),
	stmtDeleteDeletedObjects: sqlstmt.OnWriter(`DELETE FROM deleted_objects WHERE uid IN (SELECT value FROM json_each(?))`),
	stmtDeleteKindCount:      sqlstmt.OnWriter(`DELETE FROM kind_counts WHERE api_version = ? AND kind = ?`),

	stmtUpsertEvent: sqlstmt.OnWriter(`
		INSERT INTO events (
			uid, involved_uid, involved_kind, involved_namespace, involved_name,
			type, reason, message, first_seen_at, last_seen_at, count, raw_json, updated_at,
			resource_version, write_seq, name, reporting_controller, reporting_instance, involved_api_group
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(uid) DO UPDATE SET
			resource_version=excluded.resource_version,
			-- As on objects: a re-observed event that has not moved keeps its stamp, so a
			-- relist of the table is not one change per event — and an empty version is
			-- never "unchanged", or the row freezes at the position of its first write.
			write_seq=CASE WHEN excluded.resource_version <> ''
			                AND excluded.resource_version = events.resource_version
			               THEN events.write_seq ELSE excluded.write_seq END,
			involved_uid=excluded.involved_uid,
			involved_api_group=excluded.involved_api_group,
			involved_kind=excluded.involved_kind,
			involved_namespace=excluded.involved_namespace,
			involved_name=excluded.involved_name,
			type=excluded.type,
			reason=excluded.reason,
			message=excluded.message,
			first_seen_at=excluded.first_seen_at,
			last_seen_at=excluded.last_seen_at,
			count=excluded.count,
			raw_json=excluded.raw_json,
			updated_at=excluded.updated_at,
			name=excluded.name,
			reporting_controller=excluded.reporting_controller,
			reporting_instance=excluded.reporting_instance`),
	// ?3 the uid.
	stmtRecordDeletedEvent: recordDeletedEvents(`uid = ?3`),
	// ?3 the relist's mark.
	stmtRecordPrunedEvents:     recordDeletedEvents(`updated_at < ?3`),
	stmtDeleteEvent:            sqlstmt.OnWriter(`DELETE FROM events WHERE uid=?`),
	stmtDeleteAllEvents:        sqlstmt.OnWriter(`DELETE FROM events`),
	stmtDeleteAllDeletedEvents: sqlstmt.OnWriter(`DELETE FROM deleted_events`),
	stmtPruneEvents:            sqlstmt.OnWriter(`DELETE FROM events WHERE updated_at < ?`),

	stmtUpsertCookie: sqlstmt.OnWriter(`
		INSERT INTO kind_cookies (api_version, resource, resource_version) VALUES (?, ?, ?)
		ON CONFLICT(api_version, resource) DO UPDATE SET resource_version = excluded.resource_version`),
	stmtDeleteCookie: sqlstmt.OnWriter(`DELETE FROM kind_cookies WHERE api_version = ? AND resource = ?`),
	// Each kind's trimmedThrough, read from the rows the delete beside it is about to take —
	// same predicate, same transaction, so the two cannot disagree about which entries went.
	// Raise-only: `deleted_at` and `seq` rise together only within one file lifetime (the clock
	// stamp restarts on reopen, the counter is on disk), so a later sweep can compute a
	// LOWER position, and following it down would revalidate a cursor whose deletes are gone.
	stmtRaiseTrimmedThrough: sqlstmt.OnWriter(`
		INSERT INTO deletes_trimmed (api_version, kind, trimmed_through_seq)
		SELECT api_version, kind, MAX(seq)
		FROM deletes WHERE deleted_at < ?
		GROUP BY api_version, kind
		ON CONFLICT(api_version, kind) DO UPDATE SET
			trimmed_through_seq = MAX(trimmed_through_seq, excluded.trimmed_through_seq)`),
	// A write that returns a row, so it runs on the writer like any other.
	stmtNextSeq: sqlstmt.OnWriter(`UPDATE cluster_seq SET seq = seq + 1 RETURNING seq`),

	stmtResolveKindRename: sqlstmt.OnWriter(`DELETE FROM kind_catalog WHERE api_version = ? AND resource = ? AND kind <> ?`),
	// schema_json is deliberately absent from the update: nothing here fills it, and
	// writing NULL on every sweep would make the column unusable to whoever does.
	// printer_columns_json is the opposite case — the sweep is what fills it, so it rides the
	// update, or a CRD that drops a column would keep being served with it.
	stmtUpsertKindCatalog: sqlstmt.OnWriter(`
		INSERT INTO kind_catalog (api_version, kind, resource, scope, is_crd, printer_columns_json)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(api_version, kind) DO UPDATE SET
			resource = excluded.resource, scope = excluded.scope, is_crd = excluded.is_crd,
			printer_columns_json = excluded.printer_columns_json`),
	stmtDeleteAllKindCatalog: sqlstmt.OnWriter(`DELETE FROM kind_catalog`),
	stmtPruneKindCatalog: sqlstmt.OnWriter(`
		DELETE FROM kind_catalog
		WHERE (api_version, kind) NOT IN (SELECT value ->> 0, value ->> 1 FROM json_each(?))`),
	stmtUpsertKindsHash: sqlstmt.OnWriter(`
		INSERT INTO kind_catalog_sync (id, kinds_hash) VALUES (1, ?)
		ON CONFLICT(id) DO UPDATE SET kinds_hash = excluded.kinds_hash`),

	stmtTrimDeletes: sqlstmt.OnWriter(`DELETE FROM deletes WHERE deleted_at < ?`),

	// "Newest" is the highest seq in both limits, so they agree on a history's current row
	// even when the clock went backwards across a restart. The age limit never takes it.
	stmtTrimPhaseHistoryByAge:            historyAgeLimit("phase_history", "object_uid"),
	stmtTrimPhaseHistoryByRows:           historyRowLimit("phase_history", "object_uid"),
	stmtTrimConditionHistoryByAge:        historyAgeLimit("condition_history", "object_uid", "type"),
	stmtTrimConditionHistoryByRows:       historyRowLimit("condition_history", "object_uid", "type"),
	stmtTrimEndedPhaseHistory:            historyEndLimit("phase_history", "h.phase IS NULL", "object_uid"),
	stmtTrimEndedConditionHistory:        historyEndLimit("condition_history", "h.is_removed = 1", "object_uid", "type"),
	stmtTrimContainerStatusHistoryByAge:  historyAgeLimit("container_status_history", "pod_uid", "name"),
	stmtTrimContainerStatusHistoryByRows: historyRowLimit("container_status_history", "pod_uid", "name"),
	// No newest row is kept past the age limit: the current spec is the object's own body. A
	// batch so leaves no old row behind it, and the next needs no resume point.
	stmtTrimSpecChangesByAge: sqlstmt.OnWriter(`
		DELETE FROM spec_changes WHERE rowid IN (SELECT rowid FROM spec_changes WHERE at < ?1 LIMIT ?2)`),
	stmtTrimSpecChangesByRows: historyRowLimit("spec_changes", "object_uid"),

	stmtTrimDeletedObjectsByAge: sqlstmt.OnWriter(`
		DELETE FROM deleted_objects WHERE uid IN (
		  SELECT uid FROM deleted_objects WHERE deleted_at < ?1 LIMIT ?2)
		RETURNING uid`),
	// The oldest ?2 of the rows past the newest ?1, by seq, uid breaking a tie. Each batch finds
	// its cutoff in its own transaction, so a row a concurrent clear made room for stays.
	stmtTrimDeletedObjectsByCount: sqlstmt.OnWriter(`
		DELETE FROM deleted_objects WHERE uid IN (
		  SELECT uid FROM deleted_objects
		  WHERE (seq, uid) <= (SELECT seq, uid FROM deleted_objects ORDER BY seq DESC, uid DESC LIMIT 1 OFFSET ?1)
		  ORDER BY seq, uid LIMIT ?2)
		RETURNING uid`),
	// The oldest ?2 of the bodies past the first ?1 bytes, newest first by seq, uid breaking a
	// tie as the count limit does: a prune records its objects at one seq. length() of a BLOB
	// reads no overflow page.
	stmtTrimDeletedBodies: sqlstmt.OnWriter(`
		UPDATE deleted_objects SET raw_json = NULL WHERE uid IN (
		  SELECT uid FROM (
		    SELECT uid, seq, sum(length(raw_json)) OVER (ORDER BY seq DESC, uid DESC) AS kept
		    FROM deleted_objects WHERE raw_json IS NOT NULL)
		  WHERE kept > ?1 ORDER BY seq, uid LIMIT ?2)`),

	stmtTrimDeletedEventsByAge: sqlstmt.OnWriter(`
		DELETE FROM deleted_events WHERE rowid IN (
		  SELECT rowid FROM deleted_events WHERE deleted_at < ?1 LIMIT ?2)`),
	stmtTrimDeletedWarningEventsByCount: deletedEventsCountLimit(`type = 'Warning'`),
	stmtTrimDeletedOtherEventsByCount:   deletedEventsCountLimit(`type IS NOT 'Warning'`),

	stmtLiveBytes: sqlstmt.OnReader(liveBytesSQL),
	stmtSelectSeq: sqlstmt.OnReader(`SELECT seq FROM cluster_seq`),
	stmtSelectCookie: sqlstmt.OnReader(`
		SELECT resource_version FROM kind_cookies WHERE api_version = ? AND resource = ?`),
	stmtSelectTrimmedThrough: sqlstmt.OnReader(`
		SELECT trimmed_through_seq FROM deletes_trimmed WHERE api_version = ? AND kind = ?`),
	stmtCountKind: sqlstmt.OnReader(`SELECT object_count FROM kind_counts WHERE api_version=? AND kind=?`),
	// The kind catalog with each kind's whole count, off kind_counts: O(kinds). The failing
	// count reads 0, so both catalog reads scan alike.
	stmtSelectKindCatalog: sqlstmt.OnReader(`
		SELECT ` + kindCatalogColumns + `, COALESCE(knt.object_count, 0), 0
		FROM kind_catalog kc
		LEFT JOIN kind_counts knt ON knt.api_version = kc.api_version AND knt.kind = kc.kind
		ORDER BY kc.api_version, kc.kind`),
	// The kind catalog with each kind's count, then its failing count. ?1 is a namespace: empty
	// reads every count off kind_counts; otherwise a namespaced kind is counted in ?1 alone, its
	// objects through objects_namespace_kind and Events by the namespace of the object each is
	// about, through events_involved_namespace. A cluster-scoped kind keeps its whole count. CASE
	// stops at the first match, so an empty ?1 runs neither subquery. The failing count is counted
	// in the same scope, on every read, as an index range of objects_kind_verdict: it grows with
	// the failing objects, not with the kind.
	stmtSelectKindCatalogIn: sqlstmt.OnReader(`
		SELECT ` + kindCatalogColumns + `,
		       CASE
		           WHEN ?1 = '' OR kc.scope <> 'Namespaced' THEN COALESCE(knt.object_count, 0)
		           WHEN kc.api_version = 'v1' AND kc.kind = 'Event'
		               THEN (SELECT COUNT(*) FROM events e WHERE e.involved_namespace = ?1)
		           ELSE (SELECT COUNT(*) FROM objects o
		                 WHERE o.namespace = ?1 AND o.api_version = kc.api_version AND o.kind = kc.kind)
		       END,
		       CASE
		           WHEN ?1 = '' OR kc.scope <> 'Namespaced' THEN (SELECT COUNT(*) FROM objects o
		                 WHERE o.api_version = kc.api_version AND o.kind = kc.kind
		                   AND o.status_verdict = '` + VerdictFailing + `')
		           ELSE (SELECT COUNT(*) FROM objects o
		                 WHERE o.api_version = kc.api_version AND o.kind = kc.kind
		                   AND o.status_verdict = '` + VerdictFailing + `' AND o.namespace = ?1)
		       END
		FROM kind_catalog kc
		LEFT JOIN kind_counts knt ON knt.api_version = kc.api_version AND knt.kind = kc.kind
		ORDER BY kc.api_version, kc.kind`),
	stmtSelectKindsHash: sqlstmt.OnReader(`SELECT kinds_hash FROM kind_catalog_sync`),
	stmtSelectListedKinds: sqlstmt.OnReader(`
		SELECT kc.api_version, kc.kind, kc.resource
		FROM kind_catalog kc
		JOIN kind_cookies c ON c.api_version = kc.api_version AND c.resource = kc.resource
		ORDER BY kc.api_version, kc.kind`),
	stmtSelectEvents: sqlstmt.OnReader(`
		SELECT ` + eventColumns + `
		FROM events
		ORDER BY last_seen_at DESC, uid DESC`),
	stmtSelectObjectBody: sqlstmt.OnReader(`SELECT raw_json FROM objects WHERE uid = ?`),
	// A Pod's containers that have a status come with it, as one JSON array, init containers
	// first; NULL for every other kind.
	stmtSelectObjectBodyWithStatus: sqlstmt.OnReader(`
		SELECT raw_json, COALESCE(status_label, ''), COALESCE(status_verdict, ''), COALESCE(status_first_seen_at, 0),
		       COALESCE(status_cluster_at, 0),
		       CASE WHEN api_version = 'v1' AND kind = 'Pod' THEN (
		         SELECT json_group_array(json_object('name', c.name, 'is_init', json(iif(c.is_init, 'true', 'false')),
		                  'label', c.status_label, 'verdict', c.status_verdict) ORDER BY c.is_init DESC, c.position)
		         FROM containers c WHERE c.pod_uid = objects.uid AND c.status_label IS NOT NULL)
		       END
		FROM objects WHERE uid = ?`),
	// The caller binds the Kind its plural resolved to, as for stmtSelectObjects.
	stmtSelectObject: sqlstmt.OnReader(`
		SELECT ` + objectColumns + `
		FROM objects WHERE uid = ? AND api_version = ? AND kind = ?`),
	// The caller binds the Kind its plural resolved to (resolveKind); the empty Kind of an
	// unresolved plural matches nothing.
	stmtSelectObjects: sqlstmt.OnReader(`
		SELECT ` + objectColumns + `
		FROM objects
		WHERE api_version = ? AND kind = ?
		ORDER BY namespace, name`),

	stmtResolveKind: sqlstmt.OnReader(`SELECT kind FROM kind_catalog WHERE api_version = ? AND resource = ?`),
	// Both ranges are index descents: objects_kind_seq and the deletes key lead with
	// (api_version, kind) and then the position, so the cost is the rows returned.
	// Ordered by it, so a burst of writes to one row reads as that row at its latest
	// position and the frames come out in the order the writes landed.
	stmtSelectObjectsSince: sqlstmt.OnReader(`
		SELECT ` + objectColumns + `
		FROM objects
		WHERE api_version = ? AND kind = ? AND write_seq > ?
		ORDER BY write_seq, uid`),
	stmtSelectObjectDeletesSince: sqlstmt.OnReader(`
		SELECT deleted_uid FROM deletes
		WHERE api_version = ? AND kind = ? AND seq > ? ORDER BY seq, deleted_uid`),
	stmtSelectEventsSince: sqlstmt.OnReader(`
		SELECT ` + eventColumns + `
		FROM events WHERE write_seq > ? ORDER BY write_seq, uid`),
	stmtSelectEventDeletesSince: sqlstmt.OnReader(`
		SELECT deleted_uid FROM deletes
		WHERE api_version = '` + eventsLogAPIVersion + `' AND kind = '` + eventsLogKind + `'
		  AND seq > ? ORDER BY seq, deleted_uid`),

	stmtOverviewNodes: sqlstmt.OnReader(`
		SELECT COUNT(*), COALESCE(SUM(ready_count), 0) FROM objects
		WHERE api_version = 'v1' AND kind = 'Node' AND ready_count IS NOT NULL` + catalogued("v1", "Node")),
	stmtOverviewPodCounts:   sqlstmt.OnReader(overviewPodCounts + ` GROUP BY status_verdict`),
	stmtOverviewPodCountsIn: sqlstmt.OnReader(overviewPodCounts + ` AND namespace = ?1 GROUP BY status_verdict`),
	// ?2 is the row limit.
	stmtOverviewProblemPods:   sqlstmt.OnReader(overviewProblemPods + overviewProblemPodsOrder),
	stmtOverviewProblemPodsIn: sqlstmt.OnReader(overviewProblemPods + ` AND namespace = ?1` + overviewProblemPodsOrder),
	stmtOverviewNamespaces:    sqlstmt.OnReader(overviewNamespaces),
	stmtOverviewNamespacesIn:  sqlstmt.OnReader(overviewNamespaces + ` AND n.name = ?1`),
	// ?1 is the start of the hour, and ?2 the namespace. An event dated after now counts, to
	// allow for clock skew; one with no last_seen_at never compares greater.
	stmtOverviewWarningCount:   sqlstmt.OnReader(`SELECT COUNT(*) FROM events` + overviewWarningsWhere),
	stmtOverviewWarningCountIn: sqlstmt.OnReader(`SELECT COUNT(*) FROM events` + overviewWarningsWhere + ` AND involved_namespace = ?2`),
	// ?3 is the row limit.
	stmtOverviewWarnings:   sqlstmt.OnReader(overviewWarnings + overviewWarningsOrder),
	stmtOverviewWarningsIn: sqlstmt.OnReader(overviewWarnings + ` AND involved_namespace = ?2` + overviewWarningsOrder),
}

// catalogued limits an overview statement to a kind the catalog lists. A kind's own page reads
// through the catalog (resolveKind), so the overview counts no object that page cannot show.
func catalogued(apiVersion, kind string) string {
	return ` AND EXISTS (SELECT 1 FROM kind_catalog WHERE api_version = '` + apiVersion + `' AND kind = '` + kind + `')`
}

// kindCatalogColumns are a kind_catalog row kc's own columns, which lead both catalog reads.
const kindCatalogColumns = `kc.api_version, kc.kind, kc.resource, kc.scope, kc.is_crd,
		       COALESCE(kc.printer_columns_json, '')`

// The overview's pod counts leave out a finished pod and one with no status yet. Pods with a
// status are what objects_kind_verdict holds, and it carries the namespace and the phase. Each
// verdict is named, so a namespace is searched for behind it and not filtered after.
var overviewPodCounts = `
		SELECT status_verdict, COUNT(*) FROM objects
		WHERE api_version = 'v1' AND kind = 'Pod' AND status_verdict IS NOT NULL
		  AND status_verdict IN ('` + VerdictOK + `', '` + VerdictPending + `', '` + VerdictFailing + `')
		  AND phase IS NOT 'Succeeded'` + catalogued("v1", "Pod")

// The problem pods: failing before pending, then the longest-standing by the earlier of the
// cluster's time and the first sight, as the dashboard dates them, then by namespace and name,
// so the rows kept are the same on every read.
var overviewProblemPods = `
		SELECT uid, name, namespace, status_label, status_verdict, COALESCE(status_first_seen_at, 0),
		       COALESCE(status_cluster_at, 0) FROM objects
		WHERE api_version = 'v1' AND kind = 'Pod' AND status_verdict IS NOT NULL
		  AND status_verdict IN ('` + VerdictFailing + `', '` + VerdictPending + `') AND phase IS NOT 'Succeeded'` + catalogued("v1", "Pod")

const overviewProblemPodsOrder = `
		ORDER BY status_verdict = '` + VerdictPending + `',
		         min(coalesce(status_cluster_at, status_first_seen_at), status_first_seen_at), namespace, name
		LIMIT ?2`

// overviewNamespaces is each Namespace the cache holds, with every pod in it, finished ones
// included, and its workloads: its Deployments, StatefulSets, DaemonSets and CronJobs, and the
// Jobs no CronJob owns. A Job's owner is read off owner_refs, so a CronJob the cache does not
// hold still counts.
var overviewNamespaces = `
		SELECT n.name,
		       (SELECT COUNT(*) FROM objects p WHERE p.api_version = 'v1' AND p.kind = 'Pod' AND p.namespace = n.name` + catalogued("v1", "Pod") + `),
		       (SELECT COUNT(*) FROM objects w WHERE w.api_version = 'apps/v1' AND w.kind = 'Deployment' AND w.namespace = n.name` + catalogued("apps/v1", "Deployment") + `)
		     + (SELECT COUNT(*) FROM objects w WHERE w.api_version = 'apps/v1' AND w.kind = 'StatefulSet' AND w.namespace = n.name` + catalogued("apps/v1", "StatefulSet") + `)
		     + (SELECT COUNT(*) FROM objects w WHERE w.api_version = 'apps/v1' AND w.kind = 'DaemonSet' AND w.namespace = n.name` + catalogued("apps/v1", "DaemonSet") + `)
		     + (SELECT COUNT(*) FROM objects w WHERE w.api_version = 'batch/v1' AND w.kind = 'CronJob' AND w.namespace = n.name` + catalogued("batch/v1", "CronJob") + `)
		     + (SELECT COUNT(*) FROM objects j WHERE j.api_version = 'batch/v1' AND j.kind = 'Job' AND j.namespace = n.name
		          AND NOT EXISTS (SELECT 1 FROM owner_refs r WHERE r.child_uid = j.uid AND r.owner_api_group = 'batch' AND r.owner_kind = 'CronJob')` + catalogued("batch/v1", "Job") + `)
		FROM objects n
		WHERE n.api_version = 'v1' AND n.kind = 'Namespace' AND n.namespace = ''` + catalogued("v1", "Namespace")

// The newest warnings, in the events snapshot's order.
const (
	overviewWarningsWhere = ` WHERE last_seen_at > ?1 AND type = 'Warning'`
	overviewWarnings      = `
		SELECT uid, COALESCE(reason, ''), COALESCE(involved_kind, ''), COALESCE(involved_namespace, ''),
		       COALESCE(involved_name, ''), last_seen_at
		FROM events` + overviewWarningsWhere
	overviewWarningsOrder = `
		ORDER BY last_seen_at DESC, uid DESC
		LIMIT ?3`
)

// recordDeleted copies each object where selects into deleted_objects, ?1 its seq, ?2 its deleted_at
// and ?3 its resourceVersion, before the path that deletes it runs. A top-level object keeps
// its body, up to deletedBodyMaxBytes. OR REPLACE, so a delete never fails over a row of the
// same uid: a write that brings a uid back takes its row first.
func recordDeleted(isRelisted int, where string) sqlstmt.Statement {
	return sqlstmt.OnWriter(`
		INSERT OR REPLACE INTO deleted_objects (
		  uid, api_version, kind, namespace, name, owner_uid, node_name, created_at, seq, deleted_at, is_relisted,
		  resource_version, raw_json)
		SELECT uid, api_version, kind, namespace, name, owner_uid, node_name, created_at, ?1, ?2, ` + strconv.Itoa(isRelisted) + `, ?3,
		       CASE WHEN owner_uid IS NULL AND length(raw_json) <= ` + strconv.Itoa(deletedBodyMaxBytes) + ` THEN raw_json END
		FROM objects WHERE ` + where)
}

// recordDeletedEvents copies each event where selects into deleted_events, ?1 its seq and ?2
// its deleted_at, before the path that deletes it runs.
func recordDeletedEvents(where string) sqlstmt.Statement {
	return sqlstmt.OnWriter(`
		INSERT INTO deleted_events (
		  uid, name, involved_uid, involved_api_group, involved_kind, involved_namespace, involved_name, type, reason, message,
		  first_seen_at, last_seen_at, count, reporting_controller, reporting_instance, seq, deleted_at)
		SELECT uid, name, involved_uid, involved_api_group, involved_kind, involved_namespace, involved_name, type, reason, message,
		       first_seen_at, last_seen_at, count, reporting_controller, reporting_instance, ?1, ?2
		FROM events WHERE ` + where)
}

// deletedEventsCountLimit deletes the oldest ?2 of the deleted events where selects past the
// newest ?1, by seq, uid breaking a tie: a prune records its events at one seq. Each batch finds
// its cutoff in its own statement, as the deleted objects' count limit does.
func deletedEventsCountLimit(where string) sqlstmt.Statement {
	return sqlstmt.OnWriter(`
		DELETE FROM deleted_events WHERE uid IN (
		  SELECT uid FROM deleted_events
		  WHERE ` + where + ` AND (seq, uid) <= (
		    SELECT seq, uid FROM deleted_events WHERE ` + where + `
		    ORDER BY seq DESC, uid DESC LIMIT 1 OFFSET ?1)
		  ORDER BY seq, uid LIMIT ?2)`)
}

// historyAgeLimit deletes the oldest ?4 rows of table older than ?1 but the newest of each
// history, a history being the rows that share key, and returns each one's at and rowid. It
// starts after (?2, ?3) in (at, rowid) order: the newest rows it keeps sit at the front of the
// at index, and a batch that starts from the oldest row scans every one again.
func historyAgeLimit(table string, key ...string) sqlstmt.Statement {
	return sqlstmt.OnWriter(`
		DELETE FROM ` + table + ` WHERE rowid IN (
		  SELECT h.rowid FROM ` + table + ` AS h
		  WHERE h.at < ?1 AND (h.at, h.rowid) > (?2, ?3)
		    AND EXISTS (SELECT 1 FROM ` + table + ` n
		                WHERE ` + sameKey(key) + ` AND n.seq > h.seq)
		  ORDER BY h.at, h.rowid LIMIT ?4)
		RETURNING at, rowid`)
}

// historyEndLimit deletes every row of each history of table whose newest row, by seq,
// records that the thing went away and is older than ?1. gone is that test on h. Such a
// history says what no rows say, and a resource that names a new condition type per
// operation would otherwise keep one per operation for its life. The newest row decides
// alone: a clock set back can give it the smaller at.
func historyEndLimit(table, gone string, key ...string) sqlstmt.Statement {
	columns := strings.Join(key, ", ")
	return sqlstmt.OnWriter(`
		DELETE FROM ` + table + ` WHERE (` + columns + `) IN (
		  SELECT ` + columns + ` FROM ` + table + ` AS h
		  WHERE h.at < ?1 AND ` + gone + `
		    AND NOT EXISTS (SELECT 1 FROM ` + table + ` n
		                    WHERE ` + sameKey(key) + ` AND n.seq > h.seq))`)
}

// sameKey is the condition that rows n and h share key.
func sameKey(key []string) string {
	same := make([]string, len(key))
	for i, column := range key {
		same[i] = "n." + column + " = h." + column
	}
	return strings.Join(same, " AND ")
}

// historyRowLimit trims at most ?2 histories of table longer than ?1 rows to their newest ?1,
// and returns the key of each row it takes. It takes the first histories in key order after
// ?3, a JSON array of a key, or NULL to start from the first: each statement counts the
// histories off the covering index, and one that started from the first would count every
// history the run already trimmed again. It numbers only the rows of the histories it takes:
// numbering every row sorts the whole table.
func historyRowLimit(table string, key ...string) sqlstmt.Statement {
	cols := strings.Join(key, ", ")
	resume := make([]string, len(key))
	for i := range key {
		resume[i] = "coalesce(?3 ->> " + strconv.Itoa(i) + ", '')"
	}
	return sqlstmt.OnWriter(`
		DELETE FROM ` + table + ` WHERE rowid IN (
		  SELECT rowid FROM (
		    SELECT rowid, row_number() OVER (PARTITION BY ` + cols + ` ORDER BY seq DESC) AS n
		    FROM ` + table + `
		    WHERE (` + cols + `) IN (
		      SELECT ` + cols + ` FROM ` + table + `
		      WHERE (` + cols + `) > (` + strings.Join(resume, ", ") + `)
		      GROUP BY ` + cols + ` HAVING count(*) > ?1 ORDER BY ` + cols + ` LIMIT ?2))
		  WHERE n > ?1)
		RETURNING ` + cols)
}

// The column lists the identity reads share, in the order scanObjects and scanEvents scan.
const (
	objectColumns = `uid, api_version, kind, namespace, name, resource_version, created_at, write_seq,
		COALESCE(status_label, ''), COALESCE(status_verdict, ''), COALESCE(status_first_seen_at, 0),
		COALESCE(status_cluster_at, 0)`
	eventColumns = `uid,
	       COALESCE(type, ''), COALESCE(reason, ''), COALESCE(message, ''),
	       COALESCE(count, 0), COALESCE(first_seen_at, 0), COALESCE(last_seen_at, 0),
	       COALESCE(involved_uid, ''), involved_api_group, COALESCE(involved_kind, ''), COALESCE(involved_namespace, ''),
	       COALESCE(involved_name, ''),
	       COALESCE(name, ''), COALESCE(reporting_controller, ''), COALESCE(reporting_instance, '')`
)

// stmts issues the file's prepared statements: a delta writes straight on the writer, a
// relist page inside its transaction, a read that pairs rows with a position inside one on
// the reader, and one helper serves all three.
type stmts = sqlstmt.Stmts[stmtID]

// execAffected runs a write and returns how many rows it changed.
func execAffected(ctx context.Context, st stmts, id stmtID, args ...any) (int64, error) {
	res, err := st.Exec(ctx, id, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
