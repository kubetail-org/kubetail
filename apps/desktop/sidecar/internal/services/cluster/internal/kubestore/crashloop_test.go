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
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/watch"
)

const (
	loopStart = int64(1_000_000_000)
	minute    = int64(60_000)
)

// podsKey is the key a pod write is announced on.
var podsKey = busKey(podsKind)

// loopClock is a store whose clock reads now, which the test moves between writes. The store
// runs no janitor, so nothing else reads the clock.
type loopClock struct {
	t   *testing.T
	s   *Store
	now int64
}

func newLoopClock(t *testing.T) *loopClock {
	c := &loopClock{t: t, s: newTestStore(t), now: loopStart}
	openFileOf(t, c.s).now = func() int64 { return c.now }
	return c
}

// write lands body at loopStart plus minutes.
func (c *loopClock) write(minutes float64, body *unstructured.Unstructured) {
	c.t.Helper()
	c.now = at(minutes)
	applyAll(c.t, c.s, podKind, body)
}

// status is uid's stored reason, verdict and first sight.
func (c *loopClock) status(uid string) []any {
	c.t.Helper()
	rows := rowsOf(c.t, c.s, `SELECT status_reason, status_verdict, status_first_seen_at FROM objects WHERE uid = ?`, uid)
	require.Len(c.t, rows, 1)
	return rows[0]
}

// at is loopStart plus minutes, as a stored time scans.
func at(minutes float64) int64 { return loopStart + int64(minutes*float64(minute)) }

// readyPod is a pod whose Ready condition is True, as one with no readiness probe reads while
// its container runs.
func readyPod(u *unstructured.Unstructured) *unstructured.Unstructured {
	conditions := []any{map[string]any{"type": "Ready", "status": "True"}}
	_ = unstructured.SetNestedSlice(u.Object, conditions, "status", "conditions")
	return u
}

func app(status map[string]any) ctr { return ctr{name: "app", status: status} }

func worker(status map[string]any) ctr { return ctr{name: "worker", status: status} }

func setup(status map[string]any) ctr { return ctr{name: "setup", init: true, status: status} }

// kubeTime is loopStart plus minutes as the kubelet writes a time.
func kubeTime(minutes float64) string {
	return time.UnixMilli(at(minutes)).UTC().Format(time.RFC3339)
}

// lastRan gives st a last run, crashed, from started to finished, each loopStart plus minutes.
func lastRan(st map[string]any, started, finished float64) map[string]any {
	st["lastState"] = map[string]any{"terminated": map[string]any{
		"reason": "Error", "exitCode": int64(1), "startedAt": kubeTime(started), "finishedAt": kubeTime(finished),
	}}
	return st
}

// retrying is a container running since started, after a last run from lastStarted to
// lastFinished, each loopStart plus minutes.
func retrying(ready bool, restarts int64, started, lastStarted, lastFinished float64) map[string]any {
	st := lastRan(running(ready, restarts), lastStarted, lastFinished)
	st["state"] = map[string]any{"running": map[string]any{"startedAt": kubeTime(started)}}
	return st
}

// inBackOff is a container waiting out a back-off after a last run from started to finished.
func inBackOff(restarts int64, started, finished float64) map[string]any {
	return lastRan(waiting("CrashLoopBackOff", restarts), started, finished)
}

