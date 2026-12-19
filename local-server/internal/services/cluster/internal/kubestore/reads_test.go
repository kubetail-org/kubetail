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
	"fmt"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/watch"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The watches re-read on every ping, so a read must not queue behind the single-connection
// writer: a transaction held open would otherwise stall every open watch on the cache.
func TestAReadDoesNotQueueBehindAHeldWriteTransaction(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.SyncKindCatalog(ctx, []KindCatalogRow{podRow}, true, 7))

	f, err := s.file()
	require.NoError(t, err)
	tx, err := f.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer tx.Rollback() //nolint:errcheck // the writer is held on purpose

	// The reader pool is separate, so this answers rather than blocking until the
	// transaction ends.
	kinds, err := s.KindCatalog(ctx)
	require.NoError(t, err)
	assert.Len(t, kinds, 1)
}

// The catalog is what the cluster serves and the counts are what is cached, so the join is
// outer: an advertised kind with nothing synced yet reads with Count 0 rather than vanishing
// from the nav.
func TestKindCatalogJoinsCountsAndKeepsAnEmptyKind(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.SyncKindCatalog(ctx, []KindCatalogRow{podRow, deploymentRow}, true, 7))
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, pod("uid-1", "api-0", "42")))

	got, err := s.KindCatalog(ctx)
	require.NoError(t, err)

	assert.Equal(t, []KindCatalogRow{
		{APIVersion: "apps/v1", Kind: "Deployment", Resource: "deployments", Scope: ScopeNamespaced},
		{APIVersion: "v1", Kind: "Pod", Resource: "pods", Scope: ScopeNamespaced, Count: 1},
	}, got, "ordered by (api_version, kind) for stable display")
}

// Under a namespace a namespaced kind counts its objects there alone, and the Events kind
// the events about objects there, so an event about a Node counts in none. A
// cluster-scoped kind is in no namespace, so it keeps its whole count.
func TestKindCatalogInCountsTheNamespacedKindsInOneNamespace(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	nodeRow := KindCatalogRow{APIVersion: "v1", Kind: "Node", Resource: "nodes", Scope: ScopeCluster}
	eventRow := KindCatalogRow{APIVersion: "v1", Kind: "Event", Resource: "events", Scope: ScopeNamespaced}
	require.NoError(t, s.SyncKindCatalog(ctx, []KindCatalogRow{podRow, deploymentRow, nodeRow, eventRow}, true, 7))

	staging := pod("uid-3", "api-2", "44")
	staging.SetNamespace("staging")
	for _, p := range []*unstructured.Unstructured{pod("uid-1", "api-0", "42"), pod("uid-2", "api-1", "43"), staging} {
		require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, p))
	}
	node := obj(map[string]any{
		"apiVersion": "v1", "kind": "Node",
		"metadata": map[string]any{"uid": "node-1", "name": "node-1", "resourceVersion": "45"},
	})
	require.NoError(t, s.ApplyChange(ctx, Kind{APIVersion: "v1", Kind: "Node", Resource: "nodes"}, watch.Added, node))
	for uid, ns := range map[string]string{"ev-1": "prod", "ev-2": "staging"} {
		e := event(uid, "2026-08-26T10:00:00Z")
		require.NoError(t, unstructured.SetNestedField(e.Object, ns, "involvedObject", "namespace"))
		require.NoError(t, s.ApplyChange(ctx, eventsKind, watch.Added, e))
	}
	nodeEvent := event("ev-3", "2026-08-26T10:00:00Z")
	nodeEvent.SetNamespace("prod")
	nodeEvent.Object["involvedObject"] = map[string]any{"uid": "node-1", "kind": "Node", "name": "node-1"}
	require.NoError(t, s.ApplyChange(ctx, eventsKind, watch.Added, nodeEvent))

	got, err := s.KindCatalogIn(ctx, "prod")
	require.NoError(t, err)

	assert.Equal(t, []KindCatalogRow{
		{APIVersion: "apps/v1", Kind: "Deployment", Resource: "deployments", Scope: ScopeNamespaced},
		{APIVersion: "v1", Kind: "Event", Resource: "events", Scope: ScopeNamespaced, Count: 1},
		{APIVersion: "v1", Kind: "Node", Resource: "nodes", Scope: ScopeCluster, Count: 1, FailingCount: 1},
		{APIVersion: "v1", Kind: "Pod", Resource: "pods", Scope: ScopeNamespaced, Count: 2},
	}, got)
}

