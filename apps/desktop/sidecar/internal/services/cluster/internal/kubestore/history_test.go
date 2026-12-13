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

package kubestore

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/watch"
)

// phaseHistory is uid's phase history in order, a NULL phase one that went away.
func phaseHistory(t *testing.T, s *Store, uid string) [][]any {
	t.Helper()
	return rowsOf(t, s, `SELECT phase FROM phase_history WHERE object_uid = ? ORDER BY seq`, uid)
}

// podInPhase is pod uid at resourceVersion rv in phase, or with no phase when it is empty.
func podInPhase(uid, rv, phase string) *unstructured.Unstructured {
	u := pod(uid, "api-0", rv)
	if phase == "" {
		unstructured.RemoveNestedField(u.Object, "status", "phase")
	} else {
		u.Object["status"].(map[string]any)["phase"] = phase
	}
	return u
}

func TestThePhaseFirstSeenAddsARow(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, podKind, podInPhase("uid-1", "1", "Running"))

	assert.Equal(t, [][]any{{"Running"}}, phaseHistory(t, s, "uid-1"))
}

func TestAChangedPhaseAddsARow(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, podKind, podInPhase("uid-1", "1", "Pending"), podInPhase("uid-1", "2", "Running"))

	assert.Equal(t, [][]any{
		{"Pending"},
		{"Running"},
	}, phaseHistory(t, s, "uid-1"))
}

// A relist rewrites every object, so a rewrite that changes nothing must add nothing.
func TestARewriteOfTheSamePhaseAddsNoRow(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	applyAll(t, s, podKind, podInPhase("uid-1", "1", "Running"), podInPhase("uid-1", "2", "Running"))
	session := beginReplace(t, s, podKind)
	require.NoError(t, session.WritePage(ctx, []*unstructured.Unstructured{podInPhase("uid-1", "2", "Running")}))
	_, err := session.Commit(ctx, "2")
	require.NoError(t, err)

	assert.Len(t, phaseHistory(t, s, "uid-1"), 1)
}

// A phase that goes away is a row of its own, with no phase, and its return is another.
func TestAPhaseThatGoesAwayIsARowWithNoPhase(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, podKind,
		podInPhase("uid-1", "1", "Running"), podInPhase("uid-1", "2", ""), podInPhase("uid-1", "3", "Running"))

	assert.Equal(t, [][]any{
		{"Running"},
		{nil},
		{"Running"},
	}, phaseHistory(t, s, "uid-1"))
}

func TestAnObjectWithNoPhaseHasNoPhaseHistory(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, podKind, podInPhase("uid-1", "1", ""), podInPhase("uid-1", "2", ""))

	assert.Empty(t, phaseHistory(t, s, "uid-1"))
}

// Each write takes the next seq, so two changes to one history come back in the order they
// were written, whatever the clock read.
func TestEachHistoryOrdersItsRowsByTheirWrites(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	openFileOf(t, s).now = func() int64 { return 1000 }
	first := podWithStatuses("uid-1", "1", ctr{name: "app", status: waiting("ContainerCreating", 0)})
	first.Object["status"].(map[string]any)["phase"] = "Pending"
	first.Object["status"].(map[string]any)["conditions"] = []any{ready("False", "")}
	second := podWithStatuses("uid-1", "2", ctr{name: "app", status: running(true, 0)})
	second.Object["status"].(map[string]any)["conditions"] = []any{ready("True", "")}
	applyAll(t, s, podKind, first, second)

	for table, query := range map[string]string{
		"phase_history":            `SELECT seq, phase FROM phase_history ORDER BY seq`,
		"condition_history":        `SELECT seq, status FROM condition_history ORDER BY seq`,
		"container_status_history": `SELECT seq, state FROM container_status_history ORDER BY seq`,
	} {
		rows := rowsOf(t, s, query)
		require.Len(t, rows, 2, table)
		assert.Less(t, rows[0][0].(int64), rows[1][0].(int64), table)
		assert.Equal(t, map[string][]any{
			"phase_history":            {"Pending", "Running"},
			"condition_history":        {"False", "True"},
			"container_status_history": {"waiting", "running"},
		}[table], column(rows, 1), table)
	}
}

// historyColumns names each history table by the column that holds the object's uid.
var historyColumns = map[string]string{
	"phase_history":            "object_uid",
	"condition_history":        "object_uid",
	"container_status_history": "pod_uid",
	"spec_changes":             "object_uid",
}

// linkColumns names each link table's uid column, for rowsByTable.
var linkColumns = map[string]string{
	"labels": "object_uid", "refs": "object_uid", "selectors": "object_uid", "selector_terms": "object_uid", "owner_refs": "child_uid",
}

