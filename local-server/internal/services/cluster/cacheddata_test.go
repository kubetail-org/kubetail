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

package cluster

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/watch"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/sqlitepool"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster/internal/kubestore"
)

// dataFixture is a cluster with a cache, and that cache's real store to seed.
type dataFixture struct {
	t         *testing.T
	d         deps
	clusterID ClusterID
	cacheID   ClusterCacheID
	store     *kubestore.Store
}

// newDataFixture builds the record chain the gate walks, and opens the cache's file the
// way a worker would.
func newDataFixture(t *testing.T) *dataFixture {
	t.Helper()
	d, status := newClusterStatusDeps(t)
	cluster := storedCluster(t, d, status, true, "uid-1")
	cache := createCache(t, d.cacheClient, cluster, "uid-1")

	store, err := kubestoreFake(d).mgr.OpenOrCreate(int64(cache.ID))
	require.NoError(t, err)
	t.Cleanup(func() {
		if store != nil {
			store.Release()
		}
	})

	return &dataFixture{
		t:         t,
		d:         d,
		clusterID: clusterIDOf(cluster),
		cacheID:   ClusterCacheID(cache.ID),
		store:     store,
	}
}

// data is the family under test.
func (f *dataFixture) data() CachedData { return serviceOver(f.t, f.d).CachedData() }

// stopWorkers releases the cache's only claim, which is what a pause does: the workers are
// forgotten, their claims go, and the last release closes the file. The rows stay on disk.
func (f *dataFixture) stopWorkers() {
	f.t.Helper()
	require.NotNil(f.t, f.store)
	f.store.Release()
	f.store = nil
	require.False(f.t, cacheIsOpen(kubestoreFake(f.d).mgr, int64(f.cacheID)), "the file stayed open")
}

// A paused cache still holds its rows, and reading them is not what pausing stops. Nothing
// keeps its file open once the workers are forgotten, so a read that bound only to an
// already-open file would show an empty nav over a full cache — on a pause, and on every
// restart until the first worker arms.
func TestCachedDataReadsACacheWhoseWorkersStopped(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	f := newDataFixture(t)
	require.NoError(t, f.store.SyncKindCatalog(ctx, []kubestore.KindCatalogRow{
		{APIVersion: "v1", Kind: "Pod", Resource: "pods", Scope: kubestore.ScopeNamespaced},
	}, true, 7))
	require.NoError(t, f.store.ApplyChange(ctx, kubestore.Kind{
		APIVersion: "v1", Kind: "Pod", Resource: "pods",
	}, watch.Added, dataPod("uid-1", "api-0", "42")))

	f.stopWorkers()

	kinds, err := f.data().ListKinds(ctx, f.clusterID, f.cacheID, "")
	require.NoError(t, err)
	require.Len(t, kinds, 1, "ListKinds lost a paused cache's catalog")
	assert.Equal(t, 1, kinds[0].Count)

	stream, err := f.data().WatchObjectCollection(ctx, f.clusterID, f.cacheID, "v1", "pods")
	require.NoError(t, err)
	first := testutil.Recv(t, stream.Frames, "the object")
	require.NotNil(t, first.Object, "WatchObjects lost a paused cache's rows")
	assert.Equal(t, "uid-1", first.Object.UID)
}

// pod is a Pod body the store will accept.
func dataPod(uid, name, rv string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{
			"uid": uid, "name": name, "namespace": "prod", "resourceVersion": rv,
		},
	}}
}

// dataEvent is an Event body the store will accept, at a given resourceVersion and count.
func dataEvent(uid, rv string, count int64) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Event",
		"metadata":       map[string]any{"uid": uid, "name": uid, "resourceVersion": rv},
		"involvedObject": map[string]any{"uid": "pod-1", "kind": "Pod", "name": "api-0"},
		"reason":         "BackOff", "message": "restarting", "type": "Warning", "count": count,
		"source": map[string]any{"component": "kubelet", "host": "kind-worker2"},
	}}
}

// A pair that does not resolve is definitively empty rather than an error or a wait: the
// cache is gone, or was never this cluster's, and no row will ever arrive for it.
func TestCachedDataGatesAnUnknownPair(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	f := newDataFixture(t)

	kinds, err := f.data().ListKinds(ctx, f.clusterID, 9999, "")
	require.NoError(t, err)
	assert.Empty(t, kinds)

	stream, err := f.data().WatchKindCollection(ctx, f.clusterID, 9999, "")
	require.NoError(t, err)
	assert.Equal(t, CollectionWatchFrameBookmark, testutil.Recv(t, stream.Frames, "the bookmark").Type)
	_, open := <-stream.Frames
	assert.False(t, open, "a scope that can never be filled stayed open")
}

// A cache owned by another cluster is the same answer: the gate is the pair, not the id.
func TestCachedDataGatesACacheOfAnotherCluster(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	f := newDataFixture(t)

	kinds, err := f.data().ListKinds(ctx, ClusterID("9999"), f.cacheID, "")
	require.NoError(t, err)
	assert.Empty(t, kinds)
}

// A cache whose file exists but will not open — corrupt, unreadable, out of descriptors —
// is a storage failure, not an empty cache. Answering "no kinds" would report the cluster
// as serving nothing and give a caller nothing to act on.
func TestListKindsReportsAStoreThatWillNotOpen(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	f := newDataFixture(t)
	boom := errors.New("permission denied")
	kubestoreFake(f.d).err = boom

	_, err := f.data().ListKinds(ctx, f.clusterID, f.cacheID, "")

	assert.ErrorIs(t, err, boom)
}

// ListKinds is one read: what ClusterCache.kinds resolves.
func TestListKindsReadsTheCatalog(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	f := newDataFixture(t)
	require.NoError(t, f.store.SyncKindCatalog(ctx, []kubestore.KindCatalogRow{
		{APIVersion: "v1", Kind: "Pod", Resource: "pods", Scope: kubestore.ScopeNamespaced},
	}, true, 7))

	got, err := f.data().ListKinds(ctx, f.clusterID, f.cacheID, "")

	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, ClusterCachedDataKind{
		APIVersion: "v1", Kind: "Pod", Resource: "pods", Scope: "Namespaced",
	}, got[0])
}

// ListKindCatalog is the catalog for a reader that wants the kinds and not their health, such as
// the cluster card: it counts no failing objects, which ListKinds does.
func TestListKindCatalogCountsNoFailingObjects(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	f := newDataFixture(t)
	require.NoError(t, f.store.SyncKindCatalog(ctx, []kubestore.KindCatalogRow{
		{APIVersion: "v1", Kind: "Pod", Resource: "pods", Scope: kubestore.ScopeNamespaced},
	}, true, 7))
	failed := dataPod("uid-1", "api-0", "42")
	failed.Object["status"] = map[string]any{"phase": "Failed"}
	require.NoError(t, f.store.ApplyChange(ctx, kubestore.Kind{
		APIVersion: "v1", Kind: "Pod", Resource: "pods",
	}, watch.Added, failed))

	catalog, err := f.data().ListKindCatalog(ctx, f.clusterID, f.cacheID)
	require.NoError(t, err)
	require.Len(t, catalog, 1)
	assert.Equal(t, 1, catalog[0].Count)
	assert.Equal(t, 0, catalog[0].FailingCount)

	counted, err := f.data().ListKinds(ctx, f.clusterID, f.cacheID, "")
	require.NoError(t, err)
	require.Len(t, counted, 1)
	assert.Equal(t, 1, counted[0].FailingCount)
}

// An advertised kind shows before its worker has synced anything — Count 0, not absent,
// which is what the nav promises.
func TestWatchKindCollectionStreamsTheCatalogWithCounts(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	f := newDataFixture(t)
	require.NoError(t, f.store.SyncKindCatalog(ctx, []kubestore.KindCatalogRow{
		{APIVersion: "v1", Kind: "Pod", Resource: "pods", Scope: kubestore.ScopeNamespaced},
	}, true, 7))

	stream, err := f.data().WatchKindCollection(ctx, f.clusterID, f.cacheID, "")
	require.NoError(t, err)

	first := testutil.Recv(t, stream.Frames, "the kind")
	require.NotNil(t, first.Kind)
	assert.Equal(t, 0, first.Kind.Count)
	assert.Equal(t, f.cacheID, first.CacheID, "the frame carries no provenance")
	assert.Equal(t, CollectionWatchFrameBookmark, testutil.Recv(t, stream.Frames, "the bookmark").Type)

	require.NoError(t, f.store.ApplyChange(ctx, kubestore.Kind{
		APIVersion: "v1", Kind: "Pod", Resource: "pods",
	}, watch.Added, dataPod("uid-1", "api-0", "42")))

	moved := testutil.Recv(t, stream.Frames, "the count moving")
	assert.Equal(t, CollectionWatchFrameModified, moved.Type)
	assert.Equal(t, 1, moved.Kind.Count)
}

