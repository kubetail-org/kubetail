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
	"log/slog"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/watch"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
)

// retryingStore is a store holding pod-1 in a pending retry first seen running at 2000, whose
// stable minute ends at 62000, and the clock it reads.
func retryingStore(t *testing.T) (*Store, *atomic.Int64) {
	t.Helper()
	s := newTestStore(t)
	clock := new(atomic.Int64)
	clock.Store(1000)
	openFileOf(t, s).now = clock.Load
	applyAll(t, s, podKind, apiPod(t, "1", apiCrashedAs(0)))
	clock.Store(2000)
	applyAll(t, s, podKind, apiPod(t, "2", apiRunningAs(1, false)))
	require.Equal(t, "Recovering · Running", podStatusRow(t, s)[2])
	return s, clock
}

func TestADueEpisodeIsReadAgain(t *testing.T) {
	t.Parallel()
	s, clock := retryingStore(t)
	f := openFileOf(t, s)
	histories := countRows(t, s, `SELECT COUNT(*) FROM container_status_history`)
	updatedAt := countRows(t, s, `SELECT updated_at FROM objects WHERE uid = 'pod-1'`)
	clock.Store(2000 + recoveryStableAfter)

	next, err := f.expireRecoveries(context.Background())

	require.NoError(t, err)
	assert.Equal(t, [4]string{"NotReady", verdictPending, "", ""}, podStatusRow(t, s), "the stable minute released it")
	assert.Equal(t, updatedAt, countRows(t, s, `SELECT updated_at FROM objects WHERE uid = 'pod-1'`),
		"a deadline is no sight of the pod, which a relist's prune goes by")
	assert.Zero(t, next, "a released episode has no deadline")
	assert.Equal(t, 1, countRows(t, s, `SELECT released FROM pod_recovery_episodes`))
	assert.Equal(t, histories, countRows(t, s, `SELECT COUNT(*) FROM container_status_history`),
		"a deadline writes no history")
}

// A due pod whose stored body no longer reads would come due again at once, forever.
func TestADuePodThatNoLongerReadsLosesItsEpisodes(t *testing.T) {
	t.Parallel()
	s, clock := retryingStore(t)
	_, err := db(t, s).ExecContext(context.Background(), `UPDATE objects SET raw_json = x'00' WHERE uid = 'pod-1'`)
	require.NoError(t, err)
	clock.Store(2000 + recoveryStableAfter)

	next, err := openFileOf(t, s).expireRecoveries(context.Background())

	require.NoError(t, err)
	assert.Zero(t, next)
	assert.Zero(t, countRows(t, s, `SELECT COUNT(*) FROM pod_recovery_episodes`))
	assert.Empty(t, podStatusRow(t, s)[2], "nor does it keep the reading they gave it")

	replace := beginReplace(t, s, podKind)
	require.NoError(t, replace.WritePage(context.Background(), []*unstructured.Unstructured{apiPod(t, "2", apiRunningAs(1, false))}))
	assert.Equal(t, 1, countRows(t, s, `SELECT COUNT(*) FROM objects WHERE uid = 'pod-1' AND body_hash IS NOT NULL`),
		"the body it had is read afresh, not touched")
}

// A deadline met while the cache is behind the cluster releases a pod whose retry has since
// crashed. The crash's own times count it when it arrives, so the pod's third crash reads failing.
func TestACrashHeardAfterItsDeadlineIsCountedByItsOwnRun(t *testing.T) {
	t.Parallel()
	s, clock := retryingStore(t)
	applyAll(t, s, podKind, apiPod(t, "3", apiCrashedAs(1)))
	clock.Store(3000)
	applyAll(t, s, podKind, apiPod(t, "4", apiRunningAs(2, false)))
	clock.Store(3000 + recoveryResetAfter)
	_, err := openFileOf(t, s).expireRecoveries(context.Background())
	require.NoError(t, err)
	require.Empty(t, podStatusRow(t, s)[2], "the deadline released it")

	applyAll(t, s, podKind, apiPod(t, "5", apiCrashedAfter(2, "2026-12-01T10:00:00Z", "2026-12-01T10:09:30Z")))

	assert.Equal(t, recoveryFailingAt, countRows(t, s, `SELECT crashes FROM pod_recovery_episodes`))
	assert.Equal(t, [4]string{"Error", verdictFailing, "Recovering · Waiting", "api exited with code 1. Kubernetes will retry."},
		podStatusRow(t, s))
}

// apiCrashedAfter is api's status after its instance numbered restarts ran from started to
// finished and exited with code 1.
func apiCrashedAfter(restarts int, started, finished string) string {
	return `{"name":"api","restartCount":` + strconv.Itoa(restarts) + `,"state":{"terminated":{"exitCode":1,"reason":"Error",
		"startedAt":"` + started + `","finishedAt":"` + finished + `"}}}`
}

