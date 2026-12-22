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

package kubesync

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/amorey/gobus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/supervisor"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster/internal/kubeconn"
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster/internal/kubestore"
)

func TestASessionHoldsItsClaimsFromArmUntilClose(t *testing.T) {
	t.Parallel()

	svc, pool := newTestService(t)

	svc.TrackDiscovery(1, testParams)
	assert.Equal(t, 1, pool.lease("prod").held(), "arm claims the context")
	assert.NotNil(t, svc.sessionOf(1).store, "start opens the cache file")

	svc.ForgetDiscovery(1)
	assert.Equal(t, 0, pool.lease("prod").held(), "close gives the claim back")
}

func TestStartPutsTheCacheOnTheDiscoveryEngineAndCloseTakesItOff(t *testing.T) {
	t.Parallel()

	svc, _ := newTestService(t)

	sess := newSession(svc, 1, testParams)
	_, ok := svc.discoverySupervisor.Read(sess.discoverySubject())
	require.False(t, ok, "nothing sweeps for a session that has not started")

	require.NoError(t, sess.start())
	_, ok = svc.discoverySupervisor.Read(sess.discoverySubject())
	assert.True(t, ok, "start adds the cache's subject")

	sess.close()
	_, ok = svc.discoverySupervisor.Read(sess.discoverySubject())
	assert.False(t, ok, "close drops it again")
}

func TestACatalogSubscriptionEndingLeavesTheSessionRunning(t *testing.T) {
	t.Parallel()

	svc, _ := newTestService(t)
	svc.TrackDiscovery(1, testParams)

	// Clearing the cache ends the file the subscription belongs to, which is what the wake
	// loop sees: it returns, and the session — whose sweep still runs on the interval —
	// tears down as usual.
	require.NoError(t, svc.storeMgr.(*kubestore.Manager).Clear(1))

	svc.ForgetDiscovery(1)
}

// A clear that ended nothing leaves the old subscription live, so the session closes it before
// it subscribes again: two wake loops would wake the sweep twice for every CRD write.
func TestAClearThatClosesNothingLeavesOneWakeLoop(t *testing.T) {
	t.Parallel()

	svc, _ := newTestService(t)
	start(t, svc)
	svc.TrackDiscovery(1, testParams)
	sess := svc.sessionOf(1)
	sess.storeMu.Lock()
	before := sess.catalogSub
	sess.storeMu.Unlock()
	require.NotNil(t, before)

	require.NoError(t, svc.RunWithCacheSyncStopped(1, func() error { return nil }))

	sess.storeMu.Lock()
	after := sess.catalogSub
	sess.storeMu.Unlock()
	assert.Same(t, before, after, "a second subscription was started beside the live one")
	_, err := before.TryRecv()
	assert.NotErrorIs(t, err, gobus.ErrClosed, "the live subscription was ended")
}

// The fan-out skips while neither document has answered, which schedules nothing either. Reading
// that as waiting would wake the whole sweep on every connection state frame, and the failing
// documents would be re-dispatched ahead of the ladder they should be climbing.
func TestASweepWaitingOnItsOwnDocumentsIsNotParked(t *testing.T) {
	t.Parallel()

	cluster := newFakeCluster(t)
	cluster.breakPath("/api")
	cluster.breakPath("/apis")

	svc, pool := newTestService(t)
	pool.lease("prod").connect(t, cluster, "uid-1")
	start(t, svc)
	svc.TrackDiscovery(1, testParams)
	awaitReason(t, svc, 1, ReasonDiscoveryFailed)

	// A probe is marked from the moment it reaches the gate until the lease answers, so one
	// passing through it as the reason lands is waited out; a mark that stays fails.
	sess := svc.sessionOf(1)
	require.Eventually(t, func() bool { return !sess.anyWaiting() },
		testutil.Timeout, time.Millisecond, "a sweep whose documents will not load waits on its own retries, not on a wake")
}

// A run holds a supervisor worker, so a kind whose connection does not vouch records why and
// suspends rather than waiting at the gate. Nothing syncs past it, and the session ends without
// anything to join.
func TestAKindSuspendedAtTheGateSyncsNothingAndEndsWithItsSession(t *testing.T) {
	t.Parallel()

	fake := newFakeKindSync()
	svc, _ := newTestService(t, fake.option())
	start(t, svc)

	kind := testKind("apps/v1", "Deployment", "deployments")
	svc.TrackDiscovery(1, testParams)
	svc.TrackKind(1, kind)
	awaitKindReason(t, svc, 1, kind, ReasonNoConnection)

	// The gate is ahead of anything the body reads, so a run reaching it has read nothing.
	testutil.NoRecv(t, fake.runs.Chan(), quietWindow, "a kind syncs without a connection vouching for it")

	returned := testutil.NewProbe[struct{}](1)
	go func() { svc.ForgetDiscovery(1); returned.Fire(struct{}{}) }()
	testutil.Wait(t, returned.Chan(), "the session to end")
}