func TestReadCrashLoopReadsTheLoopOffTheBody(t *testing.T) {
	t.Parallel()

	noTimes := running(false, 1, "Error", int64(1))
	noTimes["state"] = map[string]any{"running": map[string]any{"startedAt": kubeTime(1)}}
	zeroEnd := retrying(false, 1, 1, 0, 0.5)
	zeroEnd["lastState"].(map[string]any)["terminated"].(map[string]any)["finishedAt"] = "0001-01-01T00:00:00Z"
	zeroTimes := retrying(false, 1, 1, 0, 0.5)
	for _, field := range []string{"startedAt", "finishedAt"} {
		zeroTimes["lastState"].(map[string]any)["terminated"].(map[string]any)[field] = "0001-01-01T00:00:00Z"
	}
	cases := map[string]struct {
		containers []ctr
		want       crashLoopReading
	}{
		"backing off":                           {[]ctr{app(inBackOff(1, 0, 0.1))}, crashLoopReading{BackingOff: true}},
		"a retry":                               {[]ctr{app(retrying(false, 1, 1, 0, 0.5))}, crashLoopReading{RetryStartedAt: at(1)}},
		"a restart with no back-off":            {[]ctr{app(retrying(false, 1, 0.55, 0, 0.5))}, crashLoopReading{}},
		"a restart after a ten-minute run":      {[]ctr{app(retrying(false, 1, 11, 0, 10))}, crashLoopReading{}},
		"a last state with no times":            {[]ctr{app(noTimes)}, crashLoopReading{}},
		"a last run with a zero end":            {[]ctr{app(zeroEnd)}, crashLoopReading{}},
		"a last run with zero times":            {[]ctr{app(zeroTimes)}, crashLoopReading{}},
		"a last run that ends before it starts": {[]ctr{app(retrying(false, 1, 1, 0.5, 0))}, crashLoopReading{}},
		"a never-restarted container":           {[]ctr{app(running(true, 0))}, crashLoopReading{}},
		"an init container's retry":             {[]ctr{setup(retrying(false, 1, 1, 0, 0.5))}, crashLoopReading{RetryStartedAt: at(1)}},
		"an init container that completed":      {[]ctr{setup(lastRan(terminated("Completed", 0, 1), 0, 0.5))}, crashLoopReading{}},
		"two retries": {[]ctr{app(retrying(false, 1, 3, 0, 0.5)), worker(retrying(false, 1, 1, 0, 0.5))},
			crashLoopReading{RetryStartedAt: at(3)}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, readCrashLoop(podWithStatuses("p", "1", tc.containers...).Object))
		})
	}
}

// release is the janitor's pass at loopStart plus minutes.
func (c *loopClock) release(minutes float64) {
	c.t.Helper()
	c.now = at(minutes)
	f := openFileOf(c.t, c.s)
	_, err := endHolds(context.Background(), f, c.now)
	require.NoError(c.t, err)
}

// clusterAt is uid's stored status_cluster_at, nil for NULL.
func (c *loopClock) clusterAt(uid string) any {
	c.t.Helper()
	return rowsOf(c.t, c.s, `SELECT status_cluster_at FROM objects WHERE uid = ?`, uid)[0][0]
}

// heldUntil is uid's stored status_held_until, nil for NULL.
func (c *loopClock) heldUntil(uid string) any {
	c.t.Helper()
	return rowsOf(c.t, c.s, `SELECT status_held_until FROM objects WHERE uid = ?`, uid)[0][0]
}

func TestACrashLoopingPodStaysFailingThroughAnUnreadyRetry(t *testing.T) {
	t.Parallel()

	c := newLoopClock(t)
	steps := []struct {
		body   *unstructured.Unstructured
		reason string
	}{
		{podWithStatuses("p", "1", app(terminated("Error", 1, 0))), "Error"},
		{podWithStatuses("p", "2", app(inBackOff(1, -0.5, 0))), "CrashLoopBackOff"},
		{podWithStatuses("p", "3", app(retrying(false, 1, 1.5, -0.5, 0))), "NotReady"},
		{podWithStatuses("p", "4", app(lastRan(terminated("Error", 1, 1), -0.5, 0))), "Error"},
		{podWithStatuses("p", "5", app(inBackOff(2, 1.5, 3.5))), "CrashLoopBackOff"},
		{podWithStatuses("p", "6", app(retrying(false, 2, 5, 1.5, 3.5))), "NotReady"},
	}
	for i, step := range steps {
		c.write(float64(i), step.body)
		assert.Equal(t, []any{step.reason, verdictFailing, loopStart}, c.status("p"), "step %d", i)
	}
	assert.Equal(t, at(15), c.heldUntil("p"), "ten minutes from the retry's start")
}

// With no readiness probe the retry reads Running, which alone is ok.
func TestACrashLoopingPodWithNoProbeStaysFailingThroughItsRetry(t *testing.T) {
	t.Parallel()

	c := newLoopClock(t)
	c.write(0, podWithStatuses("p", "1", app(inBackOff(1, -1, -0.5))))
	c.write(1, readyPod(podWithStatuses("p", "2", app(retrying(true, 1, 1, -1, -0.5)))))
	assert.Equal(t, []any{"Running", verdictFailing, loopStart}, c.status("p"))
	assert.Equal(t, at(11), c.heldUntil("p"))

	c.write(2, podWithStatuses("p", "3", app(inBackOff(2, 1, 1.9))))
	assert.Equal(t, []any{"CrashLoopBackOff", verdictFailing, loopStart}, c.status("p"))
	assert.Nil(t, c.heldUntil("p"), "a back-off holds with no deadline")
}