// Each kind counts its failing objects as it counts them all: in the namespace for a namespaced
// kind, everywhere for a cluster-scoped one. A pending object is not failing, and a kind with no
// status reader counts none.
func TestKindCatalogInCountsFailingObjects(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	nodeRow := KindCatalogRow{APIVersion: "v1", Kind: "Node", Resource: "nodes", Scope: ScopeCluster}
	certificateRow := KindCatalogRow{APIVersion: "cert-manager.io/v1", Kind: "Certificate", Resource: "certificates",
		Scope: ScopeNamespaced, IsCRD: true}
	require.NoError(t, s.SyncKindCatalog(ctx, []KindCatalogRow{podRow, nodeRow, certificateRow}, true, 7))

	staging := podInPhase("uid-4", "4", "Failed")
	staging.SetNamespace("staging")
	applyAll(t, s, podKind,
		podInPhase("uid-1", "1", "Failed"), podInPhase("uid-2", "2", "Pending"),
		podInPhase("uid-3", "3", "Succeeded"), staging)
	applyAll(t, s, nodeKind, readyNode(t, "node-1", false))
	applyAll(t, s, certificateKind, certificate("cert-1", "6", "hunter2"))

	// Each kind's count and failing count.
	for _, tc := range []struct {
		namespace string
		want      map[string][2]int
	}{
		{"", map[string][2]int{"Certificate": {1, 0}, "Node": {1, 1}, "Pod": {4, 2}}},
		{"prod", map[string][2]int{"Certificate": {0, 0}, "Node": {1, 1}, "Pod": {3, 1}}},
	} {
		t.Run(tc.namespace, func(t *testing.T) {
			got, err := s.KindCatalogIn(ctx, tc.namespace)
			require.NoError(t, err)

			counts := map[string][2]int{}
			for _, r := range got {
				counts[r.Kind] = [2]int{r.Count, r.FailingCount}
			}
			assert.Equal(t, tc.want, counts)
		})
	}
}

// A cache gone under the read answers ErrClosed, never an empty catalog.
func TestKindCatalogInReportsAClosedStore(t *testing.T) {
	t.Parallel()

	_, err := closedStore(t).KindCatalogIn(context.Background(), "prod")

	assert.ErrorIs(t, err, ErrClosed)
}

func TestKindCatalogInReportsATableItCannotRead(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	dropTable(t, s, "kind_catalog")

	_, err := s.KindCatalogIn(context.Background(), "prod")

	assert.ErrorContains(t, err, "read kind catalog")
}

// The pair the fold forks on: the rows and the hash of the sweep that wrote them,
// out of one read.
func TestKindCatalogWithHashReadsThePairTheSweepWrote(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.SyncKindCatalog(ctx, []KindCatalogRow{podRow}, true, 42))

	rows, kindsHash, ok, err := s.KindCatalogWithHash(ctx)

	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, uint64(42), kindsHash)
	require.Len(t, rows, 1)
	assert.Equal(t, "Pod", rows[0].Kind)
}

// A file no sweep has written is the state a wipe leaves behind, and the fold must read it
// as one — never as a cluster that serves nothing.
func TestKindCatalogWithHashReportsAnUnwrittenTable(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)

	rows, _, ok, err := s.KindCatalogWithHash(context.Background())

	require.NoError(t, err)
	assert.False(t, ok, "no sweep wrote this table")
	assert.Empty(t, rows)
}

// last_seen_at has one-second resolution, and a relist re-inserts every row with fresh rowids,
// so rows tied on a second would reshuffle between two reads if the order were left to rowid.
// The uid tiebreak is what makes the order total.
func TestEventsBreaksLastSeenTiesByUID(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	for _, uid := range []string{"uid-a", "uid-c", "uid-b"} {
		require.NoError(t, s.ApplyChange(ctx, eventsKind, watch.Added, event(uid, "2026-08-26T10:00:00Z")))
	}

	got, _, err := s.EventsWithCursor(ctx)
	require.NoError(t, err)

	require.Len(t, got, 3)
	assert.Equal(t, []string{"uid-c", "uid-b", "uid-a"},
		[]string{got[0].UID, got[1].UID, got[2].UID})
}