// rowsByTable counts uid's rows in each table of tables, which names each by its uid column.
func rowsByTable(t *testing.T, s *Store, tables map[string]string, uid string) map[string]int {
	t.Helper()
	out := map[string]int{}
	for table, column := range tables {
		out[table] = countRows(t, s, `SELECT COUNT(*) FROM `+table+` WHERE `+column+` = ?`, uid)
	}
	return out
}

// requireHistoryReachable fails unless every history row's uid is a live object's or a
// deleted one's: a row of neither is one no query can name.
func requireHistoryReachable(t *testing.T, s *Store) {
	t.Helper()
	for table, column := range historyColumns {
		require.Zero(t, countRows(t, s, `SELECT COUNT(*) FROM `+table+` h WHERE NOT EXISTS (
			SELECT 1 FROM objects o WHERE o.uid = h.`+column+`) AND NOT EXISTS (
			SELECT 1 FROM deleted_objects d WHERE d.uid = h.`+column+`)`), table)
	}
}

// A delete and the relist prune keep the object's history and take its current state: its
// labels, containers, conditions, references and owner edges.
func TestADeletedObjectKeepsItsHistory(t *testing.T) {
	t.Parallel()

	currentTables := map[string]string{"containers": "pod_uid", "conditions": "object_uid"}
	// A Pod has no selector.
	podLinks := map[string]string{"labels": "object_uid", "refs": "object_uid", "owner_refs": "child_uid"}
	for name, remove := range map[string]func(t *testing.T, s *Store){
		"delete": func(t *testing.T, s *Store) {
			require.NoError(t, s.ApplyChange(context.Background(), podKind, watch.Deleted, templatePod("v1", "gone")))
		},
		"prune": func(t *testing.T, s *Store) { relist(t, s, podKind) },
	} {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t)
			applyAll(t, s, podKind, templatePod("v1", "gone"))
			history := rowsByTable(t, s, historyColumns, "gone")
			links := rowsByTable(t, s, podLinks, "gone")
			for table, n := range rowsByTable(t, s, currentTables, "gone") {
				require.NotZero(t, n, table)
			}
			for table, n := range links {
				require.NotZero(t, n, table)
			}

			remove(t, s)

			assert.Equal(t, history, rowsByTable(t, s, historyColumns, "gone"))
			assert.Equal(t, links, rowsByTable(t, s, podLinks, "gone"), "a deleted object keeps its links")
			for table, n := range rowsByTable(t, s, currentTables, "gone") {
				assert.Zero(t, n, table)
			}
			requireHistoryReachable(t, s)
		})
	}
}

// conditionHistory is the history of uid's condition conditionType in order: status,
// reason, removed.
func conditionHistory(t *testing.T, s *Store, uid, conditionType string) [][]any {
	t.Helper()
	return rowsOf(t, s, `SELECT status, reason, is_removed FROM condition_history
		WHERE object_uid = ? AND type = ? ORDER BY seq`, uid, conditionType)
}

// ready is a Ready condition with status and, when set, reason.
func ready(status, reason string) map[string]any {
	c := map[string]any{"type": "Ready", "status": status, "lastTransitionTime": "2026-09-27T10:00:00Z"}
	if reason != "" {
		c["reason"] = reason
	}
	return c
}

func TestEachConditionFirstSeenAddsARow(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, backupKind, backup("uid-1", "1", ready("True", ""), map[string]any{"type": "Synced"}))

	assert.Equal(t, [][]any{{"True", nil, int64(0)}}, conditionHistory(t, s, "uid-1", "Ready"))
	assert.Equal(t, [][]any{{nil, nil, int64(0)}}, conditionHistory(t, s, "uid-1", "Synced"),
		"a condition with no status is present")
}

// A change of status or of reason alone adds a row; a change of the time alone does not,
// since Kubernetes moves it on a status change only.
func TestAConditionsStatusOrReasonChangeAddsARow(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	moved := ready("False", "Unreachable")
	moved["lastTransitionTime"] = "2026-09-27T12:00:00Z"
	applyAll(t, s, backupKind,
		backup("uid-1", "1", ready("True", "")),
		backup("uid-1", "2", ready("False", "Unhealthy")),
		backup("uid-1", "3", ready("False", "Unreachable")),
		backup("uid-1", "4", moved))

	assert.Equal(t, [][]any{
		{"True", nil, int64(0)},
		{"False", "Unhealthy", int64(0)},
		{"False", "Unreachable", int64(0)},
	}, conditionHistory(t, s, "uid-1", "Ready"))
}

func TestARewriteOfTheSameConditionsAddsNoRow(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, backupKind, backup("uid-1", "1", ready("True", "")), backup("uid-1", "2", ready("True", "")))

	assert.Len(t, conditionHistory(t, s, "uid-1", "Ready"), 1)
}