// A first crash restarts straight from terminated to running, with no back-off before it.
func TestAPodThatCrashedOnceLongAgoIsNotHeld(t *testing.T) {
	t.Parallel()

	c := newLoopClock(t)
	c.write(0, readyPod(podWithStatuses("p", "1", app(running(true, 0)))))
	c.write(1, podWithStatuses("p", "2", app(terminated("Error", 1, 0))))
	c.write(2, readyPod(podWithStatuses("p", "3", app(running(true, 1, "Error", int64(1))))))
	assert.Equal(t, []any{"Running", verdictOK, at(2)}, c.status("p"))

	c.write(60*24*30, podWithStatuses("p", "4", app(running(false, 1, "Error", int64(1)))))
	assert.Equal(t, []any{"NotReady", verdictPending, at(60 * 24 * 30)}, c.status("p"))
}

func TestAPodStartingForTheFirstTimeIsNotHeld(t *testing.T) {
	t.Parallel()

	c := newLoopClock(t)
	c.write(0, podWithStatuses("p", "1", app(waiting("ContainerCreating", 0))))
	c.write(1, podWithStatuses("p", "2", app(running(false, 0))))
	assert.Equal(t, []any{"NotReady", verdictPending, loopStart}, c.status("p"))
}

// Only a crash loop's back-off holds a pod: a pull's is over once the container runs.
func TestARunAfterAnImagePullBackOffIsNotHeld(t *testing.T) {
	t.Parallel()

	c := newLoopClock(t)
	c.write(0, podWithStatuses("p", "1", app(waiting("ImagePullBackOff", 0))))
	c.write(1, readyPod(podWithStatuses("p", "2", app(running(true, 0)))))
	assert.Equal(t, []any{"Running", verdictOK, at(1)}, c.status("p"))
}

func TestAnInitContainersCrashLoopIsHeldThroughItsRetry(t *testing.T) {
	t.Parallel()

	c := newLoopClock(t)
	c.write(0, podWithStatuses("p", "1", setup(inBackOff(1, -1, -0.5))))
	assert.Equal(t, []any{"Init:CrashLoopBackOff", verdictFailing, loopStart}, c.status("p"))

	c.write(1, podWithStatuses("p", "2", setup(retrying(false, 1, 1, -1, -0.5))))
	assert.Equal(t, []any{"Init:0/1", verdictFailing, loopStart}, c.status("p"))
	assert.Equal(t, at(11), c.heldUntil("p"))
}

// A cache that first sees a pod mid-retry has seen no back-off before it.
func TestARetryFirstSeenWithNoBackOffBeforeItIsHeld(t *testing.T) {
	t.Parallel()

	c := newLoopClock(t)
	c.write(2, readyPod(podWithStatuses("p", "1", app(retrying(true, 3, 1, -1, -0.5)))))
	assert.Equal(t, []any{"Running", verdictFailing, at(2)}, c.status("p"))
	assert.Equal(t, at(11), c.heldUntil("p"))
}

// kubectl labels a pod by its first waiting container, so a back-off and the retry after it
// beside one read ContainerCreating.
func TestABackOffHoldsThePodWhateverAnotherContainerLabelsIt(t *testing.T) {
	t.Parallel()

	sidecar := ctr{name: "sidecar", status: waiting("ContainerCreating", 0)}
	c := newLoopClock(t)
	c.write(0, podWithStatuses("p", "1", sidecar, app(inBackOff(1, -1, -0.5))))
	assert.Equal(t, []any{"ContainerCreating", verdictFailing, loopStart}, c.status("p"))
	assert.Nil(t, c.heldUntil("p"), "a back-off holds with no deadline")

	c.write(1, podWithStatuses("p", "2", sidecar, app(retrying(false, 1, 1, -1, -0.5))))
	assert.Equal(t, []any{"ContainerCreating", verdictFailing, loopStart}, c.status("p"))
	assert.Equal(t, at(11), c.heldUntil("p"))
}

