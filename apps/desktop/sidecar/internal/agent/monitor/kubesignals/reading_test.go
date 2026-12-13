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

package kubesignals

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/agent/monitor"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/cluster"
)

var (
	podSignals      = []string{SignalCrashLoop, SignalImagePull, SignalPodPending}
	workloadSignals = []string{SignalReplicasUnavailable, SignalRolloutStalled}
)

// unknownOf is each of signals unknown with code.
func unknownOf(code monitor.ReadErrorCode, signals ...string) map[string]monitor.ReadErrorCode {
	out := map[string]monitor.ReadErrorCode{}
	for _, s := range signals {
		out[s] = code
	}
	return out
}

// withoutPods is a watching health with Pods taken out of the watching kinds.
func withoutPods() cluster.ClusterCacheHealth {
	h := watching()
	h.WatchingKindRefs = slices.DeleteFunc(h.WatchingKindRefs, func(k cluster.KindRef) bool { return k == kindPod })
	return h
}

// A signal is judged only while every kind it requires watches. With the Pods
// kind paused, stale or failing, the three pod signals and the two workload
// signals read unknown with the kind's code, and node_not_ready is still judged.
// The two catch-alls leave out Pods that are paused, refused or listed by no
// discovery, and are judged over their other kinds; Pods catching up leave them
// unknown too.
func TestASignalIsJudgedOnlyWhileItsKindsWatch(t *testing.T) {
	for name, c := range map[string]struct {
		pods       cluster.UnhealthyKindRef
		paused     bool
		unanswered bool
		want       monitor.ReadErrorCode
		catchAlls  bool // whether the catch-alls read unknown too
	}{
		"paused":        {paused: true, want: monitor.CodeDisabled},
		"stale":         {pods: cluster.UnhealthyKindRef{Reason: "Stale"}, want: monitor.CodeUnavailable, catchAlls: true},
		"sync failed":   {pods: cluster.UnhealthyKindRef{Reason: "SyncFailed"}, want: monitor.CodeUnavailable, catchAlls: true},
		"forbidden":     {pods: cluster.UnhealthyKindRef{Reason: "SyncFailed", Failure: "Forbidden"}, want: monitor.CodePermissionDenied},
		"unauthorized":  {pods: cluster.UnhealthyKindRef{Reason: "SyncFailed", Failure: "Unauthorized"}, want: monitor.CodeUnauthenticated},
		"resyncing":     {pods: cluster.UnhealthyKindRef{Reason: "Resyncing"}, want: monitor.CodeNotReady, catchAlls: true},
		"no connection": {pods: cluster.UnhealthyKindRef{Reason: "NoConnection"}, want: monitor.CodeUnavailable, catchAlls: true},
		"unanswered":    {unanswered: true, want: monitor.CodeNotReady, catchAlls: true},
		"in no list":    {want: monitor.CodeNotReady},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, node("worker-1", "False", "", ""), pod("uid-1", "solo", nil, "Running", crashing("app")), lostClaim("data-db-0"))
			f.health = withoutPods()
			switch {
			case c.paused:
				f.health.PausedKindRefs = []cluster.KindRef{kindPod}
			case c.unanswered:
				f.health.UnansweredKindRefs = []cluster.KindRef{kindPod}
			case c.pods.Reason != "":
				c.pods.KindRef = kindPod
				f.health.UnhealthyKindRefs = []cluster.UnhealthyKindRef{c.pods}
			}

			r := readingOf(t, f)

			unknown := append(podSignals, workloadSignals...)
			if c.catchAlls {
				unknown = append(unknown, SignalFailing, SignalPending)
				assert.Empty(t, observed(r, SignalFailing))
			} else {
				assert.Equal(t, []string{"/PersistentVolumeClaim/default/data-db-0"}, slices.Collect(maps.Keys(observed(r, SignalFailing))),
					"the failing signal is judged over its other kinds")
			}
			assert.Equal(t, unknownOf(c.want, unknown...), r.Unknown)
			assert.Empty(t, observed(r, SignalCrashLoop))
			assert.Contains(t, observed(r, SignalNodeNotReady), "/Node//worker-1", "the node signal is judged")
		})
	}
}

// A cache whose cluster sync is off reads Paused with no kind listed, and judges
// nothing, with disabled; a reading names the server its cache reaches.
func TestAPausedCacheJudgesNothing(t *testing.T) {
	f := newFake(t)
	f.health = cluster.ClusterCacheHealth{Reason: cluster.ReasonPaused}

	r := readingOf(t, f)

	assert.Equal(t, "server-1", r.UID)
	assert.Equal(t, unknownOf(monitor.CodeDisabled, signalNames()...), r.Unknown)
}

// An answer cut at its bound opens and resolves nothing for its signals, which
// read truncated.
func TestACutAnswerIsTruncated(t *testing.T) {
	f := newFake(t, pod("uid-1", "solo", nil, "Running", crashing("app")))
	f.cut = "h.last_exit_code"

	r := readingOf(t, f)

	assert.Equal(t, unknownOf(monitor.CodeTruncated, SignalCrashLoop), r.Unknown)
	assert.Empty(t, observed(r, SignalCrashLoop))
}

// The catch-alls read after the others, and defer to none they found unknown: a
// crash loop whose answer was cut is the failing signal's.
func TestTheCatchAllsReadAfterTheSignalsTheyDeferTo(t *testing.T) {
	f := newFake(t, pod("uid-1", "solo", nil, "Running", crashing("app")))
	f.cut = "h.last_exit_code"

	r := readingOf(t, f)

	last := []string{statements[len(statements)-2].signals[0], statements[len(statements)-1].signals[0]}
	assert.Equal(t, []string{SignalPending, SignalFailing}, last)
	assert.Contains(t, observed(r, SignalFailing), "/Pod/default/solo")
}

// A statement that fails fails the reading.
func TestAStatementThatFailsFailsTheReading(t *testing.T) {
	f := newFake(t)
	f.queryErr = errors.New("unreadable")

	_, err := (&integration{svc: f, now: time.Now}).Read(t.Context(), monitor.Target{Key: "c1"})

	require.ErrorIs(t, err, f.queryErr)
	assert.ErrorContains(t, err, fmt.Sprintf("read %s", SignalCrashLoop))
}

// signalNames is every signal's name.
func signalNames() []string {
	var out []string
	for _, s := range Signals {
		out = append(out, s.Name)
	}
	return out
}