// A status change that leaves the object count alone still moves the kind's failing count, and
// the watch sends the kind again.
func TestWatchKindCollectionReportsAVerdictOnlyChange(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	f := newDataFixture(t)
	require.NoError(t, f.store.SyncKindCatalog(ctx, []kubestore.KindCatalogRow{
		{APIVersion: "v1", Kind: "Pod", Resource: "pods", Scope: kubestore.ScopeNamespaced},
	}, true, 7))
	podKind := kubestore.Kind{APIVersion: "v1", Kind: "Pod", Resource: "pods"}
	inPhase := func(rv, phase string) *unstructured.Unstructured {
		p := dataPod("uid-1", "api-0", rv)
		p.Object["status"] = map[string]any{"phase": phase}
		return p
	}
	require.NoError(t, f.store.ApplyChange(ctx, podKind, watch.Added, inPhase("42", "Pending")))

	stream, err := f.data().WatchKindCollection(ctx, f.clusterID, f.cacheID, "")
	require.NoError(t, err)
	first := testutil.Recv(t, stream.Frames, "the kind")
	require.NotNil(t, first.Kind)
	assert.Equal(t, 1, first.Kind.Count)
	assert.Equal(t, 0, first.Kind.FailingCount)
	require.Equal(t, CollectionWatchFrameBookmark, testutil.Recv(t, stream.Frames, "the bookmark").Type)

	require.NoError(t, f.store.ApplyChange(ctx, podKind, watch.Modified, inPhase("43", "Failed")))

	moved := testutil.Recv(t, stream.Frames, "the verdict moving")
	assert.Equal(t, CollectionWatchFrameModified, moved.Type)
	assert.Equal(t, 1, moved.Kind.Count)
	assert.Equal(t, 1, moved.Kind.FailingCount)
}

// Under a namespace a namespaced kind counts its objects there alone, and every frame
// names the namespace, so a client can drop one from a watch of another.
func TestWatchKindCollectionCountsInANamespace(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	f := newDataFixture(t)
	require.NoError(t, f.store.SyncKindCatalog(ctx, []kubestore.KindCatalogRow{
		{APIVersion: "v1", Kind: "Pod", Resource: "pods", Scope: kubestore.ScopeNamespaced},
	}, true, 7))
	podKind := kubestore.Kind{APIVersion: "v1", Kind: "Pod", Resource: "pods"}
	require.NoError(t, f.store.ApplyChange(ctx, podKind, watch.Added, dataPod("uid-1", "api-0", "42")))

	stream, err := f.data().WatchKindCollection(ctx, f.clusterID, f.cacheID, "staging")
	require.NoError(t, err)

	first := testutil.Recv(t, stream.Frames, "the kind")
	require.NotNil(t, first.Kind)
	assert.Equal(t, 0, first.Kind.Count, "the pod is in prod")
	assert.Equal(t, "staging", first.Namespace)
	bookmark := testutil.Recv(t, stream.Frames, "the bookmark")
	assert.Equal(t, CollectionWatchFrameBookmark, bookmark.Type)
	assert.Equal(t, "staging", bookmark.Namespace)

	staging := dataPod("uid-2", "api-1", "43")
	staging.SetNamespace("staging")
	require.NoError(t, f.store.ApplyChange(ctx, podKind, watch.Added, staging))

	moved := testutil.Recv(t, stream.Frames, "the count moving")
	assert.Equal(t, CollectionWatchFrameModified, moved.Type)
	assert.Equal(t, 1, moved.Kind.Count)
	assert.Equal(t, "staging", moved.Namespace)
}

// ListKinds counts in a namespace as the watch does.
func TestListKindsCountsInANamespace(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	f := newDataFixture(t)
	require.NoError(t, f.store.SyncKindCatalog(ctx, []kubestore.KindCatalogRow{
		{APIVersion: "v1", Kind: "Pod", Resource: "pods", Scope: kubestore.ScopeNamespaced},
	}, true, 7))
	require.NoError(t, f.store.ApplyChange(ctx, kubestore.Kind{
		APIVersion: "v1", Kind: "Pod", Resource: "pods",
	}, watch.Added, dataPod("uid-1", "api-0", "42")))

	prod, err := f.data().ListKinds(ctx, f.clusterID, f.cacheID, "prod")
	require.NoError(t, err)
	staging, err := f.data().ListKinds(ctx, f.clusterID, f.cacheID, "staging")
	require.NoError(t, err)

	require.Len(t, prod, 1)
	assert.Equal(t, 1, prod[0].Count)
	require.Len(t, staging, 1)
	assert.Equal(t, 0, staging[0].Count, "the pod is in prod")
}

// An unknown pair's empty answer names the namespace too.
func TestWatchKindCollectionNamesTheNamespaceOnAnEmptyAnswer(t *testing.T) {
	t.Parallel()

	f := newDataFixture(t)

	stream, err := f.data().WatchKindCollection(t.Context(), f.clusterID, 9999, "staging")
	require.NoError(t, err)

	assert.Equal(t, "staging", testutil.Recv(t, stream.Frames, "the bookmark").Namespace)
}

// The store carries a CRD's printer columns as JSON, and this projection is where they become
// the typed value the wire serves.
func TestWatchKindCollectionDecodesPrinterColumns(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	f := newDataFixture(t)
	require.NoError(t, f.store.SyncKindCatalog(ctx, []kubestore.KindCatalogRow{{
		APIVersion: "example.com/v1", Kind: "Widget", Resource: "widgets",
		Scope: kubestore.ScopeNamespaced, IsCRD: true,
		PrinterColumns: `[{"name":"Replicas","type":"integer","jsonPath":".spec.replicas","priority":1}]`,
	}}, true, 7))

	stream, err := f.data().WatchKindCollection(ctx, f.clusterID, f.cacheID, "")
	require.NoError(t, err)

	first := testutil.Recv(t, stream.Frames, "the kind")
	require.NotNil(t, first.Kind)
	assert.Equal(t, []PrinterColumn{
		{Name: "Replicas", Type: "integer", JSONPath: ".spec.replicas", Priority: 1},
	}, first.Kind.PrinterColumns)
}

// A projection has no error path, so a blob that will not parse yields no columns rather than
// dropping the kind out of the nav. Local-Server is the only writer, so it should never happen —
// the branch is there so "never happens" has an answer.
func TestAMalformedPrinterColumnBlobYieldsNoColumns(t *testing.T) {
	t.Parallel()

	got := toCachedDataKind(kubestore.KindCatalogRow{
		APIVersion: "example.com/v1", Kind: "Widget", Resource: "widgets", PrinterColumns: "{not json",
	})

	assert.Equal(t, "Widget", got.Kind)
	assert.Empty(t, got.PrinterColumns)
}

// The kinds watch diffs whole rows, which is what makes an edited CRD reach a client already
// sitting on the dashboard. Decoding anywhere before the diff would leave the columns out of the
// compared value, and the table would only pick them up on the next reconnect.
func TestWatchKindCollectionReportsAColumnsOnlyChange(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	f := newDataFixture(t)
	row := kubestore.KindCatalogRow{
		APIVersion: "example.com/v1", Kind: "Widget", Resource: "widgets",
		Scope: kubestore.ScopeNamespaced, IsCRD: true,
	}
	require.NoError(t, f.store.SyncKindCatalog(ctx, []kubestore.KindCatalogRow{row}, true, 7))

	stream, err := f.data().WatchKindCollection(ctx, f.clusterID, f.cacheID, "")
	require.NoError(t, err)
	testutil.Recv(t, stream.Frames, "the kind")
	require.Equal(t, CollectionWatchFrameBookmark, testutil.Recv(t, stream.Frames, "the bookmark").Type)

	edited := row
	edited.PrinterColumns = `[{"name":"Phase","type":"string","jsonPath":".status.phase","priority":0}]`
	require.NoError(t, f.store.SyncKindCatalog(ctx, []kubestore.KindCatalogRow{edited}, true, 8))

	moved := testutil.Recv(t, stream.Frames, "the edited CRD")
	assert.Equal(t, CollectionWatchFrameModified, moved.Type)
	assert.Equal(t, "Phase", moved.Kind.PrinterColumns[0].Name)
}

// The objects watch carries the kind as provenance beside the cache, since one client
// switching resources within a cache has to reject the previous subscription's stragglers.
func TestWatchObjectCollectionCarriesItsKindAsProvenance(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	f := newDataFixture(t)
	require.NoError(t, f.store.SyncKindCatalog(ctx, []kubestore.KindCatalogRow{
		{APIVersion: "v1", Kind: "Pod", Resource: "pods", Scope: kubestore.ScopeNamespaced},
	}, true, 7))
	require.NoError(t, f.store.ApplyChange(ctx, kubestore.Kind{
		APIVersion: "v1", Kind: "Pod", Resource: "pods",
	}, watch.Added, dataPod("uid-1", "api-0", "42")))

	stream, err := f.data().WatchObjectCollection(ctx, f.clusterID, f.cacheID, "v1", "pods")
	require.NoError(t, err)

	first := testutil.Recv(t, stream.Frames, "the object")
	require.NotNil(t, first.Object)
	assert.Equal(t, "uid-1", first.Object.UID)
	assert.Equal(t, f.cacheID, first.CacheID)
	assert.Equal(t, "v1", first.APIVersion)
	assert.Equal(t, "pods", first.Resource)
	assert.Contains(t, string(first.Object.RawJSON), `"uid":"uid-1"`, "an Added frame carries the body")
}