// A run is told by its start alone: the kubelet reports a container's ID only once it has one.
func TestAHoldReadsNoContainerID(t *testing.T) {
	t.Parallel()

	withID := retrying(false, 1, 1, -1, -0.5)
	withID["containerID"] = "containerd://b"
	c := newLoopClock(t)
	c.write(1, podWithStatuses("p", "1", app(retrying(false, 1, 1, -1, -0.5))))
	assert.Equal(t, at(11), c.heldUntil("p"), "a retry with no ID")

	c.write(2, podWithStatuses("p", "2", app(withID)))
	assert.Equal(t, at(11), c.heldUntil("p"), "the same run with one")

	c.write(4, podWithStatuses("p", "3", app(retrying(false, 2, 4, 2, 3))))
	assert.Equal(t, at(14), c.heldUntil("p"), "a replacement run with none")
	assert.Equal(t, []any{"NotReady", verdictFailing, at(1)}, c.status("p"))
}

// A retry that ran its span is over, though its container still shows it.
func TestAnEndedRetryIsNotRevivedByAnothersHold(t *testing.T) {
	t.Parallel()

	oldRetry := app(retrying(false, 1, 1, -1, -0.5))
	c := newLoopClock(t)
	c.write(20, podWithStatuses("p", "1", oldRetry, worker(retrying(false, 1, 15, 13, 14))))
	assert.Equal(t, at(25), c.heldUntil("p"), "the deadline is the later retry's")

	c.release(25)
	c.write(26, podWithStatuses("p", "2", oldRetry, worker(running(false, 1))))
	assert.Equal(t, []any{"NotReady", verdictPending, at(25)}, c.status("p"))
	assert.Nil(t, c.heldUntil("p"))
}

// A kubelet clock running ahead would hold a pod past the span by the cache's.
func TestAHoldIsCappedAtTheSpanFromTheWrite(t *testing.T) {
	t.Parallel()

	c := newLoopClock(t)
	c.write(0, podWithStatuses("p", "1", app(retrying(false, 1, 5, -1, -0.5))))
	assert.Equal(t, at(10), c.heldUntil("p"))
}

func TestARetryOlderThanTheSpanIsNotHeld(t *testing.T) {
	t.Parallel()

	c := newLoopClock(t)
	c.write(11, podWithStatuses("p", "1", app(retrying(false, 1, 1, -1, -0.5))))
	assert.Equal(t, []any{"NotReady", verdictPending, at(11)}, c.status("p"))
	assert.Nil(t, c.heldUntil("p"))
}

// An init container that completes after its retry lets the pod start, and a healthy pod is not
// held for the rest of the span.
func TestAnInitContainerThatCompletesAfterItsRetryEndsTheHold(t *testing.T) {
	t.Parallel()

	c := newLoopClock(t)
	c.write(0, podWithStatuses("p", "1", setup(inBackOff(1, -1, -0.5)), app(waiting("PodInitializing", 0))))
	c.write(1, podWithStatuses("p", "2", setup(retrying(false, 1, 1, -1, -0.5)), app(waiting("PodInitializing", 0))))
	assert.Equal(t, []any{"Init:0/1", verdictFailing, loopStart}, c.status("p"))

	c.write(1.5, readyPod(podWithStatuses("p", "3", setup(lastRan(terminated("Completed", 0, 1), -1, -0.5)), app(running(true, 0)))))
	assert.Equal(t, []any{"Running", verdictOK, at(1.5)}, c.status("p"))
	assert.Nil(t, c.heldUntil("p"))
}

// unreadySince is u with its Ready condition False since the time since.
func unreadySince(u *unstructured.Unstructured, since string) *unstructured.Unstructured {
	conditions := []any{map[string]any{"type": "Ready", "status": "False", "lastTransitionTime": since}}
	_ = unstructured.SetNestedSlice(u.Object, conditions, "status", "conditions")
	return u
}

// A held failure is dated by its first sight: the Ready condition's time is when the pod
// stopped being ready, which can be hours before its first crash.
func TestAHeldFailureCarriesNoTimeOfTheClusters(t *testing.T) {
	t.Parallel()

	const since = "2026-01-01T00:00:00Z"
	sinceMillis := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	c := newLoopClock(t)
	c.write(0, unreadySince(podWithStatuses("p", "1", app(running(false, 0))), since))
	assert.Equal(t, []any{"NotReady", verdictPending, loopStart}, c.status("p"))
	assert.Equal(t, sinceMillis, c.clusterAt("p"))

	c.write(1, unreadySince(podWithStatuses("p", "2", app(inBackOff(1, 0, 0.5))), since))
	c.write(2, unreadySince(podWithStatuses("p", "3", app(retrying(false, 1, 2, 0, 0.5))), since))
	assert.Equal(t, []any{"NotReady", verdictFailing, at(1)}, c.status("p"))
	assert.Nil(t, c.clusterAt("p"))

	// Released, the reading is readiness's again.
	c.release(12)
	assert.Equal(t, []any{"NotReady", verdictPending, at(12)}, c.status("p"))
	assert.Equal(t, sinceMillis, c.clusterAt("p"))
}

