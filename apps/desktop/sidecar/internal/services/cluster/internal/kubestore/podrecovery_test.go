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
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
)

// at is a time on 2026-12-07 as RFC 3339, "10:05:00" → "2026-12-07T10:05:00Z".
func at(clock string) string { return "2026-12-07T" + clock + "Z" }

// msAt is at in unix milliseconds.
func msAt(t testing.TB, clock string) int64 { return ms(t, at(clock)) }

// webPod is pod web-7d9f at resourceVersion rv, its containers' specs and statuses as JSON,
// Ready when ready.
func webPod(t testing.TB, rv string, ready bool, specs, statuses string) *unstructured.Unstructured {
	t.Helper()
	return jsonBody(t, fmt.Sprintf(`{"apiVersion":"v1","kind":"Pod","metadata":{"uid":"p","name":"web-7d9f",
		"namespace":"shop","resourceVersion":%q},"spec":{"containers":[%s]},"status":{"phase":"Running",
		"conditions":[{"type":"Ready","status":"%s"}],"containerStatuses":[%s]}}`,
		rv, specs, map[bool]string{true: "True", false: "False"}[ready], statuses))
}

// api is container api's spec, with a readiness probe when probed.
func api(probed bool) string {
	if probed {
		return `{"name":"api","readinessProbe":{"httpGet":{"path":"/healthz","port":8080}}}`
	}
	return `{"name":"api"}`
}

// lastRun is a container's last run, which ended at ended.
func lastRun(ended string) string {
	return `"lastState":{"terminated":{"reason":"Error","exitCode":1,"finishedAt":"` + at(ended) + `"}}`
}

// lastRunOf is a container's last run, which started at started and ended at ended.
func lastRunOf(started, ended string) string {
	return `"lastState":{"terminated":{"reason":"Error","exitCode":1,"startedAt":"` + at(started) + `","finishedAt":"` + at(ended) + `"}}`
}

// waitingOut is container name waiting out a back-off after a run that ended at ended.
func waitingOut(name, ended string) string {
	return `{"name":"` + name + `","ready":false,"state":{"waiting":{"reason":"CrashLoopBackOff"}},` + lastRun(ended) + `}`
}

// crashed is container name terminated at ended.
func crashed(name, ended string) string {
	return `{"name":"` + name + `","ready":false,"state":{"terminated":{"reason":"Error","exitCode":1,
		"finishedAt":"` + at(ended) + `"}},` + lastRun(ended) + `}`
}

// retrying is container name running since started after a run that ended at ended.
func retrying(name, started, ended string, ready bool) string {
	return fmt.Sprintf(`{"name":%q,"ready":%t,"state":{"running":{"startedAt":%q}},%s}`, name, ready, at(started), lastRun(ended))
}

// runningSince is the state of a container running since started.
func runningSince(started string) string {
	return `"state":{"running":{"startedAt":"` + at(started) + `"}}`
}

// statusRow is pod p's status_label, status_verdict, status_first_seen_at and
// status_expires_at, nil for NULL.
func statusRow(t *testing.T, s *Store) []any {
	t.Helper()
	rows := rowsOf(t, s, `SELECT status_label, status_verdict, status_first_seen_at, status_expires_at FROM objects WHERE uid = 'p'`)
	require.Len(t, rows, 1)
	return rows[0]
}

// containerRows is pod p's containers rows as name, status_label and status_expires_at, in
// key order, nil for NULL.
func containerRows(t *testing.T, s *Store) [][]any {
	t.Helper()
	return rowsOf(t, s, `SELECT name, status_label, status_expires_at FROM containers WHERE pod_uid = 'p' ORDER BY is_init DESC, position`)
}

// crashLoopRetries is pod p's containers rows' is_crash_loop_retry, in key order.
func crashLoopRetries(t *testing.T, s *Store) [][]any {
	t.Helper()
	return rowsOf(t, s, `SELECT is_crash_loop_retry FROM containers WHERE pod_uid = 'p' ORDER BY is_init DESC, position`)
}

// clockedStore is a test store whose file reads the clock now returns.
func clockedStore(t *testing.T) (*Store, *file, *atomic.Int64) {
	t.Helper()
	s := newTestStore(t)
	f := openFileOf(t, s)
	var now atomic.Int64
	f.now = now.Load
	return s, f, &now
}

// rereadAt runs the janitor's reread at clock.
func rereadAt(t *testing.T, f *file, now *atomic.Int64, clock string) {
	t.Helper()
	now.Store(msAt(t, clock))
	_, err := rereadExpiredStatuses(context.Background(), f, now.Load())
	require.NoError(t, err)
}

// writeAt writes a pod body at clock.
func writeAt(t *testing.T, s *Store, now *atomic.Int64, clock string, u *unstructured.Unstructured) {
	t.Helper()
	now.Store(msAt(t, clock))
	require.NoError(t, s.ApplyChange(context.Background(), podKind, watch.Modified, u))
}

