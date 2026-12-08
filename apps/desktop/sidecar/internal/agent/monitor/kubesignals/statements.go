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

package kubesignals

import (
	"strconv"
	"time"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/cluster"
)

// The statements of one reading. Every table is named main.: the own-query
// connection carries KubeQuery's TEMP views, and a bare objects or containers
// would read the view. Each read of objects by kind names its index, so a plan
// that cannot use it fails to prepare.
//
// A signal reports an object only under the status verdict the cache's status
// reader gave it: failing for a crash loop, an image pull and a Node, pending or
// failing for a Pending Pod neither being deleted nor recovering and for a
// workload. The verdict gates; the signal's own predicate names the failure. The
// two catch-alls report the rest of the failing, and the pending, objects of the
// kinds each covers, skipping every one whose owner chain reaches what another
// signal of the same reading reports. A Pod running a crash loop's retry is the
// crash loop's, whose incident stays open until the retry has recovered.

// The bounds of one statement's answer. An answer cut at either reports More, and
// its signals read truncated.
const (
	maxRows  = 50_000
	maxBytes = 16 << 20
)

// The verdicts and status labels the statements match, as SQL strings. Each is the
// cluster package's, which is the store's, so a renamed verdict or label changes the
// SQL with it.
const (
	sqlFailing     = `'` + string(cluster.ClusterCachedDataObjectStatusVerdictFailing) + `'`
	sqlPending     = `'` + string(cluster.ClusterCachedDataObjectStatusVerdictPending) + `'`
	sqlTerminating = `'` + cluster.ClusterCachedDataObjectStatusLabelTerminating + `'`
	// sqlRecovering is a container's labels of a crash loop's retry, which a Pod's
	// carry behind the init prefix when the container is an init container's.
	sqlRecovering = `'` + cluster.ClusterCachedDataObjectStatusLabelRecoveringStarting + `', '` +
		cluster.ClusterCachedDataObjectStatusLabelRecoveringRunning + `'`
	sqlInitRecovering = `'` +
		cluster.ClusterCachedDataObjectStatusLabelInitPrefix + cluster.ClusterCachedDataObjectStatusLabelRecoveringStarting + `', '` +
		cluster.ClusterCachedDataObjectStatusLabelInitPrefix + cluster.ClusterCachedDataObjectStatusLabelRecoveringRunning + `'`
	sqlRecoveringRunning = `'` + cluster.ClusterCachedDataObjectStatusLabelRecoveringRunning + `'`
)

// The container reasons of the two container signals.
const (
	crashLoopReasons = `'CrashLoopBackOff'`
	imagePullReasons = `'ImagePullBackOff', 'ErrImagePull'`
	heldReasons      = crashLoopReasons + `, ` + imagePullReasons
)

// pendingCandidates is the Pending Pods judged pending or failing, neither being
// deleted nor of recoveringPods, none of whose containers waits for a container
// signal. A Pod being deleted is ending: the status reader labels it Terminating
// and judges it pending, which the verdict alone would let through.
var pendingCandidates = `SELECT p.uid, p.name, p.node_name
  FROM main.objects p INDEXED BY objects_kind_phase
  WHERE p.api_version = 'v1' AND p.kind = 'Pod' AND p.phase = 'Pending'
    AND p.status_verdict IN (` + sqlPending + `, ` + sqlFailing + `) AND p.status_label IS NOT ` + sqlTerminating + `
    AND p.uid NOT IN (` + recoveringPods + `)
    AND NOT EXISTS (SELECT 1 FROM main.containers c
      WHERE c.pod_uid = p.uid AND c.state = 'waiting' AND c.reason IN (` + heldReasons + `))`

// candidatesCTE names the pending candidates candidates, materialized so a
// statement that reads them twice finds them once.
var candidatesCTE = `candidates AS MATERIALIZED (` + pendingCandidates + `),
`