func TestARemovedConditionIsMarkedAndItsReturnIsNot(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, backupKind,
		backup("uid-1", "1", ready("True", "")), backup("uid-1", "2"), backup("uid-1", "3", ready("True", "")))

	assert.Equal(t, [][]any{
		{"True", nil, int64(0)},
		{nil, nil, int64(1)},
		{"True", nil, int64(0)},
	}, conditionHistory(t, s, "uid-1", "Ready"))
}

// A condition that first appears on an object the cache already holds is a row of its own.
func TestAConditionAddedLaterAddsARow(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, backupKind, backup("uid-1", "1"), backup("uid-1", "2", ready("True", "")))

	assert.Equal(t, [][]any{{"True", nil, int64(0)}}, conditionHistory(t, s, "uid-1", "Ready"))
}

func TestAnObjectWithNoConditionsHasNoConditionHistory(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, backupKind, backup("uid-1", "1"), backup("uid-1", "2"))

	assert.Zero(t, countRows(t, s, `SELECT COUNT(*) FROM condition_history`))
}

// A type listed twice is one condition, its last entry.
func TestARepeatedConditionTypeIsWrittenOnce(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, backupKind, backup("uid-1", "1", ready("False", ""), ready("True", "")))

	assert.Equal(t, [][]any{{"True", nil, int64(0)}}, conditionHistory(t, s, "uid-1", "Ready"))
	assert.Equal(t, 1, countRows(t, s, `SELECT COUNT(*) FROM conditions WHERE object_uid = 'uid-1'`))
}

// A custom resource's boolean status is no status.
func TestABooleanConditionStatusIsStoredAsNone(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, backupKind, backup("uid-1", "1", map[string]any{"type": "Ready", "status": true}))

	assert.Equal(t, [][]any{{nil}}, rowsOf(t, s, `SELECT status FROM conditions WHERE object_uid = 'uid-1'`))
	assert.Equal(t, [][]any{{nil, nil, int64(0)}}, conditionHistory(t, s, "uid-1", "Ready"))
}

// containerHistory is the history of pod uid's container name in order: state, reason,
// exit_code, ready, restart_count, last_reason, last_exit_code.
func containerHistory(t *testing.T, s *Store, uid, name string) [][]any {
	t.Helper()
	return rowsOf(t, s, `SELECT state, reason, exit_code, is_ready, restart_count, last_reason, last_exit_code
		FROM container_status_history WHERE pod_uid = ? AND name = ? ORDER BY seq`, uid, name)
}

// ctr is one container of a Pod: its name, and its status unless status is nil.
type ctr struct {
	name   string
	init   bool
	status map[string]any
}

// podWithStatuses is Pod uid at resourceVersion rv with containers.
func podWithStatuses(uid, rv string, containers ...ctr) *unstructured.Unstructured {
	spec := map[string]any{}
	status := map[string]any{"phase": "Running"}
	for _, c := range containers {
		field, statusField := "containers", "containerStatuses"
		if c.init {
			field, statusField = "initContainers", "initContainerStatuses"
		}
		entry := map[string]any{"image": "app:1"}
		if c.name != "" {
			entry["name"] = c.name
		}
		spec[field] = append(asSlice(spec[field]), entry)
		if c.status != nil {
			c.status["name"] = c.name
			status[statusField] = append(asSlice(status[statusField]), c.status)
		}
	}
	return obj(map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"uid": uid, "name": "api-0", "namespace": "prod", "resourceVersion": rv},
		"spec":     spec, "status": status,
	})
}

// asSlice is v as a slice, or an empty one for nil.
func asSlice(v any) []any {
	s, _ := v.([]any)
	return s
}

// running, waiting and terminated are a container's status in that state, ready or not,
// after restarts, with the previous run ended by last (a reason and an exit code) if set.
func running(ready bool, restarts int64, last ...any) map[string]any {
	return containerStatus(map[string]any{"running": map[string]any{}}, ready, restarts, last)
}

func waiting(reason string, restarts int64, last ...any) map[string]any {
	return containerStatus(map[string]any{"waiting": map[string]any{"reason": reason}}, false, restarts, last)
}

func terminated(reason string, exitCode, restarts int64, last ...any) map[string]any {
	return containerStatus(map[string]any{"terminated": map[string]any{"reason": reason, "exitCode": exitCode}},
		false, restarts, last)
}

func containerStatus(state map[string]any, ready bool, restarts int64, last []any) map[string]any {
	st := map[string]any{"state": state, "ready": ready, "restartCount": restarts}
	if len(last) == 2 {
		st["lastState"] = map[string]any{"terminated": map[string]any{"reason": last[0], "exitCode": last[1]}}
	}
	return st
}