// web-7d9f's api crashes five seconds into each retry: its verdict stays failing, and its
// first sight with it, through every retry.
func TestACrashLoopsRetriesKeepItFailing(t *testing.T) {
	t.Parallel()

	s, _, now := clockedStore(t)
	steps := []struct {
		clock, label, status string
	}{
		{"10:00:00", "CrashLoopBackOff", waitingOut("api", "09:59:55")},
		{"10:05:00", recoveringStarting, retrying("api", "10:05:00", "09:59:55", true)},
		{"10:05:05", "Error", crashed("api", "10:05:05")},
		{"10:05:06", "CrashLoopBackOff", waitingOut("api", "10:05:05")},
	}
	for i, step := range steps {
		writeAt(t, s, now, step.clock, webPod(t, fmt.Sprint(i), false, api(false), step.status))
		row := statusRow(t, s)
		assert.Equal(t, []any{step.label, verdictFailing, msAt(t, "10:00:00")}, row[:3], step.clock)
	}
}

// With no probe, a retry is proven after a minute, reads Recovering · Running for ten
// minutes, then Running: the janitor's rereads get it there with no update from Kubernetes.
// A reread writes no history, and moves the write position so a watch reads it.
func TestARetryWithNoProbeRecoversWithNoUpdate(t *testing.T) {
	t.Parallel()

	s, f, now := clockedStore(t)
	writeAt(t, s, now, "10:00:00", webPod(t, "1", false, api(false), waitingOut("api", "09:59:55")))
	writeAt(t, s, now, "10:05:00", webPod(t, "2", true, api(false), retrying("api", "10:05:00", "09:59:55", true)))
	assert.Equal(t, []any{recoveringStarting, verdictFailing, msAt(t, "10:00:00"), msAt(t, "10:06:00")}, statusRow(t, s))

	history := rowsOf(t, s, `SELECT (SELECT count(*) FROM phase_history) + (SELECT count(*) FROM condition_history)
		+ (SELECT count(*) FROM container_status_history)`)
	seq := rowsOf(t, s, `SELECT write_seq FROM objects WHERE uid = 'p'`)

	rereadAt(t, f, now, "10:05:59")
	assert.Equal(t, recoveringStarting, statusRow(t, s)[0], "not yet expired")

	rereadAt(t, f, now, "10:06:00")
	assert.Equal(t, []any{recoveringRunning, verdictPending, msAt(t, "10:06:00"), msAt(t, "10:16:00")}, statusRow(t, s))
	assert.Equal(t, [][]any{{msAt(t, "10:05:00")}}, rowsOf(t, s, `SELECT status_cluster_at FROM objects WHERE uid = 'p'`))
	assert.NotEqual(t, seq, rowsOf(t, s, `SELECT write_seq FROM objects WHERE uid = 'p'`))

	rereadAt(t, f, now, "10:16:00")
	assert.Equal(t, []any{"Running", verdictOK, msAt(t, "10:16:00"), nil}, statusRow(t, s))
	assert.Equal(t, history, rowsOf(t, s, `SELECT (SELECT count(*) FROM phase_history) + (SELECT count(*) FROM condition_history)
		+ (SELECT count(*) FROM container_status_history)`), "a reread writes no history")

	// A later update showing the same retry keeps the ordinary status.
	writeAt(t, s, now, "10:20:00", webPod(t, "3", true, api(false), retrying("api", "10:05:00", "09:59:55", true)))
	assert.Equal(t, []any{"Running", verdictOK, msAt(t, "10:16:00"), nil}, statusRow(t, s))
}

// With a probe, a retry is proven when its probe passes, and the ten minutes count from the
// row's first sight of Recovering · Running: a later write that still reads it keeps its time.
func TestARetryWithAProbeIsProvenByItsProbe(t *testing.T) {
	t.Parallel()

	s, f, now := clockedStore(t)
	writeAt(t, s, now, "10:00:00", webPod(t, "1", false, api(true), waitingOut("api", "09:59:55")))
	writeAt(t, s, now, "10:05:00", webPod(t, "2", false, api(true), retrying("api", "10:05:00", "09:59:55", false)))
	assert.Equal(t, []any{recoveringStarting, verdictFailing, msAt(t, "10:00:00"), msAt(t, "10:15:00")}, statusRow(t, s))

	writeAt(t, s, now, "10:05:20", webPod(t, "3", true, api(true), retrying("api", "10:05:00", "09:59:55", true)))
	assert.Equal(t, []any{recoveringRunning, verdictPending, msAt(t, "10:05:20"), msAt(t, "10:15:20")}, statusRow(t, s))

	writeAt(t, s, now, "10:10:00", webPod(t, "4", true, api(true), retrying("api", "10:05:00", "09:59:55", true)))
	assert.Equal(t, msAt(t, "10:15:20"), statusRow(t, s)[3], "a write that still reads it keeps its time")

	rereadAt(t, f, now, "10:15:20")
	assert.Equal(t, []any{"Running", verdictOK, msAt(t, "10:15:20"), nil}, statusRow(t, s))
}

// Readiness lost during Recovering · Running sends the row back to Recovering · Starting, and
// the ten minutes start again when the container is next ready.
func TestReadinessLostSendsARetryBackToStarting(t *testing.T) {
	t.Parallel()

	s, _, now := clockedStore(t)
	writeAt(t, s, now, "10:00:00", webPod(t, "1", false, api(true), waitingOut("api", "09:59:55")))
	writeAt(t, s, now, "10:05:20", webPod(t, "2", true, api(true), retrying("api", "10:05:00", "09:59:55", true)))
	writeAt(t, s, now, "10:07:00", webPod(t, "3", false, api(true), retrying("api", "10:05:00", "09:59:55", false)))
	assert.Equal(t, []any{recoveringStarting, verdictFailing, msAt(t, "10:07:00"), msAt(t, "10:15:00")}, statusRow(t, s))

	writeAt(t, s, now, "10:08:00", webPod(t, "4", true, api(true), retrying("api", "10:05:00", "09:59:55", true)))
	assert.Equal(t, []any{recoveringRunning, verdictPending, msAt(t, "10:08:00"), msAt(t, "10:18:00")}, statusRow(t, s))
}