// An event reads back the involved object's identity, UID first: it is what tells an
// object from a deleted one of the same name.
func TestEventsReadTheInvolvedObject(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.ApplyChange(ctx, eventsKind, watch.Added, event("uid-a", "2026-08-26T10:00:00Z")))

	got, _, err := s.EventsWithCursor(ctx)
	require.NoError(t, err)

	require.Len(t, got, 1)
	assert.Equal(t, "pod-1", got[0].InvolvedUID)
	assert.Equal(t, "Pod", got[0].InvolvedKind)
	assert.Equal(t, "api-0", got[0].InvolvedName)
}

// Objects are keyed by Kind while a watch names the plural, so the read translates through
// kind_catalog. A kind the sweep has not registered resolves to nothing — which is why the
// catalog's rows are load-bearing for this family rather than decoration.
func TestObjectsResolveThePluralThroughTheCatalog(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, pod("uid-1", "api-0", "42")))

	got, _, err := s.ObjectsWithCursor(ctx, "v1", "pods")
	require.NoError(t, err)
	assert.Empty(t, got, "no catalog row, so the plural names no Kind")

	require.NoError(t, s.SyncKindCatalog(ctx, []KindCatalogRow{podRow}, true, 7))

	got, _, err = s.ObjectsWithCursor(ctx, "v1", "pods")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "uid-1", got[0].UID)
	assert.Equal(t, "42", got[0].ResourceVersion)
}

// notReadyPodSince is pod uid-1, running, its Ready condition False since the given time.
func notReadyPodSince(t *testing.T, since string) *unstructured.Unstructured {
	t.Helper()
	p := pod("uid-1", "api-0", "42")
	require.NoError(t, unstructured.SetNestedSlice(p.Object, []any{map[string]any{
		"type": "Ready", "status": "False", "lastTransitionTime": since}}, "status", "conditions"))
	return p
}

// The body is fetched by uid, decompressed, for the rows that become frames — the diff
// keys on (uid, resource_version) and never loads one.
func TestObjectBodyReturnsTheDecompressedBody(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.SyncKindCatalog(ctx, []KindCatalogRow{podRow}, true, 7))
	openFileOf(t, s).now = func() int64 { return 1000 }
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, notReadyPodSince(t, transitioned)))

	body, ok, err := s.ObjectBody(ctx, "uid-1")

	require.NoError(t, err)
	require.True(t, ok)
	assert.Contains(t, string(body.RawJSON), `"uid":"uid-1"`)
	assert.Equal(t, "NotReady", body.StatusLabel)
	assert.Equal(t, VerdictPending, body.StatusVerdict)
	assert.Equal(t, int64(1000), body.StatusFirstSeenAt)
	assert.Equal(t, ms(t, transitioned), body.StatusClusterAt)
}

// A Pod's body comes with its containers' statuses, read in the same statement so a frame's
// pills and its row describe one write: init containers first, and a container with no status
// yet left out. Any other kind has none.
func TestObjectBodyCarriesAPodsContainerStatuses(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, jsonBody(t,
		`{"apiVersion":"v1","kind":"Pod","metadata":{"uid":"p","name":"web","namespace":"shop","resourceVersion":"1"},
		"spec":{"initContainers":[{"name":"migrate"}],"containers":[{"name":"proxy"},{"name":"api"},{"name":"log"}]},
		"status":{"phase":"Running","initContainerStatuses":[{"name":"migrate","state":{"terminated":{"reason":"Completed","exitCode":0}}}],
		"containerStatuses":[{"name":"proxy","state":{"waiting":{"reason":"ContainerCreating"}}},
		{"name":"api","state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}}`)))
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, jsonBody(t,
		`{"apiVersion":"v1","kind":"Pod","metadata":{"uid":"q","name":"new","namespace":"shop","resourceVersion":"1"},
		"spec":{"containers":[{"name":"api"}]},"status":{"phase":"Pending"}}`)))
	require.NoError(t, s.ApplyChange(ctx, configMapKind, watch.Added, jsonBody(t,
		`{"apiVersion":"v1","kind":"ConfigMap","metadata":{"uid":"c","name":"settings","namespace":"shop","resourceVersion":"1"}}`)))

	pod, _, err := s.ObjectBody(ctx, "p")
	require.NoError(t, err)
	assert.Equal(t, "CrashLoopBackOff", pod.StatusLabel)
	assert.Equal(t, []ContainerStatus{
		{Name: "migrate", IsInit: true, Label: "Completed", Verdict: VerdictOK},
		{Name: "proxy", Label: "ContainerCreating", Verdict: VerdictPending},
		{Name: "api", Label: "CrashLoopBackOff", Verdict: VerdictFailing},
	}, pod.Containers)

	pending, _, err := s.ObjectBody(ctx, "q")
	require.NoError(t, err)
	assert.Equal(t, []ContainerStatus{}, pending.Containers, "a pod with no container status yet")

	other, _, err := s.ObjectBody(ctx, "c")
	require.NoError(t, err)
	assert.Nil(t, other.Containers)
}