// The release reads the body again, so the same body gives the same status whether or not a
// hold came between: here the time is a finished container's, which no condition carries.
func TestAReleasedPodTakesTheStatusItsBodyGives(t *testing.T) {
	t.Parallel()

	c := newLoopClock(t)
	done := terminated("Completed", 0, 0)
	done["state"].(map[string]any)["terminated"].(map[string]any)["finishedAt"] = kubeTime(0.5)
	c.write(1, podWithStatuses("p", "1", app(retrying(false, 1, 1, -1, -0.5)), worker(done)))
	assert.Equal(t, []any{"Completed", verdictFailing, at(1)}, c.status("p"))
	assert.Nil(t, c.clusterAt("p"))

	c.release(12)

	assert.Equal(t, []any{"Completed", verdictOK, at(12)}, c.status("p"))
	assert.Equal(t, at(0.5), c.clusterAt("p"))
}

// A row whose body does not read is still released, on its stored reason.
func TestAHoldOnADamagedBodyIsReleasedOnItsReason(t *testing.T) {
	t.Parallel()

	for name, raw := range map[string][]byte{"not compressed": {0}, "not a body": mustCompress(t, "[]")} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := heldLoop(t)
			_, err := db(t, c.s).ExecContext(context.Background(), `UPDATE objects SET raw_json = ? WHERE uid = 'looping'`, raw)
			require.NoError(t, err)

			c.release(11)

			assert.Equal(t, []any{"NotReady", verdictPending, at(11)}, c.status("looping"))
			assert.Nil(t, c.clusterAt("looping"))
		})
	}
}

// The cluster's time a damaged body loses on release is a change a watch reads, though the
// verdict stays.
func TestADamagedBodysReleaseThatKeepsItsVerdictMovesItsStamp(t *testing.T) {
	t.Parallel()

	c := newLoopClock(t)
	crashed := terminated("Error", 1, 1)
	crashed["state"].(map[string]any)["terminated"].(map[string]any)["finishedAt"] = kubeTime(0.5)
	c.write(1, podWithStatuses("p", "1", app(retrying(false, 1, 1, -1, -0.5)), worker(crashed)))
	require.Equal(t, verdictFailing, c.status("p")[1])
	require.NotNil(t, c.clusterAt("p"))
	seq := writeSeq(t, c.s, "p")
	_, err := db(t, c.s).ExecContext(context.Background(), `UPDATE objects SET raw_json = ? WHERE uid = 'p'`, []byte{0})
	require.NoError(t, err)

	c.release(11)

	assert.Equal(t, verdictFailing, c.status("p")[1])
	assert.Nil(t, c.clusterAt("p"))
	assert.NotEqual(t, seq, writeSeq(t, c.s, "p"))
}

func mustCompress(t *testing.T, body string) []byte {
	t.Helper()
	raw, err := compressRaw([]byte(body))
	require.NoError(t, err)
	return raw
}