// A probed retry that never becomes ready and never crashes takes its ordinary status ten
// minutes after it started, and keeps it.
func TestARetryNeverReadyTakesItsOrdinaryStatus(t *testing.T) {
	t.Parallel()

	s, f, now := clockedStore(t)
	writeAt(t, s, now, "10:00:00", webPod(t, "1", false, api(true), waitingOut("api", "09:59:55")))
	writeAt(t, s, now, "10:05:00", webPod(t, "2", false, api(true), retrying("api", "10:05:00", "09:59:55", false)))

	rereadAt(t, f, now, "10:15:00")
	assert.Equal(t, []any{"NotReady", verdictPending, msAt(t, "10:15:00"), nil}, statusRow(t, s))

	writeAt(t, s, now, "10:16:00", webPod(t, "3", false, api(true), retrying("api", "10:05:00", "09:59:55", false)))
	assert.Equal(t, []any{"NotReady", verdictPending, msAt(t, "10:15:00"), nil}, statusRow(t, s))
}

// An init container follows the rule of a container with no probe, behind `Init:`.
func TestAnInitContainersRetryRecoversBehindItsPrefix(t *testing.T) {
	t.Parallel()

	s, f, now := clockedStore(t)
	initPod := func(rv, status string) *unstructured.Unstructured {
		return jsonBody(t, `{"apiVersion":"v1","kind":"Pod","metadata":{"uid":"p","name":"web-7d9f","namespace":"shop",
			"resourceVersion":"`+rv+`"},"spec":{"initContainers":[{"name":"migrate"}],"containers":[{"name":"api"}]},
			"status":{"phase":"Pending","initContainerStatuses":[`+status+`],
			"containerStatuses":[{"name":"api","state":{"waiting":{"reason":"PodInitializing"}}}]}}`)
	}
	writeAt(t, s, now, "10:00:00", initPod("1", waitingOut("migrate", "09:59:55")))
	assert.Equal(t, "Init:CrashLoopBackOff", statusRow(t, s)[0])

	writeAt(t, s, now, "10:05:00", initPod("2", retrying("migrate", "10:05:00", "09:59:55", false)))
	assert.Equal(t, []any{"Init:" + recoveringStarting, verdictFailing, msAt(t, "10:00:00"), msAt(t, "10:06:00")}, statusRow(t, s))
	assert.Equal(t, [][]any{{"migrate", recoveringStarting, msAt(t, "10:06:00")}, {"api", "PodInitializing", nil}}, containerRows(t, s),
		"the container's own row has no prefix")

	rereadAt(t, f, now, "10:06:00")
	assert.Equal(t, []any{"Init:" + recoveringRunning, verdictPending, msAt(t, "10:06:00"), msAt(t, "10:16:00")}, statusRow(t, s))

	rereadAt(t, f, now, "10:16:00")
	assert.Equal(t, []any{"Init:0/1", verdictPending, msAt(t, "10:06:00"), nil}, statusRow(t, s))
	assert.Equal(t, [][]any{{"migrate", "Running", nil}, {"api", "PodInitializing", nil}}, containerRows(t, s))
}

// A start on a kubelet clock two hours ahead counts from the write, and a reread does not push
// the expiry later: the pod is proven a minute after the cache first saw it start.
func TestAKubeletClockRunningAheadHoldsNoPod(t *testing.T) {
	t.Parallel()

	s, f, now := clockedStore(t)
	writeAt(t, s, now, "10:00:00", webPod(t, "1", false, api(false), waitingOut("api", "11:59:55")))
	writeAt(t, s, now, "10:05:00", webPod(t, "2", true, api(false), retrying("api", "12:05:00", "11:59:55", true)))
	assert.Equal(t, msAt(t, "10:06:00"), statusRow(t, s)[3])

	writeAt(t, s, now, "10:05:30", webPod(t, "3", true, api(false), retrying("api", "12:05:00", "11:59:55", true)))
	assert.Equal(t, msAt(t, "10:06:00"), statusRow(t, s)[3], "a later write keeps the earlier expiry")

	rereadAt(t, f, now, "10:06:00")
	assert.Equal(t, []any{recoveringRunning, verdictPending, msAt(t, "10:06:00"), msAt(t, "10:16:00")}, statusRow(t, s))

	// The run the row has read through is not read again, though its start is still ahead.
	rereadAt(t, f, now, "10:16:00")
	writeAt(t, s, now, "10:20:00", webPod(t, "4", true, api(false), retrying("api", "12:05:00", "11:59:55", true)))
	assert.Equal(t, []any{"Running", verdictOK, msAt(t, "10:16:00"), nil}, statusRow(t, s))
}

