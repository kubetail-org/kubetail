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
	"time"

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
	require.Equal(t, "Recovering · Running", podStatusRow(t, s)[0])
	return s, clock
}

func TestADuePodIsReadAgain(t *testing.T) {
	t.Parallel()
	s, clock := retryingStore(t)
	f := openFileOf(t, s)
	histories := countRows(t, s, `SELECT COUNT(*) FROM container_status_history`)
	updatedAt := countRows(t, s, `SELECT updated_at FROM objects WHERE uid = 'pod-1'`)
	clock.Store(2000 + recoveryStableAfter)

	next, err := f.expireRecoveries(context.Background())

	require.NoError(t, err)
	assert.Equal(t, [3]string{"NotReady", verdictPending, ""}, podStatusRow(t, s), "the stable minute recovered it")
	assert.Equal(t, updatedAt, countRows(t, s, `SELECT updated_at FROM objects WHERE uid = 'pod-1'`),
		"a deadline is no sight of the pod, which a relist's prune goes by")
	assert.Zero(t, next, "a recovered pod has no deadline")
	assert.Zero(t, countRows(t, s, `SELECT COUNT(*) FROM pod_incidents`), "nor an incident")
	assert.True(t, apiEpisode(t, s, 2000+recoveryStableAfter).recovered)
	assert.Equal(t, histories, countRows(t, s, `SELECT COUNT(*) FROM container_status_history`),
		"a deadline writes no history")
}

// A due pod whose stored body no longer reads would come due again at once, forever.
func TestADuePodThatNoLongerReadsLosesItsIncident(t *testing.T) {
	t.Parallel()
	s, clock := retryingStore(t)
	require.NoError(t, s.SyncKinds(context.Background(), overviewKindRows, true, 1))
	_, err := db(t, s).ExecContext(context.Background(), `UPDATE objects SET raw_json = x'00' WHERE uid = 'pod-1'`)
	require.NoError(t, err)
	before := rowsOf(t, s, `SELECT write_seq FROM objects WHERE uid = 'pod-1'`)
	clock.Store(2000 + recoveryStableAfter)

	next, err := openFileOf(t, s).expireRecoveries(context.Background())

	require.NoError(t, err)
	assert.Zero(t, next)
	assert.Zero(t, countRows(t, s, `SELECT COUNT(*) FROM pod_incidents`))
	assert.Equal(t, [][]any{{nil, nil, nil, nil, nil}}, rowsOf(t, s, `SELECT status_label, status_verdict, status_detail,
		status_first_seen_at, status_cluster_at FROM objects WHERE uid = 'pod-1'`),
		"nor does it keep a status it can no longer read")
	assert.NotEqual(t, before, rowsOf(t, s, `SELECT write_seq FROM objects WHERE uid = 'pod-1'`), "a watch is sent the change")
	assert.Empty(t, overviewOf(t, s, "").ProblemPods, "and the overview still reads")

	replace := beginReplace(t, s, podKind)
	require.NoError(t, replace.WritePage(context.Background(), []*unstructured.Unstructured{apiPod(t, "2", apiRunningAs(1, false))}))
	assert.Equal(t, 1, countRows(t, s, `SELECT COUNT(*) FROM objects WHERE uid = 'pod-1' AND body_hash IS NOT NULL`),
		"the body it had is read afresh, not touched")
}

// A deadline met while the cache is behind the cluster recovers a pod whose retry has since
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
	require.Empty(t, podStatusRow(t, s)[2], "the deadline recovered it")

	applyAll(t, s, podKind, apiPod(t, "5", apiCrashedAfter(2, "2026-12-01T10:00:00Z", "2026-12-01T10:09:30Z")))

	assert.Equal(t, recoveryFailingAt, apiEpisode(t, s, clock.Load()).crashCount)
	assert.Equal(t, [3]string{"Recovering · Waiting", verdictFailing, "api exited with code 1. Kubernetes will retry."},
		podStatusRow(t, s))
}

// apiCrashedAfter is api's status after its instance numbered restarts ran from started to
// finished and exited with code 1.
func apiCrashedAfter(restarts int, started, finished string) string {
	return `{"name":"api","restartCount":` + strconv.Itoa(restarts) + `,"state":{"terminated":{"exitCode":1,"reason":"Error",
		"startedAt":"` + started + `","finishedAt":"` + finished + `"}}}`
}