func TestEachContainerFirstSeenAddsARow(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, podKind, podWithStatuses("uid-1", "1", ctr{name: "app", status: running(true, 0)}))

	assert.Equal(t, [][]any{{"running", nil, nil, int64(1), int64(0), nil, nil}},
		containerHistory(t, s, "uid-1", "app"))
}

// The spec's example: killed for its memory, restarted, then held in a crash loop.
func TestACrashLoopIsInTheContainersHistory(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, podKind,
		podWithStatuses("uid-1", "1", ctr{name: "app", status: running(true, 0)}),
		podWithStatuses("uid-1", "2", ctr{name: "app", status: running(true, 1, "OOMKilled", int64(137))}),
		podWithStatuses("uid-1", "3", ctr{name: "app", status: waiting("CrashLoopBackOff", 1, "OOMKilled", int64(137))}),
		podWithStatuses("uid-1", "4", ctr{name: "app", status: waiting("CrashLoopBackOff", 1, "OOMKilled", int64(137))}))

	assert.Equal(t, [][]any{
		{"running", nil, nil, int64(1), int64(0), nil, nil},
		{"running", nil, nil, int64(1), int64(1), "OOMKilled", int64(137)},
		{"waiting", "CrashLoopBackOff", nil, int64(0), int64(1), "OOMKilled", int64(137)},
	}, containerHistory(t, s, "uid-1", "app"))
}

// Restarts the cache missed show as one jump, with the last run's end alone.
func TestARestartCountThatJumpsAddsOneRow(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, podKind,
		podWithStatuses("uid-1", "1", ctr{name: "app", status: running(true, 2, "OOMKilled", int64(137))}),
		podWithStatuses("uid-1", "2", ctr{name: "app", status: running(true, 5, "Error", int64(1))}))

	assert.Equal(t, [][]any{
		{"running", nil, nil, int64(1), int64(2), "OOMKilled", int64(137)},
		{"running", nil, nil, int64(1), int64(5), "Error", int64(1)},
	}, containerHistory(t, s, "uid-1", "app"))
}

// A failing readiness probe leaves a container running; only ready shows it.
func TestAReadinessChangeWhileRunningAddsARow(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, podKind,
		podWithStatuses("uid-1", "1", ctr{name: "app", status: running(true, 0)}),
		podWithStatuses("uid-1", "2", ctr{name: "app", status: running(false, 0)}))

	assert.Equal(t, []any{int64(1), int64(0)}, column(containerHistory(t, s, "uid-1", "app"), 3))
}

// A run that ends and is not restarted, such as a failed Job's, ends on its exit code.
func TestATerminatedContainerEndsOnItsExitCode(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, podKind,
		podWithStatuses("uid-1", "1", ctr{name: "app", status: running(true, 0)}),
		podWithStatuses("uid-1", "2", ctr{name: "app", status: terminated("Error", 2, 0)}))

	history := containerHistory(t, s, "uid-1", "app")
	assert.Equal(t, []any{"terminated", "Error", int64(2), int64(0), int64(0), nil, nil},
		history[len(history)-1])
}

// A container the spec lists is present before it has a status.
func TestAContainerWithNoStatusYetIsPresent(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, podKind, podWithStatuses("uid-1", "1", ctr{name: "app"}))

	assert.Equal(t, [][]any{{nil, nil, nil, nil, nil, nil, nil}},
		containerHistory(t, s, "uid-1", "app"))
}

// A container with no name has no history.
func TestAContainerWithNoNameHasNoHistory(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, podKind, podWithStatuses("uid-1", "1", ctr{}), podWithStatuses("uid-1", "2"))

	assert.Zero(t, countRows(t, s, `SELECT COUNT(*) FROM container_status_history`))
}

// An init container's runs are its own history, under its name.
func TestAnInitContainersFailuresAreItsOwnHistory(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, podKind,
		podWithStatuses("uid-1", "1", ctr{name: "migrate", init: true, status: running(false, 0)}, ctr{name: "app"}),
		podWithStatuses("uid-1", "2", ctr{name: "migrate", init: true, status: waiting("CrashLoopBackOff", 1, "Error", int64(1))}, ctr{name: "app"}))

	assert.Equal(t, []any{"running", "waiting"}, column(containerHistory(t, s, "uid-1", "migrate"), 0))
	assert.Len(t, containerHistory(t, s, "uid-1", "app"), 1)
}