func TestASweepRegistersAgainstItsSessionOnlyWhileOneIsArmed(t *testing.T) {
	t.Parallel()

	svc, _ := newTestService(t)

	_, ok := svc.enterRun(1)
	assert.False(t, ok, "a cache nobody has armed registers no run")

	svc.TrackDiscovery(1, testParams)
	sess, ok := svc.enterRun(1)
	require.True(t, ok, "an armed cache registers its run")
	sess.leaveRun()

	// Closing the door is what a teardown does before it joins, so a run that has not
	// registered by then never will.
	svc.mu.Lock()
	sess.stopping = true
	svc.mu.Unlock()

	_, ok = svc.enterRun(1)
	assert.False(t, ok, "a cache already stopping registers no run")
}

func TestAConnectionAnsweringAsAnotherClusterWakesNothing(t *testing.T) {
	t.Parallel()

	cluster := newFakeCluster(t)
	cluster.serve("v1", listable("Pod", "pods", true))
	svc, pool := newTestService(t)
	start(t, svc)
	svc.TrackDiscovery(1, testParams)

	// A connection arrives, so the wake loop runs — but it answers for another cluster, so
	// it is not the connection this cache waits for and the sweep stays parked.
	pool.lease("prod").connect(t, cluster, "another-uid")

	cluster.noRead(t, "a sweep dialing a connection that answers as another cluster")
}

func TestASweepIsParkedWhileAnythingUnderItIsSuspended(t *testing.T) {
	t.Parallel()

	cluster := newFakeCluster(t)
	cluster.serve("v1", listable("Pod", "pods", true))
	svc, pool := newTestService(t)
	start(t, svc)

	// Nothing vouches yet, so every probe suspends and schedules nothing.
	svc.TrackDiscovery(1, testParams)
	sess := svc.sessionOf(1)
	require.Eventually(t, sess.anyWaiting,
		testutil.Timeout, time.Millisecond, "a suspended sweep is waiting at the gate")

	// The wake loop hands it a connection, and a settled sweep is past the gate.
	pool.lease("prod").connect(t, cluster, "uid-1")
	require.Eventually(t, func() bool { return !sess.anyWaiting() },
		testutil.Timeout, time.Millisecond, "a settled sweep is not waiting")
}

func TestASettledSweepReportsAConnectionItLost(t *testing.T) {
	t.Parallel()

	cluster := newFakeCluster(t)
	cluster.serve("v1", listable("Pod", "pods", true))
	svc, pool := newTestService(t)
	pool.lease("prod").connect(t, cluster, "uid-1")
	start(t, svc)
	svc.TrackDiscovery(1, testParams)
	awaitDiscovered(t, svc, 1)

	// A settled sweep is scheduled rather than parked, so nothing but this wake replaces a
	// verdict the connection just made wrong.
	pool.lease("prod").drop()

	awaitReason(t, svc, 1, ReasonNoConnection)
}

func TestASettledSweepReportsAConnectionThatStartedAnsweringAsAnotherCluster(t *testing.T) {
	t.Parallel()

	cluster := newFakeCluster(t)
	cluster.serve("v1", listable("Pod", "pods", true))
	svc, pool := newTestService(t)
	pool.lease("prod").connect(t, cluster, "uid-1")
	start(t, svc)
	svc.TrackDiscovery(1, testParams)
	awaitDiscovered(t, svc, 1)

	pool.lease("prod").connect(t, cluster, "another-uid")

	awaitReason(t, svc, 1, ReasonIdentityMismatch)
}