// A Deleted frame's object is the key the client removes by, so it stays non-null — but its
// body is dead weight: the client deletes by uid and never looks at the item. Nothing
// else would catch a hydrate that fired on every frame type.
func TestWatchObjectCollectionSendsADeletedFrameWithoutABody(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	f := newDataFixture(t)
	podKind := kubestore.Kind{APIVersion: "v1", Kind: "Pod", Resource: "pods"}
	require.NoError(t, f.store.SyncKindCatalog(ctx, []kubestore.KindCatalogRow{
		{APIVersion: "v1", Kind: "Pod", Resource: "pods", Scope: kubestore.ScopeNamespaced},
	}, true, 7))
	require.NoError(t, f.store.ApplyChange(ctx, podKind, watch.Added, dataPod("uid-1", "api-0", "42")))

	stream, err := f.data().WatchObjectCollection(ctx, f.clusterID, f.cacheID, "v1", "pods")
	require.NoError(t, err)
	testutil.Recv(t, stream.Frames, "the object")
	require.Equal(t, CollectionWatchFrameBookmark, testutil.Recv(t, stream.Frames, "the bookmark").Type)

	require.NoError(t, f.store.ApplyChange(ctx, podKind, watch.Deleted, dataPod("uid-1", "api-0", "42")))

	gone := testutil.Recv(t, stream.Frames, "the removal")
	assert.Equal(t, CollectionWatchFrameDeleted, gone.Type)
	require.NotNil(t, gone.Object, "the client keys the removal off the object")
	assert.Equal(t, "uid-1", gone.Object.UID)
	assert.Empty(t, gone.Object.RawJSON, "a removal carries no body")
}

// A watch narrowed to namespaces sends only their objects, with no body, and a
// change elsewhere sends nothing.
func TestWatchObjectCollectionByNamespacesSendsOnlyItsNamespaces(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	f := newDataFixture(t)
	podKind := kubestore.Kind{APIVersion: "v1", Kind: "Pod", Resource: "pods"}
	require.NoError(t, f.store.SyncKindCatalog(ctx, []kubestore.KindCatalogRow{
		{APIVersion: "v1", Kind: "Pod", Resource: "pods", Scope: kubestore.ScopeNamespaced},
	}, true, 7))
	elsewhere := func(uid, name, rv string) *unstructured.Unstructured {
		pod := dataPod(uid, name, rv)
		pod.SetNamespace("staging")
		return pod
	}
	require.NoError(t, f.store.ApplyChange(ctx, podKind, watch.Added, dataPod("uid-1", "api-0", "42")))
	require.NoError(t, f.store.ApplyChange(ctx, podKind, watch.Added, elsewhere("uid-2", "api-0", "43")))

	stream, err := f.data().WatchObjectCollectionByNamespaces(ctx, f.clusterID, f.cacheID, "v1", "pods", []string{"prod"})
	require.NoError(t, err)

	first := testutil.Recv(t, stream.Frames, "the object")
	require.NotNil(t, first.Object)
	assert.Equal(t, "uid-1", first.Object.UID)
	assert.Empty(t, first.Object.RawJSON, "a narrowed watch carries no body")
	require.Equal(t, CollectionWatchFrameBookmark, testutil.Recv(t, stream.Frames, "the bookmark").Type)

	require.NoError(t, f.store.ApplyChange(ctx, podKind, watch.Added, elsewhere("uid-3", "api-1", "44")))
	require.NoError(t, f.store.ApplyChange(ctx, podKind, watch.Deleted, elsewhere("uid-2", "api-0", "43")))
	require.NoError(t, f.store.ApplyChange(ctx, podKind, watch.Added, dataPod("uid-4", "api-1", "45")))

	next := testutil.Recv(t, stream.Frames, "the next object in prod")
	assert.Equal(t, CollectionWatchFrameAdded, next.Type)
	assert.Equal(t, "uid-4", next.Object.UID)
}

// The object's state watch sends the object whole first, with its provenance and no absent
// value ahead of it, then its own changes and its deletion. A change to another object of its
// kind sends nothing.
func TestWatchObjectStateSendsOneObjectAndNoOther(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	f := newDataFixture(t)
	podKind := kubestore.Kind{APIVersion: "v1", Kind: "Pod", Resource: "pods"}
	require.NoError(t, f.store.SyncKindCatalog(ctx, []kubestore.KindCatalogRow{
		{APIVersion: "v1", Kind: "Pod", Resource: "pods", Scope: kubestore.ScopeNamespaced},
	}, true, 7))
	require.NoError(t, f.store.ApplyChange(ctx, podKind, watch.Added, dataPod("uid-1", "api-0", "42")))
	require.NoError(t, f.store.ApplyChange(ctx, podKind, watch.Added, dataPod("uid-2", "api-1", "43")))

	stream, err := f.data().WatchObjectState(ctx, f.clusterID, f.cacheID, "v1", "pods", "uid-1")
	require.NoError(t, err)

	first := testutil.Recv(t, stream.Frames, "the object")
	require.NotNil(t, first.Object)
	assert.Equal(t, "uid-1", first.Object.UID)
	assert.Contains(t, string(first.Object.RawJSON), `"resourceVersion":"42"`)
	assert.Equal(t, ClusterCachedDataObjectState{
		Object: first.Object, CacheID: f.cacheID, APIVersion: "v1", Resource: "pods", UID: "uid-1",
	}, first)

	require.NoError(t, f.store.ApplyChange(ctx, podKind, watch.Modified, dataPod("uid-2", "api-1", "44")))
	require.NoError(t, f.store.ApplyChange(ctx, podKind, watch.Added, dataPod("uid-3", "api-2", "45")))
	// Bounded: a stream that must stay silent past the burst's re-read.
	testutil.NoRecv(t, stream.Frames, 2*dataObjectsDebounce, "a frame for another object's change")
	require.NoError(t, f.store.ApplyChange(ctx, podKind, watch.Modified, dataPod("uid-1", "api-0", "46")))

	changed := testutil.Recv(t, stream.Frames, "the object's change")
	require.NotNil(t, changed.Object, "another object's change sent a frame")
	assert.Equal(t, "uid-1", changed.Object.UID)
	assert.Contains(t, string(changed.Object.RawJSON), `"resourceVersion":"46"`)

	require.NoError(t, f.store.ApplyChange(ctx, podKind, watch.Deleted, dataPod("uid-2", "api-1", "44")))
	require.NoError(t, f.store.ApplyChange(ctx, podKind, watch.Deleted, dataPod("uid-1", "api-0", "46")))

	gone := testutil.Recv(t, stream.Frames, "the object's deletion")
	assert.Nil(t, gone.Object)
	assert.Equal(t, "uid-1", gone.UID)
}

// The uid names an object of the watched kind alone: one of another kind is absent.
func TestWatchObjectStateIsAbsentForAUIDOfAnotherKind(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	f := newDataFixture(t)
	require.NoError(t, f.store.SyncKindCatalog(ctx, []kubestore.KindCatalogRow{
		{APIVersion: "v1", Kind: "Pod", Resource: "pods", Scope: kubestore.ScopeNamespaced},
		{APIVersion: "v1", Kind: "Service", Resource: "services", Scope: kubestore.ScopeNamespaced},
	}, true, 7))
	require.NoError(t, f.store.ApplyChange(ctx, kubestore.Kind{
		APIVersion: "v1", Kind: "Pod", Resource: "pods",
	}, watch.Added, dataPod("uid-1", "api-0", "42")))

	stream, err := f.data().WatchObjectState(ctx, f.clusterID, f.cacheID, "v1", "services", "uid-1")
	require.NoError(t, err)

	absent := testutil.Recv(t, stream.Frames, "the absent object")
	assert.Nil(t, absent.Object)
	assert.Equal(t, "services", absent.Resource)
}

// A uid the cache does not hold is absent at once, and the object arriving later is sent.
func TestWatchObjectStateSendsAnObjectTheCacheGainsLater(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	f := newDataFixture(t)
	podKind := kubestore.Kind{APIVersion: "v1", Kind: "Pod", Resource: "pods"}
	require.NoError(t, f.store.SyncKindCatalog(ctx, []kubestore.KindCatalogRow{
		{APIVersion: "v1", Kind: "Pod", Resource: "pods", Scope: kubestore.ScopeNamespaced},
	}, true, 7))

	stream, err := f.data().WatchObjectState(ctx, f.clusterID, f.cacheID, "v1", "pods", "uid-1")
	require.NoError(t, err)
	absent := testutil.Recv(t, stream.Frames, "the absent object")
	assert.Nil(t, absent.Object)
	assert.Equal(t, "uid-1", absent.UID)

	require.NoError(t, f.store.ApplyChange(ctx, podKind, watch.Added, dataPod("uid-1", "api-0", "42")))

	arrived := testutil.Recv(t, stream.Frames, "the object")
	require.NotNil(t, arrived.Object)
	assert.Equal(t, "uid-1", arrived.Object.UID)
}