func TestAFinishedOrDeletedPodIsNotHeld(t *testing.T) {
	t.Parallel()

	retried := func(uid string, change func(u *unstructured.Unstructured)) *unstructured.Unstructured {
		u := podWithStatuses(uid, "2", app(retrying(false, 1, 1, -1, -0.5)))
		change(u)
		return u
	}
	c := newLoopClock(t)
	for _, uid := range []string{"succeeded", "failed", "deleted"} {
		c.write(0, podWithStatuses(uid, "1", app(waiting("CrashLoopBackOff", 1, "Error", int64(1)))))
	}
	c.write(1, retried("succeeded", func(u *unstructured.Unstructured) {
		_ = unstructured.SetNestedField(u.Object, "Succeeded", "status", "phase")
	}))
	c.write(1, retried("failed", func(u *unstructured.Unstructured) {
		_ = unstructured.SetNestedField(u.Object, "Failed", "status", "phase")
	}))
	c.write(1, retried("deleted", func(u *unstructured.Unstructured) {
		_ = unstructured.SetNestedField(u.Object, "2026-01-01T00:00:00Z", "metadata", "deletionTimestamp")
	}))
	// A pod deleted off a lost node reads Unknown, and its containers' states are stale.
	lost := podWithStatuses("lost", "1", app(inBackOff(1, -1, -0.5)))
	_ = unstructured.SetNestedField(lost.Object, "2026-01-01T00:00:00Z", "metadata", "deletionTimestamp")
	_ = unstructured.SetNestedField(lost.Object, "NodeLost", "status", "reason")
	c.write(1, lost)

	assert.Equal(t, [][]any{
		{"deleted", "Terminating", verdictPending, nil},
		{"failed", "Failed", verdictFailing, nil},
		{"lost", "Unknown", verdictPending, nil},
		{"succeeded", "Succeeded", verdictOK, nil},
	}, rowsOf(t, c.s, `SELECT uid, status_reason, status_verdict, status_held_until FROM objects ORDER BY uid`))
	assert.NotNil(t, c.clusterAt("lost"), "the deletion's time")
	assert.Nil(t, c.loopLeftAt("lost"), "no loop is remembered")
}

// heldLoop is a store holding pod "looping" NotReady, "unprobed" Running and "crashing" in its
// back-off, each since loopStart, with their retries begun a minute later.
func heldLoop(t *testing.T) *loopClock {
	c := newLoopClock(t)
	for _, uid := range []string{"looping", "unprobed", "crashing"} {
		c.write(0, podWithStatuses(uid, "1", app(inBackOff(1, -1, -0.5))))
	}
	c.write(1, podWithStatuses("looping", "2", app(retrying(false, 1, 1, -1, -0.5))))
	c.write(1, readyPod(podWithStatuses("unprobed", "2", app(retrying(true, 1, 1, -1, -0.5)))))
	return c
}

// loopLeftAt is uid's stored status_loop_left_at, nil for NULL.
func (c *loopClock) loopLeftAt(uid string) any {
	c.t.Helper()
	return rowsOf(c.t, c.s, `SELECT status_loop_left_at FROM objects WHERE uid = ?`, uid)[0][0]
}

func TestTheJanitorEndsAHoldByTimeAlone(t *testing.T) {
	t.Parallel()

	c := heldLoop(t)
	c.release(10.99)
	assert.Equal(t, []any{"NotReady", verdictFailing, loopStart}, c.status("looping"))

	seq := writeSeq(t, c.s, "looping")
	sub, err := c.s.ListenForChanges(podsKey)
	require.NoError(t, err)
	defer sub.Close()
	c.release(11)

	assert.Equal(t, []any{"NotReady", verdictPending, at(11)}, c.status("looping"))
	assert.Equal(t, []any{"Running", verdictOK, at(11)}, c.status("unprobed"))
	assert.Equal(t, []any{"CrashLoopBackOff", verdictFailing, loopStart}, c.status("crashing"))
	assert.Greater(t, writeSeq(t, c.s, "looping"), seq, "a watch past the row reads it again")
	assert.Equal(t, podsKey, recvKey(t, sub))
	assert.Equal(t, at(11), c.loopLeftAt("looping"))
	assert.Nil(t, c.heldUntil("looping"))
	assert.Nil(t, c.loopLeftAt("crashing"), "a back-off is not released")
}

// A loop seen more than the span after the last one ended is a new one, as KubeQuery's
// crash_loop_onsets counts it.
func TestALoopSeenLaterStartsANewFirstSight(t *testing.T) {
	t.Parallel()

	c := newLoopClock(t)
	c.write(0, podWithStatuses("p", "1", app(inBackOff(1, -1, -0.5))))
	c.write(1, readyPod(podWithStatuses("p", "2", app(retrying(true, 1, 1, -1, -0.5)))))
	c.release(11)

	c.write(21.5, podWithStatuses("p", "3", app(inBackOff(2, 20.5, 21))))
	assert.Equal(t, []any{"CrashLoopBackOff", verdictFailing, at(21.5)}, c.status("p"))
	c.write(22, readyPod(podWithStatuses("p", "4", app(retrying(true, 2, 22, 20.5, 21)))))
	assert.Equal(t, []any{"Running", verdictFailing, at(21.5)}, c.status("p"), "the new loop's first sight")
}