// ownerWalk climbs from each row of hits(pod_uid), a Pod or, for the failing
// signal, any object, to its last controller the cache holds, at most 8 owners
// up; an object with no controller is its own. It ends in tops(pod_uid, uid,
// depth).
const ownerWalk = `,
chain(pod_uid, uid, depth) AS (
  SELECT DISTINCT pod_uid, pod_uid, 0 FROM hits
  UNION ALL
  SELECT c.pod_uid, r.owner_uid, c.depth + 1
  FROM chain c
  JOIN main.owner_refs r ON r.child_uid = c.uid AND r.is_controller = 1
  JOIN main.objects o ON o.uid = r.owner_uid
  WHERE c.depth < 8
),
tops AS MATERIALIZED (
  SELECT pod_uid, uid, max(depth) AS depth FROM chain GROUP BY pod_uid
)`

// podSignal is a Pod signal's statement over hits, after the CTEs in ctes: one
// row per hit, its subject first, ordered so a subject's first row is its first
// Pod by name.
func podSignal(ctes, hits, columns string) string {
	return `WITH RECURSIVE ` + ctes + `hits AS MATERIALIZED (` + hits + `)` + ownerWalk + `
SELECT s.api_version, s.kind, s.namespace, s.name, h.pod_uid, ` + columns + `
FROM hits h JOIN tops t ON t.pod_uid = h.pod_uid JOIN main.objects s ON s.uid = t.uid
ORDER BY s.api_version, s.kind, s.namespace, s.name, h.pod_name, h.is_init DESC, h.position`
}

// containerHits is the containers of failing Pods waiting for one of reasons,
// read from main.containers and objects' columns alone: no body is decompressed
// for them. The verdict's index confines the read to failing Pods.
func containerHits(reasons string) string {
	return `SELECT p.uid AS pod_uid, p.name AS pod_name, p.node_name, c.is_init, c.position, c.name AS container,
    c.image, c.restart_count, c.reason, c.last_reason, c.last_exit_code
  FROM main.objects p INDEXED BY objects_kind_verdict
  JOIN main.containers c ON c.pod_uid = p.uid
  WHERE p.api_version = 'v1' AND p.kind = 'Pod' AND p.status_verdict = ` + sqlFailing + `
    AND c.state = 'waiting' AND c.reason IN (` + reasons + `)`
}

// shortWorkloads is the workloads short of ready replicas that the workload
// signals judge, of objects o.
const shortWorkloads = `o.api_version = 'apps/v1' AND o.kind IN ('Deployment', 'StatefulSet', 'DaemonSet')
    AND o.ready_count < o.total_count AND o.status_verdict IN (` + sqlFailing + `, ` + sqlPending + `)`

// notReadyNodes is the Nodes node_not_ready reports, of objects o.
const notReadyNodes = `o.api_version = 'v1' AND o.kind = 'Node' AND o.ready_count = 0 AND o.status_verdict = ` + sqlFailing

// crashLoopRun is the longest run of a restarted container that leaves its next retry a
// crash loop's: the kubelet keeps a container's back-off for as long after a restart.
const crashLoopRun = 10 * time.Minute

// retryPods is the Pods whose status is a crash loop's retry, between two of its
// back-offs: each is a recovery of the crash loop, which keeps its incident
// open. A retry is a crash loop's when its container runs and reads as
// recovering, has restarted at least twice, and ran less than crashLoopRun the
// run before: the kubelet restarts a first crash at once, so a Pod that
// restarted once is any other Pod that is not ready. A run missing its start or
// finish is not known to be short. A container's label carries no `Init:`,
// which is the Pod's, and a waiting or terminated container's is its reason,
// which may read the same. The Pod labels confine it to a Pod whose status is
// the retry's: one that reads another container's failure stays visible to the
// other signals.
var retryPods = `SELECT p.uid FROM main.objects p INDEXED BY objects_kind_verdict
  WHERE p.api_version = 'v1' AND p.kind = 'Pod' AND p.status_verdict IN (` + sqlFailing + `, ` + sqlPending + `)
    AND p.status_label IN (` + sqlRecovering + `, ` + sqlInitRecovering + `)
    AND EXISTS (SELECT 1 FROM main.containers c WHERE c.pod_uid = p.uid
      AND c.state = 'running' AND c.status_label IN (` + sqlRecovering + `)
      AND c.restart_count >= 2
      AND c.last_finished_at - c.last_started_at < ` + strconv.FormatInt(crashLoopRun.Milliseconds(), 10) + `)`

