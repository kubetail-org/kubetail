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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/watch"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/cluster/internal/kubestore"
)

var overviewPodKind = kubestore.Kind{APIVersion: "v1", Kind: "Pod", Resource: "pods"}

// crashingPod is a failing pod in namespace.
func crashingPod(uid, namespace string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{
			"uid": uid, "name": uid, "namespace": namespace, "resourceVersion": "1",
			"creationTimestamp": "2024-01-01T00:00:00Z",
		},
		"status": map[string]any{"phase": "Running", "containerStatuses": []any{map[string]any{
			"name": "app", "state": map[string]any{"waiting": map[string]any{"reason": "CrashLoopBackOff"}},
		}}},
	}}
}

// overviewService is the service over d, its overview reading on every change at once and
// never on the cadence, so a test sees only the frames its writes cause.
func overviewService(t *testing.T, d deps) *service {
	t.Helper()
	s := serviceOver(t, d)
	s.overviewMinInterval = time.Millisecond
	s.overviewCadence = time.Hour
	return s
}

func watchOverview(t *testing.T, s *service, clusterID ClusterID, cacheID ClusterCacheID, namespace string) *Stream[ClusterCachedDataOverview] {
	t.Helper()
	stream, err := s.CachedData().WatchOverviewStateByNamespace(t.Context(), clusterID, cacheID, namespace)
	require.NoError(t, err)
	return stream
}

// The first frame is the cache's overview now, carrying the pair it was read for.
func TestWatchOverviewSendsTheCurrentValueFirst(t *testing.T) {
	t.Parallel()

	f := newDataFixture(t)
	require.NoError(t, f.store.ApplyChange(t.Context(), overviewPodKind, watch.Added, crashingPod("a", "prod")))
	require.NoError(t, f.store.ApplyChange(t.Context(), overviewPodKind, watch.Added, crashingPod("b", "dev")))
	require.NoError(t, f.store.ApplyChange(t.Context(), kubestore.Kind{APIVersion: "v1", Kind: "Namespace", Resource: "namespaces"},
		watch.Added, &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"uid": "ns-prod", "name": "prod", "resourceVersion": "1"},
		}}))
	s := overviewService(t, f.d)
	seen := s.now().Add(-time.Minute)
	require.NoError(t, f.store.ApplyChange(t.Context(), kubestore.Kind{APIVersion: "v1", Kind: "Event", Resource: "events"},
		watch.Added, &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "v1", "kind": "Event", "type": "Warning", "reason": "BackOff",
			"metadata":       map[string]any{"uid": "ev", "name": "ev", "resourceVersion": "1"},
			"involvedObject": map[string]any{"kind": "Pod", "namespace": "prod", "name": "a"},
			"lastTimestamp":  seen.UTC().Format(time.RFC3339),
		}}))

	got := testutil.Recv(t, watchOverview(t, s, f.clusterID, f.cacheID, "prod").Frames, "the first value")

	assert.True(t, got.Exists)
	assert.Equal(t, f.cacheID, got.CacheID)
	assert.Equal(t, "prod", got.Namespace)
	assert.Equal(t, s.now(), got.AsOf)
	assert.Equal(t, ClusterCachedDataOverviewPods{Total: 1, Failing: 1}, got.Pods)
	require.Len(t, got.ProblemPods, 1)
	assert.Equal(t, ClusterCachedDataOverviewPod{
		UID: "a", Name: "a", Namespace: "prod",
		Status: ClusterCachedDataObjectStatus{Label: "CrashLoopBackOff", Tone: ClusterCachedDataObjectStatusToneFailing},
		Since:  time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC).Local(),
	}, got.ProblemPods[0])
	assert.Equal(t, []ClusterCachedDataOverviewNamespace{{Name: "prod", Pods: 1}}, got.Namespaces)
	assert.Equal(t, 1, got.WarningCount)
	assert.Equal(t, []ClusterCachedDataOverviewWarning{{
		UID: "ev", Reason: "BackOff", InvolvedKind: "Pod", InvolvedNamespace: "prod", InvolvedName: "a",
		LastSeen: time.UnixMilli(seen.Truncate(time.Second).UnixMilli()),
	}}, got.Warnings)
}

// A pair naming no live cache gets one value that says so, carrying the pair, and then
// silence: the stream stays open, so the client does not reconnect in a loop.
func TestWatchOverviewSendsOneAbsentValueForAnUnknownPair(t *testing.T) {
	t.Parallel()

	f := newDataFixture(t)
	s := overviewService(t, f.d)

	stream := watchOverview(t, s, f.clusterID, f.cacheID+1, "prod")

	assert.Equal(t, ClusterCachedDataOverview{CacheID: f.cacheID + 1, Namespace: "prod"},
		testutil.Recv(t, stream.Frames, "the absent value"))
	testutil.NoRecv(t, stream.Frames, quietWindow, "a frame after the absent value")
}

