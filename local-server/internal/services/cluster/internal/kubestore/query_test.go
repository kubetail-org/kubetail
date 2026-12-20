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
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
)

var (
	deploymentKind = Kind{APIVersion: "apps/v1", Kind: "Deployment", Resource: "deployments"}
	replicaSetKind = Kind{APIVersion: "apps/v1", Kind: "ReplicaSet", Resource: "replicasets"}
	configMapKind  = Kind{APIVersion: "v1", Kind: "ConfigMap", Resource: "configmaps"}
	nodeKind       = Kind{APIVersion: "v1", Kind: "Node", Resource: "nodes"}
)

// owned builds a body of kind k owned by owner (controller), with one annotation.
func owned(k Kind, uid, name, owner string) *unstructured.Unstructured {
	meta := map[string]any{
		"uid": uid, "name": name, "namespace": "prod", "resourceVersion": "1",
		"labels":      map[string]any{"app": "api", "app.kubernetes.io/name": "api"},
		"annotations": map[string]any{"note": "hello " + name},
	}
	if owner != "" {
		meta["ownerReferences"] = []any{map[string]any{
			"apiVersion": "apps/v1", "kind": "Owner", "name": "o", "uid": owner, "controller": true,
		}}
	}
	return obj(map[string]any{
		"apiVersion": k.APIVersion, "kind": k.Kind, "metadata": meta,
		"spec": map[string]any{"nodeName": "node-1",
			"containers": []any{map[string]any{"name": "api", "image": "api:1"}}},
		"status": map[string]any{"phase": "Running", "conditions": []any{map[string]any{"type": "Ready", "status": "True"}}},
	})
}

// populated is a store holding a Deployment that owns a ReplicaSet that owns a Pod the
// Deployment selects, running as a ServiceAccount the store does not hold, the three kinds in
// the catalog, one event about the Pod, and a ConfigMap that was deleted.
func populated(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.SyncKindCatalog(ctx, []KindCatalogRow{
		podRow, deploymentRow,
		{APIVersion: "apps/v1", Kind: "ReplicaSet", Resource: "replicasets", Scope: ScopeNamespaced},
		{APIVersion: "v1", Kind: "Event", Resource: "events", Scope: ScopeNamespaced},
	}, true, 1))
	pod := owned(podKind, "pod", "api-7d9f-0", "rs")
	pod.Object["spec"].(map[string]any)["serviceAccountName"] = "api"
	dep := owned(deploymentKind, "dep", "api", "")
	dep.Object["spec"].(map[string]any)["selector"] = map[string]any{"matchLabels": map[string]any{"app": "api"}}
	require.NoError(t, s.ApplyChange(ctx, deploymentKind, watch.Added, dep))
	require.NoError(t, s.ApplyChange(ctx, replicaSetKind, watch.Added, owned(replicaSetKind, "rs", "api-7d9f", "dep")))
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, pod))
	require.NoError(t, s.ApplyChange(ctx, eventsKind, watch.Added, obj(map[string]any{
		"apiVersion": "v1", "kind": "Event",
		"metadata":       map[string]any{"uid": "ev", "namespace": "prod"},
		"involvedObject": map[string]any{"uid": "pod", "kind": "Pod", "name": "api-7d9f-0", "namespace": "prod"},
		"reason":         "BackOff", "message": "Back-off pulling image ImagePullBackOff",
		"type": "Warning", "lastTimestamp": "2026-09-27T10:00:00Z",
	})))
	configMap := obj(map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap",
		"metadata": map[string]any{"uid": "cm", "name": "api-config", "namespace": "prod", "resourceVersion": "1",
			"creationTimestamp": "2026-09-27T09:00:00Z"},
		"data": map[string]any{"LOG_LEVEL": "debug"},
	})
	require.NoError(t, s.ApplyChange(ctx, configMapKind, watch.Added, configMap))
	require.NoError(t, s.ApplyChange(ctx, configMapKind, watch.Deleted, configMap))
	// A back-off row of a Pod the cache no longer holds, so crash_loop_onsets has one.
	_, err := db(t, s).ExecContext(ctx, `INSERT INTO container_status_history (pod_uid, name, seq, at, reason)
		VALUES ('gone-pod', 'app', 1000, 0, 'CrashLoopBackOff')`)
	require.NoError(t, err)
	return s
}

// query runs sql with room for every row the fixtures hold.
func query(t *testing.T, s *Store, sql string) QueryResult {
	t.Helper()
	res, err := s.Query(context.Background(), sql, 100, 1<<20)
	require.NoError(t, err)
	return res
}

// The views are the contract the prompt states, column for column.
func TestEveryViewReads(t *testing.T) {
	t.Parallel()

	s := populated(t)
	for view, columns := range map[string][]string{
		"objects": {"uid", "api_version", "api_group", "version", "kind", "resource", "namespace", "name",
			"created_at", "changed_at", "generation", "resource_version", "phase", "ready_count", "total_count",
			"restart_count", "node_name", "owner_uid", "status_label", "status_verdict", "status_first_seen_at", "status_cluster_at", "status_expires_at",
			"labels", "body"},
		"labels":      {"object_uid", "key", "value"},
		"annotations": {"object_uid", "key", "value"},
		"owners":      {"object_uid", "owner_uid", "is_controller", "owner_api_group", "owner_kind"},
		"ancestors":   {"object_uid", "ancestor_uid", "depth"},
		"events": {"uid", "involved_uid", "involved_kind", "involved_namespace", "involved_name",
			"type", "reason", "message", "first_seen_at", "last_seen_at", "count", "reporting_controller",
			"reporting_instance", "deleted_at", "body"},
		"phase_history":     {"object_uid", "seq", "at", "phase", "resource_version"},
		"conditions":        {"object_uid", "type", "status", "reason", "transitioned_at"},
		"condition_history": {"object_uid", "type", "seq", "at", "status", "reason", "is_removed", "resource_version"},
		"container_status_history": {"pod_uid", "name", "seq", "at", "state", "reason", "exit_code", "is_ready",
			"restart_count", "last_reason", "last_exit_code", "last_started_at", "last_finished_at", "running_image", "image_id", "container_id",
			"resource_version"},
		"kinds": {"api_version", "api_group", "version", "kind", "resource", "scope", "is_crd", "object_count"},
		"containers": {"pod_uid", "name", "is_init", "position", "is_sidecar", "image", "running_image", "image_id", "container_id", "is_ready", "restart_count",
			"state", "reason", "exit_code", "last_reason", "last_exit_code", "last_container_id",
			"cpu_request", "cpu_limit", "memory_request", "memory_limit", "status_label", "status_verdict", "status_expires_at"},
		"selects": {"selector_uid", "pod_uid"},
		"refs":    {"object_uid", "path", "to_api_group", "to_kind", "to_namespace", "to_name", "key", "is_optional", "to_uid", "is_to_kind_listed"},
		"deleted_objects": {"uid", "api_version", "api_group", "version", "kind", "namespace", "name",
			"owner_uid", "node_name", "created_at", "seq", "deleted_at", "is_relisted", "confirmed_at", "resource_version", "body"},
		"spec_changes": {"object_uid", "seq", "at", "is_relisted", "operation", "api_group", "kind", "namespace",
			"name", "resource_version", "changes_json", "is_truncated", "last_body"},
		"crash_loop_onsets": {"pod_uid", "name", "seq", "at", "resource_version"},
		"related":           {"object_uid", "relation", "related_uid"},
	} {
		res := query(t, s, `SELECT * FROM `+view)
		assert.Equal(t, columns, res.Columns, view)
		assert.NotEmpty(t, res.Rows, view)
	}
}

// A join to objects cannot name an owner the cache does not hold, so owners serves its group
// and kind, and no other view does.
func TestOwnersServesTheGroupAndKindOfAnOwnerTheCacheDoesNotHold(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, jsonBody(t,
		`{"apiVersion":"v1","kind":"Pod","metadata":{"uid":"p","name":"job-1-x","namespace":"shop","resourceVersion":"1",
			"ownerReferences":[{"apiVersion":"batch/v1","kind":"Job","name":"job-1","uid":"j","controller":true}]}}`)))

	assert.Empty(t, query(t, s, `SELECT uid FROM objects WHERE uid = 'j' UNION ALL SELECT uid FROM deleted_objects WHERE uid = 'j'`).Rows)
	assert.Equal(t, [][]any{{"j", "batch", "Job"}},
		query(t, s, `SELECT owner_uid, owner_api_group, owner_kind FROM owners WHERE object_uid = 'p'`).Rows)

	views := query(t, s, `SELECT name FROM sqlite_temp_master WHERE type = 'view' AND name <> 'owners'`)
	require.NotEmpty(t, views.Rows)
	for _, row := range views.Rows {
		view := row[0].(string)
		columns := query(t, s, `SELECT * FROM `+view+` LIMIT 0`).Columns
		assert.NotContains(t, columns, "owner_api_group", view)
		assert.NotContains(t, columns, "owner_kind", view)
	}
}

// The dashboard's reading of an object's status is a query's too; a kind with none reads null.
func TestTheObjectsViewShowsEachObjectsStatus(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	openFileOf(t, s).now = func() int64 { return 1000 }
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, jsonBody(t,
		`{"apiVersion":"v1","kind":"Pod","metadata":{"uid":"p","name":"web","namespace":"shop","resourceVersion":"1"},
			"status":{"phase":"Running","conditions":[`+conditionAt("Ready", "False")+`]}}`)))
	require.NoError(t, s.ApplyChange(ctx, configMapKind, watch.Added, jsonBody(t,
		`{"apiVersion":"v1","kind":"ConfigMap","metadata":{"uid":"c","name":"web","namespace":"shop","resourceVersion":"1"}}`)))

	res := query(t, s, `SELECT kind, status_label, status_verdict, status_first_seen_at, status_cluster_at
		FROM objects ORDER BY kind`)
	assert.Equal(t, [][]any{
		{"ConfigMap", nil, nil, nil, nil},
		{"Pod", "NotReady", VerdictPending, int64(1000), ms(t, transitioned)},
	}, res.Rows)
}

func TestTheViewsReadTheTables(t *testing.T) {
	t.Parallel()

	s := populated(t)

	pod := query(t, s, `SELECT api_group, version, resource, owner_uid, labels ->> '$."app.kubernetes.io/name"',
		body ->> '$.spec.nodeName' FROM objects WHERE uid = 'pod'`)
	assert.Equal(t, [][]any{{"", "v1", "pods", "rs", "api", "node-1"}}, pod.Rows)

	dep := query(t, s, `SELECT api_group, version, resource, owner_uid FROM objects WHERE uid = 'dep'`)
	assert.Equal(t, [][]any{{"apps", "v1", "deployments", nil}}, dep.Rows)

	up := query(t, s, `SELECT ancestor_uid, depth FROM ancestors WHERE object_uid = 'pod' ORDER BY depth`)
	assert.Equal(t, [][]any{{"rs", int64(1)}, {"dep", int64(2)}}, up.Rows)

	notes := query(t, s, `SELECT key, value FROM annotations WHERE object_uid = 'rs'`)
	assert.Equal(t, [][]any{{"note", "hello api-7d9f"}}, notes.Rows)

	found := query(t, s, `SELECT uid, involved_namespace FROM events WHERE message LIKE '%ImagePullBackOff%'`)
	assert.Equal(t, [][]any{{"ev", "prod"}}, found.Rows)

	kinds := query(t, s, `SELECT object_count FROM kinds WHERE kind = 'Pod'`)
	assert.Equal(t, [][]any{{int64(1)}}, kinds.Rows)

	gone := query(t, s, `SELECT api_group, version, kind, name, owner_uid, created_at, deleted_at > 0, is_relisted,
		body ->> '$.data.LOG_LEVEL' FROM deleted_objects WHERE uid = 'cm'`)
	assert.Equal(t, [][]any{{"", "v1", "ConfigMap", "api-config", nil, int64(1790499600000), int64(1), int64(0), "debug"}},
		gone.Rows)
}