// The row can be deleted between the diff read that named it and the fetch, and the next
// resync's Deleted frame is the real answer — so a body that is gone is reported, never
// raised as a read failure.
func TestObjectBodyReportsARowThatIsGone(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)

	body, ok, err := s.ObjectBody(context.Background(), "uid-gone")

	require.NoError(t, err)
	assert.False(t, ok)
	assert.Zero(t, body)
}

// One object's row by uid, the same row the kind's read gives. A uid the kind does not hold
// is reported, not an error: one the cache lacks, and one of another kind.
func TestGetObjectReadsOneRowOfTheKind(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.SyncKindCatalog(ctx, []KindCatalogRow{
		podRow, {APIVersion: "v1", Kind: "Service", Resource: "services", Scope: ScopeNamespaced},
	}, true, 7))
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, pod("uid-a", "api-0", "41")))
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, pod("uid-b", "api-1", "42")))

	got, _, ok, err := s.GetObject(ctx, "v1", "pods", "uid-b")
	require.NoError(t, err)
	require.True(t, ok)
	all, _, err := s.ObjectsWithCursor(ctx, "v1", "pods")
	require.NoError(t, err)
	assert.Equal(t, all[1], got)

	for name, tc := range map[string]struct{ resource, uid string }{
		"a uid the cache lacks": {"pods", "uid-gone"},
		"a uid of another kind": {"services", "uid-b"},
		"a plural with no kind": {"widgets", "uid-b"},
	} {
		t.Run(name, func(t *testing.T) {
			gone, _, ok, err := s.GetObject(ctx, "v1", tc.resource, tc.uid)
			require.NoError(t, err)
			assert.False(t, ok)
			assert.Zero(t, gone)
		})
	}
}

// A cache gone under the read answers ErrClosed, and a catalog it cannot read an error, never
// an object it lacks.
func TestGetObjectReportsWhatItCannotRead(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	_, _, ok, err := closedStore(t).GetObject(ctx, "v1", "pods", "uid-a")
	assert.ErrorIs(t, err, ErrClosed)
	assert.False(t, ok)

	s := newTestStore(t)
	dropTable(t, s, "kind_catalog")
	_, _, ok, err = s.GetObject(ctx, "v1", "pods", "uid-a")
	assert.Error(t, err)
	assert.False(t, ok)
}

// One kind served at two versions: the object is read at the version it is stored under alone.
func TestGetObjectReadsTheVersionItIsStoredUnder(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.SyncKindCatalog(ctx, []KindCatalogRow{
		deploymentRow,
		{APIVersion: "apps/v1beta2", Kind: "Deployment", Resource: "deployments", Scope: ScopeNamespaced},
	}, true, 7))
	require.NoError(t, s.ApplyChange(ctx, deploymentKind, watch.Added, jsonBody(t,
		`{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"uid":"d","name":"web","namespace":"shop","resourceVersion":"1"}}`)))

	_, _, ok, err := s.GetObject(ctx, "apps/v1", "deployments", "d")
	require.NoError(t, err)
	assert.True(t, ok)
	_, _, ok, err = s.GetObject(ctx, "apps/v1beta2", "deployments", "d")
	require.NoError(t, err)
	assert.False(t, ok)
}