func TestARewriteOfTheSameContainersAddsNoRow(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, podKind,
		podWithStatuses("uid-1", "1", ctr{name: "app", status: running(true, 0)}),
		podWithStatuses("uid-1", "2", ctr{name: "app", status: running(true, 0)}))

	assert.Len(t, containerHistory(t, s, "uid-1", "app"), 1)
}

// Each row records the instance its state describes and the digest it runs, so a restart
// that pulled a new build of the same tag shows where it happened. A waiting container
// describes no instance.
func TestEachContainerRowRecordsItsInstanceAndImage(t *testing.T) {
	t.Parallel()

	instance := func(st map[string]any, imageID, containerID string) map[string]any {
		st["image"], st["imageID"], st["containerID"] = "app:1", imageID, containerID
		return st
	}
	s := newTestStore(t)
	applyAll(t, s, podKind,
		podWithStatuses("uid-1", "1", ctr{name: "app", status: instance(running(true, 0), "app@sha256:a", "containerd://a")}),
		podWithStatuses("uid-1", "2", ctr{name: "app", status: instance(waiting("CrashLoopBackOff", 1, "Error", int64(1)), "app@sha256:a", "containerd://a")}),
		podWithStatuses("uid-1", "3", ctr{name: "app", status: instance(running(true, 1, "Error", int64(1)), "app@sha256:b", "containerd://b")}))

	assert.Equal(t, [][]any{
		{"app:1", "app@sha256:a", "containerd://a"},
		{"app:1", "app@sha256:a", nil},
		{"app:1", "app@sha256:b", "containerd://b"},
	}, rowsOf(t, s, `SELECT running_image, image_id, container_id FROM container_status_history ORDER BY seq`))
}

// The kubelet can report an instance's image name, digest and id in any order, and can
// correct the name later. Each arrival that changes what is known adds a row, so the
// newest row holds all three.
func TestAnImageReportedLateStillReachesTheHistory(t *testing.T) {
	t.Parallel()

	pod := func(rv string, fields ...string) *unstructured.Unstructured {
		st := running(true, 0)
		for i := 0; i < len(fields); i += 2 {
			st[fields[i]] = fields[i+1]
		}
		return podWithStatuses("uid-1", rv, ctr{name: "app", status: st})
	}
	for _, tc := range []struct {
		name  string
		pods  []*unstructured.Unstructured
		final []any
	}{
		{"name after the digest", []*unstructured.Unstructured{
			pod("1", "containerID", "containerd://a"),
			pod("2", "containerID", "containerd://a", "imageID", "app@sha256:a"),
			pod("3", "containerID", "containerd://a", "imageID", "app@sha256:a", "image", "app:1"),
		}, []any{"app:1", "app@sha256:a", "containerd://a"}},
		{"digest after the name", []*unstructured.Unstructured{
			pod("1", "containerID", "containerd://a", "image", "app:1"),
			pod("2", "containerID", "containerd://a", "image", "app:1", "imageID", "app@sha256:a"),
		}, []any{"app:1", "app@sha256:a", "containerd://a"}},
		{"name corrected", []*unstructured.Unstructured{
			pod("1", "containerID", "containerd://a", "imageID", "app@sha256:a", "image", "sha256:a"),
			pod("2", "containerID", "containerd://a", "imageID", "app@sha256:a", "image", "app:1"),
		}, []any{"app:1", "app@sha256:a", "containerd://a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			s := newTestStore(t)
			applyAll(t, s, podKind, tc.pods...)

			rows := rowsOf(t, s, `SELECT running_image, image_id, container_id
				FROM container_status_history ORDER BY seq`)
			assert.Len(t, rows, len(tc.pods))
			assert.Equal(t, tc.final, rows[len(rows)-1])
		})
	}
}

// An empty id is one the kubelet does not know yet, the same as none, so it adds no row.
func TestAnEmptyIDIsNone(t *testing.T) {
	t.Parallel()

	pod := func(rv string, empty bool) *unstructured.Unstructured {
		st := waiting("ContainerCreating", 0)
		if empty {
			st["image"], st["imageID"], st["containerID"] = "app:1", "", ""
		} else {
			st["image"] = "app:1"
		}
		return podWithStatuses("uid-1", rv, ctr{name: "app", status: st})
	}
	s := newTestStore(t)
	applyAll(t, s, podKind, pod("1", false), pod("2", true))

	assert.Equal(t, [][]any{{"app:1", nil, nil}},
		rowsOf(t, s, `SELECT running_image, image_id, container_id FROM container_status_history`))
}