// The objects view reads a Pod's controller off its own row, so the Pod still names its
// ReplicaSet once the ReplicaSet is deleted, and the deleted ReplicaSet is in deleted_objects.
func TestTheObjectsViewNamesADeletedController(t *testing.T) {
	t.Parallel()

	s := populated(t)
	require.NoError(t, s.ApplyChange(context.Background(), replicaSetKind, watch.Deleted,
		owned(replicaSetKind, "rs", "api-7d9f", "dep")))

	assert.Equal(t, [][]any{{"rs", "dep"}}, query(t, s, `
		SELECT o.owner_uid, d.owner_uid FROM objects o JOIN deleted_objects d ON d.uid = o.owner_uid
		WHERE o.uid = 'pod'`).Rows)
}

// deletedPodsLastStates and deletedPodsWarnings are the note's examples
// (docs/notes/kubequery.md), as the model would send them.
const (
	deletedPodsLastStates = `SELECT d.namespace, d.name, d.deleted_at, d.is_relisted, h.name AS container, h.state, h.reason,
       h.restart_count, h.last_reason
FROM deleted_objects d
JOIN container_status_history h ON h.pod_uid = d.uid
WHERE d.api_version = 'v1' AND d.kind = 'Pod' AND d.deleted_at > (unixepoch() - 3600) * 1000
  AND h.seq = (SELECT max(x.seq) FROM container_status_history x
               WHERE x.pod_uid = d.uid AND x.name = h.name)
ORDER BY d.deleted_at DESC, h.name`
	deletedPodsWarnings = `SELECT d.namespace, d.name, e.last_seen_at, e.reason, e.message
FROM deleted_objects d
JOIN events e ON e.involved_uid = d.uid
WHERE e.type = 'Warning' AND e.involved_uid IN (
  SELECT uid FROM deleted_objects
  WHERE api_version = 'v1' AND kind = 'Pod' AND deleted_at > (unixepoch() - 3600) * 1000)
ORDER BY d.deleted_at DESC, e.last_seen_at`
)

// A deleted Pod's last container states and its warnings are one join away each, a container
// and an event once.
func TestADeletedPodsLastStatesAndEventsAreReadable(t *testing.T) {
	t.Parallel()

	s := populated(t)
	ctx := context.Background()
	failing := podWithStatuses("pod", "2", ctr{name: "api", status: waiting("CrashLoopBackOff", 3, "Error", int64(1))})
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Modified, failing))
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Deleted, failing))

	states := query(t, s, deletedPodsLastStates)
	require.Len(t, states.Rows, 1)
	row := states.Rows[0]
	assert.Positive(t, row[2], "deleted_at")
	row[2] = nil
	assert.Equal(t, []any{"prod", "api-0", nil, int64(0), "api", "waiting", "CrashLoopBackOff", int64(3), "Error"}, row)

	warnings := query(t, s, deletedPodsWarnings)
	require.Len(t, warnings.Rows, countRows(t, s,
		`SELECT COUNT(*) FROM events WHERE involved_uid = 'pod' AND type = 'Warning'`))
	row = warnings.Rows[0]
	row[2] = nil
	assert.Equal(t, []any{"prod", "api-0", nil, "BackOff", "Back-off pulling image ImagePullBackOff"}, row)
}

// The events view holds the events in the cache and those that have left it. One that has left
// has deleted_at, when the cache saw it go, and no body.
func TestTheEventsViewReadsALiveAndADeletedEvent(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	openFileOf(t, s).now = func() int64 { return 5000 }
	applyAll(t, s, eventsKind, warning("ev-live"), warning("ev-gone"))
	require.NoError(t, s.ApplyChange(context.Background(), eventsKind, watch.Deleted, warning("ev-gone")))

	res := query(t, s, `SELECT uid, type, reporting_controller, reporting_instance, deleted_at,
		body ->> '$.reason' FROM events ORDER BY uid`)

	assert.Equal(t, [][]any{
		{"ev-gone", "Warning", "kubelet", "node-1", int64(5000), nil},
		{"ev-live", "Warning", "kubelet", "node-1", nil, "BackOff"},
	}, res.Rows)
}

// latestEvents is twenty events, a minute apart, the newest of them deleted.
func latestEvents(t *testing.T) *Store {
	t.Helper()
	s := newTestStore(t)
	for i := range 20 {
		e := warning(fmt.Sprintf("ev-%02d", i))
		e.Object["lastTimestamp"] = fmt.Sprintf("2026-08-01T00:%02d:00Z", i)
		applyAll(t, s, eventsKind, e)
	}
	require.NoError(t, s.ApplyChange(context.Background(), eventsKind, watch.Deleted, warning("ev-19")))
	return s
}

// The latest events, selected with last_seen_at, merge the two tables' last_seen_at indexes, newest
// first. A bare NULL for a live event's deleted_at gives the two arms different affinities, and
// SQLite then sorts both tables whole.
func TestTheLatestEventsMergeTheTwoLastSeenIndexes(t *testing.T) {
	t.Parallel()

	s := latestEvents(t)
	latest := `SELECT uid, last_seen_at FROM events ORDER BY last_seen_at DESC LIMIT 3`

	res := query(t, s, latest)

	var uids []any
	for _, row := range res.Rows {
		uids = append(uids, row[0])
	}
	assert.Equal(t, []any{"ev-19", "ev-18", "ev-17"}, uids)
	plan := planDetails(t, queryConnOf(t, s), latest)
	assert.Contains(t, plan, "MERGE (UNION ALL)")
	assert.Contains(t, plan, "SCAN e USING COVERING INDEX events_last_seen_at")
	assert.Contains(t, plan, "SCAN d USING INDEX deleted_events_last_seen_at")
}

// One object's latest events, by kind, namespace and name, merge the two tables'
// kind_namespace_name indexes newest first and stop at the limit, sorting neither table.
func TestAnObjectsLatestEventsMergeTheTwoKindNamespaceNameIndexes(t *testing.T) {
	t.Parallel()

	s := latestEvents(t)
	latest := `SELECT uid, last_seen_at FROM events WHERE involved_kind = 'Pod' AND involved_namespace = 'prod' AND involved_name = 'api-0'
		ORDER BY last_seen_at DESC LIMIT 3`

	res := query(t, s, latest)

	var uids []any
	for _, row := range res.Rows {
		uids = append(uids, row[0])
	}
	assert.Equal(t, []any{"ev-19", "ev-18", "ev-17"}, uids)
	plan := planDetails(t, queryConnOf(t, s), latest)
	assert.Contains(t, plan, "MERGE (UNION ALL)")
	assert.Contains(t, plan, "SEARCH e USING INDEX events_kind_namespace_name (involved_kind=? AND involved_namespace=? AND involved_name=?)")
	assert.Contains(t, plan, "SEARCH d USING INDEX deleted_events_kind_namespace_name (involved_kind=? AND involved_namespace=? AND involved_name=?)")
	assert.NotContains(t, plan, "USE TEMP B-TREE FOR ORDER BY")
}

// latestBodies is the prompt's read of the latest events' bodies, as it prints it.
const latestBodies = `WITH latest AS MATERIALIZED (SELECT uid, last_seen_at FROM events ORDER BY last_seen_at DESC LIMIT 5) SELECT uid, last_seen_at, body FROM events WHERE uid IN (SELECT uid FROM latest) ORDER BY last_seen_at DESC`

// A query that orders events and selects body inflates bodies its LIMIT drops: every live one
// when it sorts, and the head of each table when it merges. The prompt's read picks the rows
// first, through the merged last_seen_at indexes, then reads their bodies by uid: newest first,
// inflating only the live bodies it returns. MATERIALIZED keeps last_seen_at in the picking query,
// which SQLite would otherwise flatten away, sorting both tables whole.
func TestTheLatestBodiesAreReadByUIDAfterTheirOrder(t *testing.T) {
	t.Parallel()

	s := latestEvents(t)
	before := s.m.BodyCalls()

	res := query(t, s, latestBodies)

	var got [][]any
	for _, row := range res.Rows {
		got = append(got, []any{row[0], row[2] == nil})
	}
	assert.Equal(t, [][]any{{"ev-19", true}, {"ev-18", false}, {"ev-17", false}, {"ev-16", false}, {"ev-15", false}}, got)
	assert.Equal(t, int64(4), s.m.BodyCalls()-before)
	plan := planDetails(t, queryConnOf(t, s), latestBodies)
	assert.Contains(t, plan, "MERGE (UNION ALL)")
	assert.Contains(t, plan, "SCAN e USING COVERING INDEX events_last_seen_at")
	assert.Contains(t, plan, "SCAN d USING INDEX deleted_events_last_seen_at")

	before = s.m.BodyCalls()
	res = query(t, s, strings.Replace(latestBodies, "LIMIT 5", "LIMIT 1", 1))
	require.Len(t, res.Rows, 1)
	assert.Equal(t, "ev-19", res.Rows[0][0])
	assert.Zero(t, s.m.BodyCalls()-before, "the newest is a deleted event, with no body to read")
}

// The prompt's search reaches a live and a deleted event alike, in any case.
func TestTheEventsSearchFindsALiveAndADeletedEvent(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, eventsKind, warning("ev-live"), warning("ev-gone"))
	require.NoError(t, s.ApplyChange(context.Background(), eventsKind, watch.Deleted, warning("ev-gone")))

	res := query(t, s, `SELECT uid, deleted_at IS NOT NULL FROM events
		WHERE message LIKE '%RESTARTING%' ORDER BY uid`)

	assert.Equal(t, [][]any{{"ev-gone", int64(1)}, {"ev-live", int64(0)}}, res.Rows)
}

// Once the cluster expires a deleted Pod's events, the prompt's join still finds them.
func TestADeletedPodJoinsItsDeletedEvents(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := populated(t)
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Deleted, owned(podKind, "pod", "api-7d9f-0", "rs")))
	require.NoError(t, s.ApplyChange(ctx, eventsKind, watch.Deleted, obj(map[string]any{
		"apiVersion": "v1", "kind": "Event", "metadata": map[string]any{"uid": "ev", "namespace": "prod"},
	})))
	require.Zero(t, countRows(t, s, `SELECT COUNT(*) FROM events`))

	res := query(t, s, deletedPodsWarnings)

	require.Len(t, res.Rows, 1)
	row := res.Rows[0]
	row[2] = nil
	assert.Equal(t, []any{"prod", "api-7d9f-0", nil, "BackOff", "Back-off pulling image ImagePullBackOff"}, row)
}

// Each filter the prompt asks for reaches an index on each of the view's two tables, and so do a
// join from one deleted object and the note's read of many deleted objects' events.
func TestTheEventsViewSearchesAnIndexOnEachTable(t *testing.T) {
	t.Parallel()

	conn := queryConnOf(t, newTestStore(t))
	for q, want := range map[string][]string{
		`SELECT * FROM events WHERE uid = 'ev'`: {
			"SEARCH e USING INDEX sqlite_autoindex_events_1 (uid=?)",
			"SEARCH d USING INDEX sqlite_autoindex_deleted_events_1 (uid=?)",
		},
		`SELECT * FROM events WHERE involved_uid = 'pod'`: {
			"SEARCH e USING INDEX events_involved (involved_uid=?)",
			"SEARCH d USING INDEX deleted_events_involved (involved_uid=?)",
		},
		`SELECT * FROM events WHERE involved_kind = 'Pod' AND involved_namespace = 'prod' AND involved_name = 'api-0'`: {
			"SEARCH e USING INDEX events_kind_namespace_name (involved_kind=? AND involved_namespace=? AND involved_name=?)",
			"SEARCH d USING INDEX deleted_events_kind_namespace_name (involved_kind=? AND involved_namespace=? AND involved_name=?)",
		},
		`SELECT * FROM events WHERE last_seen_at > 1000`: {
			"SEARCH e USING INDEX events_last_seen_at (last_seen_at>?)",
			"SEARCH d USING INDEX deleted_events_last_seen_at (last_seen_at>?)",
		},
		`SELECT e.* FROM deleted_objects o JOIN events e ON e.involved_uid = o.uid WHERE o.uid = 'pod'`: {
			"SEARCH e USING INDEX events_involved (involved_uid=?)",
			"SEARCH d USING INDEX deleted_events_involved (involved_uid=?)",
		},
		deletedPodsWarnings: {
			"SEARCH e USING INDEX events_involved (involved_uid=?)",
			"SEARCH d USING INDEX deleted_events_involved (involved_uid=?)",
		},
	} {
		plan := planDetails(t, conn, q)
		for _, step := range want {
			assert.Contains(t, plan, step, q)
		}
	}
}