// The row and the body come from one snapshot; a uid the kind does not hold reads neither.
func TestGetObjectReadsTheRowAndItsBody(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.SyncKindCatalog(ctx, []KindCatalogRow{podRow}, true, 7))
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, pod("uid-a", "api-0", "41")))

	row, body, ok, err := s.GetObject(ctx, "v1", "pods", "uid-a")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "41", row.ResourceVersion)
	assert.Contains(t, string(body.RawJSON), `"resourceVersion":"41"`)

	row, body, ok, err = s.GetObject(ctx, "v1", "pods", "uid-gone")
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Zero(t, row)
	assert.Zero(t, body)
}

// Ordered by (namespace, name), which is what the table renders and what the index serves.
func TestObjectsAreOrderedByNamespaceAndName(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.SyncKindCatalog(ctx, []KindCatalogRow{podRow}, true, 7))
	for _, name := range []string{"api-2", "api-0", "api-1"} {
		require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, pod("uid-"+name, name, "42")))
	}

	got, _, err := s.ObjectsWithCursor(ctx, "v1", "pods")
	require.NoError(t, err)

	require.Len(t, got, 3)
	assert.Equal(t, []string{"api-0", "api-1", "api-2"}, []string{got[0].Name, got[1].Name, got[2].Name})
}

// dropTable removes one table from under the prepared statements, so a read that names it
// fails the way an unreadable file does. A prepared statement is re-prepared against the
// live schema, which is what makes this reach the reader pool too.
func dropTable(t *testing.T, s *Store, table string) {
	t.Helper()
	_, err := db(t, s).ExecContext(context.Background(), `DROP TABLE `+table)
	require.NoError(t, err)
}

// A read that cannot reach its table reports the fault. Answering empty would say the
// cluster serves nothing, and the nav would empty over a storage problem.
func TestKindCatalogReportsATableItCannotRead(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	dropTable(t, s, "kind_catalog")

	_, err := s.KindCatalog(context.Background())

	assert.ErrorContains(t, err, "read kind catalog")
}

// The rows and the hash come out of one transaction, so a hash that cannot be read fails
// the pair rather than handing back rows under a missing one — which a caller would take
// for a wiped table.
func TestKindCatalogWithHashReportsAnUnreadableHash(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	dropTable(t, s, "kind_catalog_sync")

	_, _, _, err := s.KindCatalogWithHash(context.Background())

	assert.ErrorContains(t, err, "kinds hash")
}

// A row the reader cannot make sense of is a fault, not a kind to skip: a catalog read
// short by one kind is a nav missing an entry with nothing to say why.
func TestKindCatalogReportsARowItCannotScan(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	// A view, since the table's CHECK refuses a flag that is not 0 or 1.
	swapTable(t, s, "kind_catalog", `SELECT 'v1' AS api_version, 'Pod' AS kind, 'pods' AS resource,
		'Namespaced' AS scope, 2 AS is_crd, NULL AS schema_json, NULL AS printer_columns_json`)

	_, err := s.KindCatalog(ctx)

	assert.ErrorContains(t, err, "read kind catalog")
}

// A body that will not decompress is reported rather than served: handing a caller half a
// document, or the compressed bytes, would put nonsense in front of the user.
func TestObjectBodyReportsAStoredBodyItCannotDecompress(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, pod("uid-1", "api-0", "1")))
	// A zlib stream's own leading byte, so the codec commits to inflating it and fails.
	_, err := db(t, s).ExecContext(ctx,
		`UPDATE objects SET raw_json = x'7801ffff' WHERE uid = 'uid-1'`)
	require.NoError(t, err)

	_, _, err = s.ObjectBody(ctx, "uid-1")

	assert.ErrorContains(t, err, "read object body")
}

// A snapshot is read at a position: the rows and the head come out of one transaction, so
// the cursor the reader keeps covers exactly the rows it was handed. Two reads instead
// would let a write land between them, and the cursor would claim rows nobody sent. The
// cursor also carries the Kind the rows were read under, which is the other half of "what
// is prev current with": a plural can be remapped onto a renamed Kind.
func TestASnapshotIsReadAtACursor(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.SyncKindCatalog(ctx, []KindCatalogRow{podRow}, true, 7))
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, pod("uid-1", "api-0", "42")))
	require.NoError(t, s.ApplyChange(ctx, eventsKind, watch.Added, firing("ev-1", "10", 1)))

	objects, objectsAt, err := s.ObjectsWithCursor(ctx, "v1", "pods")
	require.NoError(t, err)
	events, eventsAt, err := s.EventsWithCursor(ctx)
	require.NoError(t, err)

	require.Len(t, objects, 1)
	require.Len(t, events, 1)
	at := storeHead(t, s)
	assert.Equal(t, Cursor{Seq: at, Kind: "Pod"}, objectsAt)
	assert.Equal(t, Cursor{Seq: at, Kind: "Event"}, eventsAt)
	assert.Equal(t, at, eventSeq(t, s, "ev-1"), "the head is the last write's position")
}