// A replacement instance with the state and restart count of the one before, as after a
// node restarts, is a row of its own.
func TestAReplacementInstanceAddsARow(t *testing.T) {
	t.Parallel()

	instance := func(containerID string) map[string]any {
		st := running(true, 2)
		st["imageID"], st["containerID"] = "app@sha256:a", containerID
		return st
	}
	s := newTestStore(t)
	applyAll(t, s, podKind,
		podWithStatuses("uid-1", "1", ctr{name: "app", status: instance("containerd://a")}),
		podWithStatuses("uid-1", "2", ctr{name: "app", status: instance("containerd://b")}))

	assert.Equal(t, [][]any{{"containerd://a"}, {"containerd://b"}},
		rowsOf(t, s, `SELECT container_id FROM container_status_history ORDER BY seq`))
}

// A history row's at is the clock as read, which the relist's mark is not: that one is
// forced upward on every write, so with the clock still it would run ahead.
func TestAHistoryRowIsAtTheClock(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	openFileOf(t, s).now = func() int64 { return 1000 }
	applyAll(t, s, podKind, podInPhase("uid-1", "1", "Pending"), podInPhase("uid-1", "2", "Running"))

	assert.Equal(t, [][]any{{int64(1000)}, {int64(1000)}}, rowsOf(t, s, `SELECT at FROM phase_history ORDER BY seq`))
}

// An in-place image update names app:v2 in the spec while the v1 instance still runs. Each
// row pairs the image and digest the instance runs, so the update reads as a new image, not
// as a new build of app:v2, and the spec moving alone adds no row.
func TestAnImageUpdateShowsWithTheInstanceThatRunsIt(t *testing.T) {
	t.Parallel()

	instance := func(rv, specImage, image, imageID, containerID string, restarts int64) *unstructured.Unstructured {
		st := running(true, restarts)
		st["image"], st["imageID"], st["containerID"] = image, imageID, containerID
		u := podWithStatuses("uid-1", rv, ctr{name: "app", status: st})
		u.Object["spec"].(map[string]any)["containers"].([]any)[0].(map[string]any)["image"] = specImage
		return u
	}
	s := newTestStore(t)
	applyAll(t, s, podKind,
		instance("1", "app:v1", "app:v1", "app@sha256:1", "containerd://a", 0),
		instance("2", "app:v2", "app:v1", "app@sha256:1", "containerd://a", 0),
		instance("3", "app:v2", "app:v2", "app@sha256:2", "containerd://b", 1))

	assert.Equal(t, [][]any{
		{"app:v1", "app@sha256:1"},
		{"app:v2", "app@sha256:2"},
	}, rowsOf(t, s, `SELECT running_image, image_id FROM container_status_history ORDER BY seq`))
}

// A Pod an older build wrote has no running image stored. The relist that rewrites it stores
// the image without reading its arrival as a change, and the next change to it is a row.
func TestAPodAnOlderBuildWroteGainsItsRunningImageWithoutARow(t *testing.T) {
	t.Parallel()

	pod := func(rv, image string) *unstructured.Unstructured {
		st := running(true, 0)
		st["image"], st["imageID"], st["containerID"] = image, "app@sha256:a", "containerd://a"
		return podWithStatuses("uid-1", rv, ctr{name: "app", status: st})
	}
	s := newTestStore(t)
	applyAll(t, s, podKind, pod("1", "sha256:a"))
	_, err := db(t, s).ExecContext(context.Background(), `UPDATE containers SET running_image = NULL;
		UPDATE objects SET writer_version = ?`, runningImageWriterVersion-1)
	require.NoError(t, err)

	relist(t, s, podKind, pod("1", "sha256:a"))
	assert.Equal(t, [][]any{{"sha256:a"}}, rowsOf(t, s, `SELECT running_image FROM containers`))
	assert.Len(t, containerHistory(t, s, "uid-1", "app"), 1)

	applyAll(t, s, podKind, pod("2", "app:1"))
	assert.Equal(t, [][]any{{"sha256:a"}, {"app:1"}},
		rowsOf(t, s, `SELECT running_image FROM container_status_history ORDER BY seq`))
}