// quantity() is a statement's own call, so its bounds are what keep it cheap: 16 MB of
// digits built in the statement, or an exponent past the bound, answers NULL at once.
func TestQuantityOnAQueryConnection(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)

	res := query(t, s, `SELECT quantity('250m'), quantity(3), quantity(1.5), quantity(NULL), quantity('junk'),
		quantity(x'3130'), quantity('1e-999999999'), quantity(replace(hex(zeroblob(8000000)), '0', '9'))`)

	assert.Equal(t, [][]any{{0.25, 3.0, 1.5, nil, nil, nil, nil, nil}}, res.Rows)
}

// KubeQuery's prompt renders a time with this expression: UTC, with a `Z`.
func TestTheDocumentedTimeIsUTC(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)

	res := query(t, s, `SELECT strftime('%Y-%m-%dT%H:%M:%SZ', 1797728400000 / 1000, 'unixepoch')`)

	assert.Equal(t, [][]any{{"2026-12-20T01:00:00Z"}}, res.Rows)
}

func TestAPIGroupOnAQueryConnection(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)

	res := query(t, s, `SELECT api_group('apps/v1'), api_group('v1'), api_group(NULL), api_group(3)`)

	assert.Equal(t, [][]any{{"apps", "", nil, nil}}, res.Rows)
}

// requestsPerNode is the note's example (docs/notes/kubequery.md), as the model would send it.
const requestsPerNode = `-- CPU requested per node against what it can allocate. A Pod asks for the larger of its
-- containers and sidecars summed and, for each other init container, its request plus the
-- sidecars started before it, then its overhead. A Pod that sets its own asks that.
-- Filter on the phase, not status: a Pod in CrashLoopBackOff still holds its request.
WITH c AS (
  SELECT pod_uid, is_init, is_sidecar, coalesce(cpu_request, 0) AS cpu,
         coalesce(sum(cpu_request) FILTER (WHERE is_sidecar = 1)
                    OVER (PARTITION BY pod_uid, is_init ORDER BY position), 0) AS sidecars_before
  FROM containers
),
pod AS (
  SELECT pod_uid,
         max(sum(cpu) FILTER (WHERE is_init = 0 OR is_sidecar = 1),
             coalesce(max(cpu + sidecars_before) FILTER (WHERE is_init = 1 AND is_sidecar = 0), 0)) AS cpu
  FROM c
  GROUP BY pod_uid
)
SELECT p.node_name,
       round(sum(coalesce(quantity(p.body ->> '$.spec.resources.requests.cpu'), pod.cpu)
                 + coalesce(quantity(p.body ->> '$.spec.overhead.cpu'), 0)), 2) AS cpu_requested,
       quantity(n.body ->> '$.status.allocatable.cpu') AS cpu_allocatable
FROM objects p
JOIN pod ON pod.pod_uid = p.uid
JOIN objects n ON n.kind = 'Node' AND n.name = p.node_name
WHERE p.kind = 'Pod' AND p.node_name IS NOT NULL
  AND p.body ->> '$.status.phase' NOT IN ('Succeeded', 'Failed')
GROUP BY p.node_name
ORDER BY cpu_requested DESC;`

// scheduledPod is a Pod on node in phase, with init containers, containers and the rest of
// its spec as given; each container is {name, cpu request}, and an init container named
// "sidecar-…" restarts always.
func scheduledPod(uid, node, phase string, inits, containers [][2]string, spec map[string]any) *unstructured.Unstructured {
	list := func(cs [][2]string) []any {
		out := []any{}
		for _, c := range cs {
			m := map[string]any{"name": c[0], "image": c[0] + ":1",
				"resources": map[string]any{"requests": map[string]any{"cpu": c[1]}}}
			if strings.HasPrefix(c[0], "sidecar") {
				m["restartPolicy"] = "Always"
			}
			out = append(out, m)
		}
		return out
	}
	spec["nodeName"] = node
	spec["initContainers"] = list(inits)
	spec["containers"] = list(containers)
	return obj(map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"uid": uid, "name": uid, "namespace": "prod", "resourceVersion": "1"},
		"spec":     spec,
		"status":   map[string]any{"phase": phase},
	})
}

func TestTheContainersViewAnswersRequestsPerNode(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	nodeKind := Kind{APIVersion: "v1", Kind: "Node", Resource: "nodes"}
	for _, name := range []string{"n1", "n2", "n3"} {
		require.NoError(t, s.ApplyChange(ctx, nodeKind, watch.Added, obj(map[string]any{
			"apiVersion": "v1", "kind": "Node",
			"metadata": map[string]any{"uid": name, "name": name, "resourceVersion": "1"},
			"status":   map[string]any{"allocatable": map[string]any{"cpu": "4"}},
		})))
	}
	for _, p := range []*unstructured.Unstructured{
		// A sidecar started before the largest init container counts toward its peak:
		// max(0.2 + 0.5, 1 + 0.5).
		scheduledPod("before", "n1", "Running", [][2]string{{"sidecar-a", "500m"}, {"migrate", "1"}},
			[][2]string{{"api", "200m"}}, map[string]any{}),
		// One started after it does not: max(0.2 + 0.5, 1).
		scheduledPod("after", "n2", "Running", [][2]string{{"migrate", "1"}, {"sidecar-a", "500m"}},
			[][2]string{{"api", "200m"}}, map[string]any{}),
		// Overhead is added: 0.3 + 0.1.
		scheduledPod("overhead", "n3", "Running", nil, [][2]string{{"api", "300m"}},
			map[string]any{"overhead": map[string]any{"cpu": "100m"}}),
		// A crashing Pod still holds its request: 0.25.
		scheduledPod("crashing", "n3", "Running", nil, [][2]string{{"api", "250m"}}, map[string]any{}),
		// A finished one holds nothing.
		scheduledPod("done", "n3", "Succeeded", nil, [][2]string{{"job", "5"}}, map[string]any{}),
		// A Pod's own request stands for its containers': 0.75.
		scheduledPod("own", "n3", "Running", nil, [][2]string{{"api", "100m"}},
			map[string]any{"resources": map[string]any{"requests": map[string]any{"cpu": "750m"}}}),
	} {
		require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, p))
	}
	crashing := scheduledPod("crashing", "n3", "Running", nil, [][2]string{{"api", "250m"}}, map[string]any{})
	crashing.SetResourceVersion("2")
	crashing.Object["status"] = map[string]any{"phase": "Running", "containerStatuses": []any{map[string]any{
		"name": "api", "state": map[string]any{"waiting": map[string]any{"reason": "CrashLoopBackOff"}}}}}
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Modified, crashing))

	res := query(t, s, requestsPerNode)

	assert.Equal(t, []string{"node_name", "cpu_requested", "cpu_allocatable"}, res.Columns)
	assert.Equal(t, [][]any{{"n1", 1.5, 4.0}, {"n3", 1.4, 4.0}, {"n2", 1.0, 4.0}}, res.Rows)
}

// ten counts 1 to 10, one row each, each cell ten bytes of text.
const ten = `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 10)
	SELECT i, printf('%010d', i) AS text FROM n`

func TestAQueryStopsAtItsRowLimit(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)

	cut, err := s.Query(context.Background(), ten, 3, 1<<20)
	require.NoError(t, err)
	whole, err := s.Query(context.Background(), ten, 10, 1<<20)
	require.NoError(t, err)

	assert.Len(t, cut.Rows, 3)
	assert.True(t, cut.More)
	assert.Len(t, whole.Rows, 10)
	assert.False(t, whole.More)
}

// The byte limit counts text and blob cells; a row that would pass it is left out whole.
func TestAQueryStopsAtItsByteLimit(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)

	res, err := s.Query(context.Background(), ten, 100, 25)
	require.NoError(t, err)

	assert.Equal(t, [][]any{{int64(1), "0000000001"}, {int64(2), "0000000002"}}, res.Rows)
	assert.True(t, res.More)
}

func TestAStatementErrorIsAQueryError(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)

	_, err := s.Query(context.Background(), `SELECT nope FROM objects`, 10, 1<<20)

	var qe *QueryError
	require.ErrorAs(t, err, &qe)
	assert.Contains(t, qe.Message, "no such column: nope")
	assert.Equal(t, qe.Message, err.Error())
}

// slowPastTheFirstRow answers its first row at once and computes its second for minutes.
const slowPastTheFirstRow = `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 2)
	SELECT i, CASE WHEN i = 1 THEN 0 ELSE (
		WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 1000000000)
		SELECT count(*) FROM c) END AS v
	FROM n`

// queryError runs sql and answers the *QueryError it must fail with.
func queryError(t *testing.T, s *Store, sql string) *QueryError {
	t.Helper()
	_, err := s.Query(context.Background(), sql, 10, 1<<20)
	var qe *QueryError
	require.ErrorAs(t, err, &qe, sql)
	return qe
}

// A statement runs as a subquery, so only a query runs. Some pragmas change every
// connection in the process, and SQLite applies them while preparing, so the process's
// settings must be unchanged after each is refused.
func TestOnlyAQueryRuns(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	dir := t.TempDir()
	writer := db(t, s)
	t.Cleanup(func() {
		_, _ = writer.Exec(`PRAGMA temp_store_directory = ''`)
		_, _ = writer.Exec(`PRAGMA soft_heap_limit = 0`)
	})

	for _, sql := range []string{
		`PRAGMA temp_store_directory = '` + dir + `'`,
		`PRAGMA soft_heap_limit = 12345`,
		`ATTACH '` + dir + `/other.db' AS other`,
		`VACUUM INTO '` + dir + `/copy.db'`,
		`DROP TABLE main.objects`,
		`EXPLAIN SELECT 1`,
		`-- a comment alone`,
		`SELECT 1; SELECT 2`,
	} {
		assert.Contains(t, queryError(t, s, sql).Message, onlyOneQuery, sql)
	}

	var soft int64
	require.NoError(t, writer.QueryRow(`PRAGMA soft_heap_limit`).Scan(&soft))
	assert.Zero(t, soft)
	var tempDir string
	rows, err := writer.Query(`PRAGMA temp_store_directory`)
	require.NoError(t, err)
	for rows.Next() {
		require.NoError(t, rows.Scan(&tempDir))
	}
	require.NoError(t, rows.Close())
	assert.Empty(t, tempDir)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

// A value is bound to its placeholder, never pasted into the statement, so a quote
// or a semicolon in it is matched as written.
func TestAValueIsBoundToItsPlaceholder(t *testing.T) {
	ctx := context.Background()
	s := populated(t)
	const odd = `it's; here`
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, owned(podKind, "odd", odd, "")))

	res, err := s.Query(ctx, `SELECT uid, name FROM objects WHERE kind = ? AND name = ?`, 10, 1<<20, "Pod", odd)

	require.NoError(t, err)
	assert.Equal(t, [][]any{{"odd", odd}}, res.Rows)
}

func TestATrailingSemicolonRuns(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	for _, sql := range []string{`SELECT 1;`, "SELECT 1 ;  \n"} {
		assert.Equal(t, [][]any{{int64(1)}}, query(t, s, sql).Rows, sql)
	}
}

// A trailing unclosed /* would hide the wrap's tail and let the rest of the text run
// outside it; the statement prepared alone refuses the stray ")".
func TestACommentCannotEscapeTheWrap(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)

	qe := queryError(t, s, `SELECT 1) LIMIT 1), r AS (`+slowPastTheFirstRow+`) SELECT * FROM r /*`)

	assert.Contains(t, qe.Message, onlyOneQuery)
}