// A deadline met while the cache is behind the cluster releases a failing pod whose retry has
// since crashed. When the crash arrives the pod is failing still, since when it first was.
func TestAPodFailingAgainAfterAStaleReleaseKeepsItsFailingSince(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	clock := new(atomic.Int64)
	clock.Store(1000)
	f := openFileOf(t, s)
	f.now = clock.Load
	firstSeen := func() int { return countRows(t, s, `SELECT status_first_seen_at FROM objects WHERE uid = 'pod-1'`) }
	applyAll(t, s, podKind, apiPod(t, "1", apiCrashedAs(0)), apiPod(t, "2", apiCrashedAs(1)))
	clock.Store(2000)
	applyAll(t, s, podKind, apiPod(t, "3", apiCrashedAs(2)))
	require.Equal(t, 2000, firstSeen())
	clock.Store(3000)
	applyAll(t, s, podKind, apiPod(t, "4", apiRunningAs(3, true)))
	clock.Store(3000 + recoveryResetAfter)
	_, err := f.expireRecoveries(context.Background())
	require.NoError(t, err)
	require.Equal(t, verdictPending, podStatusRow(t, s)[1], "the deadline released it")

	clock.Add(1000)
	applyAll(t, s, podKind, apiPod(t, "5", apiCrashedAfter(3, "2026-12-01T10:00:00Z", "2026-12-01T10:00:10Z")))

	assert.Equal(t, verdictFailing, podStatusRow(t, s)[1])
	assert.Equal(t, 2000, firstSeen())
}

// A sibling that fails while the pod is released dates the failure anew. When the episode's own
// failure shows again under the same verdict, its earlier date wins.
func TestAFailureBetweenAReleaseAndItsCrashDoesNotDateThePod(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	clock := new(atomic.Int64)
	clock.Store(1000)
	f := openFileOf(t, s)
	f.now = clock.Load
	firstSeen := func() int { return countRows(t, s, `SELECT status_first_seen_at FROM objects WHERE uid = 'pod-1'`) }
	const webRunning = `{"name":"web","ready":true,"containerID":"w0","state":{"running":{}}}`
	applyAll(t, s, podKind, apiWebPod(t, "1", apiCrashedAs(0), webRunning), apiWebPod(t, "2", apiCrashedAs(1), webRunning),
		apiWebPod(t, "3", apiCrashedAs(2), webRunning))
	require.Equal(t, 1000, firstSeen())
	clock.Store(2000)
	applyAll(t, s, podKind, apiWebPod(t, "4", apiRunningAs(3, true), webRunning))
	clock.Store(2000 + recoveryResetAfter)
	_, err := f.expireRecoveries(context.Background())
	require.NoError(t, err)

	clock.Add(1000)
	applyAll(t, s, podKind, apiWebPod(t, "5", apiRunningAs(3, true), `{"name":"web","state":{"waiting":{"reason":"ImagePullBackOff"}}}`))
	require.Equal(t, int(clock.Load()), firstSeen(), "the sibling's failure is a new one")
	clock.Add(1000)
	applyAll(t, s, podKind, apiWebPod(t, "6", apiCrashedAfter(3, "2026-12-01T10:00:00Z", "2026-12-01T10:00:10Z"), webRunning))

	assert.Equal(t, "Recovering · Waiting", podStatusRow(t, s)[2])
	assert.Equal(t, 1000, firstSeen())
}

// A due pod whose stored body is another pod's would write that pod and come due again at once.
func TestADuePodWhoseBodyIsAnotherPodsLosesItsEpisodes(t *testing.T) {
	t.Parallel()
	s, clock := retryingStore(t)
	other := apiPod(t, "9", apiRunningAs(0, true))
	other.SetUID("pod-2")
	other.SetName("api-1")
	applyAll(t, s, podKind, other)
	_, err := db(t, s).ExecContext(context.Background(),
		`UPDATE objects SET raw_json = (SELECT raw_json FROM objects WHERE uid = 'pod-2') WHERE uid = 'pod-1'`)
	require.NoError(t, err)
	written := `SELECT write_seq + updated_at FROM objects WHERE uid = 'pod-2'`
	before := countRows(t, s, written)
	clock.Store(2000 + recoveryStableAfter)

	next, err := openFileOf(t, s).expireRecoveries(context.Background())

	require.NoError(t, err)
	assert.Zero(t, next)
	assert.Zero(t, countRows(t, s, `SELECT COUNT(*) FROM pod_recovery_episodes`))
	assert.Equal(t, before, countRows(t, s, written), "nor is the other pod written or touched")
}