func TestWatchObjectStateOfAPairNamingNoLiveCacheIsAbsentAndSilent(t *testing.T) {
	t.Parallel()

	f := newDataFixture(t)
	stream, err := f.data().WatchObjectState(t.Context(), ClusterID("9999"), f.cacheID, "v1", "pods", "uid-1")
	require.NoError(t, err)

	v := testutil.Recv(t, stream.Frames, "the absent object")
	assert.Equal(t, ClusterCachedDataObjectState{CacheID: f.cacheID, APIVersion: "v1", Resource: "pods", UID: "uid-1"}, v)
	// Bounded: a stream that must stay silent.
	testutil.NoRecv(t, stream.Frames, 50*time.Millisecond, "a frame after the absent one")
}

// The plural reaches the object through the catalog, so a catalog change alone moves the
// value: the object arrives once its plural maps to its kind, and goes once it no longer does.
func TestWatchObjectStateFollowsTheCatalog(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	f := newDataFixture(t)
	require.NoError(t, f.store.ApplyChange(ctx, kubestore.Kind{
		APIVersion: "v1", Kind: "Pod", Resource: "pods",
	}, watch.Added, dataPod("uid-1", "api-0", "42")))

	stream, err := f.data().WatchObjectState(ctx, f.clusterID, f.cacheID, "v1", "pods", "uid-1")
	require.NoError(t, err)
	assert.Nil(t, testutil.Recv(t, stream.Frames, "the object before its kind is mapped").Object)

	require.NoError(t, f.store.SyncKindCatalog(ctx, []kubestore.KindCatalogRow{
		{APIVersion: "v1", Kind: "Pod", Resource: "pods", Scope: kubestore.ScopeNamespaced},
	}, true, 7))
	mapped := testutil.Recv(t, stream.Frames, "the object once its kind is mapped")
	require.NotNil(t, mapped.Object)
	assert.Equal(t, "uid-1", mapped.Object.UID)

	require.NoError(t, f.store.SyncKindCatalog(ctx, nil, true, 8))
	assert.Nil(t, testutil.Recv(t, stream.Frames, "the object once its kind is gone").Object)
}

// A subscriber that changes a value it was sent changes nothing the watch compares: a wake that
// moves nothing sends nothing, and the next change is sent.
func TestWatchObjectStateIgnoresASubscribersChanges(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	f := newDataFixture(t)
	pods := kubestore.Kind{APIVersion: "v1", Kind: "Pod", Resource: "pods"}
	require.NoError(t, f.store.SyncKindCatalog(ctx, []kubestore.KindCatalogRow{
		{APIVersion: "v1", Kind: "Pod", Resource: "pods", Scope: kubestore.ScopeNamespaced},
	}, true, 7))
	require.NoError(t, f.store.ApplyChange(ctx, pods, watch.Added, dataPod("uid-1", "api-0", "42")))

	stream, err := f.data().WatchObjectState(ctx, f.clusterID, f.cacheID, "v1", "pods", "uid-1")
	require.NoError(t, err)
	first := testutil.Recv(t, stream.Frames, "the object")
	require.NotNil(t, first.Object)
	first.Object.Name = "changed"

	require.NoError(t, f.store.ApplyChange(ctx, pods, watch.Added, dataPod("uid-2", "api-1", "43")))
	require.NoError(t, f.store.ApplyChange(ctx, pods, watch.Modified, dataPod("uid-1", "api-0", "44")))
	next := testutil.Recv(t, stream.Frames, "the change")
	require.NotNil(t, next.Object)
	assert.Contains(t, string(next.Object.RawJSON), `"resourceVersion":"44"`)
}

// A read that fails because a clear retired its file ends the watch cleanly, as the clear does.
func TestWatchObjectStateEndsCleanlyOnAReadAClearCutShort(t *testing.T) {
	t.Parallel()

	f := newDataFixture(t)
	stores := kubestoreFake(f.d)
	w := objectStateWatch{
		stores:   stores,
		cacheID:  int64(f.cacheID),
		debounce: dataObjectsDebounce,
		absent:   ClusterCachedDataObjectState{CacheID: f.cacheID, APIVersion: "v1", Resource: "pods", UID: "uid-1"},
		read: func(context.Context, *kubestore.Store, string, string, string) (kubestore.ObjectRow, kubestore.ObjectBody, bool, error) {
			require.NoError(t, stores.Clear(int64(f.cacheID)))
			return kubestore.ObjectRow{}, kubestore.ObjectBody{}, false, errors.New("read object body uid-1: unexpected EOF")
		},
	}
	stream, err := w.watch(t.Context())
	require.NoError(t, err)
	testutil.WaitClosed(t, stream.Frames, "the stream to end")
	assert.NoError(t, stream.Err())
}

// newObjectStateWatch is a watch of uid-1 over m's cache 1, with read standing in for the
// store's.
func newObjectStateWatch(m *kubestore.Manager, read func() (kubestore.ObjectRow, kubestore.ObjectBody, bool, error)) objectStateWatch {
	return objectStateWatch{
		stores:   m,
		cacheID:  1,
		debounce: time.Millisecond,
		absent:   ClusterCachedDataObjectState{CacheID: 1, APIVersion: "v1", Resource: "pods", UID: "uid-1"},
		read: func(context.Context, *kubestore.Store, string, string, string) (kubestore.ObjectRow, kubestore.ObjectBody, bool, error) {
			return read()
		},
	}
}

// A cache with no file holds no object until its file opens; a clear while it waits, or a
// failed read once it opens, ends the watch.
func TestWatchObjectStateWaitsForTheCachesFile(t *testing.T) {
	t.Parallel()

	held := func() (kubestore.ObjectRow, kubestore.ObjectBody, bool, error) {
		return kubestore.ObjectRow{UID: "uid-1"}, kubestore.ObjectBody{}, true, nil
	}
	boom := errors.New("boom")
	failed := func() (kubestore.ObjectRow, kubestore.ObjectBody, bool, error) {
		return kubestore.ObjectRow{}, kubestore.ObjectBody{}, false, boom
	}
	start := func(t *testing.T, read func() (kubestore.ObjectRow, kubestore.ObjectBody, bool, error)) (*kubestore.Manager, *Stream[ClusterCachedDataObjectState]) {
		m := kubestore.NewManager(t.TempDir(), kubestore.Retention{})
		t.Cleanup(func() { assert.NoError(t, m.Close()) })
		stream, err := newObjectStateWatch(m, read).watch(t.Context())
		require.NoError(t, err)
		assert.Nil(t, testutil.Recv(t, stream.Frames, "the absent value").Object)
		return m, stream
	}
	open := func(t *testing.T, m *kubestore.Manager) {
		store, err := m.OpenOrCreate(1)
		require.NoError(t, err)
		t.Cleanup(store.Release)
	}

	t.Run("the object once the file opens", func(t *testing.T) {
		t.Parallel()
		m, stream := start(t, held)
		open(t, m)
		got := testutil.Recv(t, stream.Frames, "the object")
		require.NotNil(t, got.Object)
		assert.Equal(t, "uid-1", got.Object.UID)
	})

	t.Run("a clear while it waits", func(t *testing.T) {
		t.Parallel()
		m, stream := start(t, held)
		require.NoError(t, m.Clear(1))
		testutil.WaitClosed(t, stream.Frames, "the stream to end")
		assert.NoError(t, stream.Err())
	})

	t.Run("a failed read once the file opens", func(t *testing.T) {
		t.Parallel()
		m, stream := start(t, failed)
		open(t, m)
		testutil.WaitClosed(t, stream.Frames, "the stream to end")
		assert.ErrorIs(t, stream.Err(), boom)
	})
}

// A clear while the watch is bound and idle ends it cleanly.
func TestWatchObjectStateEndsCleanlyOnAClear(t *testing.T) {
	t.Parallel()

	m := kubestore.NewManager(t.TempDir(), kubestore.Retention{})
	t.Cleanup(func() { assert.NoError(t, m.Close()) })
	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	store.Release()
	stream, err := newObjectStateWatch(m, func() (kubestore.ObjectRow, kubestore.ObjectBody, bool, error) {
		return kubestore.ObjectRow{UID: "uid-1"}, kubestore.ObjectBody{}, true, nil
	}).watch(t.Context())
	require.NoError(t, err)
	require.NotNil(t, testutil.Recv(t, stream.Frames, "the object").Object)

	require.NoError(t, m.Clear(1))
	testutil.WaitClosed(t, stream.Frames, "the stream to end")
	assert.NoError(t, stream.Err())
}