// The feed publishes every pass, changed or not, so a frame that repeats what the cache already
// reports must not wake it. The decision is asked directly: a frame that wakes nothing leaves no
// signal to wait on.
func TestALostConnectionReportedOnceIsNotWokenAgain(t *testing.T) {
	t.Parallel()

	svc, _ := newTestService(t)
	stop, err := svc.Start(t.Context())
	require.NoError(t, err)
	svc.TrackDiscovery(1, testParams)
	sess := svc.sessionOf(1)
	// Every probe suspended, as the supervisor records it: a probe marks the gate before it
	// returns, and the sweep reads Discovering until the last one has.
	require.Eventually(t, func() bool {
		snap, ok := svc.discoverySupervisor.Read(sess.discoverySubject())
		if !ok {
			return false
		}
		state := discoveryStateOf(snap)
		for _, a := range []Attempts{state.APIVersions.Attempts, state.APIGroups.Attempts, state.Resources.Attempts} {
			if a.LastAttempt.Verdict != supervisor.VerdictSuspended || a.LastAttempt.Reason != ReasonNoConnection {
				return false
			}
		}
		return true
	}, testutil.Timeout, time.Millisecond, "every discovery probe suspended on the lost connection")
	// Then stopped, which joins the bridge and every run: a wake the first frame was still
	// deciding on could otherwise rerun a probe, which marks the gate afresh under the
	// assertions below. The session and the sweep's record stay.
	require.NoError(t, stop(t.Context()))
	sess.waitingOn(kindGateKey(idOf(podKind)), ReasonNoConnection)

	assert.False(t, sess.needsWake(kubeconn.ErrNoConnection),
		"a cache woken by a refusal it already reports")

	// A run that has not answered yet may record any cause, so the same refusal is news to it.
	sess.setWaiting(probeGateKey(nameAPIGroups))
	assert.True(t, sess.needsWake(kubeconn.ErrNoConnection),
		"a run at the gate with no answer is woken")
}

func TestAKindParkedAtTheGateReportsWhyItWaits(t *testing.T) {
	t.Parallel()

	cluster := newFakeCluster(t)
	cluster.serveKind(podKind, true)
	cluster.hasObjects(podKind, "10")
	cluster.streamKind(podKind)

	svc := newSyncingService(t, cluster)
	syncKind(t, svc, 1, podKind)
	awaitKindReason(t, svc, 1, podKind, ReasonWatching)

	// Each refusal is the kind's own news, in the order the pool moved through them, and
	// the retry countdown does not survive into the wait: nothing is retrying at the gate.
	lease := svc.connSvc.(*fakePool).lease("prod")
	lease.drop()
	awaitKindReason(t, svc, 1, podKind, ReasonNoConnection)
	state, _ := svc.GetKindState(1, podKind)
	assert.True(t, state.NextRetryAt.IsZero())

	lease.connect(t, cluster, "another-uid")
	awaitKindReason(t, svc, 1, podKind, ReasonIdentityMismatch)

	lease.connect(t, cluster, "uid-1")
	awaitKindReason(t, svc, 1, podKind, ReasonWatching)
}

func TestACacheWhoseSweepIsNotArmedNamesNoReason(t *testing.T) {
	t.Parallel()

	svc, _ := newTestService(t)

	sess := newSession(svc, 1, testParams)
	assert.Empty(t, sess.discoveryReason(),
		"a cache with no sweep names no reason, so the first frame is news")
}

// The admission is one critical section: it checks the cache is armed and reads the kind
// together. Split apart, a ForgetKind landing between the two would leave the run listing rows
// for a kind nobody tracks — the relist-behind-a-clear race ForgetKind is ordered before
// ClearKind to rule out.
func TestAKindRunIsAdmittedWithItsWholeKind(t *testing.T) {
	t.Parallel()

	svc, pool := newTestService(t)
	pool.lease("prod").vouch(t, "uid-1")
	svc.TrackDiscovery(1, testParams)
	svc.TrackKind(1, podKind)

	sess, k, ok := svc.enterKindRun(1, idOf(podKind))
	require.True(t, ok, "an armed cache with the kind tracked admits the run")
	assert.Equal(t, podKind, k, "the run is handed the whole value, singular included")

	sess.leaveRun()
}

func TestAKindRunIsRefusedForACacheOrAKindThatIsGone(t *testing.T) {
	t.Parallel()

	svc, pool := newTestService(t)
	pool.lease("prod").vouch(t, "uid-1")

	_, _, ok := svc.enterKindRun(1, idOf(podKind))
	assert.False(t, ok, "nothing has armed this cache")

	svc.TrackDiscovery(1, testParams)
	_, _, ok = svc.enterKindRun(1, idOf(podKind))
	assert.False(t, ok, "the cache is armed but nothing tracks this kind")
}

