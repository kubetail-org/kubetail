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

	"github.com/amorey/beehive"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/watch"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster/internal/kubestore"
)

var (
	overviewPodKind  = kubestore.Kind{APIVersion: "v1", Kind: "Pod", Resource: "pods"}
	overviewNodeKind = kubestore.Kind{APIVersion: "v1", Kind: "Node", Resource: "nodes"}
)

func overviewNode(uid string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Node",
		"metadata": map[string]any{"uid": uid, "name": uid, "resourceVersion": "1"},
	}}
}

// overviewPod is a running, ready pod in namespace.
func overviewPod(uid, namespace string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"uid": uid, "name": uid, "namespace": namespace, "resourceVersion": "1"},
		"status": map[string]any{"phase": "Running", "conditions": []any{
			map[string]any{"type": "Ready", "status": "True"},
		}},
	}}
}

// syncOverviewKinds lists the kinds these tests write in store's catalog, as a discovery sweep
// does: an overview counts only a listed kind.
func syncOverviewKinds(t *testing.T, store *kubestore.Store) {
	t.Helper()
	require.NoError(t, store.SyncKindCatalog(t.Context(), []kubestore.KindCatalogRow{
		{APIVersion: "v1", Kind: "Pod", Resource: "pods", Scope: kubestore.ScopeNamespaced},
		{APIVersion: "v1", Kind: "Node", Resource: "nodes", Scope: kubestore.ScopeCluster},
		{APIVersion: "v1", Kind: "Namespace", Resource: "namespaces", Scope: kubestore.ScopeCluster},
		{APIVersion: "apps/v1", Kind: "Deployment", Resource: "deployments", Scope: kubestore.ScopeNamespaced},
		{APIVersion: "batch/v1", Kind: "Job", Resource: "jobs", Scope: kubestore.ScopeNamespaced},
	}, true, 1))
}

// newOverviewFixture is a data fixture whose cache lists the overview's kinds.
func newOverviewFixture(t *testing.T) *dataFixture {
	t.Helper()
	f := newDataFixture(t)
	syncOverviewKinds(t, f.store)
	return f
}

// watchOverview subscribes to the overview of f's cache through svc.
func (f *dataFixture) watchOverview(svc *service, clusterID ClusterID, namespace string) *Stream[ClusterCachedDataOverview] {
	f.t.Helper()
	stream, err := svc.CachedData().WatchOverviewStateByNamespace(f.t.Context(), clusterID, f.cacheID, namespace)
	require.NoError(f.t, err)
	return stream
}

// quietOverviewService is the service over f's deps, with the overview's cadence past the test
// and its spacing short.
func quietOverviewService(f *dataFixture) *service {
	svc := serviceOver(f.t, f.d)
	svc.overviewCadence = time.Hour
	svc.overviewMinInterval = time.Millisecond
	return svc
}

// removeFile takes f's cache file away, so the cache has none until a test makes one.
func (f *dataFixture) removeFile() {
	f.t.Helper()
	f.stopWorkers()
	fake := kubestoreFake(f.d)
	require.NoError(f.t, fake.mgr.Clear(int64(f.cacheID)))
	fake.noFile.Store(true)
}

// overviewSource is a source over f's cache, read by hand, whose cadence is past the test.
func (f *dataFixture) overviewSource(minInterval time.Duration) *overviewSource {
	f.t.Helper()
	src := &overviewSource{
		stores: kubestoreFake(f.d).mgr, cacheID: f.cacheID, now: time.Now,
		cadence: time.Hour, minInterval: minInterval,
	}
	f.t.Cleanup(src.close)
	return src
}

func recvOverview(t *testing.T, stream *Stream[ClusterCachedDataOverview]) ClusterCachedDataOverview {
	t.Helper()
	return testutil.Recv(t, stream.Frames, "an overview frame")
}

func TestTheNextChangeReadIsSpacedByTheLastRead(t *testing.T) {
	t.Parallel()

	begun := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		took time.Duration
		want time.Duration
	}{
		{"a quick read waits out the minimum interval", time.Millisecond, 500 * time.Millisecond},
		{"a slow read waits five times its duration", 200 * time.Millisecond, time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, begun.Add(tt.want), nextChangeRead(begun, tt.took, 500*time.Millisecond))
		})
	}
}