// Every read serves a watch that holds the client's table, so each one has to report a
// fault rather than answer empty: empty is a collection the cache no longer holds, which
// the watch turns into a Deleted per row on screen.
func TestObjectsWithCursorReportsAReadItCannotMake(t *testing.T) {
	t.Parallel()

	breaks := map[string]func(*testing.T, *Store){
		"the kind": func(t *testing.T, s *Store) { dropTable(t, s, "kind_catalog") },
		"the rows": func(t *testing.T, s *Store) { dropTable(t, s, "objects") },
		// A NULL uid is a row with nothing for the watch to key on.
		"a row it cannot scan": func(t *testing.T, s *Store) {
			swapTable(t, s, "objects", `SELECT NULL AS uid, 'v1' AS api_version, 'Pod' AS kind,
				'prod' AS namespace, 'api-0' AS name, '42' AS resource_version, 0 AS created_at`)
		},
	}
	for name, brk := range breaks {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s := newTestStore(t)
			require.NoError(t, s.SyncKindCatalog(ctx, []KindCatalogRow{podRow}, true, 7))
			brk(t, s)

			_, _, err := s.ObjectsWithCursor(ctx, "v1", "pods")

			assert.Error(t, err)
		})
	}
}

func TestEventsWithCursorReportsAReadItCannotMake(t *testing.T) {
	t.Parallel()

	breaks := map[string]func(*testing.T, *Store){
		"the rows": func(t *testing.T, s *Store) { dropTable(t, s, "events") },
		"a row it cannot scan": func(t *testing.T, s *Store) {
			swapTable(t, s, "events", `SELECT NULL AS uid, 'Normal' AS type, 'Started' AS reason,
				'' AS message, 1 AS count, 0 AS first_seen_at, 0 AS last_seen_at,
				'Pod' AS involved_kind, 'prod' AS involved_namespace, 'api-0' AS involved_name`)
		},
	}
	for name, brk := range breaks {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t)
			brk(t, s)

			_, _, err := s.EventsWithCursor(context.Background())

			assert.Error(t, err)
		})
	}
}

// A read that fails partway through its rows reports it. rows.Err is the only place that
// failure surfaces — the loop simply stops, so a missing check would serve however many
// rows arrived before the fault as if they were the whole catalog.
func TestKindCatalogWithHashReportsAReadThatFailsMidway(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	// The first row reads; the second raises as it is computed, which is a fault the loop
	// itself cannot see.
	swapTable(t, s, "kind_catalog", `SELECT 'v1' AS api_version, 'Pod' AS kind,
		'pods' AS resource, 'Namespaced' AS scope, 0 AS is_crd,
		NULL AS schema_json, NULL AS printer_columns_json
		UNION ALL SELECT 'v1', json_extract('{', '$.a'), 'x', 'Namespaced', 0, NULL, NULL`)

	_, _, _, err := s.KindCatalogWithHash(context.Background())

	assert.Error(t, err)
}

// A watch that falls back to a full read diffs the rows it reads, so a body that changed
// under one resourceVersion, as a CRD's conversion can make it, must read as a different row.
func TestAnObjectRowChangesWithItsBodyUnderOneVersion(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.SyncKindCatalog(ctx, []KindCatalogRow{podRow}, true, 7))
	applyAll(t, s, podKind, podWith("uid-1", nil, map[string]any{"app": "api"}))
	before, _, err := s.ObjectsWithCursor(ctx, podKind.APIVersion, podKind.Resource)
	require.NoError(t, err)

	relist(t, s, podKind, podWith("uid-1", nil, map[string]any{"app": "web"}))
	after, _, err := s.ObjectsWithCursor(ctx, podKind.APIVersion, podKind.Resource)
	require.NoError(t, err)

	require.Len(t, before, 1)
	require.Len(t, after, 1)
	assert.Equal(t, before[0].ResourceVersion, after[0].ResourceVersion)
	assert.NotEqual(t, before[0], after[0])
}