// The three discovery probes are three registrations running concurrently under one subject, so
// a mark they shared would let the one that passed the gate strand the one that was refused.
func TestOneRunLeavingTheGateDoesNotClearAnother(t *testing.T) {
	t.Parallel()

	svc, _ := newTestService(t)
	sess := newSession(svc, 1, testParams)

	sess.setWaiting(probeGateKey(nameAPIVersions))
	sess.setWaiting(probeGateKey(nameAPIGroups))
	sess.clearWaiting(probeGateKey(nameAPIGroups))

	assert.True(t, sess.anyWaiting(), "a probe still at the gate keeps the cache waiting")
}

// The supervisor files a suspension only once the run has returned, so a connection frame read
// while the run is still deciding sees nothing parked — which is the wake that goes missing. The
// session's mark stands through that window.
func TestARunIsWaitingBeforeItsSuspensionIsFiled(t *testing.T) {
	t.Parallel()

	fake := newHeldAtGateKindSync()
	svc, pool := newTestService(t, fake.option())
	start(t, svc)
	pool.lease("prod").vouch(t, "uid-other")

	svc.TrackDiscovery(1, testParams)
	svc.TrackKind(1, podKind)
	fake.gateRefused.Await(t, "the kind reaches the gate and is refused")

	sess := svc.sessionOf(1)
	svc.mu.Lock()
	marked := sess.waiting[kindGateKey(idOf(podKind))]
	svc.mu.Unlock()
	assert.Equal(t, Reason(ReasonIdentityMismatch), marked,
		"a run refused at the gate is waiting, under its own cause, before it returns")

	snap, ok := svc.kindSupervisor.Read(kindSubject(1, podKind))
	require.True(t, ok, "the kind's subject is tracked")
	assert.False(t, snap.Attempts(nameKindSync).Suspended(),
		"the snapshot has nothing filed yet, which is why the mark has to be the session's")
}

// The bridge decides off the session's marks, never the supervisor's snapshot. A run that has
// marked itself and not yet suspended is precisely what the snapshot cannot report, and a frame
// read in that gap is the wake that goes missing.
func TestAConnectionFrameWakesAMarkTheSnapshotCannotSee(t *testing.T) {
	t.Parallel()

	cluster := newFakeCluster(t)
	cluster.serve("v1", listable("Pod", "pods", true))
	svc, pool := newTestService(t)
	pool.lease("prod").connect(t, cluster, "uid-1")
	start(t, svc)

	// The sweep settles, so nothing under this cache reads as suspended.
	svc.TrackDiscovery(1, testParams)
	cluster.awaitRead(t, "/api")

	// A run at the gate, as the mark stands during the hop the snapshot has nothing filed for.
	svc.sessionOf(1).setWaiting(probeGateKey(nameAPIVersions))
	pool.lease("prod").connect(t, cluster, "uid-1")

	cluster.awaitRead(t, "/api")
}

// A kind's reason is its own. The sweep can already be reporting what the pool now says while a
// kind is parked under an older answer, and asking the sweep alone would leave that kind naming a
// cause that is no longer true, with nothing left to correct it.
func TestAParkedRunIsWokenWhenItsOwnReasonIsStale(t *testing.T) {
	t.Parallel()

	fake := newHeldAtGateKindSync()
	fake.releaseGate() // the refusals are what this test counts, not the window between them
	svc, pool := newTestService(t, fake.option())
	start(t, svc)

	svc.TrackDiscovery(1, testParams)
	svc.TrackKind(1, podKind)
	fake.gateRefused.Await(t, "the kind is refused for want of a connection")
	awaitReason(t, svc, 1, ReasonNoConnection)

	// The kind parked under a reason the pool has since replaced, which is what the sweep's own
	// verdict cannot report: it is already saying what the next frame will say.
	svc.sessionOf(1).waitingOn(kindGateKey(idOf(podKind)), ReasonIdentityMismatch)
	pool.lease("prod").drop()

	fake.gateRefused.Await(t, "the kind runs again to record the reason that replaced its own")
}