func TestTheOverviewWatchSendsTheCachesValueFirst(t *testing.T) {
	t.Parallel()

	f := newOverviewFixture(t)
	require.NoError(t, f.store.ApplyChange(t.Context(), overviewPodKind, watch.Added, overviewPod("a", "shop")))

	v := recvOverview(t, f.watchOverview(quietOverviewService(f), f.clusterID, ""))
	assert.True(t, v.Exists)
	assert.Equal(t, f.cacheID, v.CacheID)
	assert.Empty(t, v.Namespace)
	assert.False(t, v.AsOf.IsZero())
	assert.Equal(t, ClusterCachedDataOverviewPods{Total: 1, Running: 1}, v.Pods)
	assert.NotNil(t, v.ProblemPods)
	assert.NotNil(t, v.Namespaces)
	assert.NotNil(t, v.Warnings)
}

func TestTheOverviewWatchSendsAWriteAtOnceAfterAQuietSpell(t *testing.T) {
	t.Parallel()

	f := newOverviewFixture(t)
	stream := f.watchOverview(quietOverviewService(f), f.clusterID, "shop")
	require.Zero(t, recvOverview(t, stream).Pods.Total)

	require.NoError(t, f.store.ApplyChange(t.Context(), overviewPodKind, watch.Added, overviewPod("a", "shop")))
	assert.Equal(t, 1, recvOverview(t, stream).Pods.Total)
}

// A kind's page reads empty once the catalog stops listing it, and the overview follows.
func TestTheOverviewWatchReadsAgainWhenTheCatalogChanges(t *testing.T) {
	t.Parallel()

	f := newOverviewFixture(t)
	require.NoError(t, f.store.ApplyChange(t.Context(), overviewPodKind, watch.Added, overviewPod("a", "shop")))
	stream := f.watchOverview(quietOverviewService(f), f.clusterID, "")
	require.Equal(t, 1, recvOverview(t, stream).Pods.Total)

	require.NoError(t, f.store.SyncKindCatalog(t.Context(), nil, true, 2))
	assert.Zero(t, recvOverview(t, stream).Pods.Total)
}

func TestTheOverviewWatchReadsInTheNamespaceItNames(t *testing.T) {
	t.Parallel()

	f := newOverviewFixture(t)
	require.NoError(t, f.store.ApplyChange(t.Context(), overviewPodKind, watch.Added, overviewPod("a", "shop")))
	require.NoError(t, f.store.ApplyChange(t.Context(), overviewPodKind, watch.Added, overviewPod("b", "ops")))

	v := recvOverview(t, f.watchOverview(quietOverviewService(f), f.clusterID, "shop"))
	assert.Equal(t, "shop", v.Namespace)
	assert.Equal(t, 1, v.Pods.Total)
}

// Two subscribers to one cache and namespace share one loop, so one change is one read: both
// get the same reading.
func TestTwoOverviewSubscribersShareOneRead(t *testing.T) {
	t.Parallel()

	f := newOverviewFixture(t)
	svc := quietOverviewService(f)
	first := f.watchOverview(svc, f.clusterID, "")
	recvOverview(t, first)
	second := f.watchOverview(svc, f.clusterID, "")
	joined := recvOverview(t, second)
	assert.Equal(t, joined, recvOverview(t, first), "the join's read reached both")

	require.NoError(t, f.store.ApplyChange(t.Context(), overviewPodKind, watch.Added, overviewPod("a", "shop")))
	a, b := recvOverview(t, first), recvOverview(t, second)
	assert.Equal(t, 1, a.Pods.Total)
	assert.Equal(t, a, b, "one read for both")

	svc.overviewMu.Lock()
	defer svc.overviewMu.Unlock()
	assert.Len(t, svc.overviews, 1)
}

func TestTheOverviewLoopGoesWithItsLastSubscriber(t *testing.T) {
	t.Parallel()

	f := newOverviewFixture(t)
	svc := quietOverviewService(f)
	ctx, cancel := context.WithCancel(t.Context())
	stream, err := svc.CachedData().WatchOverviewStateByNamespace(ctx, f.clusterID, f.cacheID, "")
	require.NoError(t, err)
	recvOverview(t, stream)

	cancel()
	testutil.WaitClosed(t, stream.Frames, "the stream to end")
	svc.overviewMu.Lock()
	defer svc.overviewMu.Unlock()
	assert.Empty(t, svc.overviews)
}