// A start a kubelet's clock puts thirty seconds ahead counts from the write, and the cache's
// clock passing it does not move the deadline: the retry is proven when the row said.
func TestACacheClockCatchingUpKeepsTheDeadline(t *testing.T) {
	t.Parallel()

	s, f, now := clockedStore(t)
	writeAt(t, s, now, "10:00:00", webPod(t, "1", true, api(false), retrying("api", "10:00:30", "09:59:55", true)))
	assert.Equal(t, []any{recoveringStarting, verdictFailing, msAt(t, "10:00:00"), msAt(t, "10:01:00")}, statusRow(t, s))

	rereadAt(t, f, now, "10:01:00")
	assert.Equal(t, []any{recoveringRunning, verdictPending, msAt(t, "10:01:00"), msAt(t, "10:11:00")}, statusRow(t, s))
}

// A probed retry whose recovery has ended reads its ordinary status when its probe then
// fails, though its start is still ahead of the cache's clock: readiness does not reopen it.
func TestReadinessLostAfterRecoveryReadsNotReady(t *testing.T) {
	t.Parallel()

	s, f, now := clockedStore(t)
	writeAt(t, s, now, "10:00:00", webPod(t, "1", true, api(true), retrying("api", "12:00:00", "11:59:55", true)))
	assert.Equal(t, []any{recoveringRunning, verdictPending, msAt(t, "10:00:00"), msAt(t, "10:10:00")}, statusRow(t, s))

	rereadAt(t, f, now, "10:10:00")
	require.Equal(t, [][]any{{"api", "Running", nil}}, containerRows(t, s))

	writeAt(t, s, now, "10:12:00", webPod(t, "2", false, api(true), retrying("api", "12:00:00", "11:59:55", false)))
	assert.Equal(t, [][]any{{"api", "NotReady", nil}}, containerRows(t, s))
	assert.Equal(t, []any{"NotReady", verdictPending, msAt(t, "10:12:00"), nil}, statusRow(t, s))
}

// A write that lands after a deadline reads what the janitor's reread at the deadline, then
// the write, would: a kubelet clock running ahead included, and readiness flipping either way.
func TestAWriteAfterADeadlineReadsAsTheRereadWould(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name          string
		probed        bool
		before, after bool // ready before and after the deadline
		started       string
		deadline      string
		write         string // a second past the deadline
		wantContainer []any
	}{
		{"a probed retry losing readiness", true, true, false, "10:02:00", "10:10:00", "10:10:01", []any{"api", "NotReady", nil}},
		{"a probed retry gaining readiness", true, false, true, "10:02:00", "10:10:00", "10:10:01", []any{"api", "Running", nil}},
		{"a retry with no probe", false, true, true, "10:00:00", "10:01:00", "10:01:01", []any{"api", recoveringRunning, msAt(t, "10:11:00")}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var got [][][]any
			for _, reread := range []bool{true, false} {
				s, f, now := clockedStore(t)
				writeAt(t, s, now, "10:00:00", webPod(t, "1", tt.before, api(tt.probed), retrying("api", tt.started, "09:59:55", tt.before)))
				if reread {
					rereadAt(t, f, now, tt.deadline)
				}
				writeAt(t, s, now, tt.write, webPod(t, "2", tt.after, api(tt.probed), retrying("api", tt.started, "09:59:55", tt.after)))
				got = append(got, containerRows(t, s))
			}
			assert.Equal(t, [][]any{tt.wantContainer}, got[0], "the reread first")
			assert.Equal(t, got[0], got[1], "the write first")
		})
	}
}

// A start the kubelet reports after the cache first saw the run is a retry like any other:
// the row read before it had nothing to time.
func TestAStartSeenLateIsARetry(t *testing.T) {
	t.Parallel()

	s, _, now := clockedStore(t)
	instance := func(rv, state string) *unstructured.Unstructured {
		return webPod(t, rv, true, api(false), `{"name":"api","ready":true,"restartCount":1,"containerID":"containerd://a",`+state+`}`)
	}
	writeAt(t, s, now, "10:00:00", instance("1", `"state":{"running":{}}`))
	require.Equal(t, [][]any{{"api", "Running", nil}}, containerRows(t, s))

	writeAt(t, s, now, "10:00:05", instance("2", `"state":{"running":{"startedAt":"`+at("10:00:00")+`"}},`+lastRun("09:59:59")))
	assert.Equal(t, [][]any{{"api", recoveringStarting, msAt(t, "10:01:00")}}, containerRows(t, s), "counted from the kubelet's start")
	assert.Equal(t, [][]any{{msAt(t, "10:00:05")}}, rowsOf(t, s, `SELECT retry_first_seen_at FROM containers`),
		"the row keeps the cache's own time")
	assert.Equal(t, verdictFailing, statusRow(t, s)[1])
}

// A retry that started settledAfter ago reads its ordinary status without the rows it replaces,
// and its row keeps no retry time.
func TestASettledRetryReadsNoStoredRows(t *testing.T) {
	t.Parallel()

	s, _, now := clockedStore(t)
	writeAt(t, s, now, "10:00:00", webPod(t, "1", true, api(false), retrying("api", "10:00:00", "09:59:55", true)))
	require.Equal(t, [][]any{{msAt(t, "10:00:00")}}, rowsOf(t, s, `SELECT retry_first_seen_at FROM containers`))

	writeAt(t, s, now, "10:20:00", webPod(t, "2", true, api(false), retrying("api", "10:00:00", "09:59:55", true)))
	assert.Equal(t, [][]any{{"Running", nil, nil}}, rowsOf(t, s, `SELECT status_label, status_expires_at, retry_first_seen_at FROM containers`))
	assert.False(t, readPod(webPod(t, "3", true, api(false), retrying("api", "10:00:00", "09:59:55", true)).Object, nil).recovering(msAt(t, "10:20:00")))
	assert.True(t, readPod(webPod(t, "3", true, api(false), retrying("api", "10:00:00", "09:59:55", true)).Object, nil).recovering(msAt(t, "10:19:59")))
}