// A pod's row carries its status, so the objects watch serves it with no body.
func TestAnObjectRowCarriesAPodsStatus(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.SyncKindCatalog(ctx, []KindCatalogRow{podRow}, true, 7))
	openFileOf(t, s).now = func() int64 { return 1000 }
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, notReadyPodSince(t, transitioned)))

	got, _, err := s.ObjectsWithCursor(ctx, "v1", "pods")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "NotReady", got[0].StatusLabel)
	assert.Equal(t, VerdictPending, got[0].StatusVerdict, "running but not ready")
	assert.Equal(t, int64(1000), got[0].StatusFirstSeenAt)
	assert.Equal(t, ms(t, transitioned), got[0].StatusClusterAt)

	changes, err := s.ObjectChanges(ctx, "v1", "pods", 0)
	require.NoError(t, err)
	require.Len(t, changes.Written, 1)
	assert.Equal(t, "NotReady", changes.Written[0].StatusLabel)
}

// fillVerdicts writes, straight into the tables, 100,000 Pods over 50 namespaces (10% pending, 2%
// failing), 30,000 ReplicaSets, 5,000 Deployments in a rollout (5% pending) and 200 Nodes, and a
// catalog of those kinds and 200 more that hold nothing. No body: the catalog reads none.
func fillVerdicts(b *testing.B, s *Store) {
	b.Helper()
	f, err := s.file()
	require.NoError(b, err)
	exec := func(query string) {
		_, err := f.db.ExecContext(context.Background(), query)
		require.NoError(b, err)
	}
	exec(`WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < 199)
		INSERT INTO kind_catalog (api_version, kind, resource, scope, is_crd)
		SELECT 'example.com/v1', 'Kind' || i, 'kinds' || i, iif(i % 4 = 0, 'Cluster', 'Namespaced'), 1 FROM n`)
	exec(`INSERT INTO kind_catalog (api_version, kind, resource, scope, is_crd) VALUES
		('v1', 'Pod', 'pods', 'Namespaced', 0), ('apps/v1', 'ReplicaSet', 'replicasets', 'Namespaced', 0),
		('apps/v1', 'Deployment', 'deployments', 'Namespaced', 0), ('v1', 'Node', 'nodes', 'Cluster', 0)`)
	for _, k := range []struct {
		apiVersion, kind string
		n                int
		verdict          string
	}{
		{"v1", "Pod", 100_000, `CASE WHEN i % 50 = 7 THEN 'failing' WHEN i % 10 = 3 THEN 'pending' ELSE 'ok' END`},
		{"apps/v1", "ReplicaSet", 30_000, `'ok'`},
		{"apps/v1", "Deployment", 5_000, `CASE WHEN i % 20 = 1 THEN 'pending' ELSE 'ok' END`},
		{"v1", "Node", 200, `CASE WHEN i = 3 THEN 'failing' ELSE 'ok' END`},
	} {
		namespace := `'ns-' || (i % 50)`
		if k.kind == "Node" {
			namespace = `''`
		}
		exec(fmt.Sprintf(`WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < %d)
			INSERT INTO objects (uid, api_version, kind, namespace, name, resource_version, created_at,
			  updated_at, write_seq, changed_at, status_verdict, status_first_seen_at, raw_json)
			SELECT '%s-' || i, '%s', '%s', %s, 'o-' || i, '1', 0, 0, i, 0, %s, 0, x'' FROM n`,
			k.n-1, k.kind, k.apiVersion, k.kind, namespace, k.verdict))
	}
	exec(`ANALYZE`)
}

// The nav's catalog read, for the whole cache, for a namespace with no failing Pods (ns-3) and for
// the one that holds them all (ns-7), on a cache of 135,000 objects of which 2,001 are failing and
// 10,250 pending: what each burst of writes costs a watch.
func BenchmarkReadTheKindCatalog(b *testing.B) {
	s := newTestStore(b)
	fillVerdicts(b, s)
	ctx := context.Background()
	for _, namespace := range []string{"", "ns-3", "ns-7"} {
		b.Run(fmt.Sprintf("namespace=%q", namespace), func(b *testing.B) {
			for b.Loop() {
				_, err := s.KindCatalogIn(ctx, namespace)
				require.NoError(b, err)
			}
		})
	}
}