func TestAnOverviewOfAPairNamingNoLiveCacheIsAbsentAndSilent(t *testing.T) {
	t.Parallel()

	f := newOverviewFixture(t)
	svc := quietOverviewService(f)
	stream, err := svc.CachedData().WatchOverviewStateByNamespace(t.Context(), f.clusterID, 9999, "shop")
	require.NoError(t, err)

	v := recvOverview(t, stream)
	assert.False(t, v.Exists)
	assert.Equal(t, ClusterCacheID(9999), v.CacheID)
	assert.Equal(t, "shop", v.Namespace)
	assert.False(t, v.AsOf.IsZero())
	assert.NotNil(t, v.ProblemPods)
	// Bounded: a stream that must stay silent.
	testutil.NoRecv(t, stream.Frames, 50*time.Millisecond, "a frame after the absent one")
}

// A loop's key has no cluster in it, so the pair is checked before a subscriber joins one.
func TestAnOverviewSubscriberNamingAnotherClusterJoinsNoLoop(t *testing.T) {
	t.Parallel()

	f := newOverviewFixture(t)
	svc := quietOverviewService(f)
	first := f.watchOverview(svc, f.clusterID, "")
	recvOverview(t, first)

	other := f.watchOverview(svc, ClusterID("9999"), "")
	assert.False(t, recvOverview(t, other).Exists)

	require.NoError(t, f.store.ApplyChange(t.Context(), overviewPodKind, watch.Added, overviewPod("a", "shop")))
	assert.Equal(t, 1, recvOverview(t, first).Pods.Total)
	// Bounded: a stream that must stay silent.
	testutil.NoRecv(t, other.Frames, 50*time.Millisecond, "a frame on the other cluster's stream")
}

func TestAnOverviewOfACacheWithNoFileIsEmptyUntilTheFileOpens(t *testing.T) {
	t.Parallel()

	f := newOverviewFixture(t)
	f.removeFile()

	stream := f.watchOverview(quietOverviewService(f), f.clusterID, "")
	v := recvOverview(t, stream)
	assert.True(t, v.Exists)
	assert.Zero(t, v.Pods)

	// After the read that found no file, and before the file opens: the open's signal orders the
	// loop's next read after this write.
	fake := kubestoreFake(f.d)
	fake.noFile.Store(false)
	store, err := fake.mgr.OpenOrCreate(int64(f.cacheID))
	require.NoError(t, err)
	t.Cleanup(store.Release)
	syncOverviewKinds(t, store)
	require.NoError(t, store.ApplyChange(t.Context(), overviewPodKind, watch.Added, overviewPod("a", "shop")))
	// The open is read, then the writes: a read may land before the pod's.
	for v = recvOverview(t, stream); v.Pods.Total == 0; {
		v = recvOverview(t, stream)
	}
	assert.Equal(t, 1, v.Pods.Total, "the write after the file opened")
}

func TestAClearEndsAnOverviewWatchThatHasNoFile(t *testing.T) {
	t.Parallel()

	f := newOverviewFixture(t)
	f.removeFile()

	// The cadence is past the test, so only the clear's signal can wake the loop.
	stream := f.watchOverview(quietOverviewService(f), f.clusterID, "")
	assert.Zero(t, recvOverview(t, stream).Pods)

	require.NoError(t, kubestoreFake(f.d).mgr.Clear(int64(f.cacheID)))

	testutil.RecvClosed(t, stream.Frames, "the stream")
	assert.NoError(t, stream.Err())
}

func TestAClearEndsAnOverviewWatchThatHasNoFileWhenAFileOpensBeforeItReads(t *testing.T) {
	t.Parallel()

	f := newOverviewFixture(t)
	f.removeFile()

	stream := f.watchOverview(quietOverviewService(f), f.clusterID, "")
	assert.Zero(t, recvOverview(t, stream).Pods)

	// The clear and the open may land before the loop reads again, so one signal carries both.
	fake := kubestoreFake(f.d)
	require.NoError(t, fake.mgr.Clear(int64(f.cacheID)))
	fake.noFile.Store(false)
	store, err := fake.mgr.OpenOrCreate(int64(f.cacheID))
	require.NoError(t, err)
	t.Cleanup(store.Release)
	syncOverviewKinds(t, store)
	require.NoError(t, store.ApplyChange(t.Context(), overviewPodKind, watch.Added, overviewPod("a", "shop")))

	testutil.RecvClosed(t, stream.Frames, "the stream")
	assert.NoError(t, stream.Err())
}