func TestATrailingLineCommentRuns(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	assert.Equal(t, [][]any{{int64(1)}}, query(t, s, `SELECT 1 -- done`).Rows)
}

func TestAQueryKeepsItsOrder(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	res := query(t, s, `SELECT i FROM (`+ten+`) ORDER BY i DESC`)
	assert.Equal(t, []any{int64(10)}, res.Rows[0])
	assert.Equal(t, []any{int64(1)}, res.Rows[9])
}

func TestARepeatedColumnNameIsNumbered(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	assert.Equal(t, []string{"a", "a:1"}, query(t, s, `SELECT 1 AS a, 2 AS a`).Columns)
}

// An error while the statement runs is SQLite's own: the statement was a query.
func TestARunTimeErrorIsSQLitesOwn(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)

	qe := queryError(t, s, `SELECT json('{')`)

	assert.Contains(t, qe.Message, "malformed JSON")
	assert.NotContains(t, qe.Message, onlyOneQuery)
}

// modernc interrupts only the step that fetches the first row, so a statement slow past it
// ends at its deadline only because the wrap runs all of it in that step.
func TestADeadlinePastTheFirstRowInterruptsTheQuery(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := s.Query(ctx, slowPastTheFirstRow, 10, 1<<20)

	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), testutil.Timeout)
}

// A query waits for one of the pool's connections only as long as its context allows.
func TestAQueryEndsWithItsContextBeforeItHasAConnection(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := s.Query(ctx, `SELECT 1`, 10, 1<<20)

	require.ErrorIs(t, err, context.Canceled)
}

// queryConnOf is a query connection with no wrap in front of it, as Query takes one.
func queryConnOf(t *testing.T, s *Store) *sql.Conn {
	t.Helper()
	f, err := s.file()
	require.NoError(t, err)
	conn, err := queryConn(context.Background(), f.queryDB.DB)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })
	return conn
}

func TestAQueryConnectionCannotWrite(t *testing.T) {
	t.Parallel()

	s := populated(t)
	conn := queryConnOf(t, s)

	_, err := conn.ExecContext(context.Background(), `DELETE FROM main.objects`)

	require.ErrorContains(t, err, "readonly")
	assert.Equal(t, 3, countRows(t, s, `SELECT count(*) FROM objects`))
}

// ATTACH and VACUUM INTO both open another file, which the attached-database limit
// refuses: a read-only connection can still attach a file that exists and write a copy.
func TestAQueryConnectionCannotAttach(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	dir := t.TempDir()
	other, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "other.db"))
	require.NoError(t, err)
	_, err = other.Exec(`CREATE TABLE t (x)`)
	require.NoError(t, err)
	require.NoError(t, other.Close())
	conn := queryConnOf(t, s)

	_, err = conn.ExecContext(context.Background(), `ATTACH '`+filepath.Join(dir, "other.db")+`' AS other`)
	require.Error(t, err)
	_, err = conn.ExecContext(context.Background(), `VACUUM INTO '`+filepath.Join(dir, "copy.db")+`'`)
	require.Error(t, err)

	assert.NoFileExists(t, filepath.Join(dir, "copy.db"))
}

// A view dropped and a temp table left on one connection do not reach the next query:
// objects.resource is a column of the view alone, so a reused connection, on which
// objects then names the table, would fail it.
func TestAQueryConnectionLeavesNothingForTheNext(t *testing.T) {
	t.Parallel()

	s := populated(t)
	conn := queryConnOf(t, s)
	_, err := conn.ExecContext(context.Background(), `DROP VIEW objects`)
	require.NoError(t, err)
	_, err = conn.ExecContext(context.Background(), `CREATE TEMP TABLE left_behind (x)`)
	require.NoError(t, err)
	require.NoError(t, conn.Close())

	res := query(t, s, `SELECT resource FROM objects WHERE uid = 'pod'`)
	left := query(t, s, `SELECT count(*) FROM temp.sqlite_master WHERE name = 'left_behind'`)

	assert.Equal(t, [][]any{{"pods"}}, res.Rows)
	assert.Equal(t, [][]any{{int64(0)}}, left.Rows)
}

// A reading's statements read the views and bind their values as Query does, on a
// connection the next reading takes again.
func TestReadOwnReadsTheViewsOnAKeptConnection(t *testing.T) {
	s := populated(t)
	for range 2 {
		require.NoError(t, s.ReadOwn(context.Background(), func(r Reading) error {
			res, err := r.Query(`SELECT resource FROM objects WHERE uid = ?`, 100, 1<<20, "pod")
			require.NoError(t, err)
			assert.Equal(t, [][]any{{"pods"}}, res.Rows)
			return nil
		}))
	}

	f, err := s.file()
	require.NoError(t, err)
	assert.Equal(t, 1, f.ownQueryDB.Stats().OpenConnections)
	assert.Zero(t, f.queryDB.Stats().OpenConnections)
}

// A reading's statements see the cache as its first did, whatever commits between
// them, and the next reading sees the commit.
func TestAReadingIsOneSnapshot(t *testing.T) {
	ctx := context.Background()
	s := populated(t)
	pods := func(r Reading) [][]any {
		res, err := r.Query(`SELECT name FROM objects WHERE kind = 'Pod' ORDER BY name`, 100, 1<<20)
		require.NoError(t, err)
		return res.Rows
	}

	require.NoError(t, s.ReadOwn(ctx, func(r Reading) error {
		before := pods(r)
		require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, owned(podKind, "pod-2", "api-7d9f-1", "rs")))
		assert.Equal(t, before, pods(r))
		return nil
	}))
	require.NoError(t, s.ReadOwn(ctx, func(r Reading) error {
		assert.Equal(t, [][]any{{"api-7d9f-0"}, {"api-7d9f-1"}}, pods(r))
		return nil
	}))
}

// prepares counts the statements s compiles from now on.
func prepares(t *testing.T, s *Store) *atomic.Int32 {
	t.Helper()
	f, err := s.file()
	require.NoError(t, err)
	n := new(atomic.Int32)
	f.onPrepare = func() { n.Add(1) }
	return n
}

// A statement a reading runs again is compiled once. Its row limit is part of it.
func TestAReadingCompilesARepeatOnce(t *testing.T) {
	s := populated(t)
	n := prepares(t, s)

	require.NoError(t, s.ReadOwn(context.Background(), func(r Reading) error {
		_, err := r.Query(`SELECT uid FROM objects ORDER BY uid`, 1, 1<<20)
		require.NoError(t, err)
		one, err := r.Query(`SELECT uid FROM objects ORDER BY uid`, 1, 1<<20)
		require.NoError(t, err)
		all, err := r.Query(`SELECT uid FROM objects ORDER BY uid`, 100, 1<<20)
		require.NoError(t, err)

		assert.Equal(t, [][]any{{"dep"}}, one.Rows)
		assert.True(t, one.More)
		assert.Equal(t, [][]any{{"dep"}, {"pod"}, {"rs"}}, all.Rows)
		assert.False(t, all.More)
		assert.Equal(t, int32(2), n.Load())
		return nil
	}))
}

// A statement compiles twice in its first reading, once for the reading and once for
// the file's pool, then never again.
func TestAFileCompilesAStatementOnce(t *testing.T) {
	s := populated(t)
	n := prepares(t, s)
	read := func() {
		t.Helper()
		require.NoError(t, s.ReadOwn(context.Background(), func(r Reading) error {
			res, err := r.Query(`SELECT uid FROM objects WHERE uid <> ? ORDER BY uid`, 2, 1<<20, "dep")
			require.NoError(t, err)
			assert.Equal(t, [][]any{{"pod"}, {"rs"}}, res.Rows)
			return nil
		}))
	}

	read()
	assert.Equal(t, int32(2), n.Load(), "the reading, then the pool's copy")
	read()
	assert.Equal(t, int32(2), n.Load(), "a later reading")
}

// Past the table's cap a statement compiles for each reading and is never kept, so
// texts built from data cannot grow the table.
func TestATextPastTheCapIsNotKept(t *testing.T) {
	s := populated(t)
	f, err := s.file()
	require.NoError(t, err)
	f.own.max = 1
	for _, text := range []string{`SELECT 1`, `SELECT 2`, `SELECT 1`} {
		require.NoError(t, s.ReadOwn(context.Background(), func(r Reading) error {
			_, err := r.Query(text, 10, 1<<20)
			return err
		}))
	}

	assert.NotNil(t, f.own.get(ownKey{`SELECT 1`, 10}))
	assert.Nil(t, f.own.get(ownKey{`SELECT 2`, 10}))
}

// Readings holding every connection of the pool can each meet a text the file has not
// compiled; all of them finish, and each text is kept.
func TestReadingsThatMissTogetherFinish(t *testing.T) {
	s := populated(t)
	f, err := s.file()
	require.NoError(t, err)
	var inside sync.WaitGroup
	inside.Add(queryPoolSize)
	done := make(chan error, queryPoolSize)
	for i := range queryPoolSize {
		go func() {
			done <- s.ReadOwn(context.Background(), func(r Reading) error {
				inside.Done()
				inside.Wait()
				_, err := r.Query(fmt.Sprintf(`SELECT %d FROM objects`, i), 10, 1<<20)
				return err
			})
		}()
	}
	for range queryPoolSize {
		require.NoError(t, testutil.Recv(t, done, "a reading"))
	}
	for i := range queryPoolSize {
		assert.NotNil(t, f.own.get(ownKey{fmt.Sprintf(`SELECT %d FROM objects`, i), 10}))
	}
}

// A reading that fails leaves its connection with no transaction open, so the next
// reading on it sees the cache as it is.
func TestAFailedReadingEndsItsTransaction(t *testing.T) {
	ctx := context.Background()
	s := populated(t)
	failed := errors.New("failed")

	require.ErrorIs(t, s.ReadOwn(ctx, func(r Reading) error {
		_, err := r.Query(`SELECT 1`, 10, 1<<20)
		require.NoError(t, err)
		return failed
	}), failed)
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, owned(podKind, "pod-2", "api-7d9f-1", "rs")))
	require.NoError(t, s.ReadOwn(ctx, func(r Reading) error {
		res, err := r.Query(`SELECT count(*) FROM objects WHERE kind = 'Pod'`, 10, 1<<20)
		require.NoError(t, err)
		assert.Equal(t, [][]any{{int64(2)}}, res.Rows)
		return nil
	}))
}

func TestAValuePastTheLengthLimitFails(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)

	qe := queryError(t, s, `SELECT length(zeroblob(17 * 1024 * 1024))`)

	assert.Contains(t, qe.Message, "too big")
	assert.NotContains(t, qe.Message, onlyOneQuery)
}

// queryResult is one Query's answer, for a test that runs it on a goroutine.
type queryResult struct {
	res QueryResult
	err error
}

// runQuery runs sql on its own goroutine and delivers what it answers.
func runQuery(s *Store, sql string) <-chan queryResult {
	out := make(chan queryResult, 1)
	go func() {
		res, err := s.Query(context.Background(), sql, 10, 1<<20)
		out <- queryResult{res, err}
	}()
	return out
}

// A clear cancels the file's queries rather than waiting them out: this one runs for
// minutes and has no deadline of its own. It answers the clear, which the reader above it
// reads as a cache gone rather than broken.
func TestAQueryInterruptedByAClearAnswersErrCleared(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	s, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	t.Cleanup(s.Release)
	f, err := s.file()
	require.NoError(t, err)
	running := testutil.NewSignal()
	f.onQuery = func() { running.Fire() }

	done := runQuery(s, slowPastTheFirstRow)
	running.Wait(t, "the query to start")
	testutil.WaitReturn(t, func() { require.NoError(t, m.Clear(1)) }, "the clear")

	require.ErrorIs(t, testutil.Recv(t, done, "the query").err, ErrCleared)
}