// The worst container wins: one failing for its own reason over a recovering one, and among
// recovering containers Starting over Running. The row expires when its first container's
// status does, whichever decides it.
func TestTheWorstContainerWins(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		specs, statuses string
		label           string
		expires         any
	}{
		"an image pull failing beside a retry": {
			api(false) + `,{"name":"sidecar"}`,
			retrying("api", "10:05:00", "09:59:55", true) + `,{"name":"sidecar","state":{"waiting":{"reason":"ImagePullBackOff"}}}`,
			"ImagePullBackOff", msAt(t, "10:06:00"),
		},
		"a container being created beside a retry": {
			api(false) + `,{"name":"sidecar"}`,
			retrying("api", "10:05:00", "09:59:55", true) + `,{"name":"sidecar","state":{"waiting":{"reason":"ContainerCreating"}}}`,
			recoveringStarting, msAt(t, "10:06:00"),
		},
		"a retry starting beside one proven": {
			api(true) + `,{"name":"worker"},{"name":"cron"}`,
			retrying("api", "10:04:00", "10:03:00", true) + `,` + retrying("worker", "10:04:50", "10:04:00", true) + `,` +
				retrying("cron", "10:04:40", "10:04:00", true),
			recoveringStarting, msAt(t, "10:05:40"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, _, now := clockedStore(t)
			writeAt(t, s, now, "10:05:00", webPod(t, "1", true, c.specs, c.statuses))
			row := statusRow(t, s)
			assert.Equal(t, []any{c.label, c.expires}, []any{row[0], row[3]})
		})
	}
}

// A pod that is not coming back from a crash keeps its ordinary status, on a cache that first
// sees it now: a first start, a restart long ago that is ready, a pod being deleted or
// finished, and an init container that is not on a retry.
func TestAPodNotOnARetryKeepsItsOrdinaryStatus(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		body, label string
	}{
		"a first start": {`{"metadata":{"uid":"p"},"spec":{"containers":[{"name":"api"}]},"status":{"phase":"Running",
			"conditions":[{"type":"Ready","status":"True"}],"containerStatuses":[{"name":"api","ready":true,
			"state":{"running":{"startedAt":"` + at("10:00:00") + `"}}}]}}`, "Running"},
		"a restart months ago": {`{"metadata":{"uid":"p"},"spec":{"containers":[{"name":"api"}]},"status":{"phase":"Running",
			"conditions":[{"type":"Ready","status":"True"}],"containerStatuses":[{"name":"api","ready":true,"restartCount":1,
			"state":{"running":{"startedAt":"2026-03-02T08:00:00Z"}},"lastState":{"terminated":{"reason":"OOMKilled",
			"exitCode":137,"finishedAt":"2026-03-02T08:00:00Z"}}}]}}`, "Running"},
		"a probed restart ten minutes ago that is ready": {`{"metadata":{"uid":"p"},"spec":{"containers":[` + api(true) + `]},
			"status":{"phase":"Running","conditions":[{"type":"Ready","status":"True"}],"containerStatuses":[` +
			retrying("api", "09:55:00", "09:54:59", true) + `]}}`, "Running"},
		"being deleted": {`{"metadata":{"uid":"p","deletionTimestamp":"` + at("10:05:30") + `"},"spec":{"containers":[{"name":"api"}]},
			"status":{"phase":"Running","containerStatuses":[` + retrying("api", "10:05:00", "09:59:55", true) + `]}}`, "Terminating"},
		"finished": {`{"metadata":{"uid":"p"},"spec":{"containers":[{"name":"api"}]},"status":{"phase":"Succeeded",
			"containerStatuses":[` + retrying("api", "10:05:00", "09:59:55", true) + `]}}`, "Succeeded"},
		"an init container on its first run": {`{"metadata":{"uid":"p"},"spec":{"initContainers":[{"name":"migrate"}]},
			"status":{"phase":"Pending","initContainerStatuses":[{"name":"migrate","state":{"running":{"startedAt":"` + at("10:00:00") + `"}}}]}}`,
			"Init:0/1"},
		"an init container being created": {`{"metadata":{"uid":"p"},"spec":{"initContainers":[{"name":"migrate"}]},
			"status":{"phase":"Pending","initContainerStatuses":[{"name":"migrate","state":{"waiting":{"reason":"ContainerCreating"}}}]}}`,
			"Init:ContainerCreating"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, _, now := clockedStore(t)
			u := jsonBody(t, c.body)
			u.SetAPIVersion("v1")
			u.SetKind("Pod")
			u.SetName("web-7d9f")
			u.SetResourceVersion("1")
			writeAt(t, s, now, "10:05:00", u)
			row := statusRow(t, s)
			assert.Equal(t, []any{c.label, nil}, []any{row[0], row[3]})
		})
	}
}