// overviewStores is a manager whose OpenExisting answers openErr when it is set, and which
// runs onListen as a reader starts listening, so a test can put a clear between the two.
type overviewStores struct {
	*kubestore.Manager
	openErr  error
	onListen func()
}

func (o *overviewStores) OpenExisting(ctx context.Context, cacheID int64) (*kubestore.Store, bool, error) {
	if o.openErr != nil {
		return nil, false, o.openErr
	}
	return o.Manager.OpenExisting(ctx, cacheID)
}

func (o *overviewStores) ListenForCacheOpenChanges(cacheID int64) kubestore.CacheOpenChangeNotifications {
	if o.onListen != nil {
		o.onListen()
	}
	return o.Manager.ListenForCacheOpenChanges(cacheID)
}

// newOverviewSourceOver is a source over stores' cache 1, read by hand.
func newOverviewSourceOver(t *testing.T, stores *overviewStores) *overviewSource {
	t.Helper()
	t.Cleanup(func() { require.NoError(t, stores.Close()) })
	src := &overviewSource{stores: stores, cacheID: 1, now: time.Now, cadence: time.Hour, minInterval: time.Millisecond}
	t.Cleanup(src.close)
	return src
}

func TestAClearAsAnOverviewSourceStartsListeningEndsItsRun(t *testing.T) {
	t.Parallel()

	stores := &overviewStores{Manager: kubestore.NewManager(t.TempDir(), kubestore.Retention{})}
	stores.onListen = func() { require.NoError(t, stores.Clear(1)) }
	src := newOverviewSourceOver(t, stores)

	_, err := src.read(t.Context())
	assert.ErrorIs(t, err, errStateWatchSourceClosed)
}

func TestAClearEndsAnOverviewSourcesRunWhenItsNextFileWillNotOpen(t *testing.T) {
	t.Parallel()

	stores := &overviewStores{Manager: kubestore.NewManager(t.TempDir(), kubestore.Retention{})}
	src := newOverviewSourceOver(t, stores)
	_, err := src.read(t.Context())
	require.NoError(t, err)

	boom := errors.New("file is not a database")
	stores.openErr = boom
	_, err = src.read(t.Context())
	require.ErrorIs(t, err, boom, "with no clear, the failure is the run's")

	require.NoError(t, stores.Clear(1))
	_, err = src.read(t.Context())
	assert.ErrorIs(t, err, errStateWatchSourceClosed, "the clear's, and a new run reports the file")
}

func TestAClearEndsTheOverviewWatchCleanly(t *testing.T) {
	t.Parallel()

	f := newOverviewFixture(t)
	svc := quietOverviewService(f)
	stream := f.watchOverview(svc, f.clusterID, "")
	recvOverview(t, stream)

	require.NoError(t, kubestoreFake(f.d).mgr.Clear(int64(f.cacheID)))
	testutil.WaitClosed(t, stream.Frames, "the stream to end")
	assert.NoError(t, stream.Err())

	f.store = claimNewGeneration(t, f.d, f.cacheID)
	syncOverviewKinds(t, f.store)
	again := f.watchOverview(svc, f.clusterID, "")
	assert.Zero(t, recvOverview(t, again).Pods, "the new file is empty")
	require.NoError(t, f.store.ApplyChange(t.Context(), overviewPodKind, watch.Added, overviewPod("a", "shop")))
	assert.Equal(t, 1, recvOverview(t, again).Pods.Total)
}