// A due pod whose stored body is of another kind writes no episode and would come due again at
// once.
func TestADuePodWhoseBodyIsNotAPodLosesItsEpisodes(t *testing.T) {
	t.Parallel()
	s, clock := retryingStore(t)
	cm, err := jsonBody(t, `{"apiVersion":"v1","kind":"ConfigMap",
		"metadata":{"uid":"pod-1","name":"api-0","namespace":"prod","resourceVersion":"9"}}`).MarshalJSON()
	require.NoError(t, err)
	raw, err := compressRaw(cm)
	require.NoError(t, err)
	_, err = db(t, s).ExecContext(context.Background(), `UPDATE objects SET raw_json = ? WHERE uid = 'pod-1'`, raw)
	require.NoError(t, err)
	clock.Store(2000 + recoveryStableAfter)

	next, err := openFileOf(t, s).expireRecoveries(context.Background())

	require.NoError(t, err)
	assert.Zero(t, next)
	assert.Zero(t, countRows(t, s, `SELECT COUNT(*) FROM pod_recovery_episodes`))
}

// Overdue pods are reread a batch per transaction.
func TestOverduePodsAreRereadABatchAtATime(t *testing.T) {
	t.Parallel()
	s, clock := retryingStore(t)
	f := openFileOf(t, s)
	f.recoveryBatch = 1
	// pod-2 retries as pod-1 does, a crash then a run first seen at 2000.
	other := func(rv, status string) *unstructured.Unstructured {
		u := apiPod(t, rv, status)
		u.SetUID("pod-2")
		u.SetName("api-1")
		return u
	}
	clock.Store(1000)
	applyAll(t, s, podKind, other("5", apiCrashedAs(0)))
	clock.Store(2000)
	applyAll(t, s, podKind, other("6", apiRunningAs(1, false)))
	clock.Store(2000 + recoveryStableAfter)

	_, err := f.expireRecoveries(context.Background())

	require.NoError(t, err)
	assert.Equal(t, 2, countRows(t, s, `SELECT COUNT(*) FROM pod_recovery_episodes WHERE released`))
	assert.Equal(t, 2, countRows(t, s, `SELECT COUNT(DISTINCT write_seq) FROM objects`), "each in a transaction of its own")
}

func TestADeadlineIsTheLatestInstances(t *testing.T) {
	t.Parallel()
	s, clock := retryingStore(t)
	clock.Store(60_000)
	applyAll(t, s, podKind, apiPod(t, "3", apiRunningAs(2, false)))
	clock.Store(2000 + recoveryStableAfter)

	next, err := openFileOf(t, s).expireRecoveries(context.Background())

	require.NoError(t, err)
	assert.Equal(t, int64(60_000+recoveryStableAfter), next, "the replaced instance's deadline is gone")
	assert.Equal(t, "Recovering · Running", podStatusRow(t, s)[2])
}

func TestADeletedPodLeavesNoDeadline(t *testing.T) {
	t.Parallel()
	s, clock := retryingStore(t)
	require.NoError(t, s.ApplyChange(context.Background(), podKind, watch.Deleted, apiPod(t, "3", apiCrashedAs(0))))
	clock.Store(2000 + recoveryStableAfter)

	next, err := openFileOf(t, s).expireRecoveries(context.Background())

	require.NoError(t, err)
	assert.Zero(t, next)
}

// startDeadlineLoop starts f's deadline loop over clock and returns once its first pass has
// read the clock twice: to find nothing due, and to time its wait.
func startDeadlineLoop(t *testing.T, f *file, clock *atomic.Int64) {
	t.Helper()
	reads := testutil.NewProbe[struct{}](4)
	f.now = func() int64 {
		// Read first, so a test that has seen both reads cannot move the clock under one.
		now := clock.Load()
		reads.Fire(struct{}{})
		return now
	}
	// The wake the fixture's writes left would run a second pass at once.
	select {
	case <-f.recoveryWakeups:
	default:
	}
	f.startRecoveries()
	reads.Await(t, "the loop to look for a due pod")
	reads.Await(t, "the loop to time its wait")
}

func TestTheDeadlineLoopRereadsAPodAtItsDeadline(t *testing.T) {
	t.Parallel()
	s, clock := retryingStore(t)
	sub := subscribe(t, s)
	// A millisecond short, so the loop's wait is one millisecond of real time.
	clock.Store(2000 + recoveryStableAfter - 1)
	startDeadlineLoop(t, openFileOf(t, s), clock)

	clock.Store(2000 + recoveryStableAfter)

	assert.Equal(t, busKey(podKind), recvKey(t, sub))
	assert.Empty(t, podStatusRow(t, s)[2])
}

func TestTheDeadlineLoopLooksAgainWhenWoken(t *testing.T) {
	t.Parallel()
	s, clock := retryingStore(t)
	sub := subscribe(t, s)
	f := openFileOf(t, s)
	startDeadlineLoop(t, f, clock)

	clock.Store(2000 + recoveryStableAfter)
	f.wakeRecoveries()

	assert.Equal(t, busKey(podKind), recvKey(t, sub))
	assert.Empty(t, podStatusRow(t, s)[2])
}