// Two containers restart together, as after a node reboot: the one with no probe is proven
// after a minute, and the pod still reads Recovering · Starting for the probed one.
func TestARetryProvenLeavesAnotherStarting(t *testing.T) {
	t.Parallel()

	s, f, now := clockedStore(t)
	specs := api(false) + `,{"name":"worker","readinessProbe":{"httpGet":{"path":"/healthz","port":8080}}}`
	statuses := retrying("api", "10:05:00", "10:04:00", true) + `,` + retrying("worker", "10:05:00", "10:04:00", false)
	writeAt(t, s, now, "10:05:00", webPod(t, "1", false, specs, statuses))
	assert.Equal(t, []any{recoveringStarting, verdictFailing, msAt(t, "10:05:00"), msAt(t, "10:06:00")}, statusRow(t, s))

	rereadAt(t, f, now, "10:06:00")
	assert.Equal(t, []any{recoveringStarting, verdictFailing, msAt(t, "10:05:00"), msAt(t, "10:15:00")}, statusRow(t, s))
}

// Two containers restart together, and each resolves its retry against its own row: api has
// no probe and is proven a minute in; worker's probe passes at 10:08. The pod reads the worse
// of the two, and its row expires when the first of theirs does. A reread that changes a
// container alone still moves the pod's write position, since a reader of the pod sees its
// containers.
func TestTwoContainersRestartingTogetherRecoverEachOnItsOwn(t *testing.T) {
	t.Parallel()

	s, f, now := clockedStore(t)
	specs := api(false) + `,{"name":"worker","readinessProbe":{"httpGet":{"path":"/healthz","port":8080}}}`
	pod := func(rv string, workerReady bool) *unstructured.Unstructured {
		return webPod(t, rv, workerReady, specs,
			retrying("api", "10:05:00", "10:04:00", true)+`,`+retrying("worker", "10:05:00", "10:04:00", workerReady))
	}
	steps := []struct {
		clock       string
		write       *unstructured.Unstructured
		api, worker string
		pod         string
		expires     string
	}{
		{"10:05:00", pod("1", false), recoveringStarting, recoveringStarting, recoveringStarting, "10:06:00"},
		{"10:06:00", nil, recoveringRunning, recoveringStarting, recoveringStarting, "10:15:00"},
		{"10:08:00", pod("2", true), recoveringRunning, recoveringRunning, recoveringRunning, "10:16:00"},
		{"10:16:00", nil, "Running", recoveringRunning, recoveringRunning, "10:18:00"},
		{"10:18:00", nil, "Running", "Running", "Running", ""},
	}
	for _, step := range steps {
		seq := rowsOf(t, s, `SELECT write_seq FROM objects WHERE uid = 'p'`)
		if step.write != nil {
			writeAt(t, s, now, step.clock, step.write)
		} else {
			rereadAt(t, f, now, step.clock)
		}
		rows := containerRows(t, s)
		assert.Equal(t, []any{step.api, step.worker}, []any{rows[0][1], rows[1][1]}, step.clock)
		var expires any
		if step.expires != "" {
			expires = msAt(t, step.expires)
		}
		row := statusRow(t, s)
		assert.Equal(t, []any{step.pod, expires}, []any{row[0], row[3]}, step.clock)
		assert.Equal(t, expires, min64(rows[0][2], rows[1][2]), step.clock, "the pod's expiry is its first container's")
		assert.NotEqual(t, seq, rowsOf(t, s, `SELECT write_seq FROM objects WHERE uid = 'p'`), step.clock)
	}
}

// min64 is the smaller of two nullable times, nil when both are.
func min64(a, b any) any {
	switch {
	case a == nil:
		return b
	case b == nil:
		return a
	}
	return min(a.(int64), b.(int64))
}

// A native sidecar's retry reads on its own row, and does not decide its pod's status.
func TestANativeSidecarsRetryReadsOnItsOwnRow(t *testing.T) {
	t.Parallel()

	s, _, now := clockedStore(t)
	writeAt(t, s, now, "10:05:00", jsonBody(t, `{"apiVersion":"v1","kind":"Pod","metadata":{"uid":"p","name":"web-7d9f",
		"namespace":"shop","resourceVersion":"1"},"spec":{"initContainers":[{"name":"proxy","restartPolicy":"Always"}],
		"containers":[{"name":"api"}]},"status":{"phase":"Running","conditions":[{"type":"Ready","status":"True"},
		{"type":"Initialized","status":"True"}],"initContainerStatuses":[{"name":"proxy","started":true,"ready":true,
		"restartCount":1,"state":{"running":{"startedAt":"`+at("10:05:00")+`"}}}],
		"containerStatuses":[{"name":"api","ready":true,"state":{"running":{"startedAt":"`+at("09:00:00")+`"}}}]}}`))

	assert.Equal(t, [][]any{{"proxy", recoveringStarting, msAt(t, "10:06:00")}, {"api", "Running", nil}}, containerRows(t, s))
	assert.Equal(t, []any{"Running", msAt(t, "10:06:00")}, []any{statusRow(t, s)[0], statusRow(t, s)[3]})
}