// The old loop is held in a read while the cache is cleared, so it has not ended when the next
// subscriber comes: that subscriber reads the new file all the same.
func TestASubscriberAfterAClearReadsTheNewFileWhileTheOldLoopStillRuns(t *testing.T) {
	t.Parallel()

	f := newOverviewFixture(t)
	svc := quietOverviewService(f)
	// hold stops the next read at its clock, until the channel it carries closes.
	hold := make(chan chan struct{}, 1)
	held := make(chan struct{})
	svc.now = func() time.Time {
		select {
		case release := <-hold:
			close(held)
			<-release
		default:
		}
		return t0
	}
	stream := f.watchOverview(svc, f.clusterID, "")
	recvOverview(t, stream)

	release := make(chan struct{})
	hold <- release
	require.NoError(t, f.store.ApplyChange(t.Context(), overviewPodKind, watch.Added, overviewPod("a", "shop")))
	testutil.WaitClosed(t, held, "the old loop's read")
	require.NoError(t, kubestoreFake(f.d).mgr.Clear(int64(f.cacheID)))

	f.store = claimNewGeneration(t, f.d, f.cacheID)
	syncOverviewKinds(t, f.store)
	again := f.watchOverview(svc, f.clusterID, "")
	v := recvOverview(t, again)
	assert.True(t, v.Exists)
	assert.Zero(t, v.Pods, "the new file is empty")

	close(release)
	testutil.WaitClosed(t, stream.Frames, "the old stream to end")
	assert.NoError(t, stream.Err())
}

// A cache marked for deletion keeps its record until its files are gone, and its store is
// retired first: a subscriber is told there is no cache, as for one already collected.
func TestTheOverviewWatchReportsACacheMarkedForDeletionAsAbsent(t *testing.T) {
	t.Parallel()

	f := newOverviewFixture(t)
	require.NoError(t, f.d.cacheClient.Delete(t.Context(), beehive.ObjectID(f.cacheID)))
	obj, err := f.d.cacheClient.Get(t.Context(), beehive.ObjectID(f.cacheID))
	require.NoError(t, err)
	require.NotNil(t, obj.DeletionRequestedAt, "the finalizer holds the record")
	f.stopWorkers()
	require.NoError(t, kubestoreFake(f.d).mgr.Remove(int64(f.cacheID)))

	assert.False(t, recvOverview(t, f.watchOverview(quietOverviewService(f), f.clusterID, "")).Exists)
}

// A change after a read waits out the spacing, and a join during the wait is read at once.
func TestAnOverviewSourceSpacesAChangeButNotAJoin(t *testing.T) {
	t.Parallel()

	f := newOverviewFixture(t)
	src := f.overviewSource(50 * time.Millisecond)
	begun := time.Now()
	_, err := src.read(t.Context())
	require.NoError(t, err)

	require.NoError(t, f.store.ApplyChange(t.Context(), overviewPodKind, watch.Added, overviewPod("a", "shop")))
	ctx, cancel := context.WithTimeout(t.Context(), testutil.Timeout)
	defer cancel()
	require.NoError(t, src.wait(ctx, nil))
	assert.GreaterOrEqual(t, time.Since(begun), 50*time.Millisecond, "the change waited out the spacing")

	// An hour's spacing: a wait that honoured it for a join would outlast the failsafe.
	src.minInterval = time.Hour
	_, err = src.read(t.Context())
	require.NoError(t, err)
	require.NoError(t, f.store.ApplyChange(t.Context(), overviewPodKind, watch.Added, overviewPod("b", "shop")))
	wake := make(chan struct{}, 1)
	wake <- struct{}{}
	require.NoError(t, src.wait(ctx, wake), "the join waited for the spacing")
}

// A burst that touches several kinds queues a change for each, and costs one read.
func TestAnOverviewSourceReadsABurstAcrossKindsOnce(t *testing.T) {
	t.Parallel()

	const minInterval = 20 * time.Millisecond
	f := newOverviewFixture(t)
	src := f.overviewSource(minInterval)
	_, err := src.read(t.Context())
	require.NoError(t, err)

	require.NoError(t, f.store.ApplyChange(t.Context(), overviewPodKind, watch.Added, overviewPod("a", "shop")))
	require.NoError(t, f.store.ApplyChange(t.Context(), overviewNodeKind, watch.Added, overviewNode("n")))
	ctx, cancel := context.WithTimeout(t.Context(), testutil.Timeout)
	defer cancel()
	require.NoError(t, src.wait(ctx, nil))
	v, err := src.read(t.Context())
	require.NoError(t, err)
	require.Equal(t, 1, v.Pods.Total)
	require.Equal(t, 1, v.Nodes.Total)

	// A negative assertion: a change left queued would end the wait within one spacing.
	quiet, cancel := context.WithTimeout(t.Context(), 10*minInterval)
	defer cancel()
	assert.ErrorIs(t, src.wait(quiet, nil), context.DeadlineExceeded, "the burst's second change asked for another read")
}