// A pair the service cannot check is an error from the call, before any stream.
func TestWatchObjectStateReportsAPairItCannotCheck(t *testing.T) {
	t.Parallel()

	f := newDataFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := f.data().WatchObjectState(ctx, f.clusterID, f.cacheID, "v1", "pods", "uid-1")
	assert.ErrorIs(t, err, context.Canceled)
}

// corruptBody makes uid's stored body one no read can inflate.
func corruptBody(t *testing.T, f *dataFixture, uid string) {
	t.Helper()
	db, err := sqlitepool.OpenWriter(filepath.Join(kubestoreFake(f.d).dir, fmt.Sprintf("%d.g0.db", f.cacheID)))
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()
	_, err = db.Exec(`UPDATE objects SET raw_json = x'00' WHERE uid = ?`, uid)
	require.NoError(t, err)
}

// An object the store cannot read whole ends the stream with the error, never a value without
// its body: whether it is unreadable from the start or becomes so after a value was sent.
func TestWatchObjectStateReportsAnObjectItCannotReadWhole(t *testing.T) {
	t.Parallel()

	pods := kubestore.Kind{APIVersion: "v1", Kind: "Pod", Resource: "pods"}
	setup := func(t *testing.T) *dataFixture {
		f := newDataFixture(t)
		require.NoError(t, f.store.SyncKindCatalog(t.Context(), []kubestore.KindCatalogRow{
			{APIVersion: "v1", Kind: "Pod", Resource: "pods", Scope: kubestore.ScopeNamespaced},
		}, true, 7))
		require.NoError(t, f.store.ApplyChange(t.Context(), pods, watch.Added, dataPod("uid-1", "api-0", "42")))
		return f
	}

	t.Run("from the start", func(t *testing.T) {
		t.Parallel()
		f := setup(t)
		corruptBody(t, f, "uid-1")

		stream, err := f.data().WatchObjectState(t.Context(), f.clusterID, f.cacheID, "v1", "pods", "uid-1")
		require.NoError(t, err)
		testutil.WaitClosed(t, stream.Frames, "the stream to end")
		assert.ErrorContains(t, stream.Err(), "read object body uid-1")
	})

	t.Run("after a value", func(t *testing.T) {
		t.Parallel()
		f := setup(t)
		stream, err := f.data().WatchObjectState(t.Context(), f.clusterID, f.cacheID, "v1", "pods", "uid-1")
		require.NoError(t, err)
		require.NotNil(t, testutil.Recv(t, stream.Frames, "the object").Object)

		// A write to another object of the kind wakes the watch; the file edit itself sends no ping.
		corruptBody(t, f, "uid-1")
		require.NoError(t, f.store.ApplyChange(t.Context(), pods, watch.Added, dataPod("uid-2", "api-1", "43")))
		testutil.WaitClosed(t, stream.Frames, "the stream to end")
		assert.ErrorContains(t, stream.Err(), "read object body uid-1")
	})
}

// A store that will not open fails each watch's method, before any stream: the subscribe
// failed, and a client must not read it as a stream to reconnect.
func TestCachedDataWatchesReportAStoreThatWillNotOpen(t *testing.T) {
	t.Parallel()

	watches := map[string]func(ctx context.Context, d CachedData, clusterID ClusterID, cacheID ClusterCacheID) error{
		"kinds": func(ctx context.Context, d CachedData, clusterID ClusterID, cacheID ClusterCacheID) error {
			_, err := d.WatchKindCollection(ctx, clusterID, cacheID, "")
			return err
		},
		"objects": func(ctx context.Context, d CachedData, clusterID ClusterID, cacheID ClusterCacheID) error {
			_, err := d.WatchObjectCollection(ctx, clusterID, cacheID, "v1", "pods")
			return err
		},
		"objects by namespaces": func(ctx context.Context, d CachedData, clusterID ClusterID, cacheID ClusterCacheID) error {
			_, err := d.WatchObjectCollectionByNamespaces(ctx, clusterID, cacheID, "v1", "pods", []string{"prod"})
			return err
		},
		"events": func(ctx context.Context, d CachedData, clusterID ClusterID, cacheID ClusterCacheID) error {
			_, err := d.WatchEventCollection(ctx, clusterID, cacheID)
			return err
		},
		"object state": func(ctx context.Context, d CachedData, clusterID ClusterID, cacheID ClusterCacheID) error {
			_, err := d.WatchObjectState(ctx, clusterID, cacheID, "v1", "pods", "uid-1")
			return err
		},
	}
	for name, watch := range watches {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newDataFixture(t)
			boom := errors.New("permission denied")
			kubestoreFake(f.d).err = boom

			assert.ErrorIs(t, watch(t.Context(), f.data(), f.clusterID, f.cacheID), boom)
		})
	}
}

// An object state watch of a cache that went away before it bound ends clean, with no value.
func TestWatchObjectStateEndsCleanlyWhenTheCacheIsGoneAtTheOpen(t *testing.T) {
	t.Parallel()

	f := newDataFixture(t)
	kubestoreFake(f.d).err = kubestore.ErrRemoved

	stream, err := f.data().WatchObjectState(t.Context(), f.clusterID, f.cacheID, "v1", "pods", "uid-1")
	require.NoError(t, err)

	select {
	case _, sent := <-stream.Frames:
		assert.False(t, sent, "a value from a cache that is gone")
	case <-time.After(testutil.Timeout):
		t.Fatal("the stream did not end")
	}
	assert.NoError(t, stream.Err())
}

// A guard on the split's cost: the diff read and the body fetch are two queries against a
// moving table, so a row can go between them. The frame serves a null body and the watch
// carries on — the next resync's Deleted frame is the real answer, and failing the stream
// would be reporting a race as a breakage.
func TestHydrateObjectServesNoBodyForARowThatIsGone(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	f := newDataFixture(t)

	obj := hydrateObject(ctx, f.store, CollectionWatchFrameAdded, kubestore.ObjectRow{
		UID: "uid-gone", APIVersion: "v1", Kind: "Pod", Namespace: "prod", Name: "api-0",
	})

	assert.Equal(t, "uid-gone", obj.UID)
	assert.Empty(t, obj.RawJSON)
}

// A pod written between the diff's read and the body's is drawn as the body has it.
func TestHydrateObjectServesTheStatusStoredWithTheBody(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	f := newDataFixture(t)
	require.NoError(t, f.store.ApplyChange(ctx, overviewPodKind, watch.Added, overviewPod("a", "shop")))

	// The row as the diff read it, before the pod was ready.
	obj := hydrateObject(ctx, f.store, CollectionWatchFrameModified, kubestore.ObjectRow{
		UID: "a", APIVersion: "v1", Kind: "Pod", Namespace: "shop", Name: "a",
		StatusLabel: "Pending", StatusVerdict: "pending",
	})

	assert.Contains(t, string(obj.RawJSON), `"phase":"Running"`)
	assert.Equal(t, "Running", obj.Status.Label)
	assert.Equal(t, ClusterCachedDataObjectStatusVerdictOk, obj.Status.Verdict)
	assert.False(t, obj.Status.FirstSeenAt.IsZero(), "the stored row's, not the diff's")
}

// A pod's frame carries its containers' statuses, read with its body and its status; a kind
// with no containers carries none.
func TestHydrateObjectServesAPodsContainerStatuses(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	f := newDataFixture(t)
	pod := overviewPod("a", "shop")
	pod.Object["spec"] = map[string]any{"containers": []any{map[string]any{"name": "proxy"}, map[string]any{"name": "api"}}}
	pod.Object["status"].(map[string]any)["containerStatuses"] = []any{
		map[string]any{"name": "proxy", "state": map[string]any{"waiting": map[string]any{"reason": "ContainerCreating"}}},
		map[string]any{"name": "api", "state": map[string]any{"waiting": map[string]any{"reason": "CrashLoopBackOff"}}},
	}
	require.NoError(t, f.store.ApplyChange(ctx, overviewPodKind, watch.Added, pod))

	obj := hydrateObject(ctx, f.store, CollectionWatchFrameModified, kubestore.ObjectRow{UID: "a", APIVersion: "v1", Kind: "Pod"})

	assert.Equal(t, "CrashLoopBackOff", obj.Status.Label)
	assert.Equal(t, []ClusterCachedDataObjectContainerStatus{
		{Name: "proxy", Label: "ContainerCreating", Verdict: ClusterCachedDataObjectStatusVerdictPending},
		{Name: "api", Label: "CrashLoopBackOff", Verdict: ClusterCachedDataObjectStatusVerdictFailing},
	}, obj.Status.Containers)
	assert.Nil(t, containerStatusesOf(nil), "a kind with no containers")
}