// A container that restarts again while its pod reads Recovering · Running, seen in one
// update, is a new retry: what the row says of the earlier run proves nothing of this one.
func TestARestartDuringRecoveringRunningStartsAgain(t *testing.T) {
	t.Parallel()

	s, f, now := clockedStore(t)
	run := func(rv string, restarts int, started, ended string) *unstructured.Unstructured {
		return webPod(t, rv, true, api(false), fmt.Sprintf(`{"name":"api","ready":true,"restartCount":%d,
			"state":{"running":{"startedAt":%q}},%s}`, restarts, at(started), lastRun(ended)))
	}
	writeAt(t, s, now, "10:00:00", run("1", 1, "10:00:00", "09:59:59"))
	rereadAt(t, f, now, "10:01:00")
	assert.Equal(t, []any{recoveringRunning, verdictPending, msAt(t, "10:01:00"), msAt(t, "10:11:00")}, statusRow(t, s))

	writeAt(t, s, now, "10:05:00", run("2", 2, "10:05:00", "10:04:59"))
	assert.Equal(t, []any{recoveringStarting, verdictFailing, msAt(t, "10:05:00"), msAt(t, "10:06:00")}, statusRow(t, s))
}

// A new instance at the same restart count is a new run: what the row says of the instance
// before proves nothing of it.
func TestANewContainerAtTheSameRestartCountIsANewRun(t *testing.T) {
	t.Parallel()

	s, _, now := clockedStore(t)
	instance := func(rv, id, started string) *unstructured.Unstructured {
		return webPod(t, rv, true, api(false), fmt.Sprintf(`{"name":"api","ready":true,"restartCount":1,
			"containerID":"containerd://%s","state":{"running":{"startedAt":%q}},%s}`, id, at(started), lastRun("08:59:59")))
	}
	writeAt(t, s, now, "10:00:00", instance("1", "a", "09:00:00"))
	require.Equal(t, [][]any{{"api", "Running", nil}}, containerRows(t, s))

	writeAt(t, s, now, "10:05:00", instance("2", "b", "10:05:00"))
	assert.Equal(t, [][]any{{"api", recoveringStarting, msAt(t, "10:06:00")}}, containerRows(t, s))
	assert.Equal(t, []any{recoveringStarting, verdictFailing, msAt(t, "10:05:00"), msAt(t, "10:06:00")}, statusRow(t, s))
}

// Any restart is a retry: a container the kubelet restarted at once after its first crash,
// seen in one update, reads Recovering · Starting.
func TestAFirstRestartIsARetry(t *testing.T) {
	t.Parallel()

	s, _, now := clockedStore(t)
	running := func(rv, state string) *unstructured.Unstructured {
		return webPod(t, rv, true, api(false), `{"name":"api","ready":true,`+state+`}`)
	}
	writeAt(t, s, now, "10:00:00", running("1", `"restartCount":0,"state":{"running":{"startedAt":"`+at("09:00:00")+`"}}`))
	assert.Equal(t, "Running", statusRow(t, s)[0])

	writeAt(t, s, now, "10:05:00", running("2", `"restartCount":1,"state":{"running":{"startedAt":"`+at("10:05:00")+`"}},`+lastRun("10:04:59")))
	assert.Equal(t, []any{recoveringStarting, verdictFailing, msAt(t, "10:05:00"), msAt(t, "10:06:00")}, statusRow(t, s))
}

// A retry is a crash loop's when the run before it was a restart that lasted less than
// crashLoopRun. The body alone says so, with no row before it, and the row says so for as long
// as the retry reads as recovering.
func TestARetryAfterAShortRestartedRunIsACrashLoops(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name     string
		restarts int
		lastRun  string
		want     int64
	}{
		{"a restart that ran a minute", 2, lastRunOf("10:04:00", "10:04:59"), 1},
		{"a first run", 1, lastRunOf("10:04:00", "10:04:59"), 0},
		{"a restart that ran ten minutes", 2, lastRunOf("09:54:59", "10:04:59"), 0},
		{"a restart with no start time", 2, lastRun("10:04:59"), 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, f, now := clockedStore(t)
			writeAt(t, s, now, "10:05:00", webPod(t, "1", true, api(false),
				fmt.Sprintf(`{"name":"api","ready":true,"restartCount":%d,%s,%s}`, tt.restarts, runningSince("10:05:00"), tt.lastRun)))
			require.Equal(t, [][]any{{"api", recoveringStarting, msAt(t, "10:06:00")}}, containerRows(t, s))
			assert.Equal(t, [][]any{{tt.want}}, crashLoopRetries(t, s))

			rereadAt(t, f, now, "10:06:00")
			require.Equal(t, [][]any{{"api", recoveringRunning, msAt(t, "10:16:00")}}, containerRows(t, s))
			assert.Equal(t, [][]any{{tt.want}}, crashLoopRetries(t, s), "a reread keeps it")

			rereadAt(t, f, now, "10:16:00")
			require.Equal(t, [][]any{{"api", "Running", nil}}, containerRows(t, s))
			assert.Equal(t, [][]any{{int64(0)}}, crashLoopRetries(t, s), "a settled container is on no retry")
		})
	}
}

// A reread gives the status an ordinary write of the same body gives at the same time.
func TestAReadAtExpiryIsTheSameByTimerOrWrite(t *testing.T) {
	t.Parallel()

	for _, clock := range []string{"10:06:00", "10:16:00"} {
		byTimer, f, timerNow := clockedStore(t)
		byWrite, _, writeNow := clockedStore(t)
		for _, s := range []struct {
			s   *Store
			now *atomic.Int64
		}{{byTimer, timerNow}, {byWrite, writeNow}} {
			writeAt(t, s.s, s.now, "10:00:00", webPod(t, "1", false, api(false), waitingOut("api", "09:59:55")))
			writeAt(t, s.s, s.now, "10:05:00", webPod(t, "2", true, api(false), retrying("api", "10:05:00", "09:59:55", true)))
		}
		if clock == "10:16:00" {
			rereadAt(t, f, timerNow, "10:06:00")
			writeAt(t, byWrite, writeNow, "10:06:00", webPod(t, "3", true, api(false), retrying("api", "10:05:00", "09:59:55", true)))
		}

		rereadAt(t, f, timerNow, clock)
		writeAt(t, byWrite, writeNow, clock, webPod(t, "4", true, api(false), retrying("api", "10:05:00", "09:59:55", true)))

		assert.Equal(t, statusRow(t, byTimer), statusRow(t, byWrite), clock)
		assert.Equal(t, containerRows(t, byTimer), containerRows(t, byWrite), clock)
	}
}