// recoveringPods is the retryPods that are the crash loop's alone, which no
// other signal reports: all but one reading `Recovering · Running`, a regular
// container's proven retry, whose Pod is ready. An init container's Pod stays
// Pending through `Init:Recovering · Running` too.
var recoveringPods = retryPods + ` AND p.status_label <> ` + sqlRecoveringRunning

// heldPods is the Pods a Pod signal judged in this reading reports, after
// candidatesCTE: a failing Pod waiting for a container signal, a pending
// candidate, and a recovering Pod, which is the crash loop's. crashLoop,
// imagePull and podPending are the parameters that say whether crash_loop,
// image_pull and pod_pending are judged; what one left unknown reports nothing,
// so it holds nothing.
func heldPods(crashLoop, imagePull, podPending string) string {
	return `SELECT pod_uid FROM (` + containerHits(crashLoopReasons) + `) WHERE ` + crashLoop + `
  UNION
  SELECT pod_uid FROM (` + containerHits(imagePullReasons) + `) WHERE ` + imagePull + `
  UNION
  SELECT uid FROM candidates WHERE ` + podPending + `
  UNION
  ` + recoveringPods + ` AND ` + crashLoop
}

var (
	// stmtCrashLoop answers a crashLoopRow per hit. A recovering row is a Pod of
	// retryPods and carries nothing more: the crash loop's, but not a sighting
	// of it.
	stmtCrashLoop = podSignal("", `SELECT *, 0 AS recovering FROM (`+containerHits(crashLoopReasons)+`)
  UNION ALL
  SELECT uid, name, node_name, 0, 0, NULL, NULL, NULL, NULL, NULL, NULL, 1 FROM main.objects
  WHERE uid IN (`+retryPods+`)`,
		`h.pod_name, h.node_name, h.container, h.image, h.restart_count, h.last_reason, h.last_exit_code, h.recovering`)
	// stmtImagePull answers an imagePullRow per hit.
	stmtImagePull = podSignal("", containerHits(imagePullReasons),
		`h.pod_name, h.node_name, h.container, h.image, h.reason`)
	// stmtPodPending answers a podPendingRow per hit. The reason is the
	// PodScheduled condition's; else the first container reason in the spec's
	// order that is no clean exit, an init container's prefixed as kubectl
	// prefixes it; else Pending. A body is decompressed for a candidate alone,
	// once, for the condition's message, which the cache keeps nowhere else:
	// SQLite would otherwise flatten the bodies into each use of b.
	stmtPodPending = podSignal(candidatesCTE+`bodies AS MATERIALIZED (
  SELECT c.uid, c.name, c.node_name, body(o.raw_json) AS b
  FROM candidates c JOIN main.objects o ON o.uid = c.uid
),
`, `SELECT uid AS pod_uid, name AS pod_name, node_name, 0 AS is_init, 0 AS position,
    c.value ->> '$.reason' AS scheduled_reason, c.value ->> '$.message' AS scheduled_message,
    (SELECT CASE k.is_init WHEN 1 THEN '`+cluster.ClusterCachedDataObjectStatusLabelInitPrefix+`' ELSE '' END || k.reason FROM main.containers k
      WHERE k.pod_uid = bodies.uid AND coalesce(k.reason, '') NOT IN ('', 'Completed')
      ORDER BY k.is_init DESC, k.position LIMIT 1) AS container_reason
  FROM bodies LEFT JOIN json_each(bodies.b, '$.status.conditions') c
    ON c.value ->> '$.type' = 'PodScheduled' AND c.value ->> '$.status' <> 'True'`,
		`h.pod_name, h.node_name, coalesce(h.scheduled_reason, h.container_reason, 'Pending'), h.scheduled_message`)
	// stmtNodeNotReady answers a nodeRow per Node.
	stmtNodeNotReady = `WITH nodes AS MATERIALIZED (
  SELECT o.name, body(o.raw_json) AS b
  FROM main.objects o INDEXED BY objects_kind_verdict
  WHERE ` + notReadyNodes + `
)
SELECT name, c.value ->> '$.status', c.value ->> '$.reason', c.value ->> '$.message'
FROM nodes LEFT JOIN json_each(nodes.b, '$.status.conditions') c ON c.value ->> '$.type' = 'Ready'
ORDER BY name`
	// stmtWorkloads answers a workloadRow per Deployment, StatefulSet and
	// DaemonSet short of ready replicas none of whose Pods, its hits, holds a Pod
	// signal judged in this reading. ?1 to ?3 say whether crash_loop, image_pull
	// and pod_pending are judged. A workload anywhere in a held Pod's chain is
	// left out, not its top alone, since a custom resource may control the
	// workload.
	stmtWorkloads = `WITH RECURSIVE ` + candidatesCTE + `hits AS MATERIALIZED (` + heldPods("?1", "?2", "?3") + `)` + ownerWalk + `,
short AS MATERIALIZED (
  SELECT o.uid, o.kind, o.namespace, o.name, o.generation, o.ready_count, o.total_count, body(o.raw_json) AS b
  FROM main.objects o INDEXED BY objects_kind_verdict
  WHERE ` + shortWorkloads + `
    AND o.uid NOT IN (SELECT uid FROM chain)
)
SELECT kind, namespace, name, ready_count, total_count,
  CASE kind WHEN 'DaemonSet' THEN b ->> '$.status.updatedNumberScheduled' ELSE b ->> '$.status.updatedReplicas' END,
  coalesce(b ->> '$.status.observedGeneration', 0) < generation
  OR (coalesce(b ->> '$.spec.updateStrategy.type', '') <> 'OnDelete' AND CASE kind
    WHEN 'Deployment' THEN coalesce(b ->> '$.status.replicas', 0) > coalesce(b ->> '$.status.updatedReplicas', 0)
    WHEN 'StatefulSet' THEN coalesce(b ->> '$.status.updateRevision', '') <> coalesce(b ->> '$.status.currentRevision', '')
      AND coalesce(b ->> '$.status.updatedReplicas', 0)
        < coalesce(b ->> '$.spec.replicas', 1) - coalesce(b ->> '$.spec.updateStrategy.rollingUpdate.partition', 0)
    ELSE coalesce(b ->> '$.status.updatedNumberScheduled', 0) < coalesce(b ->> '$.status.currentNumberScheduled', 0)
  END)
FROM short
ORDER BY kind, namespace, name`
	// stmtFailing is the failing signal's catch-all: each failing object of a
	// covered kind. A finished failure, a Failed Pod or Job, counts only while the
	// cache first saw it failing at or after ?2, in the cache's milliseconds.
	//
	// A Failed Pod a batch Job controls is a try of the Job's, which reports its
	// own failure. The Pod's reference tells it, so the cache need not hold the
	// Job.
	stmtFailing = catchAll(sqlFailing, `NOT (o.status_first_seen_at < ?2
    AND (o.api_version = 'v1' AND o.kind = 'Pod' AND o.phase = 'Failed'
      OR o.api_version = 'batch/v1' AND o.kind = 'Job' AND o.status_label = 'Failed'))
    AND NOT (o.api_version = 'v1' AND o.kind = 'Pod' AND o.phase = 'Failed' AND EXISTS (
      SELECT 1 FROM main.owner_refs r
      WHERE r.child_uid = o.uid AND r.is_controller = 1
        AND r.owner_api_group = 'batch' AND r.owner_kind = 'Job'))`)
	// stmtPending is the pending signal's catch-all: each pending object of a
	// covered kind that the cache first saw pending at or before ?2, in the cache's
	// milliseconds. One being deleted counts only once the cache first saw it
	// deleting at or before ?2 too, whatever its label: its first sight as pending
	// runs on from the pending status it was deleted in.
	//
	// A Pod counts only while it is being deleted: the Pod signals and the crash
	// loop's retry own its other pending states. A Pod on a Node node_not_ready
	// reports is the Node's, while ?7 says that signal is judged. An unscheduled
	// Pod's node_name is NULL, and NULL IN a list that is not empty is NULL, which
	// would drop the Pod.
	//
	// A Pending claim is left out: one whose storage class binds on first use
	// waits, by design, for a Pod that may never come, and a Pod waiting for its
	// claim is pod_pending's.
	stmtPending = catchAll(sqlPending, `o.status_first_seen_at <= ?2
    AND (o.deletion_first_seen_at <= ?2
      OR o.deletion_first_seen_at IS NULL AND o.status_label IS NOT `+sqlTerminating+`)
    AND NOT (o.api_version = 'v1' AND o.kind = 'Pod' AND (o.status_label IS NOT `+sqlTerminating+`
      OR ?7 AND o.node_name IS NOT NULL
        AND o.node_name IN (SELECT o.name FROM main.objects o INDEXED BY objects_kind_verdict WHERE `+notReadyNodes+`)))
    AND NOT (o.api_version = 'v1' AND o.kind = 'PersistentVolumeClaim' AND o.status_label = 'Pending')`)
)