// A loop is remembered for the span past its hold's end, whenever the janitor gets to it: an
// app closed through the hold releases it late.
func TestALoopSeenAfterALateReleaseStartsANewFirstSight(t *testing.T) {
	t.Parallel()

	c := newLoopClock(t)
	c.write(0, podWithStatuses("p", "1", app(inBackOff(1, -1, -0.5))))
	c.write(1, readyPod(podWithStatuses("p", "2", app(retrying(true, 1, 1, -1, -0.5)))))
	c.release(25)
	assert.Equal(t, at(11), c.loopLeftAt("p"), "the hold's end")

	c.write(25.5, podWithStatuses("p", "3", app(inBackOff(9, 24, 25))))
	assert.Equal(t, []any{"CrashLoopBackOff", verdictFailing, at(25.5)}, c.status("p"))
}

// A write that finds its pod's hold ended releases it first, so the write reads the same
// whether or not the janitor got there before it.
func TestAWriteEndsAnEndedHoldAsTheJanitorWould(t *testing.T) {
	t.Parallel()

	c := newLoopClock(t)
	for _, uid := range []string{"soon", "late"} {
		c.write(0, podWithStatuses(uid, "1", app(inBackOff(1, -1, -0.5))))
		c.write(1, readyPod(podWithStatuses(uid, "2", app(retrying(true, 1, 1, -1, -0.5)))))
	}

	c.write(15, podWithStatuses("soon", "3", app(inBackOff(2, 1, 14.5))))
	c.write(25.5, podWithStatuses("late", "3", app(inBackOff(9, 24, 25))))

	assert.Equal(t, []any{"CrashLoopBackOff", verdictFailing, loopStart}, c.status("soon"), "inside the span")
	assert.Equal(t, []any{"CrashLoopBackOff", verdictFailing, at(25.5)}, c.status("late"), "past it")
}

// A relist that brings back a held pod's body unchanged past its deadline releases it, as a
// changed body would.
func TestAnUnchangedWriteEndsAnEndedHold(t *testing.T) {
	t.Parallel()

	c := heldLoop(t)
	c.write(12, readyPod(podWithStatuses("unprobed", "2", app(retrying(true, 1, 1, -1, -0.5)))))

	assert.Equal(t, []any{"Running", verdictOK, at(12)}, c.status("unprobed"))
	assert.Nil(t, c.heldUntil("unprobed"))
}

// A release on a write leaves the hold the body gives, whether or not the body changed: a
// kubelet clock ahead of the cache's caps a hold short of the one a later write reads.
func TestAWriteThatEndsAHoldHoldsWhatItsBodyGives(t *testing.T) {
	t.Parallel()

	ahead := func(rv string) *unstructured.Unstructured {
		return readyPod(podWithStatuses("p", rv, app(retrying(true, 1, 5, 4, 4.5))))
	}
	// The kubelet's clock runs five minutes ahead, so the hold is capped at minute 10. Its
	// body still warrants one at minute 11, whoever ends it.
	rowAt11 := func(janitorFirst bool, rv string) []any {
		c := newLoopClock(t)
		c.write(0, ahead("1"))
		if janitorFirst {
			c.release(10)
		}
		c.write(11, ahead(rv))
		return append(c.status("p"), c.heldUntil("p"), c.loopLeftAt("p"))
	}

	want := []any{"Running", verdictFailing, loopStart, at(15), nil}
	assert.Equal(t, want, rowAt11(false, "1"), "an unchanged body")
	assert.Equal(t, want, rowAt11(false, "2"), "a changed body")
	assert.Equal(t, want, rowAt11(true, "1"), "an unchanged body the janitor released")
}