// The janitor rereads a status when it expires, with no update from Kubernetes, and picks up
// the times that passed while the cache was closed when it opens again.
func TestTheJanitorRereadsAStatusWhenItExpiresAndAtOpen(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	var now atomic.Int64
	timers := testutil.NewProbe[time.Duration](8)
	// Buffered: a wake the open's reread left owed can reread the expired status first, and the
	// janitor then arms no timer to receive from.
	fire := make(chan time.Time, 1)
	after := func(d time.Duration) <-chan time.Time {
		timers.Fire(d)
		return fire
	}
	open := func(ret Retention) (*Manager, *Store) {
		m := NewManager(dir, ret, withClock(now.Load, after))
		s, err := m.OpenOrCreate(1)
		require.NoError(t, err)
		return m, s
	}

	m, s := open(Retention{})
	writeAt(t, s, &now, "10:00:00", webPod(t, "1", false, api(false), waitingOut("api", "09:59:55")))
	writeAt(t, s, &now, "10:05:00", webPod(t, "2", true, api(false), retrying("api", "10:05:00", "09:59:55", true)))
	s.Release()
	require.NoError(t, m.Close())

	// Closed when Recovering · Starting ran out at 10:06, the open's reread reads the retry
	// proven then.
	now.Store(msAt(t, "10:07:00"))
	m, s = open(Retention{Interval: time.Hour})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	t.Cleanup(s.Release)
	assert.Equal(t, 9*time.Minute, timers.Await(t, "the timer for the status the open reread"))
	assert.Equal(t, []any{recoveringRunning, verdictPending, msAt(t, "10:07:00"), msAt(t, "10:16:00")}, statusRow(t, s))

	now.Store(msAt(t, "10:16:00"))
	fire <- time.Time{}
	require.Eventually(t, func() bool { return statusRow(t, s)[0] == "Running" }, testutil.Timeout, time.Millisecond)
}

// Rereads go a batch to a transaction until none is left. A container with no status yet
// keeps none.
func TestRereadsGoABatchAtATime(t *testing.T) {
	t.Parallel()

	s, f, now := clockedStore(t)
	f.expiryBatch = 1
	for _, uid := range []string{"p", "q"} {
		u := webPod(t, "1", true, `{"name":"log"},`+api(false),
			`{"name":"log","state":{}},`+retrying("api", "10:05:00", "09:59:55", true))
		u.SetUID(k8stypes.UID(uid))
		u.SetName(uid)
		writeAt(t, s, now, "10:05:00", u)
	}

	rereadAt(t, f, now, "10:06:00")

	assert.Equal(t, [][]any{{recoveringRunning}, {recoveringRunning}}, rowsOf(t, s, `SELECT status_label FROM objects ORDER BY uid`))
	assert.Equal(t, [][]any{{"log", nil, nil}, {"api", recoveringRunning, msAt(t, "10:16:00")}}, containerRows(t, s))
}

// A stored body that does not read keeps its status and loses its expiry, so it is not reread
// forever.
func TestADamagedBodyKeepsItsStatusAndLosesItsExpiry(t *testing.T) {
	t.Parallel()

	s, f, now := clockedStore(t)
	writeAt(t, s, now, "10:05:00", webPod(t, "1", true, api(false), retrying("api", "10:05:00", "09:59:55", true)))
	_, err := db(t, s).ExecContext(context.Background(), `UPDATE objects SET raw_json = x'00'`)
	require.NoError(t, err)

	seq := rowsOf(t, s, `SELECT write_seq FROM objects WHERE uid = 'p'`)

	rereadAt(t, f, now, "10:06:00")

	assert.Equal(t, []any{recoveringStarting, verdictFailing, msAt(t, "10:05:00"), nil}, statusRow(t, s))
	assert.Equal(t, [][]any{{"api", recoveringStarting, nil}}, containerRows(t, s))
	assert.Equal(t, seq, rowsOf(t, s, `SELECT write_seq FROM objects WHERE uid = 'p'`), "nothing a reader sees moved")
}

// A reread that fails arms no timer, and the janitor's next wake tries again.
func TestAFailedRereadArmsNoTimer(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	for _, table := range []string{"containers", "objects"} {
		s, f, now := clockedStore(t)
		writeAt(t, s, now, "10:05:00", webPod(t, "1", true, api(false), retrying("api", "10:05:00", "09:59:55", true)))
		failWrites(t, s, table, "UPDATE")
		now.Store(msAt(t, "10:06:00"))
		assert.Nil(t, expiryTimer(ctx, f), "a failed write of %s", table)

		breakStorage(t, s)
		assert.Nil(t, expiryTimer(ctx, f), "a failed read")
	}
}