// The rows the statements answer. Each scan names its row's columns in the
// order the statement selects them, and nothing else reads a cell by its place.

// scanRows is each row of an answer, scanned.
func scanRows[R any](rows [][]any, scan func([]any) R) []R {
	out := make([]R, 0, len(rows))
	for _, r := range rows {
		out = append(out, scan(r))
	}
	return out
}

// objectRef is an object by its apiVersion, kind, namespace and name.
type objectRef struct {
	apiVersion, kind, namespace, name string
}

// subjectRow opens each row of a Pod signal or a catch-all: the subject it
// reports, then the uid of the object under it that holds the signal.
type subjectRow struct {
	subject   objectRef
	objectUID string
}

func scanSubject(r []any) subjectRow {
	return subjectRow{
		subject:   objectRef{apiVersion: text(r[0]), kind: text(r[1]), namespace: text(r[2]), name: text(r[3])},
		objectUID: text(r[4]),
	}
}

// head is the row's opening columns. Each row that embeds a subjectRow
// promotes it.
func (r subjectRow) head() subjectRow { return r }

// crashLoopRow is a row of stmtCrashLoop.
type crashLoopRow struct {
	subjectRow
	pod, node, container, image, restarts, lastReason, lastExitCode string
	recovering                                                      bool
}

func scanCrashLoop(r []any) crashLoopRow {
	return crashLoopRow{
		subjectRow: scanSubject(r),
		pod:        text(r[5]), node: text(r[6]), container: text(r[7]), image: text(r[8]),
		restarts: text(r[9]), lastReason: text(r[10]), lastExitCode: text(r[11]),
		recovering: cluster.CellInteger(r[12]) != 0,
	}
}