// The whole point of the bridge, end to end and at both levels: a connection that went away and
// came back leaves nothing behind it.
func TestAConnectionThatCameBackStartsEveryWaitingKind(t *testing.T) {
	t.Parallel()

	deployKind := testKind("apps/v1", "Deployment", "deployments")
	cluster := newFakeCluster(t)
	for _, k := range []kubestore.Kind{podKind, deployKind} {
		cluster.serveKind(k, true)
		cluster.hasObjects(k, "10")
		cluster.streamKind(k)
	}

	svc := newSyncingService(t, cluster)
	syncKind(t, svc, 1, podKind)
	syncKind(t, svc, 1, deployKind)
	awaitKindReason(t, svc, 1, podKind, ReasonWatching)
	awaitKindReason(t, svc, 1, deployKind, ReasonWatching)

	lease := svc.connSvc.(*fakePool).lease("prod")
	lease.drop()
	awaitReason(t, svc, 1, ReasonNoConnection)
	awaitKindReason(t, svc, 1, podKind, ReasonNoConnection)
	awaitKindReason(t, svc, 1, deployKind, ReasonNoConnection)

	lease.connect(t, cluster, "uid-1")

	awaitDiscovered(t, svc, 1)
	awaitKindReason(t, svc, 1, podKind, ReasonWatching)
	awaitKindReason(t, svc, 1, deployKind, ReasonWatching)
}

// A run reads the gate at its own moment, so it can catch an outage the bridge never hears about:
// the pool keeps only the latest state per context, and an outage that ended arrives as one frame
// saying what the bridge already believed. The mark is what releases the cache anyway — the
// success branch asks whether anything is waiting, never whether the answer moved.
func TestACacheHeldBehindARefusalTheBridgeNeverSawIsReleased(t *testing.T) {
	t.Parallel()

	cluster := newFakeCluster(t)
	cluster.serve("v1", listable("Pod", "pods", true))

	svc, pool := newTestService(t)
	lease := pool.lease("prod")
	conn := cluster.connection(t)
	lease.hand(conn, "uid-1")
	start(t, svc)
	svc.TrackDiscovery(1, testParams)
	awaitDiscovered(t, svc, 1)
	awaitDialsQuiet(t, lease)

	// The outage, and a run that catches it. The bridge is told nothing.
	lease.setQuietly(nil, "")
	svc.discoverySupervisor.Wake(svc.sessionOf(1).discoverySubject(), discoveryProbes...)
	awaitReason(t, svc, 1, ReasonNoConnection)

	// It is back before the one frame the bridge does get, which therefore says exactly what
	// the bridge last read.
	lease.setQuietly(conn, "uid-1")
	lease.publish()

	awaitDiscovered(t, svc, 1)
}

// A gate error that names neither a missing connection nor a mismatched identity is a Fail, not
// a park: the probe climbs its backoff ladder, and a mark left standing over it would have the
// bridge re-dispatch it on every connection frame, ahead of that ladder.
func TestASweepThatFailsAtTheGateIsNotWaiting(t *testing.T) {
	t.Parallel()

	svc, pool := newTestService(t)
	pool.lease("prod").refuse(errors.New("the pool will not answer"))
	start(t, svc)

	svc.TrackDiscovery(1, testParams)
	awaitReason(t, svc, 1, ReasonDiscoveryFailed)

	// The first probe to fail publishes the reason while the other two may still be at the
	// gate, each marked until its own refusal clears it, so the marks are waited out.
	sess := svc.sessionOf(1)
	require.Eventually(t, func() bool { return !sess.anyWaiting() },
		testutil.Timeout, time.Millisecond, "a probe pacing its own retries is not waiting on a connection")
}

func TestAForgottenKindStopsWakingTheCache(t *testing.T) {
	t.Parallel()

	svc, _ := newTestService(t)
	sess := newSession(svc, 1, testParams)

	sess.setWaiting(kindGateKey(idOf(podKind)))
	sess.dropKind(idOf(podKind))

	assert.False(t, sess.anyWaiting(), "a kind nothing tracks is not waiting at the gate")
}

// scriptedStores answers each OpenOrCreate from the next of its managers, the last one
// answering every call after.
type scriptedStores struct {
	mu   sync.Mutex
	next []storeManager
}

func (s *scriptedStores) OpenOrCreate(cacheID int64) (*kubestore.Store, error) {
	s.mu.Lock()
	mgr := s.next[0]
	if len(s.next) > 1 {
		s.next = s.next[1:]
	}
	s.mu.Unlock()
	return mgr.OpenOrCreate(cacheID)
}

// startedOver starts a session whose first store comes from a manager the test closes to retire
// it, and whose next open is answered by then.
func startedOver(t *testing.T, then storeManager) (sess *session, first *kubestore.Manager) {
	t.Helper()
	first = kubestore.NewManager(t.TempDir(), kubestore.Retention{})
	t.Cleanup(func() { _ = first.Close() })
	svc, _ := newTestServiceOverStore(t, &scriptedStores{next: []storeManager{first, then}})
	sess = newSession(svc, 1, testParams)
	require.NoError(t, sess.start())
	t.Cleanup(sess.close)
	return sess, first
}