// A point read that fails fails the write.
func TestAWriteThatCannotReadItsHoldFails(t *testing.T) {
	t.Parallel()

	c := heldLoop(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := releaseEndedHold(ctx, openFileOf(t, c.s).set.Stmts(), "looping", writeStamp{wall: at(12)})

	assert.ErrorIs(t, err, context.Canceled)
}

// A write whose release fails fails, and the next write of the pod tries again.
func TestAWriteThatCannotEndAnEndedHoldFails(t *testing.T) {
	t.Parallel()

	c := heldLoop(t)
	c.now = at(12)
	failWrites(t, c.s, "objects", "UPDATE")

	err := c.s.ApplyChange(context.Background(), podKind, watch.Modified,
		podWithStatuses("looping", "3", app(inBackOff(2, 1, 11.5))))

	assert.Error(t, err)
}

// Holds that ended while the app was closed are released a batch to a transaction, so the
// writer is free between two.
func TestEndedHoldsAreReleasedABatchPerTransaction(t *testing.T) {
	t.Parallel()

	c := heldLoop(t)
	f := openFileOf(t, c.s)
	f.holdBatch = 1
	batches := 0
	f.afterBatch = func(time.Duration) { batches++ }

	c.release(11)

	assert.Equal(t, 3, batches, "one per hold, and the one that finds none")
	assert.Equal(t, []any{"NotReady", verdictPending, at(11)}, c.status("looping"))
	assert.Equal(t, []any{"Running", verdictOK, at(11)}, c.status("unprobed"))
	assert.NotEqual(t, writeSeq(t, c.s, "looping"), writeSeq(t, c.s, "unprobed"))
}

// A release is a guess: a kubelet clock behind the cache's ends a hold early. A loop seen again
// within the span of the release is the same loop, first seen when it was.
func TestALoopSeenAgainAfterAReleaseKeepsItsFirstSight(t *testing.T) {
	t.Parallel()

	c := newLoopClock(t)
	c.write(0, podWithStatuses("p", "1", app(inBackOff(1, -1, -0.5))))
	c.write(1, readyPod(podWithStatuses("p", "2", app(retrying(true, 1, 1, -1, -0.5)))))
	c.release(11)
	require.Equal(t, []any{"Running", verdictOK, at(11)}, c.status("p"))

	c.write(15, podWithStatuses("p", "3", app(inBackOff(2, 1, 14.5))))
	assert.Equal(t, []any{"CrashLoopBackOff", verdictFailing, loopStart}, c.status("p"))
	assert.Nil(t, c.loopLeftAt("p"), "back in the loop")
}

// Between a crash and its back-off a pod can read its last state alone, here Completed: ok, and
// no loop.
func TestALoopSeenAgainAfterAWriteThatShowedNoneKeepsItsFirstSight(t *testing.T) {
	t.Parallel()

	c := newLoopClock(t)
	c.write(0, podWithStatuses("p", "1", app(inBackOff(1, -1, -0.5))))
	c.write(1, podWithStatuses("p", "2", app(retrying(false, 1, 1, -1, -0.5))))
	c.write(2, podWithStatuses("p", "3", app(lastRan(terminated("Completed", 0, 1), -1, -0.5))))
	require.Equal(t, []any{"Completed", verdictOK, at(2)}, c.status("p"))
	assert.Equal(t, at(2), c.loopLeftAt("p"))

	c.write(2.1, podWithStatuses("p", "4", app(inBackOff(2, 1, 2))))
	assert.Equal(t, []any{"CrashLoopBackOff", verdictFailing, loopStart}, c.status("p"))
}

// A release reports what failed, and the janitor logs it and tries again on its next pass.
func TestAReleaseThatCannotRunFails(t *testing.T) {
	t.Parallel()

	breaks := map[string]func(t *testing.T, s *Store){
		"the earliest hold":  func(t *testing.T, s *Store) { dropTable(t, s, "objects") },
		"the write position": func(t *testing.T, s *Store) { dropTable(t, s, "cluster_seq") },
		"the release":        func(t *testing.T, s *Store) { failWrites(t, s, "objects", "UPDATE") },
	}
	for name, breakIt := range breaks {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := heldLoop(t)
			c.now = at(11)
			f := openFileOf(t, c.s)
			logs := captureWarnings(f)
			breakIt(t, c.s)

			assert.Error(t, releaseCrashLoopHolds(context.Background(), f, at(11)))
			_, err := endHolds(context.Background(), f, at(11))
			assert.Error(t, err)

			assert.Nil(t, holdTimer(context.Background(), f), "a failed release waits for the next pass")
			assert.Contains(t, logs.String(), "kubestore: crash loop release failed")
		})
	}
}

// The hold ends when the kubelet starts its back-off over, which is also where KubeQuery's
// crash_loop_onsets ends a loop.
func TestTheHoldEndsWhereACrashLoopOnsetDoes(t *testing.T) {
	t.Parallel()

	assert.Contains(t, queryViews, ">= "+strconv.FormatInt(backOffResetAfter.Milliseconds(), 10)+")")
}