func (r crashLoopRow) detail() map[string]string {
	return details("pod", r.pod, "node", r.node, "container", r.container, "image", r.image,
		"restarts", r.restarts, "lastReason", r.lastReason, "lastExitCode", r.lastExitCode)
}

// imagePullRow is a row of stmtImagePull.
type imagePullRow struct {
	subjectRow
	pod, node, container, image, reason string
}

func scanImagePull(r []any) imagePullRow {
	return imagePullRow{
		subjectRow: scanSubject(r),
		pod:        text(r[5]), node: text(r[6]), container: text(r[7]), image: text(r[8]), reason: text(r[9]),
	}
}

func (r imagePullRow) detail() map[string]string {
	return details("pod", r.pod, "node", r.node, "container", r.container, "image", r.image, "reason", r.reason)
}

// podPendingRow is a row of stmtPodPending.
type podPendingRow struct {
	subjectRow
	pod, node, reason, message string
}

func scanPodPending(r []any) podPendingRow {
	return podPendingRow{subjectRow: scanSubject(r), pod: text(r[5]), node: text(r[6]), reason: text(r[7]), message: text(r[8])}
}

func (r podPendingRow) detail() map[string]string {
	return details("pod", r.pod, "node", r.node, "reason", r.reason, "message", r.message)
}