// A close waits for its queries' connections before the file goes, which Windows needs to
// delete it.
func TestACloseWaitsForItsQueries(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	s, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	t.Cleanup(s.Release)
	f, err := s.file()
	require.NoError(t, err)
	held, release := testutil.NewSignal(), make(chan struct{})
	f.afterQuery = func() {
		held.Fire()
		<-release
	}

	done := runQuery(s, `SELECT 1`)
	held.Wait(t, "the query to hold its connection")
	cleared := make(chan error, 1)
	go func() { cleared <- m.Clear(1) }()

	// A negative assertion: nothing marks the moment a close would wrongly return, so it is
	// given a window, and fails the instant the clear returns inside it.
	testutil.NoRecv(t, cleared, 100*time.Millisecond, "the clear, while a query holds its connection")
	close(release)

	require.NoError(t, testutil.Recv(t, cleared, "the clear"))
	require.NoError(t, testutil.Recv(t, done, "the query").err)
}

// A clear closes the statements its file compiled for readings, with its pools.
func TestAClearClosesTheReadingsStatements(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	s, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	t.Cleanup(s.Release)
	f, err := s.file()
	require.NoError(t, err)
	for range 2 {
		require.NoError(t, s.ReadOwn(context.Background(), func(r Reading) error {
			_, err := r.Query(`SELECT 1`, 10, 1<<20)
			return err
		}))
	}
	stmt := f.own.get(ownKey{`SELECT 1`, 10})
	require.NotNil(t, stmt)

	require.NoError(t, m.Clear(1))

	_, err = stmt.QueryContext(context.Background())
	require.ErrorContains(t, err, "statement is closed")
}

func TestAReadingAfterACloseIsClosed(t *testing.T) {
	t.Parallel()

	err := closedStore(t).ReadOwn(context.Background(), func(Reading) error { return nil })
	require.ErrorIs(t, err, ErrClosed)
}

// A reading refuses a second statement as Query does, before it compiles anything.
func TestAReadingRunsOneStatement(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	require.NoError(t, s.ReadOwn(context.Background(), func(r Reading) error {
		_, err := r.Query(`SELECT 1; SELECT 2`, 10, 1<<20)
		var qe *QueryError
		require.ErrorAs(t, err, &qe)
		assert.Equal(t, onlyOneQuery, qe.Message)
		return nil
	}))
}

func TestAQueryAfterACloseIsClosed(t *testing.T) {
	t.Parallel()

	_, err := closedStore(t).Query(context.Background(), `SELECT 1`, 10, 1<<20)
	require.ErrorIs(t, err, ErrClosed)
}

// body() is JSON text for a stored body and NULL for anything else, as a watch serves a body
// that will not load.
func TestBodyIsNullForWhatIsNotABody(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	res := query(t, s, `SELECT body(NULL), body(x'00'), body('text')`)
	assert.Equal(t, [][]any{{nil, nil, nil}}, res.Rows)
}

func TestTheByteLimitCountsBlobs(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)

	res, err := s.Query(context.Background(), `SELECT zeroblob(10) UNION ALL SELECT zeroblob(10)`, 10, 15)

	require.NoError(t, err)
	assert.Len(t, res.Rows, 1)
	assert.True(t, res.More)
}

func TestACancelledQueryAnswersItsContext(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := s.Query(ctx, `SELECT 1`, 10, 1<<20)

	require.ErrorIs(t, err, context.Canceled)
}

// A small blob can inflate to far more than a query may build, so body() stops at the
// length limit rather than decompressing it all first.
func TestBodyStopsAtTheLengthLimit(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	bomb, err := compressRaw(make([]byte, 2*queryMaxLength))
	require.NoError(t, err)

	qe := queryError(t, s, `SELECT length(body(x'`+hex.EncodeToString(bomb)+`'))`)

	assert.Contains(t, qe.Message, "past the 16 MiB limit")
}

// labeledPod is a Pod of the given uid in namespace ns carrying the given labels.
func labeledPod(uid, ns string, labels map[string]any) *unstructured.Unstructured {
	return obj(map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"uid": uid, "name": uid, "namespace": ns, "resourceVersion": "1", "labels": labels},
	})
}

// selecting is an object of kind k, of the given uid in namespace ns, with the given spec.
func selecting(k Kind, uid, ns string, spec map[string]any) *unstructured.Unstructured {
	return obj(map[string]any{
		"apiVersion": k.APIVersion, "kind": k.Kind,
		"metadata": map[string]any{"uid": uid, "name": uid, "namespace": ns, "resourceVersion": "1"},
		"spec":     spec,
	})
}

func TestTheSelectsViewMatchesPods(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	networkPolicyKind := Kind{APIVersion: "networking.k8s.io/v1", Kind: "NetworkPolicy", Resource: "networkpolicies"}
	pdbKind := Kind{APIVersion: "policy/v1", Kind: "PodDisruptionBudget", Resource: "poddisruptionbudgets"}
	expressions := func(exprs ...map[string]any) map[string]any {
		list := []any{}
		for _, e := range exprs {
			list = append(list, e)
		}
		return map[string]any{"selector": map[string]any{"matchExpressions": list}}
	}
	for _, p := range []*unstructured.Unstructured{
		labeledPod("web-1", "prod", map[string]any{"app": "web", "tier": "front"}),
		labeledPod("web-2", "prod", map[string]any{"app": "web"}),
		labeledPod("db-1", "prod", map[string]any{"app": "db"}),
		labeledPod("bare", "prod", nil),
		labeledPod("web-3", "other", map[string]any{"app": "web"}),
	} {
		require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, p))
	}
	// Not a Pod, so selected by nothing, whatever its labels.
	rs := selecting(replicaSetKind, "rs", "prod", map[string]any{})
	rs.SetLabels(map[string]string{"app": "web"})
	require.NoError(t, s.ApplyChange(ctx, replicaSetKind, watch.Added, rs))

	for _, sel := range []struct {
		k    Kind
		uid  string
		ns   string
		spec map[string]any
	}{
		{serviceKind, "svc", "prod", map[string]any{"selector": map[string]any{"app": "web"}}},
		{serviceKind, "svc-other", "other", map[string]any{"selector": map[string]any{"app": "web"}}},
		{networkPolicyKind, "np-all", "prod", map[string]any{"podSelector": map[string]any{}}},
		{deploymentKind, "dep-db", "prod", map[string]any{"selector": map[string]any{"matchLabels": map[string]any{"app": "db"}}}},
		{pdbKind, "pdb-none", "prod", map[string]any{"minAvailable": int64(1)}},
		{deploymentKind, "in", "prod", expressions(map[string]any{"key": "app", "operator": "In", "values": []any{"web", "db"}})},
		{deploymentKind, "notin", "prod", expressions(map[string]any{"key": "tier", "operator": "NotIn", "values": []any{"front"}})},
		{deploymentKind, "exists", "prod", expressions(map[string]any{"key": "tier", "operator": "Exists"})},
		{deploymentKind, "absent", "prod", expressions(map[string]any{"key": "tier", "operator": "DoesNotExist"})},
		{deploymentKind, "both", "prod", map[string]any{"selector": map[string]any{
			"matchLabels":      map[string]any{"app": "web"},
			"matchExpressions": []any{map[string]any{"key": "tier", "operator": "Exists"}},
		}}},
	} {
		require.NoError(t, s.ApplyChange(ctx, sel.k, watch.Added, selecting(sel.k, sel.uid, sel.ns, sel.spec)))
	}

	res := query(t, s, `SELECT selector_uid, pod_uid FROM selects ORDER BY selector_uid, pod_uid`)
	assert.Equal(t, [][]any{
		{"absent", "bare"}, {"absent", "db-1"}, {"absent", "web-2"},
		{"both", "web-1"},
		{"dep-db", "db-1"},
		{"exists", "web-1"},
		{"in", "db-1"}, {"in", "web-1"}, {"in", "web-2"},
		{"notin", "bare"}, {"notin", "db-1"}, {"notin", "web-2"},
		{"np-all", "bare"}, {"np-all", "db-1"}, {"np-all", "web-1"}, {"np-all", "web-2"},
		{"svc", "web-1"}, {"svc", "web-2"},
		{"svc-other", "web-3"},
	}, res.Rows)

	one := query(t, s, `SELECT selector_uid FROM selects WHERE pod_uid = 'web-3'`)
	assert.Equal(t, [][]any{{"svc-other"}}, one.Rows)

	// A deleted selector, and a deleted Pod, keep their rows and select nothing.
	require.NoError(t, s.ApplyChange(ctx, serviceKind, watch.Deleted,
		selecting(serviceKind, "svc-other", "other", map[string]any{"selector": map[string]any{"app": "web"}})))
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Deleted,
		labeledPod("web-2", "prod", map[string]any{"app": "web"})))
	require.Equal(t, 1, countRows(t, s, `SELECT COUNT(*) FROM selectors WHERE object_uid = 'svc-other'`))
	require.Equal(t, 1, countRows(t, s, `SELECT COUNT(*) FROM labels WHERE object_uid = 'web-2'`))
	assert.Empty(t, query(t, s, `SELECT * FROM selects WHERE selector_uid = 'svc-other' OR pod_uid = 'web-2'`).Rows)
}

func TestTheRefsViewResolvesTargets(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	clusterRoleKind := Kind{APIVersion: rbacGroup + "/v1", Kind: "ClusterRole", Resource: "clusterroles"}
	bindingKind := Kind{APIVersion: rbacGroup + "/v1", Kind: "RoleBinding", Resource: "rolebindings"}
	widgetV1 := Kind{APIVersion: "example.com/v1", Kind: "Widget", Resource: "widgets"}
	hpaKind := Kind{APIVersion: "autoscaling/v2", Kind: "HorizontalPodAutoscaler", Resource: "horizontalpodautoscalers"}
	var rows []KindCatalogRow
	for _, k := range []Kind{podKind, configMapKind, clusterRoleKind, bindingKind, widgetV1, hpaKind,
		{APIVersion: "v1", Kind: "Secret", Resource: "secrets"},
		// The same kind at a second version: the lookup must not double a row.
		{APIVersion: "example.com/v2", Kind: "Widget", Resource: "widgets"},
	} {
		rows = append(rows, KindCatalogRow{APIVersion: k.APIVersion, Kind: k.Kind, Resource: k.Resource, Scope: ScopeNamespaced})
	}
	require.NoError(t, s.SyncKindCatalog(ctx, rows, true, 1))
	for _, r := range rows {
		require.NoError(t, s.SetCookie(ctx, r.APIVersion, r.Resource, "1"))
	}

	for _, o := range []struct {
		k Kind
		u *unstructured.Unstructured
	}{
		{configMapKind, selecting(configMapKind, "cm", "prod", nil)},
		{clusterRoleKind, obj(map[string]any{"apiVersion": clusterRoleKind.APIVersion, "kind": "ClusterRole",
			"metadata": map[string]any{"uid": "view", "name": "view", "resourceVersion": "1"}})},
		{widgetV1, selecting(widgetV1, "w", "prod", nil)},
		{podKind, obj(map[string]any{"apiVersion": "v1", "kind": "Pod",
			"metadata": map[string]any{"uid": "pod", "name": "pod", "namespace": "prod", "resourceVersion": "1"},
			"spec": map[string]any{"volumes": []any{
				map[string]any{"name": "a", "configMap": map[string]any{"name": "cm"}},
				map[string]any{"name": "b", "secret": map[string]any{"secretName": "missing"}},
			}}})},
		{bindingKind, obj(map[string]any{"apiVersion": bindingKind.APIVersion, "kind": "RoleBinding",
			"metadata": map[string]any{"uid": "rb", "name": "rb", "namespace": "prod", "resourceVersion": "1"},
			"roleRef":  map[string]any{"apiGroup": rbacGroup, "kind": "ClusterRole", "name": "view"}})},
		{hpaKind, selecting(hpaKind, "hpa", "prod", map[string]any{
			"scaleTargetRef": map[string]any{"apiVersion": "example.com/v1", "kind": "Widget", "name": "w"}})},
	} {
		require.NoError(t, s.ApplyChange(ctx, o.k, watch.Added, o.u))
	}

	res := query(t, s, `SELECT object_uid, path, to_namespace, to_uid, is_to_kind_listed FROM refs ORDER BY object_uid, path`)
	assert.Equal(t, [][]any{
		{"hpa", "$.spec.scaleTargetRef", "prod", "w", int64(1)},
		{"pod", "$.spec.volumes[0].configMap.name", "prod", "cm", int64(1)},
		{"pod", "$.spec.volumes[1].secret.secretName", "prod", nil, int64(1)},
		{"rb", "$.roleRef", "", "view", int64(1)},
	}, res.Rows)
}