// A run that finds the session's store retired opens the current file in its place, and the
// sweep's wake moves with it.
func TestLiveStoreReopensARetiredStore(t *testing.T) {
	t.Parallel()

	second := kubestore.NewManager(t.TempDir(), kubestore.Retention{})
	t.Cleanup(func() { _ = second.Close() })
	sess, first := startedOver(t, second)
	retired := sess.store
	oldSub := sess.catalogSub
	require.NoError(t, first.Close())
	require.Error(t, retired.Err())

	got, err := sess.liveStore()

	require.NoError(t, err)
	assert.NotSame(t, retired, got)
	assert.NoError(t, got.Err())
	assert.Same(t, got, sess.store)
	assert.NotSame(t, oldSub, sess.catalogSub, "the wake still rides the retired file")

	again, err := sess.liveStore()
	require.NoError(t, err)
	assert.Same(t, got, again, "a live store is kept")
}

// A session that is stopping subscribes no new wake when it reopens its store: no loop may
// join the group after its wait began.
func TestLiveStoreOfAStoppingSessionSubscribesNoWake(t *testing.T) {
	t.Parallel()

	second := kubestore.NewManager(t.TempDir(), kubestore.Retention{})
	t.Cleanup(func() { _ = second.Close() })
	sess, first := startedOver(t, second)
	sess.s.mu.Lock()
	sess.stopping = true
	sess.s.mu.Unlock()
	require.NoError(t, first.Close())

	_, err := sess.liveStore()

	require.NoError(t, err)
	assert.Nil(t, sess.catalogSub)
}

// A reopen that fails keeps the retired store, so the run fails and the supervisor retries.
func TestLiveStoreKeepsItsStoreWhenTheReopenFails(t *testing.T) {
	t.Parallel()

	sess, first := startedOver(t, refusing("disk full"))
	retired := sess.store
	require.NoError(t, first.Close())

	_, err := sess.liveStore()

	assert.ErrorContains(t, err, "disk full")
	assert.Same(t, retired, sess.store)
}

// A reopen that fails at the end of a clear leaves the cache armed on the retired store, so the
// next run retries the reopen under the supervisor's backoff.
func TestAReopenThatFailsAfterAClearLeavesTheCacheArmed(t *testing.T) {
	t.Parallel()

	first := kubestore.NewManager(t.TempDir(), kubestore.Retention{})
	t.Cleanup(func() { _ = first.Close() })
	svc, _ := newTestServiceOverStore(t, &scriptedStores{next: []storeManager{first, refusing("disk full")}})
	start(t, svc)
	svc.TrackDiscovery(1, testParams)
	sess := svc.sessionOf(1)
	retired := sess.store

	require.NoError(t, svc.RunWithCacheSyncStopped(1, func() error { return first.Remove(1) }))

	assert.Same(t, retired, sess.store)
	_, swept := svc.discoverySupervisor.Read(discoverySubject(1))
	assert.True(t, swept, "the sweep is armed again")
}

// --- the identity refusal ---

// newRefusedService is newTrackingService over a context that answers as another server: cache
// 1, with one kind, refused.
func newRefusedService(t *testing.T) (*Service, *fakeLease, *fakeCluster) {
	t.Helper()
	svc, lease, cluster := newTrackingService(t, "uid-other")
	svc.TrackKind(1, podKind)
	awaitReason(t, svc, 1, ReasonIdentityMismatch)
	return svc, lease, cluster
}

// assertRefused reads the cache's answer once, with no wait.
func assertRefused(t *testing.T, svc *Service, msg string) {
	t.Helper()
	state, ok := svc.GetDiscoveryState(1)
	assert.True(t, ok, msg)
	assert.Equal(t, ReasonIdentityMismatch, state.Reason, msg)
}

// assertRefusedAcrossAClear reads the refusal inside a clear and after it, with no wait.
func assertRefusedAcrossAClear(t *testing.T, svc *Service) {
	t.Helper()
	require.NoError(t, svc.RunWithCacheSyncStopped(1, func() error {
		assertRefused(t, svc, "inside the clear")
		return nil
	}))
	assertRefused(t, svc, "after the clear")
}