// The events watch is its own bus, so an event storm does not drive the object watches.
func TestWatchEventCollectionStreamsTheNewestWindow(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	f := newDataFixture(t)
	require.NoError(t, f.store.ApplyChange(ctx, kubestore.Kind{
		APIVersion: "v1", Kind: "Event", Resource: "events",
	}, watch.Added, &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Event",
		"metadata": map[string]any{"uid": "uid-ev", "name": "ev", "namespace": "prod"},
		"reason":   "Pulled", "message": "ok", "type": "Normal",
	}}))

	stream, err := f.data().WatchEventCollection(ctx, f.clusterID, f.cacheID)
	require.NoError(t, err)

	first := testutil.Recv(t, stream.Frames, "the event")
	require.NotNil(t, first.Event)
	assert.Equal(t, "uid-ev", first.Event.UID)
	assert.Equal(t, "Pulled", first.Event.Reason)
	assert.Equal(t, f.cacheID, first.CacheID)
}

// An event carries the involved object's UID beside its kind, namespace and name: the UID
// is what tells the object from a deleted one of the same name.
func TestToCachedDataEventCarriesTheInvolvedObject(t *testing.T) {
	t.Parallel()

	e := toCachedDataEvent(kubestore.EventRow{
		UID: "uid-ev", InvolvedUID: "pod-1", InvolvedKind: "Pod", InvolvedNamespace: "prod", InvolvedName: "api-0",
	})

	assert.Equal(t, "pod-1", e.InvolvedUID)
	assert.Equal(t, "Pod", e.InvolvedKind)
	assert.Equal(t, "prod", e.InvolvedNamespace)
	assert.Equal(t, "api-0", e.InvolvedName)
}

// A stored stamp of zero is absence, not the epoch: the field resolvers map a zero time to
// null, and 1970 would sort to the bottom of every window instead.
func TestMillisToTimeKeepsZeroAsAbsence(t *testing.T) {
	t.Parallel()

	assert.True(t, millisToTime(0).IsZero())
	assert.Equal(t, int64(1500), millisToTime(1500).UnixMilli())
}

// The two watches gate on the same pair the reads do, and a pair that can never resolve
// gets a bookmark over an empty collection rather than a stream that waits forever.
func TestTheObjectAndEventWatchesGateOnThePairToo(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	f := newDataFixture(t)

	objects, err := f.data().WatchObjectCollection(ctx, ClusterID("9999"), f.cacheID, "v1", "pods")
	require.NoError(t, err)
	assert.Equal(t, CollectionWatchFrameBookmark, testutil.Recv(t, objects.Frames, "the bookmark").Type)

	events, err := f.data().WatchEventCollection(ctx, ClusterID("9999"), f.cacheID)
	require.NoError(t, err)
	assert.Equal(t, CollectionWatchFrameBookmark, testutil.Recv(t, events.Frames, "the bookmark").Type)

	narrowed, err := f.data().WatchObjectCollectionByNamespaces(ctx, ClusterID("9999"), f.cacheID, "v1", "pods", []string{"prod"})
	require.NoError(t, err)
	assert.Equal(t, CollectionWatchFrameBookmark, testutil.Recv(t, narrowed.Frames, "the bookmark").Type)
	testutil.WaitClosed(t, narrowed.Frames, "a scope that can never be filled to end")
}

// A cache with no file has never synced anything, which is empty rather than a fault: the
// read never creates one, so there is nothing to report.
func TestListKindsAnswersACacheWithNoFileAsEmpty(t *testing.T) {
	t.Parallel()

	f := newDataFixture(t)
	kubestoreFake(f.d).noFile.Store(true)

	kinds, err := f.data().ListKinds(context.Background(), f.clusterID, f.cacheID, "")

	require.NoError(t, err)
	assert.Empty(t, kinds)
}

// A cache whose file goes between the claim and the read is a fault to report — the rows
// were there a moment ago, and answering empty would blank a populated table.
func TestListKindsReportsACatalogItCannotRead(t *testing.T) {
	t.Parallel()

	f := newDataFixture(t)
	store := kubestoreFake(f.d)
	store.afterOpen = func(cacheID int64) { require.NoError(t, store.mgr.Remove(cacheID)) }

	_, err := f.data().ListKinds(context.Background(), f.clusterID, f.cacheID, "")

	assert.ErrorContains(t, err, "kinds")
}

// A cleared kind that relists the same uids is the case deletes-before-writes exists for:
// ClearKind logs a delete per row and the sync writes the same objects back above it, so a
// watch reading both in one burst must end holding the rows. Final state, not frame count —
// the two land in one burst here and in two on a kind large enough to outrun the debounce.
func TestWatchObjectCollectionKeepsRowsThatWereClearedAndRelisted(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	f := newDataFixture(t)
	podKind := kubestore.Kind{APIVersion: "v1", Kind: "Pod", Resource: "pods"}
	require.NoError(t, f.store.SyncKindCatalog(ctx, []kubestore.KindCatalogRow{
		{APIVersion: "v1", Kind: "Pod", Resource: "pods", Scope: kubestore.ScopeNamespaced},
	}, true, 7))
	require.NoError(t, f.store.ApplyChange(ctx, podKind, watch.Added, dataPod("uid-1", "api-0", "42")))

	stream, err := f.data().WatchObjectCollection(ctx, f.clusterID, f.cacheID, "v1", "pods")
	require.NoError(t, err)
	testutil.Recv(t, stream.Frames, "the object")
	require.Equal(t, CollectionWatchFrameBookmark, testutil.Recv(t, stream.Frames, "the bookmark").Type)

	require.NoError(t, f.store.ClearKind(ctx, podKind))
	require.NoError(t, f.store.ApplyChange(ctx, podKind, watch.Added, dataPod("uid-1", "api-0", "43")))

	held := map[string]bool{}
	for range 2 {
		fr := testutil.Recv(t, stream.Frames, "a frame")
		require.NotNil(t, fr.Object)
		if fr.Type == CollectionWatchFrameDeleted {
			delete(held, fr.Object.UID)
			continue
		}
		held[fr.Object.UID] = len(fr.Object.RawJSON) > 0
	}
	assert.Equal(t, map[string]bool{"uid-1": true}, held, "the relisted row was dropped")
}

// A CRD whose Kind is renamed keeps its plural, and the catalog remaps to the new Kind
// (stmtResolveKindRename). The rows and the deletes the old worker logged are keyed by the
// OLD Kind, so a cursor read under the new one sees neither — the watch would hold the old
// rows for as long as it stayed connected.
func TestWatchObjectCollectionDropsRowsWhenTheKindBehindThePluralIsRenamed(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	f := newDataFixture(t)
	was := kubestore.Kind{APIVersion: "v1", Kind: "Widget", Resource: "widgets"}
	require.NoError(t, f.store.SyncKindCatalog(ctx, []kubestore.KindCatalogRow{
		{APIVersion: "v1", Kind: "Widget", Resource: "widgets", Scope: kubestore.ScopeNamespaced},
	}, true, 7))
	require.NoError(t, f.store.ApplyChange(ctx, was, watch.Added, dataPod("uid-1", "api-0", "42")))

	stream, err := f.data().WatchObjectCollection(ctx, f.clusterID, f.cacheID, "v1", "widgets")
	require.NoError(t, err)
	testutil.Recv(t, stream.Frames, "the object")
	require.Equal(t, CollectionWatchFrameBookmark, testutil.Recv(t, stream.Frames, "the bookmark").Type)

	// The sweep remaps the plural onto the new Kind, and the old kind's worker clears its
	// rows on the way out.
	require.NoError(t, f.store.SyncKindCatalog(ctx, []kubestore.KindCatalogRow{
		{APIVersion: "v1", Kind: "Gadget", Resource: "widgets", Scope: kubestore.ScopeNamespaced},
	}, true, 8))
	require.NoError(t, f.store.ClearKind(ctx, was))

	gone := testutil.Recv(t, stream.Frames, "the removal")
	assert.Equal(t, CollectionWatchFrameDeleted, gone.Type)
	assert.Equal(t, "uid-1", gone.Object.UID)
}

// The events watch reads what moved past its cursor like the objects watch does, so a
// re-fired event reaches the client as a Modified rather than waiting for a reconnect.
func TestWatchEventCollectionSendsWhatMovedAfterTheSnapshot(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	f := newDataFixture(t)
	eventsKind := kubestore.Kind{APIVersion: "v1", Kind: "Event", Resource: "events"}
	require.NoError(t, f.store.ApplyChange(ctx, eventsKind, watch.Added, dataEvent("ev-1", "10", 1)))

	stream, err := f.data().WatchEventCollection(ctx, f.clusterID, f.cacheID)
	require.NoError(t, err)
	testutil.Recv(t, stream.Frames, "the event")
	require.Equal(t, CollectionWatchFrameBookmark, testutil.Recv(t, stream.Frames, "the bookmark").Type)

	require.NoError(t, f.store.ApplyChange(ctx, eventsKind, watch.Modified, dataEvent("ev-1", "11", 2)))

	fr := testutil.Recv(t, stream.Frames, "the re-fired event")
	assert.Equal(t, CollectionWatchFrameModified, fr.Type)
	require.NotNil(t, fr.Event)
	assert.Equal(t, 2, fr.Event.Count)
}