// to_listed is 1 only while the target's kind has a completed list on disk.
func TestTheRefsViewSaysWhenItCannotTell(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.SyncKindCatalog(ctx, []KindCatalogRow{podRow,
		{APIVersion: "v1", Kind: "Secret", Resource: "secrets", Scope: ScopeNamespaced}}, true, 1))
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, obj(map[string]any{"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"uid": "pod", "name": "pod", "namespace": "prod", "resourceVersion": "1"},
		"spec": map[string]any{
			"volumes":            []any{map[string]any{"name": "a", "secret": map[string]any{"secretName": "creds"}}},
			"serviceAccountName": "api",
		}})))
	listed := func() [][]any {
		return query(t, s, `SELECT to_kind, is_to_kind_listed FROM refs ORDER BY to_kind`).Rows
	}

	// A catalog row and no list; and a kind the catalog does not hold.
	assert.Equal(t, [][]any{{"Secret", int64(0)}, {"ServiceAccount", int64(0)}}, listed())

	session := beginReplace(t, s, secretKind)
	require.NoError(t, session.WritePage(ctx, nil))
	_, err := session.Commit(ctx, "10")
	require.NoError(t, err)
	assert.Equal(t, [][]any{{"Secret", int64(1)}, {"ServiceAccount", int64(0)}}, listed())

	// A relist under way has cleared its kind's list.
	session = beginReplace(t, s, secretKind)
	require.NoError(t, session.WritePage(ctx, nil))
	assert.Equal(t, [][]any{{"Secret", int64(0)}, {"ServiceAccount", int64(0)}}, listed())
	_, err = session.Commit(ctx, "11")
	require.NoError(t, err)

	require.NoError(t, s.ClearKind(ctx, secretKind))
	assert.Equal(t, [][]any{{"Secret", int64(0)}, {"ServiceAccount", int64(0)}}, listed())
}

// syntheticCache is the spec's measure of the step-4 views: 10,000 Pods and 2,000 selectors
// in 50 namespaces, each selector of two terms, and each Pod making five references to 2,000
// ConfigMaps and Secrets of which half exist. Every kind is listed, as a relist leaves it.
func syntheticCache(b *testing.B) *Store {
	b.Helper()
	ctx := context.Background()
	s := newTestStore(b)

	kinds := []Kind{podKind, configMapKind, secretKind, serviceKind, deploymentKind}
	var rows []KindCatalogRow
	for _, k := range kinds {
		rows = append(rows, KindCatalogRow{APIVersion: k.APIVersion, Kind: k.Kind, Resource: k.Resource, Scope: ScopeNamespaced})
	}
	require.NoError(b, s.SyncKindCatalog(ctx, rows, true, 1))

	const namespaces, podsPer, selectorsPer, targetsPer = 50, 200, 40, 20
	bodies := map[Kind][]*unstructured.Unstructured{}
	add := func(k Kind, u *unstructured.Unstructured) { bodies[k] = append(bodies[k], u) }
	for n := range namespaces {
		ns := fmt.Sprintf("ns-%02d", n)
		// Half of each namespace's targets exist.
		for i := range targetsPer / 2 {
			cm := selecting(configMapKind, fmt.Sprintf("%s-cm-%d", ns, i), ns, nil)
			cm.SetName(fmt.Sprintf("cm-%d", i))
			add(configMapKind, cm)
			secret := selecting(secretKind, fmt.Sprintf("%s-sec-%d", ns, i), ns, nil)
			secret.SetName(fmt.Sprintf("sec-%d", i))
			add(secretKind, secret)
		}
		for i := range podsPer {
			ref := func(k int) string { return fmt.Sprint((i + k) % targetsPer) }
			p := labeledPod(fmt.Sprintf("%s-pod-%d", ns, i), ns, map[string]any{
				"app": fmt.Sprintf("a%d", i%10), "tier": fmt.Sprintf("t%d", i%3)})
			p.Object["spec"] = map[string]any{
				"volumes": []any{
					map[string]any{"name": "a", "configMap": map[string]any{"name": "cm-" + ref(0)}},
					map[string]any{"name": "b", "secret": map[string]any{"secretName": "sec-" + ref(0)}},
					map[string]any{"name": "c", "projected": map[string]any{"sources": []any{
						map[string]any{"configMap": map[string]any{"name": "cm-" + ref(2)}}}}},
				},
				"containers": []any{map[string]any{"name": "api",
					"env": []any{map[string]any{"name": "A", "valueFrom": map[string]any{
						"configMapKeyRef": map[string]any{"name": "cm-" + ref(1), "key": "k"}}}},
					"envFrom": []any{map[string]any{"secretRef": map[string]any{"name": "sec-" + ref(1)}}},
				}},
			}
			add(podKind, p)
		}
		for i := range selectorsPer {
			uid := fmt.Sprintf("%s-sel-%d", ns, i)
			if i%2 == 0 {
				add(serviceKind, selecting(serviceKind, uid, ns, map[string]any{"selector": map[string]any{
					"app": fmt.Sprintf("a%d", i%10), "tier": fmt.Sprintf("t%d", i%3)}}))
				continue
			}
			add(deploymentKind, selecting(deploymentKind, uid, ns, map[string]any{"selector": map[string]any{
				"matchExpressions": []any{
					map[string]any{"key": "app", "operator": "In", "values": []any{fmt.Sprintf("a%d", i%10)}},
					map[string]any{"key": "tier", "operator": "NotIn", "values": []any{fmt.Sprintf("t%d", i%3)}},
				}}}))
		}
	}
	for _, k := range kinds {
		session, err := s.BeginReplace(k)
		require.NoError(b, err)
		for page := range slices.Chunk(bodies[k], 500) {
			require.NoError(b, session.WritePage(ctx, page))
		}
		_, err = session.Commit(ctx, "1")
		require.NoError(b, err)
	}
	return s
}

// benchQuery times one statement over s, each run returning at least one row.
func benchQuery(b *testing.B, s *Store, sql string) {
	b.Helper()
	ctx := context.Background()
	for b.Loop() {
		res, err := s.Query(ctx, sql, 2000, 1<<20)
		require.NoError(b, err)
		require.NotEmpty(b, res.Rows)
	}
}

func BenchmarkSelects(b *testing.B) {
	s := syntheticCache(b)
	b.Run("every row", func(b *testing.B) { benchQuery(b, s, `SELECT count(*) FROM selects`) })
	b.Run("one selector", func(b *testing.B) {
		benchQuery(b, s, `SELECT pod_uid FROM selects WHERE selector_uid = 'ns-25-sel-7'`)
	})
	b.Run("one pod", func(b *testing.B) {
		benchQuery(b, s, `SELECT selector_uid FROM selects WHERE pod_uid = 'ns-25-pod-17'`)
	})
}

func BenchmarkRefs(b *testing.B) {
	s := syntheticCache(b)
	b.Run("missing targets", func(b *testing.B) {
		benchQuery(b, s, `SELECT count(*) FROM refs WHERE to_uid IS NULL`)
	})
}

// A reference finds its target through the catalog and objects_kind_namespace_name, every column
// known. With no statistics the planner prefers objects_namespace_kind, which walks every object of
// the namespace for each reference: twenty times slower over the benchmark's cache.
func TestTheRefsViewFindsATargetByItsIndex(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	rows, err := queryConnOf(t, s).QueryContext(context.Background(),
		`EXPLAIN QUERY PLAN SELECT count(*) FROM refs WHERE to_uid IS NULL`)
	require.NoError(t, err)
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, notUsed int
		var detail string
		require.NoError(t, rows.Scan(&id, &parent, &notUsed, &detail))
		plan = append(plan, detail)
	}
	require.NoError(t, rows.Err())

	assert.Contains(t, plan, "SEARCH k USING INDEX kind_catalog_kind (kind=?)")
	assert.Contains(t, plan, "SEARCH o USING INDEX objects_kind_namespace_name (api_version=? AND kind=? AND namespace=? AND name=?)")
}

// crashLoopSeen is the note's example (docs/notes/kubequery.md), as the model would send it,
// at in milliseconds.
const crashLoopSeen = `SELECT p.namespace, p.name AS pod, c.name AS container,
       h.at AS earliest_seen
FROM containers c
JOIN objects p ON p.uid = c.pod_uid
JOIN container_status_history h ON h.pod_uid = c.pod_uid AND h.name = c.name
WHERE c.reason = 'CrashLoopBackOff'
  AND h.seq = (SELECT min(x.seq) FROM container_status_history x
               WHERE x.pod_uid = c.pod_uid AND x.name = c.name AND x.reason = 'CrashLoopBackOff')`

// The example names the first CrashLoopBackOff the history holds: not an earlier restart that
// ended cleanly, and not a later row whose at a clock set back made the smaller.
func TestTheCrashLoopExampleFindsTheFirstLoopSeen(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	var at int64
	openFileOf(t, s).now = func() int64 { return at }
	for i, u := range []*unstructured.Unstructured{
		podWithStatuses("uid-1", "1", ctr{name: "app", status: running(true, 0)}),
		podWithStatuses("uid-1", "2", ctr{name: "app", status: running(true, 1, "Completed", int64(0))}),
		podWithStatuses("uid-1", "3", ctr{name: "app", status: waiting("CrashLoopBackOff", 2, "Error", int64(1))}),
		podWithStatuses("uid-1", "4", ctr{name: "app", status: running(false, 3, "Error", int64(1))}),
		podWithStatuses("uid-1", "5", ctr{name: "app", status: waiting("CrashLoopBackOff", 3, "Error", int64(1))}),
	} {
		at = int64(i+1) * 1000
		applyAll(t, s, podKind, u)
	}
	_, err := db(t, s).ExecContext(context.Background(),
		`UPDATE container_status_history SET at = 500 WHERE seq = (SELECT max(seq) FROM container_status_history)`)
	require.NoError(t, err)

	assert.Equal(t, [][]any{{"prod", "api-0", "app", int64(3000)}}, query(t, s, crashLoopSeen).Rows)
}

func TestTheSpecChangesView(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	ctx := context.Background()

	changedDeployment(t, s, "live")
	changedDeployment(t, s, "gone")
	deleteDeployment(t, s, "gone")
	applyAll(t, s, configMapKind, settings("1", "info"))
	require.NoError(t, s.ApplyChange(ctx, configMapKind, watch.Deleted, settings("1", "info")))
	applyAll(t, s, podKind, owned(podKind, "pod", "api-0", "rs"))
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Deleted, owned(podKind, "pod", "api-0", "rs")))

	res := query(t, s, `SELECT object_uid, operation, api_group, kind, namespace, name, changes_json IS NOT NULL, is_truncated,
		last_body ->> '$.data.level', seq = (SELECT seq FROM deleted_objects d WHERE d.uid = spec_changes.object_uid)
		FROM spec_changes ORDER BY object_uid, operation DESC`)
	assert.Equal(t, [][]any{
		{"cm", "delete", "", "ConfigMap", "shop", "settings", int64(0), nil, "info", int64(1)},
		{"gone", "update", "apps", "Deployment", "shop", "api", int64(1), int64(0), nil, int64(0)},
		{"gone", "delete", "apps", "Deployment", "shop", "api", int64(0), nil, nil, int64(1)},
		{"live", "update", "apps", "Deployment", "shop", "api", int64(1), int64(0), nil, nil},
	}, res.Rows, "a controlled Pod's delete is not a row")

	// A top-level delete whose body the budget dropped is still a row.
	_, err := db(t, s).ExecContext(ctx, `UPDATE deleted_objects SET raw_json = NULL WHERE uid = 'cm'`)
	require.NoError(t, err)
	res = query(t, s, `SELECT object_uid, operation, seq IS NOT NULL, last_body FROM spec_changes WHERE object_uid = 'cm'`)
	assert.Equal(t, [][]any{{"cm", "delete", int64(1), nil}}, res.Rows)

	// A top-level object a relist found missing left the cache; the cluster may still have it.
	other := settings("1", "info")
	other.SetUID("other-cm")
	other.SetName("other")
	applyAll(t, s, configMapKind, other)
	relist(t, s, configMapKind)
	res = query(t, s, `SELECT operation, is_relisted FROM spec_changes WHERE object_uid = 'other-cm'`)
	assert.Equal(t, [][]any{{"left-cache", int64(1)}}, res.Rows)

	// The watch's delete then confirms the cluster deleted it, and the row stays relisted: the
	// cache saw it gone after a gap, so its order against another change is unknown.
	require.NoError(t, s.ApplyChange(ctx, configMapKind, watch.Deleted, other))
	res = query(t, s, `SELECT operation, is_relisted FROM spec_changes WHERE object_uid = 'other-cm'`)
	assert.Equal(t, [][]any{{"delete", int64(1)}}, res.Rows)
}