// assertRefusalLiftsWhenVouched hands the lease a new connection that vouches for the cache,
// and waits for the news that the refusal lifted.
func assertRefusalLiftsWhenVouched(t *testing.T, svc *Service, lease *fakeLease, cluster *fakeCluster) {
	t.Helper()
	news := svc.ListenForDiscoveryChanges()
	defer news.Close()
	lease.connect(t, cluster, "uid-1")

	testutil.Recv(t, news.Chan(), "the news that the refusal lifted")
	state, _ := svc.GetDiscoveryState(1)
	assert.NotEqual(t, ReasonIdentityMismatch, state.Reason)
}

// The lease is a level, so the refusal is read when asked: no run has to reach the gate and no
// frame has to arrive.
func TestAnIdentityRefusalIsReadWithoutARunReachingTheGate(t *testing.T) {
	t.Parallel()

	svc, lease, _ := newTrackingService(t, "uid-1")
	awaitDiscovered(t, svc, 1)

	lease.answerQuietlyAs("uid-other")

	assertRefused(t, svc, "with no frame sent")
}

// A connection that has not said which server it reached serves no cache's work, but it is no
// evidence of another server: every start and every rebuild passes through it.
func TestAConnectionNotYetIdentifiedRefusesNoCache(t *testing.T) {
	t.Parallel()

	cluster := newFakeCluster(t)
	cluster.serve("v1", listable("Pod", "pods", true))
	svc, pool := newTestService(t)
	lease := pool.lease("prod")
	lease.connect(t, cluster, "uid-1")
	stop, err := svc.Start(t.Context())
	require.NoError(t, err)
	svc.TrackDiscovery(1, testParams)
	awaitDiscovered(t, svc, 1)
	// Stopped, which joins the bridge and every run: a probe can be queued to run again after
	// the sweep reads Discovered, and would suspend on the refusal below. The stop can fail a
	// run it cancels, so the answer is compared with the one before the refusal.
	require.NoError(t, stop(t.Context()))
	before, ok := svc.GetDiscoveryState(1)
	require.True(t, ok)
	require.NotEqual(t, ReasonIdentityMismatch, before.Reason)

	lease.refuseQuietly(fmt.Errorf("context %q: %w", "prod", kubeconn.ErrNotIdentified))

	after, ok := svc.GetDiscoveryState(1)
	require.True(t, ok)
	assert.Equal(t, before, after)
}

// A sweep suspended at the gate keeps the reason it was refused with until it runs again. Whether
// the cache is refused is the lease's answer alone, so that reason is never served for it.
func TestASuspendedSweepsOwnMismatchRefusesNoCache(t *testing.T) {
	t.Parallel()

	svc, pool := newTestService(t)
	pool.lease("prod").refuse(fmt.Errorf("context %q: %w", "prod", kubeconn.ErrNotIdentified))
	start(t, svc)
	svc.TrackDiscovery(1, testParams)
	sess := svc.sessionOf(1)
	require.Eventually(t, func() bool {
		return sess.discoveryReason() == ReasonIdentityMismatch
	}, testutil.Timeout, time.Millisecond, "the sweep suspends at the gate")

	state, ok := svc.GetDiscoveryState(1)

	require.True(t, ok)
	assert.Equal(t, ReasonDiscovering, state.Reason)
	assert.Empty(t, state.Message)
}

func TestAnIdentityRefusalHoldsAcrossAClear(t *testing.T) {
	t.Parallel()

	svc, _, _ := newRefusedService(t)

	assertRefusedAcrossAClear(t, svc)
}

// A connection going away says nothing about the server it reached, so the context still
// refuses this cache, and a clear, which removes every run, changes nothing either.
func TestAnIdentityRefusalHoldsAcrossALostConnectionAndAClear(t *testing.T) {
	t.Parallel()

	svc, lease, _ := newRefusedService(t)

	lease.drop()
	assertRefused(t, svc, "after the connection went away")
	assertRefusedAcrossAClear(t, svc)
}

// The pool's trap, through the lease: a connection that answered as another server and then as
// this cache's vouches for neither, and still does once it has gone.
func TestAConflictedConnectionThatWentAwayStillRefusesItsCache(t *testing.T) {
	t.Parallel()

	svc, lease, cluster := newRefusedService(t)

	lease.conflictWith("uid-1")
	lease.drop()
	assertRefused(t, svc, "after the conflicted connection went away")
	assertRefusedAcrossAClear(t, svc)
	assertRefusalLiftsWhenVouched(t, svc, lease, cluster)
}

func TestAnIdentityRefusalLiftsWhenTheConnectionVouchesAgain(t *testing.T) {
	t.Parallel()

	svc, lease, cluster := newRefusedService(t)
	lease.drop()
	assertRefused(t, svc, "after the connection went away")

	assertRefusalLiftsWhenVouched(t, svc, lease, cluster)
}