// Every frame carries the event's name and source: the snapshot, a re-fire, and the
// last-known row a Deleted carries.
func TestWatchEventCollectionCarriesTheNameAndSourceOnEveryFrame(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	f := newDataFixture(t)
	eventsKind := kubestore.Kind{APIVersion: "v1", Kind: "Event", Resource: "events"}
	require.NoError(t, f.store.ApplyChange(ctx, eventsKind, watch.Added, dataEvent("ev-1", "10", 1)))

	stream, err := f.data().WatchEventCollection(ctx, f.clusterID, f.cacheID)
	require.NoError(t, err)
	added := testutil.Recv(t, stream.Frames, "the event")
	require.Equal(t, CollectionWatchFrameBookmark, testutil.Recv(t, stream.Frames, "the bookmark").Type)
	require.NoError(t, f.store.ApplyChange(ctx, eventsKind, watch.Modified, dataEvent("ev-1", "11", 2)))
	modified := testutil.Recv(t, stream.Frames, "the re-fired event")
	require.NoError(t, f.store.ApplyChange(ctx, eventsKind, watch.Deleted, dataEvent("ev-1", "11", 2)))
	deleted := testutil.Recv(t, stream.Frames, "the deleted event")

	require.Equal(t, CollectionWatchFrameDeleted, deleted.Type)
	for _, fr := range []ClusterCachedDataEventCollectionWatchFrame{added, modified, deleted} {
		require.NotNil(t, fr.Event, fr.Type)
		assert.Equal(t, "ev-1", fr.Event.Name, fr.Type)
		assert.Equal(t, "kubelet", fr.Event.ReportingController, fr.Type)
		assert.Equal(t, "kind-worker2", fr.Event.ReportingInstance, fr.Type)
	}
}

// ListObjects is the snapshot WatchObjectCollection would open with, bodies never loaded: a
// reader that wants names alone does not pay for a body per row.
func TestListObjectsReadsTheIdentityRowsWithoutBodies(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	f := newDataFixture(t)
	require.NoError(t, f.store.SyncKindCatalog(ctx, []kubestore.KindCatalogRow{
		{APIVersion: "v1", Kind: "Pod", Resource: "pods", Scope: kubestore.ScopeNamespaced},
	}, true, 7))
	require.NoError(t, f.store.ApplyChange(ctx, kubestore.Kind{APIVersion: "v1", Kind: "Pod", Resource: "pods"},
		watch.Added, dataPod("uid-1", "api-0", "42")))
	require.NoError(t, f.store.ApplyChange(ctx, kubestore.Kind{APIVersion: "v1", Kind: "Pod", Resource: "pods"},
		watch.Added, dataPod("uid-2", "api-1", "43")))

	got, ok, err := f.data().ListObjects(ctx, f.clusterID, f.cacheID, "v1", "pods")

	require.NoError(t, err)
	assert.True(t, ok)
	require.Len(t, got, 2)
	names := []string{got[0].Name, got[1].Name}
	assert.ElementsMatch(t, []string{"api-0", "api-1"}, names)
	assert.Equal(t, "prod", got[0].Namespace)
	assert.Empty(t, got[0].RawJSON, "no body is loaded")
}

// A cache the pair does not resolve to, or one with no file, is reported rather
// than answered empty: a reader that wants a count must not read zero off a cache
// that is not there.
func TestListObjectsAnswersNothingForACacheOfAnotherCluster(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	f := newDataFixture(t)
	other := createCluster(t, f.d, "other")

	got, ok, err := f.data().ListObjects(ctx, clusterIDOf(other), f.cacheID, "v1", "pods")

	require.NoError(t, err)
	assert.False(t, ok)
	assert.Empty(t, got)
}

func TestListObjectsAnswersAnEmptyCacheAsEmpty(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	d, status := newClusterStatusDeps(t)
	cluster := storedCluster(t, d, status, true, "uid-1")
	cache := createCache(t, d.cacheClient, cluster, "uid-1")
	kubestoreFake(d).createFile(t, int64(cache.ID))

	got, ok, err := serviceOver(t, d).CachedData().ListObjects(ctx, clusterIDOf(cluster), ClusterCacheID(cache.ID), "v1", "pods")

	require.NoError(t, err)
	assert.True(t, ok, "the file is there, with nothing in it")
	assert.Empty(t, got)
}

func TestListObjectsReportsAStoreThatWillNotOpen(t *testing.T) {
	t.Parallel()

	f := newDataFixture(t)
	boom := errors.New("permission denied")
	kubestoreFake(f.d).err = boom

	_, _, err := f.data().ListObjects(context.Background(), f.clusterID, f.cacheID, "v1", "pods")

	assert.ErrorIs(t, err, boom)
}

func TestListObjectsReportsRowsItCannotRead(t *testing.T) {
	t.Parallel()

	f := newDataFixture(t)
	store := kubestoreFake(f.d)
	store.afterOpen = func(cacheID int64) { require.NoError(t, store.mgr.Remove(cacheID)) }

	_, _, err := f.data().ListObjects(context.Background(), f.clusterID, f.cacheID, "v1", "pods")

	assert.ErrorContains(t, err, "objects")
}

func TestListObjectsAnswersACacheWhoseFileIsGoneAsMissing(t *testing.T) {
	t.Parallel()

	f := newDataFixture(t)
	kubestoreFake(f.d).noFile.Store(true)

	got, ok, err := f.data().ListObjects(context.Background(), f.clusterID, f.cacheID, "v1", "pods")

	require.NoError(t, err)
	assert.False(t, ok)
	assert.Empty(t, got)
}

// Query runs a statement over the cache's views, a paused cache's included.
func TestQueryReadsTheCache(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	f := newDataFixture(t)
	require.NoError(t, f.store.ApplyChange(ctx, kubestore.Kind{APIVersion: "v1", Kind: "Pod", Resource: "pods"},
		watch.Added, dataPod("uid-1", "api-0", "42")))
	f.stopWorkers()

	got, ok, err := f.data().Query(ctx, f.clusterID, f.cacheID, `SELECT name FROM objects`, 10, 1<<20)

	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, ClusterCachedDataQueryResult{Columns: []string{"name"}, Rows: [][]any{{"api-0"}}}, got)
}

// A reading's statements read the cache's views as Query does, their values bound.
func TestReadOwnReadsTheCache(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	f := newDataFixture(t)
	require.NoError(t, f.store.ApplyChange(ctx, kubestore.Kind{APIVersion: "v1", Kind: "Pod", Resource: "pods"},
		watch.Added, dataPod("uid-1", "api-0", "42")))
	f.stopWorkers()

	var got ClusterCachedDataQueryResult
	ok, err := f.data().ReadOwn(ctx, f.clusterID, f.cacheID, func(query OwnQuery) error {
		var err error
		got, err = query(`SELECT name FROM objects WHERE uid = ?`, 10, 1<<20, "uid-1")
		return err
	})

	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, ClusterCachedDataQueryResult{Columns: []string{"name"}, Rows: [][]any{{"api-0"}}}, got)
}

// A reading's statement SQLite refuses is a *QueryError, and a reading of a cache of
// another cluster is not ok.
func TestReadOwnRefusesWhatQueryRefuses(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	f := newDataFixture(t)
	f.stopWorkers()

	ok, err := f.data().ReadOwn(ctx, f.clusterID, f.cacheID, func(query OwnQuery) error {
		_, err := query(`SELECT nope FROM objects`, 10, 1<<20)
		return err
	})
	var qe *QueryError
	require.ErrorAs(t, err, &qe)
	assert.True(t, ok)

	other := createCluster(t, f.d, "other")
	ok, err = f.data().ReadOwn(ctx, clusterIDOf(other), f.cacheID, func(OwnQuery) error { return nil })
	require.NoError(t, err)
	assert.False(t, ok)
}

// ListedKinds is the store's listed kinds keyed as the health names them; a cache of
// another cluster is not ok.
func TestListedKindsReadsTheKindsWithACookie(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	f := newDataFixture(t)
	require.NoError(t, f.store.SyncKindCatalog(ctx, []kubestore.KindCatalogRow{
		{APIVersion: "v1", Kind: "Pod", Resource: "pods", Scope: kubestore.ScopeNamespaced},
		{APIVersion: "apps/v1", Kind: "Deployment", Resource: "deployments", Scope: kubestore.ScopeNamespaced},
	}, true, 7))
	require.NoError(t, f.store.SetCookie(ctx, "v1", "pods", "20"))
	f.stopWorkers()

	listed, ok, err := f.data().ListedKinds(ctx, f.clusterID, f.cacheID)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, map[KindRef]bool{{APIVersion: "v1", Resource: "pods"}: true}, listed)

	other := createCluster(t, f.d, "other")
	_, ok, err = f.data().ListedKinds(ctx, clusterIDOf(other), f.cacheID)
	require.NoError(t, err)
	assert.False(t, ok)
}