// ClearKind takes everything the cache holds of the kind: its live objects, the deleted ones
// with their bodies, and the history of both. Clearing is not a deletion, so it records
// none. Another kind's rows stay.
func TestClearKindTakesEverythingOfTheKind(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	applyAll(t, s, podKind, templatePod("v1", "live"), templatePod("v1", "gone"), podInPhase("bare", "1", "Running"))
	applyAll(t, s, backupKind, backup("kept-live", "1", ready("True", "")), backup("kept-gone", "1", ready("True", "")))
	for _, u := range []*unstructured.Unstructured{templatePod("v1", "gone"), podInPhase("bare", "1", "Running")} {
		require.NoError(t, s.ApplyChange(ctx, podKind, watch.Deleted, u))
	}
	require.NoError(t, s.ApplyChange(ctx, backupKind, watch.Deleted, backup("kept-gone", "1")))
	require.Equal(t, 1, countRows(t, s, `SELECT COUNT(*) FROM deleted_objects WHERE uid = 'bare' AND raw_json IS NOT NULL`))

	require.NoError(t, s.ClearKind(ctx, podKind))

	assert.Zero(t, countRows(t, s, `SELECT COUNT(*) FROM deleted_objects WHERE kind = 'Pod'`))
	for _, uid := range []string{"live", "gone", "bare"} {
		for table, n := range rowsByTable(t, s, historyColumns, uid) {
			assert.Zero(t, n, "%s of %s", table, uid)
		}
		for table, n := range rowsByTable(t, s, linkColumns, uid) {
			assert.Zero(t, n, "%s of %s", table, uid)
		}
	}
	for _, uid := range []string{"kept-live", "kept-gone"} {
		assert.Equal(t, 1, countRows(t, s, `SELECT COUNT(*) FROM condition_history WHERE object_uid = ?`, uid), uid)
	}
	assert.Equal(t, 1, countRows(t, s, `SELECT COUNT(*) FROM deleted_objects WHERE uid = 'kept-gone'`))
	requireHistoryReachable(t, s)
}

// A uid the cache recorded as deleted and is then written again is one the cluster has: one a
// relist pruned, or one an etcd restore brought back after a watch delete, by the watch or by
// a relist. The cache cannot say what happened in between, so the object starts again, its row
// and history gone. Its histories then hold what a new object's hold: one row per thing
// present, at the write's position, and none for a condition that went away in the gap.
func TestAnObjectThatComesBackStartsAgain(t *testing.T) {
	t.Parallel()

	gone := map[string]func(*testing.T, *Store){
		"pruned": func(t *testing.T, s *Store) { relist(t, s, podKind) },
		"watch deleted": func(t *testing.T, s *Store) {
			require.NoError(t, s.ApplyChange(context.Background(), podKind, watch.Deleted, templatePod("v1", "uid-1")))
		},
	}
	back := map[string]func(*testing.T, *Store, *unstructured.Unstructured){
		"by the watch": func(t *testing.T, s *Store, u *unstructured.Unstructured) { applyAll(t, s, podKind, u) },
		"by a relist":  func(t *testing.T, s *Store, u *unstructured.Unstructured) { relist(t, s, podKind, u) },
	}
	bodies := map[string]*unstructured.Unstructured{
		"unchanged": templatePod("v1", "uid-1"),
		"without Ready": func() *unstructured.Unstructured {
			u := templatePod("v1", "uid-1")
			status := u.Object["status"].(map[string]any)
			status["conditions"] = status["conditions"].([]any)[:2]
			return u
		}(),
	}
	for goneName, goes := range gone {
		for backName, comes := range back {
			for bodyName, body := range bodies {
				t.Run(goneName+" "+backName+" "+bodyName, func(t *testing.T) {
					s := newTestStore(t)
					applyAll(t, s, podKind, templatePod("v1", "uid-1"))
					goes(t, s)
					require.NotNil(t, deletedObject(t, s, "uid-1"))

					comes(t, s, body)

					assert.Nil(t, deletedObject(t, s, "uid-1"))
					seq := writeSeq(t, s, "uid-1")
					conditions := len(body.Object["status"].(map[string]any)["conditions"].([]any))
					for table, want := range map[string]int{"phase_history": 1, "condition_history": conditions,
						"container_status_history": 4} {
						assert.Equal(t, [][]any{{int64(want), seq}}, rowsOf(t, s, `SELECT COUNT(*), MIN(seq) FROM `+table), table)
					}
					assert.Zero(t, countRows(t, s, `SELECT COUNT(*) FROM condition_history WHERE is_removed = 1`))
					requireHistoryReachable(t, s)
				})
			}
		}
	}
}

// whatADeleteLeft is everything the cache holds of uid once it is deleted: its deleted_objects
// row whole and each history's rows, in order.
func whatADeleteLeft(t *testing.T, s *Store, uid string) map[string][][]any {
	t.Helper()
	return map[string][][]any{
		"deleted_objects":          rowsOf(t, s, `SELECT * FROM deleted_objects WHERE uid = ?`, uid),
		"phase_history":            rowsOf(t, s, `SELECT * FROM phase_history WHERE object_uid = ? ORDER BY seq`, uid),
		"condition_history":        rowsOf(t, s, `SELECT * FROM condition_history WHERE object_uid = ? ORDER BY seq, type`, uid),
		"container_status_history": rowsOf(t, s, `SELECT * FROM container_status_history WHERE pod_uid = ? ORDER BY seq, name`, uid),
	}
}