// A deadline met while the cache is behind the cluster recovers a failing pod whose retry has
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
	require.Equal(t, verdictPending, podStatusRow(t, s)[1], "the deadline recovered it")

	clock.Add(1000)
	applyAll(t, s, podKind, apiPod(t, "5", apiCrashedAfter(3, "2026-12-01T10:00:00Z", "2026-12-01T10:00:10Z")))

	assert.Equal(t, verdictFailing, podStatusRow(t, s)[1])
	assert.Equal(t, 2000, firstSeen())
}

// A sibling that fails while the pod is recovered dates the failure anew. When the episode's own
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

	assert.Equal(t, "Recovering · Waiting", podStatusRow(t, s)[0])
	assert.Equal(t, 1000, firstSeen())
}

// A due pod whose stored body is another pod's would write that pod and come due again at once.
func TestADuePodWhoseBodyIsAnotherPodsLosesItsIncident(t *testing.T) {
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
	assert.Zero(t, countRows(t, s, `SELECT COUNT(*) FROM pod_incidents`))
	assert.Equal(t, before, countRows(t, s, written), "nor is the other pod written or touched")
}

// A due pod whose stored body is of another kind is read as no pod and would come due again at
// once.
func TestADuePodWhoseBodyIsNotAPodLosesItsIncident(t *testing.T) {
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
	assert.Zero(t, countRows(t, s, `SELECT COUNT(*) FROM pod_incidents`))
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
	assert.Zero(t, countRows(t, s, `SELECT COUNT(*) FROM pod_incidents`), "both recovered")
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
	assert.Equal(t, "Recovering · Running", podStatusRow(t, s)[0])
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

func TestAPodWriteReportsARecoveryStatementThatFails(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("opening an incident", func(t *testing.T) {
		t.Parallel()
		s := newTestStore(t)
		failWrites(t, s, "pod_incidents", "INSERT")
		assert.ErrorContains(t, s.ApplyChange(ctx, podKind, watch.Added, apiPod(t, "1", apiCrashedAs(0))), "injected")
	})
	t.Run("closing an incident", func(t *testing.T) {
		t.Parallel()
		s, clock := retryingStore(t)
		failWrites(t, s, "pod_incidents", "DELETE")
		clock.Store(2000 + recoveryStableAfter)
		assert.ErrorContains(t, s.ApplyChange(ctx, podKind, watch.Modified, apiPod(t, "3", apiRunningAs(1, false))), "injected")
	})
	t.Run("reading the incident", func(t *testing.T) {
		t.Parallel()
		s := newTestStore(t)
		_, err := db(t, s).ExecContext(ctx, `ALTER TABLE pod_incidents RENAME COLUMN pod_uid TO gone`)
		require.NoError(t, err)
		assert.Error(t, s.ApplyChange(ctx, podKind, watch.Added, apiPod(t, "1", apiCrashedAs(0))))
	})
	t.Run("the history", func(t *testing.T) {
		t.Parallel()
		s := newTestStore(t)
		_, err := db(t, s).ExecContext(ctx, `ALTER TABLE container_status_history RENAME COLUMN started_at TO gone`)
		require.NoError(t, err)
		assert.Error(t, s.ApplyChange(ctx, podKind, watch.Added, apiPod(t, "1", apiCrashedAs(0))))
	})
}

func TestADeadlinePassReportsAStatementThatFails(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("a reread", func(t *testing.T) {
		t.Parallel()
		s, clock := retryingStore(t)
		failWrites(t, s, "pod_incidents", "DELETE")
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
		failWrites(t, s, "pod_incidents", "DELETE")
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

// On a quiet cluster no pod write wakes the loop, so a pass that failed is tried again on its own.
func TestTheDeadlineLoopRetriesAPassThatFails(t *testing.T) {
	t.Parallel()
	s, clock := retryingStore(t)
	sub := subscribe(t, s)
	f := openFileOf(t, s)
	failWrites(t, s, "cluster_seq", "UPDATE")
	clock.Store(2000 + recoveryStableAfter)
	w := warningWriter{logs: &testutil.LogCapture{}, warned: testutil.NewProbe[struct{}](1)}
	f.log = slog.New(slog.NewTextHandler(w, nil))
	f.recoveryRetry = time.Millisecond
	select {
	case <-f.recoveryWakeups:
	default:
	}
	f.startRecoveries()
	w.warned.Await(t, "the first pass to fail")

	_, err := db(t, s).ExecContext(context.Background(), `DROP TRIGGER fail_cluster_seq_UPDATE`)
	require.NoError(t, err)

	assert.Equal(t, busKey(podKind), recvKey(t, sub))
	assert.Equal(t, "NotReady", podStatusRow(t, s)[0])
}