// After a quiet spell the first change of a burst is read at once, and the read has the rest.
func TestAnOverviewSourceReadsABurstAfterAQuietSpellOnce(t *testing.T) {
	t.Parallel()

	const minInterval = 20 * time.Millisecond
	f := newOverviewFixture(t)
	src := f.overviewSource(minInterval)
	_, err := src.read(t.Context())
	require.NoError(t, err)
	src.begun = time.Now().Add(-time.Hour)

	require.NoError(t, f.store.ApplyChange(t.Context(), overviewPodKind, watch.Added, overviewPod("a", "shop")))
	require.NoError(t, f.store.ApplyChange(t.Context(), overviewNodeKind, watch.Added, overviewNode("n")))
	ctx, cancel := context.WithTimeout(t.Context(), testutil.Timeout)
	defer cancel()
	require.NoError(t, src.wait(ctx, nil))
	v, err := src.read(t.Context())
	require.NoError(t, err)
	require.Equal(t, 1, v.Pods.Total)
	require.Equal(t, 1, v.Nodes.Total)

	// A negative assertion: a change left queued would end the wait within one spacing.
	quiet, cancel := context.WithTimeout(t.Context(), 10*minInterval)
	defer cancel()
	assert.ErrorIs(t, src.wait(quiet, nil), context.DeadlineExceeded, "the burst's second change asked for another read")
}

// A cache removed before its first file will never have one, so the wait for it ends.
func TestAnOverviewOfACacheRemovedBeforeItsFirstFileEndsCleanly(t *testing.T) {
	t.Parallel()

	f := newOverviewFixture(t)
	mgr := kubestoreFake(f.d).mgr
	const unopened = ClusterCacheID(999)
	src := &overviewSource{
		stores: mgr, cacheID: unopened, now: time.Now,
		cadence: time.Hour, minInterval: time.Millisecond,
	}
	t.Cleanup(src.close)
	v, err := src.read(t.Context())
	require.NoError(t, err)
	require.Zero(t, v.Pods)

	require.NoError(t, mgr.Remove(int64(unopened)))

	ctx, cancel := context.WithTimeout(t.Context(), testutil.Timeout)
	defer cancel()
	require.NoError(t, src.wait(ctx, nil), "the removal woke the wait")
	_, err = src.read(t.Context())
	assert.ErrorIs(t, err, errStateWatchSourceClosed)
}

func TestAnOverviewSubscriberCanLeaveACacheWithNoFile(t *testing.T) {
	t.Parallel()

	f := newOverviewFixture(t)
	f.removeFile()
	svc := quietOverviewService(f)
	ctx, cancel := context.WithCancel(t.Context())
	stream, err := svc.CachedData().WatchOverviewStateByNamespace(ctx, f.clusterID, f.cacheID, "")
	require.NoError(t, err)
	recvOverview(t, stream)

	cancel()
	testutil.WaitClosed(t, stream.Frames, "the stream to end")
	assert.NoError(t, stream.Err())
}

// The cadence reads with no write, which is what moves the warnings' hour forward.
func TestTheOverviewIsReadAgainOnItsCadence(t *testing.T) {
	t.Parallel()

	f := newOverviewFixture(t)
	svc := serviceOver(t, f.d)
	svc.overviewCadence = time.Millisecond
	stream := f.watchOverview(svc, f.clusterID, "")
	recvOverview(t, stream)
	assert.True(t, recvOverview(t, stream).Exists, "a reading with no write")
}

func TestAnOverviewOfACacheThatWillNotOpenFails(t *testing.T) {
	t.Parallel()

	f := newOverviewFixture(t)
	f.stopWorkers()
	kubestoreFake(f.d).err = errors.New("disk on fire")

	stream := f.watchOverview(quietOverviewService(f), f.clusterID, "")
	testutil.WaitClosed(t, stream.Frames, "the stream to end")
	assert.ErrorContains(t, stream.Err(), "disk on fire")
}

// A cache a teardown took between the gate and the bind is gone, not broken.
func TestAnOverviewOfACacheTornDownUnderItEndsCleanly(t *testing.T) {
	t.Parallel()

	f := newOverviewFixture(t)
	f.stopWorkers()
	kubestoreFake(f.d).err = kubestore.ErrRemoved

	stream := f.watchOverview(quietOverviewService(f), f.clusterID, "")
	testutil.WaitClosed(t, stream.Frames, "the stream to end")
	assert.NoError(t, stream.Err())
}