func TestAPodWriteReportsAnEpisodeStatementThatFails(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("the insert", func(t *testing.T) {
		t.Parallel()
		s := newTestStore(t)
		failWrites(t, s, "pod_recovery_episodes", "INSERT")
		assert.ErrorContains(t, s.ApplyChange(ctx, podKind, watch.Added, apiPod(t, "1", apiCrashedAs(0))), "injected")
	})
	t.Run("the delete", func(t *testing.T) {
		t.Parallel()
		s := newTestStore(t)
		applyAll(t, s, podKind, apiPod(t, "1", apiCrashedAs(0)))
		failWrites(t, s, "pod_recovery_episodes", "DELETE")
		assert.ErrorContains(t, s.ApplyChange(ctx, podKind, watch.Modified, apiPod(t, "2", apiCrashedAs(1))), "injected")
	})
	t.Run("the episodes", func(t *testing.T) {
		t.Parallel()
		s := newTestStore(t)
		_, err := db(t, s).ExecContext(ctx, `ALTER TABLE pod_recovery_episodes RENAME COLUMN crashes TO gone`)
		require.NoError(t, err)
		assert.Error(t, s.ApplyChange(ctx, podKind, watch.Added, apiPod(t, "1", apiCrashedAs(0))))
	})
	t.Run("the stored restarts", func(t *testing.T) {
		t.Parallel()
		s := newTestStore(t)
		applyAll(t, s, podKind, apiPod(t, "1", apiRunningAs(0, true)))
		_, err := db(t, s).ExecContext(ctx, `ALTER TABLE containers RENAME COLUMN restarts TO gone`)
		require.NoError(t, err)
		assert.Error(t, s.ApplyChange(ctx, podKind, watch.Modified, apiPod(t, "2", apiRunningAs(1, false))))
	})
}

func TestADeadlinePassReportsAStatementThatFails(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("a reread", func(t *testing.T) {
		t.Parallel()
		s, clock := retryingStore(t)
		failWrites(t, s, "pod_recovery_episodes", "DELETE")
		clock.Store(2000 + recoveryStableAfter)
		_, err := openFileOf(t, s).expireRecoveries(ctx)
		assert.ErrorContains(t, err, "injected")
	})
	t.Run("the write position", func(t *testing.T) {
		t.Parallel()
		s, clock := retryingStore(t)
		failWrites(t, s, "cluster_seq", "UPDATE")
		clock.Store(2000 + recoveryStableAfter)
		_, err := openFileOf(t, s).expireRecoveries(ctx)
		assert.ErrorContains(t, err, "injected")
	})
	t.Run("the due pods", func(t *testing.T) {
		t.Parallel()
		s, clock := retryingStore(t)
		_, err := db(t, s).ExecContext(ctx, `ALTER TABLE objects RENAME COLUMN raw_json TO gone`)
		require.NoError(t, err)
		clock.Store(2000 + recoveryStableAfter)
		_, err = openFileOf(t, s).expireRecoveries(ctx)
		assert.Error(t, err)
	})
	t.Run("forgetting a body that no longer reads", func(t *testing.T) {
		t.Parallel()
		s, clock := retryingStore(t)
		_, err := db(t, s).ExecContext(ctx, `UPDATE objects SET raw_json = x'00' WHERE uid = 'pod-1'`)
		require.NoError(t, err)
		failWrites(t, s, "pod_recovery_episodes", "DELETE")
		clock.Store(2000 + recoveryStableAfter)
		_, err = openFileOf(t, s).expireRecoveries(ctx)
		assert.ErrorContains(t, err, "injected")
	})
}

// warningWriter is a log sink that fires warned on each line.
type warningWriter struct {
	logs   *testutil.LogCapture
	warned *testutil.Probe[struct{}]
}

func (w warningWriter) Write(p []byte) (int, error) {
	n, err := w.logs.Write(p)
	w.warned.Fire(struct{}{})
	return n, err
}

func TestTheDeadlineLoopWarnsOfAPassThatFails(t *testing.T) {
	t.Parallel()
	s, clock := retryingStore(t)
	f := openFileOf(t, s)
	failWrites(t, s, "cluster_seq", "UPDATE")
	clock.Store(2000 + recoveryStableAfter)
	w := warningWriter{logs: &testutil.LogCapture{}, warned: testutil.NewProbe[struct{}](1)}
	f.log = slog.New(slog.NewTextHandler(w, nil))

	f.startRecoveries()

	w.warned.Await(t, "the loop to warn")
	assert.Contains(t, w.logs.String(), "kubestore: recovery deadlines failed")
}