// A clear that ends the listed-kinds read is a cache gone, not a fault; any other
// failure of it is reported.
func TestListedKindsOfACacheAClearEndsIsNotOK(t *testing.T) {
	t.Parallel()

	f := newDataFixture(t)
	store := kubestoreFake(f.d)
	store.afterOpen = func(cacheID int64) { require.NoError(t, store.mgr.Remove(cacheID)) }

	_, ok, err := f.data().ListedKinds(context.Background(), f.clusterID, f.cacheID)
	require.NoError(t, err)
	assert.False(t, ok)

	f = newDataFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	kubestoreFake(f.d).afterOpen = func(int64) { cancel() }
	_, ok, err = f.data().ListedKinds(ctx, f.clusterID, f.cacheID)
	require.ErrorIs(t, err, context.Canceled)
	assert.False(t, ok)
}

// A clear that ends a reading before it starts is a cache gone, not a fault.
func TestAReadingAClearEndsIsNotOK(t *testing.T) {
	t.Parallel()

	f := newDataFixture(t)
	store := kubestoreFake(f.d)
	store.afterOpen = func(cacheID int64) { require.NoError(t, store.mgr.Remove(cacheID)) }

	ok, err := f.data().ReadOwn(context.Background(), f.clusterID, f.cacheID, func(OwnQuery) error { return nil })

	require.NoError(t, err)
	assert.False(t, ok)
}

func TestQueryOfACacheOfAnotherClusterIsNotOK(t *testing.T) {
	t.Parallel()

	f := newDataFixture(t)
	other := createCluster(t, f.d, "other")

	_, ok, err := f.data().Query(context.Background(), clusterIDOf(other), f.cacheID, `SELECT 1`, 10, 1<<20)

	require.NoError(t, err)
	assert.False(t, ok)
}

func TestQueryOfACacheWithNoFileIsNotOK(t *testing.T) {
	t.Parallel()

	f := newDataFixture(t)
	kubestoreFake(f.d).noFile.Store(true)

	_, ok, err := f.data().Query(context.Background(), f.clusterID, f.cacheID, `SELECT 1`, 10, 1<<20)

	require.NoError(t, err)
	assert.False(t, ok)
}

// A clear that ends the query is a cache gone, not a fault.
func TestAQueryAClearEndsIsNotOK(t *testing.T) {
	t.Parallel()

	f := newDataFixture(t)
	store := kubestoreFake(f.d)
	store.afterOpen = func(cacheID int64) { require.NoError(t, store.mgr.Remove(cacheID)) }

	_, ok, err := f.data().Query(context.Background(), f.clusterID, f.cacheID, `SELECT 1`, 10, 1<<20)

	require.NoError(t, err)
	assert.False(t, ok)
}

// A claim a clear retired before its query ran answers ErrCleared, which reads as the cache
// gone. A query a clear interrupts mid-run answers the same (kubestore's
// TestAQueryInterruptedByAClearAnswersErrCleared).
func TestAQueryOnAStoreAClearRetiredReadsAsAbsent(t *testing.T) {
	t.Parallel()

	f := newDataFixture(t)
	store := kubestoreFake(f.d)
	store.afterOpen = func(cacheID int64) { require.NoError(t, store.mgr.Clear(cacheID)) }

	_, ok, err := f.data().Query(context.Background(), f.clusterID, f.cacheID, `SELECT 1`, 10, 1<<20)

	require.NoError(t, err)
	assert.False(t, ok)
}

func TestAStatementErrorIsAClusterQueryError(t *testing.T) {
	t.Parallel()

	f := newDataFixture(t)

	_, _, err := f.data().Query(context.Background(), f.clusterID, f.cacheID, `SELECT nope FROM objects`, 10, 1<<20)

	var qe *QueryError
	require.ErrorAs(t, err, &qe)
	assert.Contains(t, qe.Message, "no such column: nope")
	assert.Equal(t, qe.Message, err.Error())
}

// Any other failure of the query is reported, never read as a cache gone.
func TestAQueryThatFailsIsReported(t *testing.T) {
	t.Parallel()

	f := newDataFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	kubestoreFake(f.d).afterOpen = func(int64) { cancel() }

	_, ok, err := f.data().Query(ctx, f.clusterID, f.cacheID, `SELECT 1`, 10, 1<<20)

	require.ErrorIs(t, err, context.Canceled)
	assert.False(t, ok)
}

func TestQueryReportsAStoreThatWillNotOpen(t *testing.T) {
	t.Parallel()

	f := newDataFixture(t)
	boom := errors.New("permission denied")
	kubestoreFake(f.d).err = boom

	_, _, err := f.data().Query(context.Background(), f.clusterID, f.cacheID, `SELECT 1`, 10, 1<<20)

	assert.ErrorIs(t, err, boom)
}

// ReadActive reads the service's own records: a cache that has synced nothing is
// not trusted, and a cluster that is gone has no cache.
func TestReadActiveReadsTheServicesCluster(t *testing.T) {
	t.Parallel()

	f := newDataFixture(t)
	read := func(CacheReading, ActiveCluster) error { return nil }

	assert.ErrorIs(t, f.data().ReadActive(context.Background(), f.clusterID, "", 10, 1<<20, read), ErrSyncing)
	assert.ErrorIs(t, f.data().ReadActive(context.Background(), "404", "", 10, 1<<20, read), ErrNoCache)
}

// A pod's record carries its status off the row, on a frame and from a list alike, so a table
// draws it with no body of its own.
func TestACachedPodCarriesItsStatus(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	f := newDataFixture(t)
	require.NoError(t, f.store.SyncKindCatalog(ctx, []kubestore.KindCatalogRow{
		{APIVersion: "v1", Kind: "Pod", Resource: "pods", Scope: kubestore.ScopeNamespaced},
	}, true, 7))
	ready := time.Date(2026, 11, 30, 1, 0, 0, 0, time.UTC)
	pod := overviewPod("uid-1", "shop")
	require.NoError(t, unstructured.SetNestedSlice(pod.Object, []any{map[string]any{
		"type": "Ready", "status": "True", "lastTransitionTime": ready.Format(time.RFC3339)}}, "status", "conditions"))
	require.NoError(t, f.store.ApplyChange(ctx, overviewPodKind, watch.Added, pod))

	listed, ok, err := f.data().ListObjects(ctx, f.clusterID, f.cacheID, "v1", "pods")
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, listed, 1)
	status := listed[0].Status
	assert.Equal(t, "Running", status.Label)
	assert.Equal(t, ClusterCachedDataObjectStatusVerdictOk, status.Verdict)
	assert.False(t, status.FirstSeenAt.IsZero(), "the cache's first sight")
	assert.Equal(t, time.UnixMilli(ready.UnixMilli()), status.ClusterAt)

	stream, err := f.data().WatchObjectCollection(ctx, f.clusterID, f.cacheID, "v1", "pods")
	require.NoError(t, err)
	fr := testutil.Recv(t, stream.Frames, "the pod")
	require.NotNil(t, fr.Object)
	assert.Nil(t, status.Containers, "a list reads no body, so no containers")
	status.Containers = []ClusterCachedDataObjectContainerStatus{}
	assert.Equal(t, status, fr.Object.Status, "a frame's pod carries its containers, none here")
}

func TestAPausedStatusIsServedAsPaused(t *testing.T) {
	t.Parallel()

	assert.Equal(t, ClusterCachedDataObjectStatusVerdictPaused, objectStatusOf("Suspended", "paused", 0, 0).Verdict)
}

func TestClusterCachedDataCollectionWatchFrameIDs(t *testing.T) {
	t.Parallel()

	t.Run("kind", func(t *testing.T) {
		t.Parallel()
		assert.Nil(t, ClusterCachedDataKindCollectionWatchFrame{Type: CollectionWatchFrameBookmark}.ID())
		frame := ClusterCachedDataKindCollectionWatchFrame{
			Type: CollectionWatchFrameAdded,
			Kind: &ClusterCachedDataKind{APIVersion: "apps/v1", Resource: "deployments"},
		}
		assert.Equal(t, new("apps/v1/deployments"), frame.ID())
	})
	t.Run("event", func(t *testing.T) {
		t.Parallel()
		assert.Nil(t, ClusterCachedDataEventCollectionWatchFrame{Type: CollectionWatchFrameBookmark}.ID())
		frame := ClusterCachedDataEventCollectionWatchFrame{Type: CollectionWatchFrameAdded, Event: &ClusterCachedDataEvent{UID: "e1"}}
		assert.Equal(t, new("e1"), frame.ID())
	})
	t.Run("object", func(t *testing.T) {
		t.Parallel()
		assert.Nil(t, ClusterCachedDataObjectCollectionWatchFrame{Type: CollectionWatchFrameBookmark}.ID())
		frame := ClusterCachedDataObjectCollectionWatchFrame{Type: CollectionWatchFrameAdded, Object: &ClusterCachedDataObject{UID: "o1"}}
		assert.Equal(t, new("o1"), frame.ID())
	})
}