func TestAnOverviewWhoseGateFailsIsAnError(t *testing.T) {
	t.Parallel()

	f := newOverviewFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := quietOverviewService(f).CachedData().WatchOverviewStateByNamespace(ctx, f.clusterID, f.cacheID, "")
	assert.Error(t, err)
}

// The store's reading reaches the record whole: a problem pod's status as the tone enum, its
// time and its static Pod, a namespace's counts and a warning's object.
func TestAnOverviewCarriesTheStoresRows(t *testing.T) {
	t.Parallel()

	since := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	seen := time.Date(2026, 11, 30, 11, 0, 0, 0, time.UTC)
	static := "static-uid"
	v := toCachedDataOverview(7, "shop", seen, true, kubestore.Overview{
		ProblemPods: []kubestore.OverviewPod{
			{UID: "p", Name: "etcd", Namespace: "shop", OwnerKind: "Node", OwnerName: "n1", StatusLabel: "CrashLoopBackOff",
				StatusVerdict: "failing", StatusFirstSeenAt: seen.UnixMilli(), StatusClusterAt: since.UnixMilli(), StaticPodUID: static},
			{UID: "q", Name: "web", Namespace: "shop", StatusLabel: "Pending", StatusVerdict: "pending"},
		},
		Namespaces: []kubestore.OverviewNamespace{{Name: "shop", Workloads: 2, Pods: 3}},
		Warnings: []kubestore.OverviewWarning{
			{UID: "w", Reason: "BackOff", InvolvedKind: "Pod", InvolvedNamespace: "shop", InvolvedName: "web", LastSeenAt: seen.UnixMilli()},
		},
	})

	assert.Equal(t, []ClusterCachedDataOverviewPod{
		{UID: "p", Name: "etcd", Namespace: "shop", OwnerKind: "Node", OwnerName: "n1",
			Status: ClusterCachedDataObjectStatus{Label: "CrashLoopBackOff", Verdict: ClusterCachedDataObjectStatusVerdictFailing,
				FirstSeenAt: time.UnixMilli(seen.UnixMilli()), ClusterAt: time.UnixMilli(since.UnixMilli())},
			StaticPodUID: &static},
		{UID: "q", Name: "web", Namespace: "shop",
			Status: ClusterCachedDataObjectStatus{Label: "Pending", Verdict: ClusterCachedDataObjectStatusVerdictPending}},
	}, v.ProblemPods)
	assert.Equal(t, []ClusterCachedDataOverviewNamespace{{Name: "shop", Workloads: 2, Pods: 3}}, v.Namespaces)
	assert.Equal(t, []ClusterCachedDataOverviewWarning{
		{UID: "w", Reason: "BackOff", InvolvedKind: "Pod", InvolvedNamespace: "shop", InvolvedName: "web", LastSeen: time.UnixMilli(seen.UnixMilli())},
	}, v.Warnings)
}

// A change after a quiet spell is read at once: the spacing counts from the last read.
func TestAnOverviewSourceReadsAChangeAfterAQuietSpellAtOnce(t *testing.T) {
	t.Parallel()

	f := newOverviewFixture(t)
	src := f.overviewSource(time.Hour)
	_, err := src.read(t.Context())
	require.NoError(t, err)
	src.begun = time.Now().Add(-2 * time.Hour)

	require.NoError(t, f.store.ApplyChange(t.Context(), overviewPodKind, watch.Added, overviewPod("a", "shop")))
	ctx, cancel := context.WithTimeout(t.Context(), testutil.Timeout)
	defer cancel()
	require.NoError(t, src.wait(ctx, nil), "the change waited out a spacing already past")
}

// claimNewGeneration claims the file a clear started, as the sync session does after a clear:
// the fixture's claim ended with the clear.
func claimNewGeneration(t *testing.T, d deps, cacheID ClusterCacheID) *kubestore.Store {
	t.Helper()
	store, err := kubestoreFake(d).mgr.OpenOrCreate(int64(cacheID))
	require.NoError(t, err)
	t.Cleanup(store.Release)
	return store
}