// A clear whose new file cannot be made clears nothing: the old file stays current with every
// kind it listed, which is what a reader trusting the cache would answer from.
func TestAnIdentityRefusalHoldsAcrossAClearThatClearedNothing(t *testing.T) {
	t.Parallel()

	cluster := newFakeCluster(t)
	cluster.serveKind(podKind, true)
	cluster.hasObjects(podKind, "10", object("v1", "Pod", "one", "1"))
	cluster.streamKind(podKind)
	svc := newSyncingService(t, cluster)
	syncKind(t, svc, 1, podKind)
	awaitKindReason(t, svc, 1, podKind, ReasonWatching)

	svc.connSvc.(*fakePool).lease("prod").connect(t, cluster, "uid-other")
	awaitReason(t, svc, 1, ReasonIdentityMismatch)

	failed := errors.New("create the new generation")
	err := svc.RunWithCacheSyncStopped(1, func() error { return failed })
	require.ErrorIs(t, err, failed)

	store, ok, err := svc.storeMgr.(*kubestore.Manager).OpenExisting(t.Context(), 1)
	require.NoError(t, err)
	require.True(t, ok)
	defer store.Release()
	listed, err := store.ListedKinds(t.Context())
	require.NoError(t, err)
	require.Contains(t, listed, podKind, "the old file still lists the kind")
	assertRefused(t, svc, "after the clear that cleared nothing")
}

// A lost connection is an outage, not a refusal, and so is one nothing has handed out yet.
func TestACacheThatLostAVouchingConnectionIsNotRefused(t *testing.T) {
	t.Parallel()

	cluster := newFakeCluster(t)
	cluster.serve("v1", listable("Pod", "pods", true))
	svc, pool := newTestService(t)
	start(t, svc)
	svc.TrackDiscovery(1, testParams)
	awaitReason(t, svc, 1, ReasonNoConnection)

	lease := pool.lease("prod")
	lease.connect(t, cluster, "uid-1")
	awaitDiscovered(t, svc, 1)
	lease.drop()

	awaitReason(t, svc, 1, ReasonNoConnection)
}

// The bridge reads on every frame, and the pool sends one every pass whether or not anything
// moved, so the wake rests on the baseline: a run of frames carrying one move is one wake.
func TestTheDiscoveryNewsFiresOncePerMove(t *testing.T) {
	t.Parallel()

	// Not started, so no probe runs: the bridge is the one caller of ConnFor, once per frame,
	// after any news that frame sends.
	svc, pool := newTestService(t)
	lease := pool.lease("prod")
	lease.vouch(t, "uid-1")
	svc.TrackDiscovery(1, testParams)
	lease.dialed.Await(t, "the bridge reading the first frame")

	news := svc.ListenForDiscoveryChanges()
	defer news.Close()
	lease.answerQuietlyAs("uid-other")
	lease.publish()
	lease.dialed.Await(t, "the bridge reading the move")
	testutil.Recv(t, news.Chan(), "the news of the refusal")

	// Each frame read before the next is sent, so the frames cannot coalesce.
	for range 2 {
		lease.publish()
		lease.dialed.Await(t, "the bridge reading a frame that carries no move")
		// A negative assertion, bounded: a frame that carries no move.
		testutil.NoRecv(t, news.Chan(), quietWindow, "a second wake for the same move")
	}
}

// The baseline is the last answer handed out, not the last a pass or a frame saw. The lease is a
// level, so a reader can be handed a refusal no frame was delivered for; the one frame that
// arrives for both moves must still tell it the refusal lifted.
func TestAReaderHandedATransientRefusalHearsItLift(t *testing.T) {
	t.Parallel()

	svc, lease, _ := newTrackingService(t, "uid-1")
	awaitDiscovered(t, svc, 1)
	awaitNewsQuiet(t, svc)

	news := svc.ListenForDiscoveryChanges()
	defer news.Close()
	lease.answerQuietlyAs("uid-other")
	assertRefused(t, svc, "the transient refusal")
	testutil.Recv(t, news.Chan(), "the news the read sent")

	lease.answerQuietlyAs("uid-1")
	lease.publish()

	testutil.Recv(t, news.Chan(), "the news that the refusal lifted")
	// Waited for: a probe still queued when the lease refused suspends, and runs again now.
	awaitDiscovered(t, svc, 1)
}