// suspectsPod is the Pod of suspectsCache: api-1's, on node-1, mounting the ConfigMap settings,
// its container in state.
func suspectsPod(rv string, state map[string]any) *unstructured.Unstructured {
	return obj(map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{
			"uid": "pod", "name": "api-1-x", "namespace": "shop", "resourceVersion": rv,
			"labels": map[string]any{"app": "api"},
			"ownerReferences": []any{map[string]any{
				"apiVersion": "apps/v1", "kind": "ReplicaSet", "name": "api-1", "uid": "rs", "controller": true,
			}},
		},
		"spec": map[string]any{
			"nodeName":   "node-1",
			"containers": []any{map[string]any{"name": "app", "image": "shop/api:1"}},
			"volumes":    []any{map[string]any{"name": "cfg", "configMap": map[string]any{"name": "settings"}}},
		},
		"status": map[string]any{"phase": "Running", "containerStatuses": []any{map[string]any{
			"name": "app", "ready": false, "restartCount": int64(1), "state": state,
		}}},
	})
}

// appStatus is the status of a suspectsPod's container.
func appStatus(pod *unstructured.Unstructured) map[string]any {
	return pod.Object["status"].(map[string]any)["containerStatuses"].([]any)[0].(map[string]any)
}

// backingOff is the state of a container in a crash loop.
func backingOff() map[string]any {
	return map[string]any{"waiting": map[string]any{"reason": "CrashLoopBackOff"}}
}

// workload is a Deployment, or a ReplicaSet owned by owner, whose template mounts settings.
func workload(k Kind, uid, name, owner, rv string, replicas int64) *unstructured.Unstructured {
	meta := map[string]any{"uid": uid, "name": name, "namespace": "shop", "resourceVersion": rv}
	if owner != "" {
		meta["ownerReferences"] = []any{map[string]any{
			"apiVersion": "apps/v1", "kind": "Deployment", "name": "api", "uid": owner, "controller": true,
		}}
	}
	return obj(map[string]any{
		"apiVersion": k.APIVersion, "kind": k.Kind, "metadata": meta,
		"spec": map[string]any{
			"replicas": replicas,
			"selector": map[string]any{"matchLabels": map[string]any{"app": "api"}},
			"template": map[string]any{"spec": map[string]any{
				"containers": []any{map[string]any{"name": "app", "image": "shop/api:1"}},
				"volumes":    []any{map[string]any{"name": "cfg", "configMap": map[string]any{"name": "settings"}}},
			}},
		},
	})
}

// node is the Node node-1, labelled zone.
func node(rv, zone string) *unstructured.Unstructured {
	return obj(map[string]any{
		"apiVersion": "v1", "kind": "Node",
		"metadata": map[string]any{"uid": "node", "name": "node-1", "resourceVersion": rv,
			"labels": map[string]any{"zone": zone}},
	})
}

// shopService is the Service svc of suspectsCache, selecting by selector.
func shopService(rv string, selector map[string]any) *unstructured.Unstructured {
	svc := service("svc", rv, selector)
	svc.SetNamespace("shop")
	return svc
}

// suspectsCache holds a Deployment that owns a ReplicaSet that owns a Pod on node-1, each
// naming the ConfigMap settings, and a Service selecting the Pod.
func suspectsCache(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.SyncKindCatalog(ctx, []KindCatalogRow{
		podRow, deploymentRow,
		{APIVersion: "apps/v1", Kind: "ReplicaSet", Resource: "replicasets", Scope: ScopeNamespaced},
		{APIVersion: "v1", Kind: "ConfigMap", Resource: "configmaps", Scope: ScopeNamespaced},
		{APIVersion: "v1", Kind: "Service", Resource: "services", Scope: ScopeNamespaced},
		{APIVersion: "v1", Kind: "Node", Resource: "nodes", Scope: ScopeCluster},
	}, true, 1))
	require.NoError(t, s.ApplyChange(ctx, nodeKind, watch.Added, node("1", "a")))
	require.NoError(t, s.ApplyChange(ctx, configMapKind, watch.Added, settings("1", "info")))
	require.NoError(t, s.ApplyChange(ctx, deploymentKind, watch.Added, workload(deploymentKind, "dep", "api", "", "1", 2)))
	require.NoError(t, s.ApplyChange(ctx, replicaSetKind, watch.Added, workload(replicaSetKind, "rs", "api-1", "dep", "1", 2)))
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added,
		suspectsPod("1", map[string]any{"running": map[string]any{}})))
	require.NoError(t, s.ApplyChange(ctx, serviceKind, watch.Added, shopService("1", map[string]any{"app": "api"})))
	return s
}

// relatedOf is the related view's rows for uid, as relation and related_uid, in order.
func relatedOf(t *testing.T, s *Store, uid string) [][]any {
	t.Helper()
	return query(t, s, `SELECT relation, related_uid FROM related WHERE object_uid = '`+uid+`'
		ORDER BY relation, related_uid`).Rows
}

func TestTheRelatedViewOfALivePod(t *testing.T) {
	t.Parallel()
	s := suspectsCache(t)

	assert.Equal(t, [][]any{
		{"node", "node"},
		{"owner", "dep"},
		{"owner", "rs"},
		{"ref", "cm"},
		{"selector", "dep"},
		{"selector", "rs"},
		{"selector", "svc"},
		{"self", "pod"},
	}, relatedOf(t, s, "pod"), "settings once, though the Pod and both owners name it")
}

func TestTheRelatedViewEndsAnOwnerCycle(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	_, err := db(t, s).ExecContext(context.Background(), `
		INSERT INTO deleted_objects (uid, api_version, kind, namespace, name, owner_uid, created_at, seq, deleted_at, is_relisted)
		VALUES ('a', 'apps/v1', 'ReplicaSet', 'shop', 'a', 'b', 0, 1, 0, 0),
		       ('b', 'apps/v1', 'ReplicaSet', 'shop', 'b', 'a', 0, 2, 0, 0);
		INSERT INTO owner_refs (child_uid, owner_uid, is_controller, owner_api_group, owner_kind) VALUES ('a', 'b', 1, '', 'Pod'), ('b', 'a', 1, '', 'Pod')`)
	require.NoError(t, err)

	assert.Equal(t, [][]any{{"owner", "a"}, {"owner", "b"}, {"self", "a"}}, relatedOf(t, s, "a"))
	assert.Equal(t, [][]any{{int64(8)}}, query(t, s, `SELECT max(depth) FROM owner_chain WHERE object_uid = 'a'`).Rows)
}

func TestTheRelatedViewMatchesADeletedReferenceByName(t *testing.T) {
	t.Parallel()
	s := suspectsCache(t)
	ctx := context.Background()

	require.NoError(t, s.ApplyChange(ctx, configMapKind, watch.Deleted, settings("2", "info")))
	// Another group's object of the same kind and name is not the one the Pod names.
	_, err := db(t, s).ExecContext(ctx, `
		INSERT INTO deleted_objects (uid, api_version, kind, namespace, name, created_at, seq, deleted_at, is_relisted)
		VALUES ('other', 'example.com/v1', 'ConfigMap', 'shop', 'settings', 0, 99, 0, 0)`)
	require.NoError(t, err)

	rows := relatedOf(t, s, "pod")
	assert.Contains(t, rows, []any{"ref-by-name", "cm"})
	assert.NotContains(t, rows, []any{"ref-by-name", "other"})
	assert.NotContains(t, rows, []any{"ref", "cm"}, "the ConfigMap is not live")
}

func TestTheRelatedViewOfADeletedPod(t *testing.T) {
	t.Parallel()
	s := suspectsCache(t)
	ctx := context.Background()

	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Deleted, suspectsPod("2", map[string]any{})))
	require.NoError(t, s.ApplyChange(ctx, replicaSetKind, watch.Deleted, workload(replicaSetKind, "rs", "api-1", "dep", "2", 2)))

	assert.Equal(t, [][]any{
		{"node-by-name", "node"},
		{"owner", "dep"},
		{"owner", "rs"},
		{"ref", "cm"},
		{"self", "pod"},
	}, relatedOf(t, s, "pod"), "the Deployment's template names the ConfigMap")

	// With the ReplicaSet's row gone with what it kept, as the janitor trims one, the chain ends
	// there, and the Pod keeps what it named.
	_, err := db(t, s).ExecContext(ctx, `DELETE FROM deleted_objects WHERE uid = 'rs'`)
	require.NoError(t, err)
	require.NoError(t, openFileOf(t, s).set.InTx(ctx, func(st stmts) error {
		return deleteKeptRows(ctx, st, []string{"rs"})
	}))
	assert.Equal(t, [][]any{{"node-by-name", "node"}, {"ref", "cm"}, {"self", "pod"}}, relatedOf(t, s, "pod"))
}

// nodeAt is the Node node-1 under uid, created at created.
func nodeAt(uid string, created time.Time) *unstructured.Unstructured {
	u := node("1", "a")
	u.SetUID(types.UID(uid))
	u.SetCreationTimestamp(metav1.NewTime(created))
	return u
}

// A deleted Pod's node is the Node of its node name whose life overlaps its own: one created
// under that name after the Pod went is not it. Two that overlap are each a candidate.
func TestTheRelatedViewMatchesADeletedPodsNodeByItsLife(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	ms := func(d time.Duration) int64 { return start.Add(d).UnixMilli() }

	for name, c := range map[string]struct {
		oldGone, podGone, newCreated time.Duration
		want                         [][]any
	}{
		"a Node of the name created after the Pod went": {
			oldGone: 2 * time.Hour, podGone: 3 * time.Hour, newCreated: 4 * time.Hour,
			want: [][]any{{"node-by-name", "node"}, {"self", "pod"}},
		},
		"two Nodes of the name while the Pod lived": {
			oldGone: 2 * time.Hour, podGone: 3 * time.Hour, newCreated: 150 * time.Minute,
			want: [][]any{{"node-by-name", "node"}, {"node-by-name", "node-new"}, {"self", "pod"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := suspectsCache(t)
			f := openFileOf(t, s)
			require.NoError(t, s.ApplyChange(ctx, nodeKind, watch.Modified, nodeAt("node", start)))
			pod := suspectsPod("2", map[string]any{})
			pod.SetOwnerReferences(nil)
			pod.SetCreationTimestamp(metav1.NewTime(start.Add(time.Hour)))
			require.NoError(t, s.ApplyChange(ctx, podKind, watch.Modified, pod))

			f.now = func() int64 { return ms(c.oldGone) }
			require.NoError(t, s.ApplyChange(ctx, nodeKind, watch.Deleted, nodeAt("node", start)))
			f.now = func() int64 { return ms(c.podGone) }
			require.NoError(t, s.ApplyChange(ctx, podKind, watch.Deleted, pod))
			require.NoError(t, s.ApplyChange(ctx, nodeKind, watch.Added, nodeAt("node-new", start.Add(c.newCreated))))

			got := relatedOf(t, s, "pod")
			assert.Equal(t, c.want, slices.DeleteFunc(got, func(r []any) bool { return r[0] == "ref" }))
		})
	}
}

// A live object's owners are every ownerReference it holds, not its controller alone, a deleted
// one's included.
func TestTheRelatedViewFollowsAnOwnerThatIsNotTheController(t *testing.T) {
	t.Parallel()
	s := suspectsCache(t)
	ctx := context.Background()

	require.NoError(t, s.ApplyChange(ctx, deploymentKind, watch.Added, workload(deploymentKind, "dep-2", "api-2", "", "1", 1)))
	pod := suspectsPod("2", map[string]any{})
	pod.SetOwnerReferences(append(pod.GetOwnerReferences(), metav1.OwnerReference{
		APIVersion: "apps/v1", Kind: "Deployment", Name: "api-2", UID: "dep-2",
	}))
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Modified, pod))

	assert.Contains(t, relatedOf(t, s, "pod"), []any{"owner", "dep-2"})

	// Deleted, it stays the Pod's owner while the Pod names it.
	require.NoError(t, s.ApplyChange(ctx, deploymentKind, watch.Deleted, workload(deploymentKind, "dep-2", "api-2", "", "2", 1)))
	assert.Contains(t, relatedOf(t, s, "pod"), []any{"owner", "dep-2"})
}