// nodeRow is a row of stmtNodeNotReady: a Node and its Ready condition.
type nodeRow struct {
	name, status, reason, message string
}

func scanNode(r []any) nodeRow {
	return nodeRow{name: text(r[0]), status: text(r[1]), reason: text(r[2]), message: text(r[3])}
}

// workloadRow is a row of stmtWorkloads.
type workloadRow struct {
	kind, namespace, name   string
	ready, desired, updated string
	rolling                 bool
}

func scanWorkload(r []any) workloadRow {
	return workloadRow{
		kind: text(r[0]), namespace: text(r[1]), name: text(r[2]),
		ready: text(r[3]), desired: text(r[4]), updated: text(r[5]),
		rolling: cluster.CellInteger(r[6]) != 0,
	}
}

// catchAllRow is a row of a catchAll statement: the object's kind, namespace
// and name, and its status label.
type catchAllRow struct {
	subjectRow
	kind, namespace, name, reason string
}

func scanCatchAll(r []any) catchAllRow {
	return catchAllRow{subjectRow: scanSubject(r), kind: text(r[5]), namespace: text(r[6]), name: text(r[7]), reason: text(r[8])}
}

func (r catchAllRow) detail() map[string]string {
	return details("kind", r.kind, "namespace", r.namespace, "name", r.name, "reason", r.reason)
}

// catchAll is a catch-all signal's statement: each object under verdict, an SQL
// string, that where keeps, of a kind ?1 lists, a JSON array of [apiVersion,
// kind] pairs. It answers a catchAllRow per object, ordered so a subject's
// first row is its object nearest the subject.
//
// An object is skipped when its chain, itself included, reaches what another
// signal of this reading reports: a Pod a Pod signal reports and its subject, a
// short workload, a Node not ready. ?3 to ?7 say whether crash_loop, image_pull,
// pod_pending, the workload signals and node_not_ready are judged; what one left
// unknown reports nothing, so it skips nothing. A short workload stmtWorkloads
// leaves out is in a held Pod's chain under the same arguments, so whatever
// reaches it reaches that Pod's subject too.
func catchAll(verdict, where string) string {
	return `WITH RECURSIVE ` + candidatesCTE + `held AS MATERIALIZED (` + heldPods("?3", "?4", "?5") + `),
covered(api_version, kind) AS (SELECT value ->> 0, value ->> 1 FROM json_each(?1)),
flagged AS MATERIALIZED (
  SELECT o.uid, o.kind, o.namespace, o.name, o.status_label
  FROM covered k JOIN main.objects o INDEXED BY objects_kind_verdict
    ON o.api_version = k.api_version AND o.kind = k.kind AND o.status_verdict = ` + verdict + `
  WHERE ` + where + `
),
hits AS MATERIALIZED (SELECT pod_uid FROM held UNION SELECT uid FROM flagged)` + ownerWalk + `,
reported AS MATERIALIZED (
  SELECT t.uid FROM held h JOIN tops t ON t.pod_uid = h.pod_uid
  UNION
  SELECT o.uid FROM main.objects o INDEXED BY objects_kind_verdict WHERE ` + shortWorkloads + ` AND ?6
  UNION
  SELECT o.uid FROM main.objects o INDEXED BY objects_kind_verdict WHERE ` + notReadyNodes + ` AND ?7
)
SELECT s.api_version, s.kind, s.namespace, s.name, f.uid, f.kind, f.namespace, f.name, f.status_label
FROM flagged f JOIN tops t ON t.pod_uid = f.uid JOIN main.objects s ON s.uid = t.uid
WHERE NOT EXISTS (SELECT 1 FROM chain c WHERE c.pod_uid = f.uid AND c.uid IN (SELECT uid FROM reported))
ORDER BY s.api_version, s.kind, s.namespace, s.name, t.depth, f.kind, f.namespace, f.name`
}