// A write after the first frame sends a value that holds it.
func TestWatchOverviewSendsAValueAfterAWrite(t *testing.T) {
	t.Parallel()

	f := newDataFixture(t)
	stream := watchOverview(t, overviewService(t, f.d), f.clusterID, f.cacheID, "")
	assert.Zero(t, testutil.Recv(t, stream.Frames, "the first value").Pods.Total)

	require.NoError(t, f.store.ApplyChange(t.Context(), overviewPodKind, watch.Added, crashingPod("a", "prod")))

	assert.Equal(t, 1, testutil.Recv(t, stream.Frames, "the value after the write").Pods.Failing)
}

// A write to a kind the overview does not read sends nothing.
func TestWatchOverviewIgnoresAWriteToAnotherKind(t *testing.T) {
	t.Parallel()

	f := newDataFixture(t)
	stream := watchOverview(t, overviewService(t, f.d), f.clusterID, f.cacheID, "")
	testutil.Recv(t, stream.Frames, "the first value")

	require.NoError(t, f.store.ApplyChange(t.Context(), kubestore.Kind{APIVersion: "v1", Kind: "ConfigMap", Resource: "configmaps"},
		watch.Added, &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"uid": "cm", "name": "cm", "namespace": "prod", "resourceVersion": "1"},
		}}))

	// A negative assertion: the change spacing is a millisecond, so a recount would be here.
	testutil.NoRecv(t, stream.Frames, quietWindow, "a value after a ConfigMap write")
}

// A clear ends the stream without an error, and a new subscriber reads the new file.
func TestWatchOverviewEndsCleanlyWhenTheCacheIsCleared(t *testing.T) {
	t.Parallel()

	f := newDataFixture(t)
	s := overviewService(t, f.d)
	stream := watchOverview(t, s, f.clusterID, f.cacheID, "")
	testutil.Recv(t, stream.Frames, "the first value")

	require.NoError(t, kubestoreFake(f.d).Clear(int64(f.cacheID)))

	testutil.WaitClosed(t, stream.Frames, "the stream to end")
	assert.NoError(t, stream.Err())

	again := watchOverview(t, s, f.clusterID, f.cacheID, "")
	assert.Zero(t, testutil.Recv(t, again.Frames, "the new file's first value").Pods.Total)
	require.NoError(t, f.store.ApplyChange(t.Context(), overviewPodKind, watch.Added, crashingPod("a", "prod")))
	assert.Equal(t, 1, testutil.Recv(t, again.Frames, "the new file's write").Pods.Total)
}

// A cache with no file yet is empty, and the first write after its file opens is read.
func TestWatchOverviewReadsAFileThatOpensLater(t *testing.T) {
	t.Parallel()

	d, status := newClusterStatusDeps(t)
	cluster := storedCluster(t, d, status, true, "uid-1")
	cache := createCache(t, d.cacheClient, cluster, "uid-1")
	stream := watchOverview(t, overviewService(t, d), clusterIDOf(cluster), ClusterCacheID(cache.ID), "")

	first := testutil.Recv(t, stream.Frames, "the empty value")
	assert.True(t, first.Exists)
	assert.Zero(t, first.Pods.Total)

	store, err := kubestoreFake(d).mgr.OpenOrCreate(int64(cache.ID))
	require.NoError(t, err)
	t.Cleanup(store.Release)
	require.NoError(t, store.ApplyChange(t.Context(), overviewPodKind, watch.Added, crashingPod("a", "prod")))

	// The open and the write may arrive as one frame or two.
	for testutil.Recv(t, stream.Frames, "a value after the file opened").Pods.Total != 1 {
	}
}

// Two subscribers to one cache and namespace share one loop, which goes with the last of
// them; another namespace has a loop of its own.
func TestWatchOverviewSharesOneLoopPerCacheAndNamespace(t *testing.T) {
	t.Parallel()

	f := newDataFixture(t)
	s := overviewService(t, f.d)
	ctx, cancel := context.WithCancel(t.Context())
	first, err := s.CachedData().WatchOverviewStateByNamespace(ctx, f.clusterID, f.cacheID, "prod")
	require.NoError(t, err)
	second, err := s.CachedData().WatchOverviewStateByNamespace(ctx, f.clusterID, f.cacheID, "prod")
	require.NoError(t, err)
	other, err := s.CachedData().WatchOverviewStateByNamespace(ctx, f.clusterID, f.cacheID, "dev")
	require.NoError(t, err)
	for _, stream := range []*Stream[ClusterCachedDataOverview]{first, second, other} {
		testutil.Recv(t, stream.Frames, "the first value")
	}

	assert.Equal(t, 2, s.overviews.len())

	cancel()
	for _, stream := range []*Stream[ClusterCachedDataOverview]{first, second, other} {
		testutil.WaitClosed(t, stream.Frames, "the stream to end")
	}
	require.Eventually(t, func() bool { return s.overviews.len() == 0 }, testutil.Timeout, time.Millisecond)
}