// A delete the cache already applied, replayed, leaves what was written since alone: a Pod
// written after its ReplicaSet went keeps its edge to it.
func TestAReplayedDeleteKeepsALiveChildsEdge(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	ctx := context.Background()
	rs := owned(replicaSetKind, "rs", "api", "")
	applyAll(t, s, replicaSetKind, rs)
	require.NoError(t, s.ApplyChange(ctx, replicaSetKind, watch.Deleted, rs))
	applyAll(t, s, podKind, owned(podKind, "uid-1", "api-0", "rs"))
	left := whatADeleteLeft(t, s, "rs")

	require.NoError(t, s.ApplyChange(ctx, replicaSetKind, watch.Deleted, rs))

	assert.Equal(t, [][]any{{"uid-1", "rs"}}, rowsOf(t, s, `SELECT child_uid, owner_uid FROM owner_refs`))
	assert.Equal(t, left, whatADeleteLeft(t, s, "rs"))
}

// A watch delete of an object a relist pruned confirms the prune's record: it keeps its seq,
// at, body and history, and now says the cluster deleted it.
func TestAWatchDeleteConfirmsAPrune(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, podKind, templatePod("v1", "uid-1"))
	relist(t, s, podKind)
	const record = `SELECT seq, deleted_at, raw_json FROM deleted_objects WHERE uid = 'uid-1'`
	const relisted = `SELECT is_relisted FROM deleted_objects WHERE uid = 'uid-1'`
	const confirmedAt = `SELECT confirmed_at FROM deleted_objects WHERE uid = 'uid-1'`
	prunedRecord, prunedHistory := rowsOf(t, s, record), rowsOf(t, s, `SELECT * FROM phase_history ORDER BY seq`)
	require.Equal(t, 1, countRows(t, s, relisted))
	require.Equal(t, [][]any{{nil}}, rowsOf(t, s, confirmedAt))

	openFileOf(t, s).now = func() int64 { return 5000 }
	require.NoError(t, s.ApplyChange(context.Background(), podKind, watch.Deleted, templatePod("v1", "uid-1")))

	assert.Zero(t, countRows(t, s, relisted))
	assert.Equal(t, [][]any{{int64(5000)}}, rowsOf(t, s, confirmedAt))
	assert.Equal(t, prunedRecord, rowsOf(t, s, record))
	assert.Equal(t, prunedHistory, rowsOf(t, s, `SELECT * FROM phase_history ORDER BY seq`))
	requireHistoryReachable(t, s)
}

// Each history row carries the resourceVersion of the write that added it, and none when the
// body had none.
func TestEachHistoryRowCarriesItsWritesResourceVersion(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	first := podWithStatuses("uid-1", "7", ctr{name: "app", status: waiting("ContainerCreating", 0)})
	first.Object["status"].(map[string]any)["phase"] = "Pending"
	first.Object["status"].(map[string]any)["conditions"] = []any{ready("False", "")}
	second := podWithStatuses("uid-1", "", ctr{name: "app", status: running(true, 0)})
	second.Object["status"].(map[string]any)["conditions"] = []any{ready("True", "")}
	applyAll(t, s, podKind, first, second)

	for _, table := range []string{"phase_history", "condition_history", "container_status_history"} {
		assert.Equal(t, [][]any{{"7"}, {nil}},
			rowsOf(t, s, `SELECT resource_version FROM `+table+` ORDER BY seq`), table)
	}
}

// A watch delete records the delete's resourceVersion, and a prune none, until a watch delete
// confirms it.
func TestADeletedObjectCarriesItsDeletesResourceVersion(t *testing.T) {
	t.Parallel()
	const rv = `SELECT resource_version FROM deleted_objects WHERE uid = 'uid-1'`

	t.Run("a watch delete", func(t *testing.T) {
		t.Parallel()
		s := newTestStore(t)
		applyAll(t, s, podKind, pod("uid-1", "api", "7"))
		require.NoError(t, s.ApplyChange(context.Background(), podKind, watch.Deleted, pod("uid-1", "api", "9")))
		assert.Equal(t, [][]any{{"9"}}, rowsOf(t, s, rv))
	})

	t.Run("a prune, then its watch delete", func(t *testing.T) {
		t.Parallel()
		s := newTestStore(t)
		applyAll(t, s, podKind, pod("uid-1", "api", "7"))
		relist(t, s, podKind)
		assert.Equal(t, [][]any{{nil}}, rowsOf(t, s, rv))

		require.NoError(t, s.ApplyChange(context.Background(), podKind, watch.Deleted, pod("uid-1", "api", "9")))
		assert.Equal(t, [][]any{{"9"}}, rowsOf(t, s, rv))
	})
}