// A Node's life and a Pod's are read by what the cache saw: a life it saw end ends then, one a
// relist pruned has no known end, and one the watch then confirmed ended by the confirmation.
// Only a live Pod and a live Node are each other's node: a Node a relist pruned may have gone
// before the Pod was created, while the cache was not watching.
func TestTheRelatedViewReadsALifeByWhatTheCacheSaw(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	at := func(minutes int) time.Time { return start.Add(time.Duration(minutes) * time.Minute) }
	writePodCreatedAt := func(t *testing.T, s *Store, minutes int) {
		t.Helper()
		pod := suspectsPod("2", map[string]any{})
		pod.SetCreationTimestamp(metav1.NewTime(at(minutes)))
		require.NoError(t, s.ApplyChange(ctx, podKind, watch.Modified, pod))
	}

	for name, c := range map[string]struct {
		build func(t *testing.T, s *Store, now func(minutes int))
		want  []any
	}{
		"a Node pruned, then a Pod created on its name": {
			build: func(t *testing.T, s *Store, now func(int)) {
				now(20)
				relist(t, s, nodeKind)
				writePodCreatedAt(t, s, 35)
			},
			want: []any{"node-by-name", "node"},
		},
		"a Node pruned, a Pod created on its name, then the prune confirmed": {
			build: func(t *testing.T, s *Store, now func(int)) {
				now(20)
				relist(t, s, nodeKind)
				writePodCreatedAt(t, s, 35)
				now(50)
				require.NoError(t, s.ApplyChange(ctx, nodeKind, watch.Deleted, node("2", "a")))
			},
			want: []any{"node-by-name", "node"},
		},
		"a live Pod's Node pruned after the Pod was created": {
			build: func(t *testing.T, s *Store, now func(int)) {
				writePodCreatedAt(t, s, 10)
				now(20)
				relist(t, s, nodeKind)
			},
			want: []any{"node-by-name", "node"},
		},
		"a Pod pruned, then the only Node of its name created": {
			build: func(t *testing.T, s *Store, now func(int)) {
				now(10)
				require.NoError(t, s.ApplyChange(ctx, nodeKind, watch.Deleted, node("2", "a")))
				_, err := db(t, s).ExecContext(ctx, `DELETE FROM deleted_objects WHERE uid = 'node'`)
				require.NoError(t, err)
				now(20)
				relist(t, s, podKind)
				require.NoError(t, s.ApplyChange(ctx, nodeKind, watch.Added, nodeAt("node-new", at(30))))
			},
			want: []any{"node-by-name", "node-new"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := suspectsCache(t)
			f := openFileOf(t, s)
			c.build(t, s, func(minutes int) {
				f.now = func() int64 { return at(minutes).UnixMilli() }
			})

			rows := relatedOf(t, s, "pod")
			assert.Contains(t, rows, c.want)
			for _, row := range rows {
				if row[0] == "node" || row[0] == "node-by-name" {
					assert.Equal(t, c.want, row)
				}
			}
		})
	}
}

// crashLoop writes the suspects Pod into a crash loop.
func crashLoop(t *testing.T, s *Store, rv string) {
	t.Helper()
	require.NoError(t, s.ApplyChange(context.Background(), podKind, watch.Modified, suspectsPod(rv, backingOff())))
}

// crashedAfter writes the suspects Pod back in its crash loop after its restarts-th restart,
// the last instance having run for ran by the kubelet's clock.
func crashedAfter(t *testing.T, s *Store, rv string, restarts int64, ran time.Duration) {
	t.Helper()
	pod := suspectsPod(rv, backingOff())
	status := appStatus(pod)
	status["restartCount"] = restarts
	finished := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	status["lastState"] = map[string]any{"terminated": map[string]any{
		"reason": "Error", "exitCode": int64(1),
		"startedAt":  finished.Add(-ran).Format(time.RFC3339),
		"finishedAt": finished.Format(time.RFC3339),
	}}
	require.NoError(t, s.ApplyChange(context.Background(), podKind, watch.Modified, pod))
}

// onsetOf is the seq crash_loop_onsets gives the suspects Pod's container, nil for none.
func onsetOf(t *testing.T, s *Store) any {
	t.Helper()
	rows := query(t, s, `SELECT seq FROM crash_loop_onsets WHERE pod_uid = 'pod' AND name = 'app'`).Rows
	if len(rows) == 0 {
		return nil
	}
	require.Len(t, rows, 1)
	return rows[0][0]
}

// lastBackOff is the seq of the suspects Pod container's newest CrashLoopBackOff row.
func lastBackOff(t *testing.T, s *Store) any {
	t.Helper()
	return query(t, s, `SELECT max(seq) FROM container_status_history
		WHERE pod_uid = 'pod' AND name = 'app' AND reason = 'CrashLoopBackOff'`).Rows[0][0]
}

// A loop begins at the first back-off row after the latest run of ten minutes, which the
// kubelet's own times for the last instance say. The cache's times say nothing of it: a ready
// change splits one run into rows, and a gap in what the cache saw is no run at all.
func TestTheCrashLoopOnsetsView(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	running := func(rv string, ready bool) *unstructured.Unstructured {
		pod := suspectsPod(rv, map[string]any{"running": map[string]any{}})
		status := appStatus(pod)
		status["containerID"] = "containerd://b"
		status["ready"] = ready
		return pod
	}

	t.Run("a container that never backed off has none", func(t *testing.T) {
		t.Parallel()
		s := suspectsCache(t)
		assert.Nil(t, onsetOf(t, s))
	})

	t.Run("a loop begins at its first back-off row", func(t *testing.T) {
		t.Parallel()
		s := suspectsCache(t)
		crashLoop(t, s, "2")
		first := lastBackOff(t, s)
		crashedAfter(t, s, "3", 2, time.Minute)
		crashedAfter(t, s, "4", 3, time.Minute)
		assert.Equal(t, first, onsetOf(t, s))
	})

	t.Run("an earlier loop does not set it", func(t *testing.T) {
		t.Parallel()
		s := suspectsCache(t)
		crashLoop(t, s, "2")
		require.NoError(t, s.ApplyChange(ctx, podKind, watch.Modified, running("3", true)))
		crashedAfter(t, s, "4", 2, time.Hour)
		assert.Equal(t, lastBackOff(t, s), onsetOf(t, s))
	})

	for name, c := range map[string]struct {
		ran     time.Duration
		newLoop bool
	}{
		"a run under ten minutes keeps the loop":           {9 * time.Minute, false},
		"a run of ten minutes starts a new loop":           {10 * time.Minute, true},
		"a run past ten minutes that turned ready halfway": {12 * time.Minute, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := suspectsCache(t)
			crashLoop(t, s, "2")
			first := lastBackOff(t, s)
			require.NoError(t, s.ApplyChange(ctx, podKind, watch.Modified, running("3", false)))
			require.NoError(t, s.ApplyChange(ctx, podKind, watch.Modified, running("4", true)))
			crashedAfter(t, s, "5", 2, c.ran)

			want := first
			if c.newLoop {
				want = lastBackOff(t, s)
			}
			assert.Equal(t, want, onsetOf(t, s))
		})
	}

	t.Run("a gap in what the cache saw is no run", func(t *testing.T) {
		t.Parallel()
		s := suspectsCache(t)
		clock := time.Now().UnixMilli()
		openFileOf(t, s).now = func() int64 { return clock }
		crashLoop(t, s, "2")
		first := lastBackOff(t, s)
		require.NoError(t, s.ApplyChange(ctx, podKind, watch.Modified, running("3", true)))
		// The container crashed a minute in; the cache saw nothing for twenty.
		clock += (20 * time.Minute).Milliseconds()
		crashedAfter(t, s, "4", 2, time.Minute)
		assert.Equal(t, first, onsetOf(t, s))
	})

	t.Run("a container that ran ten minutes since its loop has none", func(t *testing.T) {
		t.Parallel()
		s := suspectsCache(t)
		crashLoop(t, s, "2")
		running := running("3", true)
		status := appStatus(running)
		status["restartCount"] = int64(2)
		status["lastState"] = map[string]any{"terminated": map[string]any{
			"startedAt": "2026-11-01T11:00:00Z", "finishedAt": "2026-11-01T12:00:00Z",
		}}
		require.NoError(t, s.ApplyChange(ctx, podKind, watch.Modified, running))
		assert.Nil(t, onsetOf(t, s))
	})
}

// related reaches each table by its index, so its cost is the rows it returns, and so does a
// read of an object's changes by uid. An onset is read off the container history's index. The
// age limit is a range of its index.
func TestTheViewsForACauseUseTheirIndexes(t *testing.T) {
	t.Parallel()
	s := suspectsCache(t)
	conn := queryConnOf(t, s)

	for _, line := range planDetails(t, conn, `SELECT * FROM related WHERE object_uid = 'pod'`) {
		for _, table := range []string{"objects", "deleted_objects", "refs", "selectors", "labels"} {
			assert.NotRegexp(t, `^SCAN (main\.)?`+table+`\b`, line)
		}
		assert.NotRegexp(t, `^SCAN (o|p|d|r|n|s|l|k)\b`, line)
	}
	assert.Contains(t, planDetails(t, conn, `SELECT * FROM spec_changes
		WHERE object_uid IN (SELECT related_uid FROM related WHERE object_uid = 'pod')`),
		"SEARCH c USING INDEX spec_changes_object_seq (object_uid=?)")
	assert.Contains(t, planDetails(t, conn, `SELECT * FROM crash_loop_onsets WHERE pod_uid = 'pod' AND name = 'app'`),
		"SEARCH h USING INDEX container_status_history_pod_name_seq (pod_uid=? AND name=?)")
	assert.Contains(t, queryPlan(t, s, statements[stmtTrimSpecChangesByAge].Text, 1, 1),
		"SEARCH spec_changes USING COVERING INDEX spec_changes_at (at<?)")
}

// The cache writes each kind's stream as it comes, so seq can put a cause after the failure it
// caused. On an etcd-backed server the resourceVersions of two kinds share one counter, and give
// the server's order: here a ConfigMap change the cache saw after a crash loop's onset was
// written by the server before it.
func TestResourceVersionsOrderAChangeAndAnOnsetAcrossKinds(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := suspectsCache(t)

	crashLoop(t, s, "110")
	require.NoError(t, s.ApplyChange(ctx, configMapKind, watch.Modified, settings("105", "debug")))

	res := query(t, s, `SELECT c.name, c.seq > o.seq AS seen_after
		FROM spec_changes c, crash_loop_onsets o
		WHERE o.pod_uid = 'pod' AND c.namespace = 'shop'
		  AND CAST(c.resource_version AS INTEGER) < CAST(o.resource_version AS INTEGER)`)
	assert.Equal(t, [][]any{{"settings", int64(1)}}, res.Rows)
}