// overviewClock is the clock the source tests read at.
func overviewClock() time.Time { return time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC) }

func readOverview(t *testing.T, src stateWatchSource[ClusterCachedDataOverview]) ClusterCachedDataOverview {
	t.Helper()
	v, err := src.read(t.Context())
	require.NoError(t, err)
	return v
}

// A cache with no file reads empty, and the source pings once its file opens.
func TestTheOverviewSourceReadsEmptyUntilTheFileOpens(t *testing.T) {
	t.Parallel()

	m := newFakeKubestore(t).mgr
	src, err := openOverviewSource(t.Context(), m, overviewClock, 1, "")
	require.NoError(t, err)
	t.Cleanup(src.close)
	assert.Equal(t, ClusterCachedDataOverview{
		Exists: true, CacheID: 1, AsOf: overviewClock(),
		ProblemPods: []ClusterCachedDataOverviewPod{}, Namespaces: []ClusterCachedDataOverviewNamespace{},
		Warnings: []ClusterCachedDataOverviewWarning{},
	}, readOverview(t, src))

	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	t.Cleanup(store.Release)
	require.NoError(t, store.ApplyChange(t.Context(), overviewPodKind, watch.Added, crashingPod("a", "prod")))

	for readOverview(t, src).Pods.Total != 1 {
		testutil.Recv(t, src.changes(), "a ping")
	}
}

// A manager that shuts down while the source waits for a file ends the source cleanly.
func TestTheOverviewSourceEndsWhenItsManagerClosesFirst(t *testing.T) {
	t.Parallel()

	m := kubestore.NewManager(t.TempDir(), kubestore.Retention{})
	src, err := openOverviewSource(t.Context(), m, overviewClock, 1, "")
	require.NoError(t, err)
	t.Cleanup(src.close)

	require.NoError(t, m.Close())
	testutil.WaitClosed(t, src.changes(), "the pings")
	_, err = src.read(t.Context())
	assert.ErrorIs(t, err, errStateWatchEnded)
}

// overviewStores answers every claim with err.
type overviewStores struct {
	cachedDataWatchStores
	err error
}

func (s overviewStores) OpenExisting(int64) (*kubestore.Store, bool, error) { return nil, false, s.err }

// A file that will not open is a fault; a cache that went is the source's clean end.
func TestOpenOverviewSourceTellsAFaultFromACacheThatWent(t *testing.T) {
	t.Parallel()

	boom := errors.New("disk on fire")
	_, err := openOverviewSource(t.Context(), overviewStores{err: boom}, overviewClock, 1, "")
	assert.ErrorIs(t, err, boom)
	_, err = openOverviewSource(t.Context(), overviewStores{err: kubestore.ErrRemoved}, overviewClock, 1, "")
	assert.ErrorIs(t, err, errStateWatchEnded)
}

// A read of a store that went is the source's clean end; any other failure is reported.
func TestTheOverviewSourceTellsAReadFaultFromAStoreThatWent(t *testing.T) {
	t.Parallel()

	m := newFakeKubestore(t).mgr
	created, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	created.Release()
	store, _, err := m.OpenExisting(1)
	require.NoError(t, err)
	t.Cleanup(store.Release)
	src := &overviewSource{now: overviewClock, cacheID: 1, store: store}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = src.read(ctx)
	assert.ErrorIs(t, err, context.Canceled)

	require.NoError(t, m.Remove(1))
	_, err = src.read(t.Context())
	assert.ErrorIs(t, err, errStateWatchEnded)
}

// A pair the gate cannot check is a failed subscribe, and a store that will not open ends
// the stream with its error.
func TestWatchOverviewReportsWhatItCannotRead(t *testing.T) {
	t.Parallel()

	d := newTestDepsOverAClosedStore(t)
	_, err := overviewService(t, d).CachedData().WatchOverviewStateByNamespace(t.Context(), "c", 1, "")
	assert.Error(t, err)

	f := newDataFixture(t)
	kubestoreFake(f.d).err = errors.New("disk on fire")
	stream := watchOverview(t, overviewService(t, f.d), f.clusterID, f.cacheID, "")
	testutil.WaitClosed(t, stream.Frames, "the stream to end")
	assert.ErrorContains(t, stream.Err(), "disk on fire")
}
