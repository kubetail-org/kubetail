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

package logs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// zoneScope is webScope on the nodes of the zone eu-1a, where web-1 runs.
var zoneScope = Scope{Sources: webScope.Sources, Filters: []ScopeFilter{{Field: FilterZone, Values: []string{"eu-1a"}}}}

// movingService is the service over f, a mirror the test changes, and the kubelet s,
// at 10:00:20, as followService waits for a follow's commits. Its tails resolve at
// once after a mirror frame, and each tail's resolve fires the probe it answers, as
// it asks its last statement: a syncer's look at the mirror fires none.
func movingService(t *testing.T, f *fakeService, s http.Handler) (*Service, *testutil.Probe[struct{}]) {
	t.Helper()
	resolves := testutil.NewProbe[struct{}](16)
	f.beforeStatement = func(text string) {
		// Only a tail's resolve asks whether a container is starting (reading.starting).
		if strings.Contains(text, "coalesce(c.last_container_id, '') = ''") {
			resolves.Fire(struct{}{})
		}
	}
	svc, _ := serviceOver(t, f, s)
	svc.set.timing.Flush = testutil.Timeout
	svc.set.settle = 0
	svc.set.now = func() time.Time { return at(20 * time.Second) }
	return svc, resolves
}

// joinWeb3 adds web-3 to web's replica set on node-a in f's mirror, and tells the
// tail's pods watch so past its snapshot.
func joinWeb3(t *testing.T, f *fakeService) {
	t.Helper()
	f.store.Apply(t, webPod("web-3", "node-a", container{name: "app"}))
	tell(t, f.pods, bookmark)
	tell(t, f.pods, podFrame(cluster.CollectionWatchFrameAdded, "web-3"))
}

// moveNode applies body, a node, to f's mirror and tells the tail's nodes watch, past
// its snapshot.
func moveNode(t *testing.T, f *fakeService, body map[string]any) {
	t.Helper()
	f.store.Apply(t, body)
	tell(t, f.nodes, bookmark)
	tell(t, f.nodes, nodeFrame(cluster.CollectionWatchFrameModified, body))
}

// tell sends frame on a watch's channel, ch, failing the test where no watch takes it
// before the failsafe: the tail ended.
func tell(t *testing.T, ch chan<- cluster.ClusterCachedDataObjectCollectionWatchFrame, frame cluster.ClusterCachedDataObjectCollectionWatchFrame) {
	t.Helper()
	select {
	case ch <- frame:
	case <-time.After(testutil.Timeout): // coverage:ignore the failsafe arm: reaching it waits out Timeout
		t.Fatal("no watch took the frame")
	}
}

// podsOfRecords is the pod of each record.
func podsOfRecords(records []logline.Record) []string {
	out := make([]string, len(records))
	for i, rec := range records {
		out[i] = rec.Stream.PodName
	}
	return out
}

// web3Server is webServer with web-3's app writing at 10:00:00, 10:00:02 and
// 10:00:08.
func web3Server() *logstest.Server {
	s := webServer()
	for _, second := range []int{0, 2, 8} {
		writeWeb(s, "web-3", second)
	}
	return s
}

// A pod added to the Deployment after the tail opened is read from the tail's start,
// not from the moment it joined: from Since, from its first line under a Follow whose
// window has an open Since, and from the moment the tail resolved at for a tail from
// now (case 1, G39).
func TestAPodThatJoinsIsReadFromTheTailsStart(t *testing.T) {
	t.Parallel()
	openFollow := func(t *testing.T) TailRequest {
		c := pageCursor{scope: webScope, window: resolvedWindow{resolvedAt: at(10 * time.Second)}, dir: logline.Newer, follow: true}
		c.start = c.window.start()
		token := c.encode()
		return TailRequest{Cursor: &token}
	}
	for _, tc := range []struct {
		name string
		req  func(t *testing.T) TailRequest
		// caught is the lines catching up sends, and web3 web-3's.
		caught, web3 []int
	}{
		{"from since", func(*testing.T) TailRequest { return TailRequest{Scope: webScope, Since: timeAt(time.Second)} }, []int{3, 5, 12}, []int{2, 8, 25}},
		{"from an open follow", openFollow, []int{0, 3, 5, 12}, []int{0, 2, 8, 25}},
		{"from now", func(*testing.T) TailRequest { return TailRequest{Scope: webScope} }, []int{}, []int{25}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := web3Server()
			writeWeb(s, "web-3", 25)
			f := webMirror(t)
			svc, _ := movingService(t, f, s)

			tl, _ := tailOf(t, svc, tc.req(t))
			caught := takeRecords(t, tl.Frames, len(tc.caught))
			joinWeb3(t, f)
			joined := takeRecords(t, tl.Frames, len(tc.web3))

			assert.Equal(t, tc.caught, secondsOf(caught))
			assert.Equal(t, tc.web3, secondsOf(joined))
			assert.Equal(t, slices.Repeat([]string{"web-3"}, len(tc.web3)), podsOfRecords(joined))
		})
	}
}

// web-1 is deleted during a tail of the Deployment. The tail goes on with web-2, and
// sends no more of web-1 (case 2, G39).
func TestAPodDeletedUnderATailLeavesTheOthersRead(t *testing.T) {
	t.Parallel()
	s := webServer()
	f := webMirror(t)
	svc, resolves := movingService(t, f, s)
	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})
	takeRecords(t, tl.Frames, 4)
	// A line of web-1 sent live: its follow found it in the mirror. One that looks
	// once the pod is gone ends, its reader having left the view.
	writeWeb(s, "web-1", 21)
	takeRecords(t, tl.Frames, 1)
	resolves.Drain()

	f.store.Delete(t, webPod("web-1", "node-a", container{name: "app"}, container{name: "istio-proxy"}))
	tell(t, f.pods, bookmark)
	tell(t, f.pods, podFrame(cluster.CollectionWatchFrameDeleted, "web-1"))
	resolves.Await(t, "the resolve after web-1's deletion")
	writeWeb(s, "web-1", 22)
	writeWeb(s, "web-2", 23)

	live := takeRecords(t, tl.Frames, 1)
	assert.Equal(t, []string{"web-2"}, podsOfRecords(live))
	assert.Equal(t, []int{23}, secondsOf(live))
	noFrame(t, tl.Frames)
}

// unsentWeb1 is heldWeb1 whose mirror has lost web-1.
func unsentWeb1(t *testing.T, scope Scope, seconds ...int) *tail {
	t.Helper()
	tl, f := heldWeb1(t, scope, seconds...)
	f.store.Delete(t, webObjects()[2])
	return tl
}

// heldWeb1 is a tail of scope, which reads web-1 and web-2, caught up and following,
// whose file holds a line of web-1 at each of seconds that it has not sent, and its
// mirror. No loop runs, so the lines wait for the tail's next resolve.
func heldWeb1(t *testing.T, scope Scope, seconds ...int) (*tail, *fakeService) {
	t.Helper()
	s := twoWebs()
	f := webMirror(t)
	svc, _ := movingService(t, f, s)
	tl := catchingUp(t, svc, scope, 0)
	caughtUp(t, tl)
	require.NoError(t, tl.startFollows(t.Context()))
	for _, second := range seconds {
		writeWeb(s, "web-1", second)
		awaitSaved(t, tailReaderOf(t, tl, web1A).r, second)
	}
	return tl, f
}

// reconciled is the frames one reconcile of tl sends.
func reconciled(t *testing.T, tl *tail) []TailFrame {
	t.Helper()
	out := make(chan TailFrame, 10)
	require.NoError(t, tl.reconcile(t.Context(), out))
	close(out)
	var frames []TailFrame
	for f := range out {
		frames = append(frames, f)
	}
	return frames
}

// frameRecords is frames' lines, each frame being one.
func frameRecords(t *testing.T, frames []TailFrame) []logline.Record {
	t.Helper()
	var records []logline.Record
	for _, f := range frames {
		require.NotNil(t, f.Record, "a frame that is not a line: %s", describeFrame(f))
		records = append(records, *f.Record)
	}
	return records
}

// A deleted pod's reader sends every line the file holds of it, however few bytes a
// turn reads: each walk has a turn's bytes of its own (G39).
func TestADeletedPodSendsABacklogLongerThanATurn(t *testing.T) {
	t.Parallel()
	tl := unsentWeb1(t, web1Web2, 21, 22, 23)
	tl.batchBytes = 1
	// The reader's own budget, nearly spent by its last live turn.
	spent := &walkBudget{}
	spent.left.Store(1)
	web1 := tailReaderOf(t, tl, web1A)
	web1.r.budget = spent

	held := frameRecords(t, reconciled(t, tl))

	assert.Equal(t, []int{21, 22, 23}, secondsOf(held))
	assert.Equal(t, readerLeft, web1.state)
}

// A deleted pod's reader that passed a hole no line carried names it in a notice
// before it leaves (G21).
func TestADeletedPodNamesTheHoleNoLineCarried(t *testing.T) {
	t.Parallel()
	tl := unsentWeb1(t, web1Web2)
	tr := tailReaderOf(t, tl, web1A)
	hole := holeOver(posAt(11*time.Second).TS, posAt(12*time.Second).TS)
	tr.r.hole = hole

	frames := reconciled(t, tl)

	require.Len(t, frames, 1)
	assert.Equal(t, new(holeNotice(tr.r.st.lineKey(), *hole)), frames[0].Notice)
	assert.Nil(t, tr.r.hole)
	assert.Equal(t, readerLeft, tr.state)
}

// web-1 is deleted from the Deployment web, as a rollout deletes it, while the file
// holds a line of it the tail has not sent. Its reader sends the line before it
// leaves, though no source of the view is deleted (G39).
func TestAPodDeletedFromItsWorkloadSendsWhatTheFileHolds(t *testing.T) {
	t.Parallel()
	tl := unsentWeb1(t, webScope, 21)
	web1 := tailReaderOf(t, tl, web1A)

	held := frameRecords(t, reconciled(t, tl))

	assert.Equal(t, []string{"web-1"}, podsOfRecords(held))
	assert.Equal(t, []int{21}, secondsOf(held))
	assert.Equal(t, readerLeft, web1.state)
	assert.Equal(t, readerReading, tailReaderOf(t, tl, web2A).state)
}

// web-1 goes from the mirror with no deletion recorded, as a clear of the pods takes
// it out. It is not a deleted pod: its reader stops, and the file's line of it is not
// sent (G39).
func TestAPodTheMirrorLacksWithNoDeletionStopsAtOnce(t *testing.T) {
	t.Parallel()
	tl, f := heldWeb1(t, webScope, 21)
	f.store.Exec(t, `DELETE FROM containers WHERE pod_uid = 'uid-web-1'`)
	f.store.Exec(t, `DELETE FROM objects WHERE uid = 'uid-web-1'`)
	web1 := tailReaderOf(t, tl, web1A)

	assert.Empty(t, reconciled(t, tl))
	assert.Equal(t, readerLeft, web1.state)
	assert.Equal(t, readerReading, tailReaderOf(t, tl, web2A).state)
}

// web's ReplicaSet releases web-1 to another. web-1 still runs, so its reader stops,
// and the file's line of it is not sent (G39).
func TestAPodItsWorkloadReleasedStopsAtOnce(t *testing.T) {
	t.Parallel()
	tl, f := heldWeb1(t, webScope, 21)
	f.store.Apply(t, workload("apps/v1", "ReplicaSet", "other", "rs-other", nil))
	f.store.Apply(t, pod("web-1", "uid-web-1", "node-a", controller("apps/v1", "ReplicaSet", "other", "rs-other"), container{name: "app"}, container{name: "istio-proxy"}))

	assert.Empty(t, reconciled(t, tl))
	assert.Equal(t, readerLeft, tailReaderOf(t, tl, web1A).state)
	assert.Equal(t, readerReading, tailReaderOf(t, tl, web2A).state)
}

// web-1 holds a hole no line carried when it leaves a node filter, so its reader
// stops with the hole. Once both pods are deleted, the tail names the hole before it
// ends (G21, G46).
func TestATailEndingNamesTheHoleOfAReaderThatLeft(t *testing.T) {
	t.Parallel()
	scope := Scope{Sources: web1Web2.Sources, Filters: []ScopeFilter{{Field: FilterNode, Values: []string{"node-a", "node-b"}}}}
	tl, f := heldWeb1(t, scope)
	tr := tailReaderOf(t, tl, web1A)
	hole := holeOver(posAt(11*time.Second).TS, posAt(12*time.Second).TS)
	tr.r.hole = hole
	f.store.Apply(t, pod("web-1", "uid-web-1", "node-c", webReplicaSet(), container{name: "app"}, container{name: "istio-proxy"}))
	require.Empty(t, reconciled(t, tl))
	require.Equal(t, readerLeft, tr.state)

	objects := webObjects()
	f.store.Delete(t, objects[2])
	f.store.Delete(t, objects[3])
	frames := reconciled(t, tl)
	out := make(chan TailFrame, 10)
	err := tl.end(t.Context(), out, nil)
	close(out)
	for frame := range out {
		frames = append(frames, frame)
	}

	assert.Equal(t, refusal.New(refusal.CodeFinished, "pods/web-1 in prod, pods/web-2 in prod were deleted"), err)
	require.Len(t, frames, 1)
	assert.Equal(t, new(holeNotice(tr.r.st.lineKey(), *hole)), frames[0].Notice)
}

// web-1's follow saves its lines, and its pod is deleted before the loop takes the
// join's answer. Its reader, still joining, sends the lines before it leaves (G39).
func TestAJoinerWhosePodIsDeletedStillSendsItsSavedLines(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	tl, ctx := reconcilingTail(t, f, webServer(), TailRequest{Scope: zoneScope, Since: timeAt(0)})
	require.NoError(t, tl.reconcile(ctx, nil))
	web1 := tailReaderOf(t, tl, web1A)
	awaitSaved(t, web1.r, 5)
	require.Equal(t, readerJoining, web1.state)
	out := make(chan TailFrame, 8)

	f.store.Delete(t, webPod("web-1", "node-a", container{name: "app"}, container{name: "istio-proxy"}))
	require.NoError(t, tl.reconcile(ctx, out))

	close(out)
	assert.Equal(t, []int{0, 5}, secondsOf(frameRecords(t, framesIn(out))))
	assert.Equal(t, readerLeft, web1.state)
	assert.NotContains(t, tl.byKey, web1A)
}

// web-1 joins, and its pod is deleted before the loop takes the join's answer: the
// reader sends its saved lines and gives back its handle. An answer that the cluster
// no longer serves web-1's previous log then names it after those lines (G22). Any
// other answer names nothing.
func TestAJoinerWhosePodIsDeletedNamesItsUnservedPreviousLog(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		unserved error
		notices  []Notice
	}{
		{"unserved", errSkipped, []Notice{{
			Code:    refusal.CodeStreamSkipped,
			Message: errSkipped.Error(),
			Stream:  &refusal.Stream{Namespace: "prod", PodName: "web-1", ContainerName: "app", Previous: true},
		}}},
		{"served", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := webMirror(t)
			tl, ctx := reconcilingTail(t, f, webServer(), TailRequest{Scope: zoneScope, Since: timeAt(0)})
			require.NoError(t, tl.reconcile(ctx, nil))
			web1 := tailReaderOf(t, tl, web1A)
			awaitSaved(t, web1.r, 5)
			out := make(chan TailFrame, 8)
			f.store.Delete(t, webPod("web-1", "node-a", container{name: "app"}, container{name: "istio-proxy"}))
			require.NoError(t, tl.reconcile(ctx, out))
			require.NotContains(t, tl.byKey, web1A)
			a := recvFollow(t, tl)
			if tc.unserved != nil {
				// As a joiner's probe answers: no follow was asked for.
				tl.release(a.following, nil)
				a.following, a.unserved = nil, tc.unserved
			}

			require.NoError(t, tl.takeFollow(ctx, out, a))

			close(out)
			frames := framesIn(out)
			lines := len(frames) - len(tc.notices)
			require.GreaterOrEqual(t, lines, 0)
			assert.Equal(t, []int{0, 5}, secondsOf(frameRecords(t, frames[:lines])))
			var notices []Notice
			for _, fr := range frames[lines:] {
				require.NotNil(t, fr.Notice, "a frame that is not a notice: %s", describeFrame(fr))
				notices = append(notices, *fr.Notice)
			}
			assert.Equal(t, tc.notices, notices)
		})
	}
}

// web-1's reader crosses the gap a rotation left, the grep rejects the line past it,
// and web's ReplicaSet releases the pod, which runs on. The reader keeps the hole, and
// the tail names it as it ends (G21).
func TestALeaversHoleIsNamedByTheTailsEnd(t *testing.T) {
	t.Parallel()
	scope := webScope
	scope.Grep = "keep"
	tl, f := heldWeb1(t, scope)
	web1 := tailReaderOf(t, tl, web1A)
	past := logstore.Fill{Stream: web1.r.row, Lines: []logstore.Line{{Pos: posAt(30 * time.Second), Message: "drop"}}, AtBeginning: true}
	_, err := web1.r.file.(*logstore.Store).Write(t.Context(), []logstore.Fill{past}, false)
	require.NoError(t, err)
	_, _, err = tl.walkBatch(t.Context(), web1)
	require.NoError(t, err)
	hole := holeFrom(5, 30)
	require.Equal(t, hole, web1.r.hole)

	f.store.Apply(t, workload("apps/v1", "ReplicaSet", "other", "rs-other", nil))
	f.store.Apply(t, pod("web-1", "uid-web-1", "node-a", controller("apps/v1", "ReplicaSet", "other", "rs-other"), container{name: "app"}, container{name: "istio-proxy"}))
	frames := reconciled(t, tl)
	require.Equal(t, readerLeft, web1.state)
	out := make(chan TailFrame, 8)
	require.Equal(t, ErrTooMany, tl.end(t.Context(), out, ErrTooMany))
	close(out)

	frames = append(frames, framesIn(out)...)
	assert.Equal(t, []TailFrame{{Notice: new(holeNotice(web1.r.st.lineKey(), *hole))}}, frames)
}

// web-1 leaves a node filter while it stands. Its lines stop at once: the file's line
// of it is not sent (G39).
func TestAPodThatLeavesAFilterSendsNothingOfWhatTheFileHolds(t *testing.T) {
	t.Parallel()
	scope := Scope{Sources: webScope.Sources, Filters: []ScopeFilter{{Field: FilterNode, Values: []string{"node-a", "node-b"}}}}
	tl, f := heldWeb1(t, scope, 21)
	f.store.Apply(t, pod("web-1", "uid-web-1", "node-c", webReplicaSet(), container{name: "app"}, container{name: "istio-proxy"}))

	assert.Empty(t, reconciled(t, tl))
	assert.Equal(t, readerLeft, tailReaderOf(t, tl, web1A).state)
	assert.Equal(t, readerReading, tailReaderOf(t, tl, web2A).state)
}

// web-1 is deleted under a view of web-1 and web-2 while the file holds a line of
// web-1 the tail has not sent. The resolve that finds it gone sends the line, and
// web-1's reader leaves; web-2 is read on, and the tail does not end (case 2, G39).
// The same holds when an earlier source, web's Deployment, leads to web-1 too.
func TestAPodDeletedUnderAViewOfOthersSendsWhatTheFileHolds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		scope Scope
	}{
		{"two pods", web1Web2},
		{"its Deployment first", Scope{Sources: []ScopeSource{webScope.Sources[0], web1Scope.Sources[0]}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tl := unsentWeb1(t, tc.scope, 21)
			web1 := tailReaderOf(t, tl, web1A)
			out := make(chan TailFrame, 10)

			err := tl.end(t.Context(), out, tl.reconcile(t.Context(), out))
			close(out)

			require.NoError(t, err)
			var held []logline.Record
			for f := range out {
				require.NotNil(t, f.Record, "a frame that is not a line: %s", describeFrame(f))
				held = append(held, *f.Record)
			}
			assert.Equal(t, []string{"web-1"}, podsOfRecords(held))
			assert.Equal(t, []int{21}, secondsOf(held))
			assert.Equal(t, readerLeft, web1.state)
			assert.Equal(t, readerReading, tailReaderOf(t, tl, web2A).state)
		})
	}
}

// A resolve that cannot send what the file holds of a deleted pod, its caller gone
// after the first line, fails with the cancel, though the pod's instance is excluded
// and waits for its turn.
func TestAResolveThatCannotSendWhatTheFileHoldsFails(t *testing.T) {
	t.Parallel()
	for name, excluded := range map[string]bool{"reading": false, "excluded": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tl := unsentWeb1(t, web1Web2, 21, 22)
			if excluded {
				tr := tailReaderOf(t, tl, web1A)
				tl.exclude(t.Context(), tr, exclusionOf(tr.r.st))
				tl.takeSettle(testutil.Recv(t, tl.settles, "web-1's settle"))
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			out := make(chan TailFrame)
			go func() {
				<-out
				cancel()
			}()

			assert.ErrorIs(t, tl.reconcile(ctx, out), context.Canceled)
		})
	}
}

// awaitSaved waits until r's file holds a line of its row stamped second seconds past
// 10:00.
func awaitSaved(t *testing.T, r *reader, second int) {
	t.Helper()
	from, to := posAt(time.Duration(second)*time.Second).Prev(), posAt(time.Duration(second+1)*time.Second).Prev()
	require.Eventually(t, func() bool {
		var saved bool
		err := r.file.Read(t.Context(), func(rd logstore.Reader) (err error) {
			saved, err = rd.HasLine(r.row, from, to)
			return err
		})
		return err == nil && saved
	}, testutil.Timeout, time.Millisecond)
}

// web-3 joins the mirror after the tail resolved its view and before its pods watch
// opened, so it is in the watch's snapshot and no frame past it names it. The tail
// reads it once the snapshot closes (case 3, G39).
func TestAPodThatJoinedBeforeTheWatchIsReadOnceItsSnapshotCloses(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	svc, _ := movingService(t, f, web3Server())
	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})
	takeRecords(t, tl.Frames, 4)

	f.store.Apply(t, webPod("web-3", "node-a", container{name: "app"}))
	tell(t, f.pods, podFrame(cluster.CollectionWatchFrameAdded, "web-3"))
	tell(t, f.pods, bookmark)

	assert.Equal(t, []int{0, 2, 8}, secondsOf(takeRecords(t, tl.Frames, 3)))
}

// The bookmark that closes the snapshot and ten pod frames past it, in a burst, cause
// one resolve: the first arms the settle, and the others share it (case 4).
func TestABurstOfPodFramesCausesOneResolve(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	svc, resolves := movingService(t, f, webServer())
	// Long beside eleven sends on a channel, so the burst falls inside one settle.
	svc.set.settle = 200 * time.Millisecond
	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})
	takeRecords(t, tl.Frames, 4)
	resolves.Drain()

	tell(t, f.pods, bookmark)
	for range 10 {
		tell(t, f.pods, podFrame(cluster.CollectionWatchFrameModified, "web-1"))
	}
	resolves.Await(t, "the resolve after the burst")

	// A negative assertion against a bounded wait: a frame that missed the settle
	// would arm another, whose resolve follows within one more.
	select {
	case <-resolves.Chan():
		t.Error("a second resolve")
	case <-time.After(2 * svc.set.settle):
	}
}

// A watch pings for the bookmark that closes its snapshot and for each frame past it
// that can move the view: any frame of a pods watch, and of a nodes watch a node that
// came, went or moved a label a line carries. A frame of the snapshot pings nothing,
// and neither does a node's status alone. Once the watch ends, the view is told.
func TestAWatchPingsForWhatCanMoveTheView(t *testing.T) {
	t.Parallel()
	const added, modified, deleted = cluster.CollectionWatchFrameAdded, cluster.CollectionWatchFrameModified, cluster.CollectionWatchFrameDeleted
	anyFrame := func() func(objectFrame) bool { return func(objectFrame) bool { return true } }
	nodeA := node("node-a", "eu", "eu-1a", "linux", "amd64")
	for _, tc := range []struct {
		name   string
		moves  func() func(objectFrame) bool
		frames []objectFrame
		// pings is how many of frames ping.
		pings int
	}{
		{"a snapshot's pods", anyFrame, []objectFrame{podFrame(added, "web-1"), podFrame(added, "web-2")}, 0},
		{"the bookmark that closes a snapshot", anyFrame, []objectFrame{podFrame(added, "web-1"), bookmark}, 1},
		{"each pod frame past the snapshot", anyFrame, []objectFrame{bookmark, podFrame(added, "web-3"), podFrame(modified, "web-3"), podFrame(deleted, "web-3")}, 4},
		{"a node's status alone", nodeMoves, []objectFrame{nodeFrame(added, nodeA), bookmark, nodeFrame(modified, nodeA)}, 1},
		{"a node that moves a label, goes and comes", nodeMoves, []objectFrame{
			nodeFrame(added, nodeA), bookmark,
			nodeFrame(modified, node("node-a", "eu", "eu-1c", "linux", "amd64")), nodeFrame(deleted, nodeA), nodeFrame(added, nodeA),
		}, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := cluster.NewStream(t.Context(), func(ctx context.Context, out chan<- objectFrame) error {
				for _, frame := range tc.frames {
					send(ctx, out, frame)
				}
				return nil
			})
			v := &view{ended: make(chan objectWatch, 1)}
			// Room for a ping a frame, where a tail's has room for one.
			moved := make(chan struct{}, len(tc.frames))

			v.forward(w, moved, tc.moves())

			assert.Len(t, moved, tc.pings)
			assert.Same(t, w, <-v.ended)
		})
	}
}

// Under a filter on eu-1a, node-a leaves the zone, then comes back. web-1 sends
// nothing while it is out, then sends what it wrote meanwhile and goes on, past the
// last line it sent (case 5, G39).
func TestAPodThatLeavesAndComesBackIsReadPastItsLastLine(t *testing.T) {
	t.Parallel()
	s := webServer()
	f := webMirror(t)
	svc, resolves := movingService(t, f, s)
	tl, _ := tailOf(t, svc, TailRequest{Scope: zoneScope, Since: timeAt(0)})
	require.Equal(t, []int{0, 5}, secondsOf(takeRecords(t, tl.Frames, 2)))
	resolves.Drain()

	moveNode(t, f, node("node-a", "eu", "eu-1c", "linux", "amd64"))
	resolves.Await(t, "the resolve after node-a left the zone")
	writeWeb(s, "web-1", 21)
	noFrame(t, tl.Frames)
	moveNode(t, f, node("node-a", "eu", "eu-1a", "linux", "amd64"))
	back := takeRecords(t, tl.Frames, 1)
	writeWeb(s, "web-1", 22)
	more := takeRecords(t, tl.Frames, 1)

	assert.Equal(t, []int{21}, secondsOf(back))
	assert.Equal(t, []int{22}, secondsOf(more))
	noFrame(t, tl.Frames)
}

// web-1 leaves its workload once the tail has sent its line at 10:00:10. While it is
// out, the file evicts that line, the node rotates 10:00:11 away, and a page saves
// 10:00:12 as the log's beginning. Back in the view, web-1 goes on from its place:
// 10:00:12 carries a hole from 10:00:10 (G21, G39).
func TestALeaverThatComesBackGoesOnPastAnEvictedLine(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	s := newLogServer()
	writeWeb(s, "web-1", 10)
	f := webMirror(t)
	tl, ctx := reconcilingTail(t, f, s, TailRequest{Scope: zoneScope, Since: timeAt(0)})
	require.NoError(t, tl.reconcile(ctx, nil))
	takeFollows(t, ctx, tl, 1)
	web1 := tailReaderOf(t, tl, web1A)
	awaitSaved(t, web1.r, 10)
	out := make(chan TailFrame, 8)
	require.NoError(t, tl.takeTurn(ctx, out, web1))
	following := web1.following

	f.store.Apply(t, workload("apps/v1", "ReplicaSet", "other", "rs-other", nil))
	f.store.Apply(t, pod("web-1", "uid-web-1", "node-a", controller("apps/v1", "ReplicaSet", "other", "rs-other"), container{name: "app"}))
	require.NoError(t, tl.reconcile(ctx, out))
	require.Equal(t, readerLeft, web1.state)
	require.Eventually(t, func() bool { return following.State().Ended }, testutil.Timeout, time.Millisecond)
	file := web1.r.file.(*logstore.Store)
	for _, chunk := range chunksOf(t, file, web1.r.row) {
		evictChunk(t, file, chunk)
	}
	require.Empty(t, chunksOf(t, file, web1.r.row))
	writeWeb(s, "web-1", 11)
	s.Rotate(key, 12*time.Second)
	writeWeb(s, "web-1", 12)
	page := logstore.Fill{Stream: web1.r.row, Lines: []logstore.Line{{Pos: posAt(12 * time.Second), Message: "12"}}, AtBeginning: true}
	_, err := file.Write(ctx, []logstore.Fill{page}, true)
	require.NoError(t, err)

	f.store.Apply(t, webPod("web-1", "node-a", container{name: "app"}))
	require.NoError(t, tl.reconcile(ctx, out))
	takeFollows(t, ctx, tl, 1)
	require.NoError(t, tl.takeTurn(ctx, out, web1))

	close(out)
	sent := frameRecords(t, framesIn(out))
	assert.Equal(t, []int{10, 12}, secondsOf(sent))
	assert.Equal(t, []*logline.Gap{nil, holeFrom(10, 12)}, holesOf(sent))
}

// Under a filter on eu-1a, node-a leaves the zone and node-b enters it. web-1's stream
// ends, and web-2's opens, read from the tail's start (case 6, G39).
func TestANodeThatMovesZoneMovesItsPodsStreams(t *testing.T) {
	t.Parallel()
	s := webServer()
	f := webMirror(t)
	svc, _ := movingService(t, f, s)
	tl, _ := tailOf(t, svc, TailRequest{Scope: zoneScope, Since: timeAt(0)})
	takeRecords(t, tl.Frames, 2)

	f.store.Apply(t, node("node-a", "eu", "eu-1c", "linux", "amd64"))
	moveNode(t, f, node("node-b", "eu", "eu-1a", "linux", "arm64"))
	joined := takeRecords(t, tl.Frames, 2)
	writeWeb(s, "web-1", 21)
	writeWeb(s, "web-2", 22)
	live := takeRecords(t, tl.Frames, 1)

	assert.Equal(t, []int{3, 12}, secondsOf(joined))
	assert.Equal(t, []string{"web-2", "web-2"}, podsOfRecords(joined))
	assert.Equal(t, []string{"web-2"}, podsOfRecords(live))
	assert.Equal(t, []int{22}, secondsOf(live))
	noFrame(t, tl.Frames)
}

// node-a's architecture label moves under a tail filtered on its zone. web-1 keeps
// its reader, sends no line again, and its next line carries the new label (G39).
func TestAPodWhoseNodesLabelsMoveKeepsItsReader(t *testing.T) {
	t.Parallel()
	s := webServer()
	f := webMirror(t)
	svc, resolves := movingService(t, f, s)
	tl, _ := tailOf(t, svc, TailRequest{Scope: zoneScope, Since: timeAt(0)})
	takeRecords(t, tl.Frames, 2)
	resolves.Drain()

	moveNode(t, f, node("node-a", "eu", "eu-1a", "linux", "arm64"))
	resolves.Await(t, "the resolve after node-a's labels moved")
	writeWeb(s, "web-1", 21)
	live := takeRecords(t, tl.Frames, 1)

	assert.Equal(t, []int{21}, secondsOf(live))
	assert.Equal(t, "arm64", live[0].Place.Arch)
	noFrame(t, tl.Frames)
}

// A tail of the Deployment while it has no pod is not refused. It waits, and reads
// its first pod from the tail's start (case 10, G39).
func TestATailOfAViewWithNoPodWaitsForOne(t *testing.T) {
	t.Parallel()
	// The Deployment and its ReplicaSet, and a pod of no workload.
	objects := webObjects()
	f := newMirror(t, append([]map[string]any{objects[0], objects[1], objects[4]}, webNodes()...)...)
	s := newLogServer()
	svc, _ := movingService(t, f, s)
	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(time.Second)})
	noFrame(t, tl.Frames)

	for _, second := range []int{0, 2, 8} {
		writeWeb(s, "web-1", second)
	}
	f.store.Apply(t, webPod("web-1", "node-a", container{name: "app"}))
	tell(t, f.pods, bookmark)
	tell(t, f.pods, podFrame(cluster.CollectionWatchFrameAdded, "web-1"))

	assert.Equal(t, []int{2, 8}, secondsOf(takeRecords(t, tl.Frames, 2)))
}

// A pod that joins as an instance the tail's start excludes is not read, and the tail
// goes on with the others (G29).
func TestAPodThatJoinsExcludedIsNotRead(t *testing.T) {
	t.Parallel()
	s := web3Server()
	f := webMirror(t)
	svc, resolves := movingService(t, f, s)
	web3 := Exclusion{Stream: logline.StreamKey{Namespace: "prod", PodName: "web-3", ContainerName: "app"}, Instance: containerID("uid-web-3", "app", 0), Reason: refusal.CodeReadFailed}
	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0), Excluded: []string{web3.Encode()}})
	takeRecords(t, tl.Frames, 4)
	resolves.Drain()

	joinWeb3(t, f)
	resolves.Await(t, "the resolve after web-3 joined")
	writeWeb(s, "web-2", 22)

	assert.Equal(t, []int{22}, secondsOf(takeRecords(t, tl.Frames, 1)))
	noFrame(t, tl.Frames)
}

// A pod that joins whose follow cannot claim the cluster fails the tail.
func TestAPodThatJoinsWithNoFollowFailsTheTail(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	s := web3Server()
	svc, _ := movingService(t, f, s)
	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})
	takeRecords(t, tl.Frames, 4)
	// A line sent live: the tail's own follows hold their claims.
	writeWeb(s, "web-2", 21)
	takeRecords(t, tl.Frames, 1)
	f.set(func() { f.acquireErr = errors.New("boom") })

	// One frame: the tail that fails takes no other.
	f.store.Apply(t, webPod("web-3", "node-a", container{name: "app"}))
	tell(t, f.pods, bookmark)
	for range tl.Frames.Frames {
	}

	assert.ErrorContains(t, tl.Frames.Err(), "boom")
}

// A reconcile over a log file that was cleared fails the tail: it files no row in a
// file that is gone.
func TestAReconcileOverAClearedLogFileFailsTheTail(t *testing.T) {
	t.Parallel()
	svc, f := followService(t, webServer())
	reg, err := svc.registry("7", f.active.Cache.ID, f.active.Cache.Spec.ServerUID)
	require.NoError(t, err)
	tl := newTail(svc, "7", &kubelet.Claim{}, reg, pageCursor{scope: webScope}, nil, TailRequest{})
	require.NoError(t, svc.Clear(int64(f.active.Cache.ID)))

	assert.ErrorIs(t, tl.reconcile(t.Context(), nil), logstore.ErrClosed)
}

// A joiner whose handle cannot be taken, its log file cleared after its row was
// filed, fails the tail with the clear's refusal: it reads nothing.
func TestAJoinerWhoseHandleCannotBeTakenFailsTheTail(t *testing.T) {
	t.Parallel()
	svc, f := followService(t, webServer())
	reg, err := svc.registry("7", f.active.Cache.ID, f.active.Cache.Spec.ServerUID)
	require.NoError(t, err)
	tl := newTail(svc, "7", &kubelet.Claim{}, reg, pageCursor{scope: webScope}, nil, TailRequest{})
	ids, err := reg.PutStreams(t.Context(), []logstore.Stream{rowOf("web-1", "app")})
	require.NoError(t, err)
	tr := tl.newReader(web1Stream(), ids[0])
	require.NoError(t, svc.Clear(int64(f.active.Cache.ID)))

	require.ErrorIs(t, tl.readLive(t.Context(), tr), errCacheCleared)
	assert.Nil(t, tr.syncer)
	assert.Empty(t, tl.ready)
}

// A joiner's probe found its previous log unserved, and the log file is cleared before
// the tail takes the answer: the tail fails with the file's error.
func TestAJoinerFoundUnservedOverAClearedFileFailsTheTail(t *testing.T) {
	t.Parallel()
	svc, f := followService(t, webServer())
	reg, err := svc.registry("7", f.active.Cache.ID, f.active.Cache.Spec.ServerUID)
	require.NoError(t, err)
	tl := newTail(svc, "7", &kubelet.Claim{}, reg, pageCursor{scope: webScope}, nil, TailRequest{})
	ids, err := reg.PutStreams(t.Context(), []logstore.Stream{rowOf("web-1", "app")})
	require.NoError(t, err)
	tr := tl.newReader(web1Stream(), ids[0])
	require.NoError(t, svc.Clear(int64(f.active.Cache.ID)))

	err = tl.followed(t.Context(), nil, followAnswer{reader: tr, unserved: errSkipped})

	require.ErrorIs(t, err, logstore.ErrClosed)
	assert.Empty(t, tl.ready)
}

// A reader that leaves the view with a demand in flight cancels it, gives back its
// follow and its handle, and the demand's answer is dropped.
func TestAReaderThatLeavesCancelsItsDemand(t *testing.T) {
	t.Parallel()
	s := webServer()
	svc, f := followService(t, s)
	tl := followedTail(t, svc, f, s)
	tr := tailReaderOf(t, tl, web1A)
	cancelled := make(chan struct{})
	tr.r.syncer = liveCoverer{cover: func(ctx context.Context, _ logsync.Demand) (logsync.Outcome, error) {
		<-ctx.Done()
		close(cancelled)
		return logsync.Outcome{}, ctx.Err()
	}}
	require.NoError(t, tl.demand(t.Context(), tr, logsync.Demand{}))

	tl.leave(tr)
	testutil.Wait(t, cancelled, "the demand's cancel")
	walk, err := tl.answered(t.Context(), recvAnswer(t, tl))
	tl.running.Wait()

	require.NoError(t, err)
	assert.False(t, walk)
	assert.Equal(t, readerLeft, tr.state)
	assert.Nil(t, tr.following)
	assert.Nil(t, tr.syncer)
}

// A reader that leaves the view leaves the queue of readers with a walk to make, and
// gives up its share of a query.
func TestALeaverGivesUpItsPlaceInTheQueue(t *testing.T) {
	t.Parallel()
	s := webServer()
	svc, f := followService(t, s)
	tl := followedTail(t, svc, f, s)
	tr := tailReaderOf(t, tl, web1A)
	tl.ready = []*tailReader{tr}
	tl.sharing.Store(1)

	tl.leave(tr)

	assert.Empty(t, tl.ready)
	assert.False(t, tr.ready())
	assert.Zero(t, tl.sharing.Load())
}

// reconcilingTail is a tail of req over f's mirror and the kubelet s, at 10:00:20,
// whose loop the test stands in for: it reconciles, and takes each joiner's follow
// (takeFollows). Its context ends with the test.
func reconcilingTail(t *testing.T, f *fakeService, s http.Handler, req TailRequest) (*tail, context.Context) {
	t.Helper()
	svc, _ := movingService(t, f, s)
	reg, err := svc.registry("7", f.active.Cache.ID, f.active.Cache.Spec.ServerUID)
	require.NoError(t, err)
	_, start, _, err := tailStartCursor(req, at(20*time.Second))
	require.NoError(t, err)
	// A joiner that reads a previous log probes it over the claim.
	claim, err := kubelet.Open(t.Context(), svc.clusters, "7", f.active.Cache.Spec.ServerUID, svc.set.retry)
	require.NoError(t, err)
	tl := newTail(svc, "7", claim, reg, start, nil, req)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(func() {
		cancel()
		tl.running.Wait()
		claim.Close()
	})
	return tl, ctx
}

// takeFollows takes n joiners' follows as the loop does.
func takeFollows(t *testing.T, ctx context.Context, tl *tail, n int) {
	t.Helper()
	for range n {
		require.NoError(t, tl.followed(ctx, nil, recvFollow(t, tl)))
	}
}

// recvFollow is the next joiner's follow answer tl's loop would take, counted as the
// loop counts it (tail.joins).
func recvFollow(t *testing.T, tl *tail) followAnswer {
	t.Helper()
	a := testutil.Recv(t, tl.follows, "a joiner's follow")
	tl.joins--
	return a
}

// recvAnswer is the next demand's answer tl's loop would take, counted as the loop
// counts it (tail.demands).
func recvAnswer(t *testing.T, tl *tail) demandAnswer {
	t.Helper()
	a := testutil.Recv(t, tl.answers, "a demand's answer")
	tl.demands--
	return a
}

// watchReleases records each handle tl gives back, and answers whether it gave back
// h.
func watchReleases(tl *tail) (released func(h *logsync.Handle) bool) {
	var mu sync.Mutex
	got := map[*logsync.Handle]bool{}
	release := tl.releaseHandle
	tl.releaseHandle = func(h *logsync.Handle) {
		release(h)
		mu.Lock()
		defer mu.Unlock()
		got[h] = true
	}
	return func(h *logsync.Handle) bool {
		mu.Lock()
		defer mu.Unlock()
		return got[h]
	}
}

// A pod the start cursor owes a hole joins the tail: its reader takes the hole, which
// the tail's ending then does not name (G21).
func TestAJoinersReaderTakesTheHoleTheCursorOwesIt(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	tl, ctx := reconcilingTail(t, f, web3Server(), TailRequest{Scope: webScope, Since: timeAt(0)})
	resolved, err := resolveScope(ctx, f, "7", "", webScope, true)
	require.NoError(t, err)
	for _, st := range resolved.streams {
		tl.unread[keyOf(st)] = *holeOver(posAt(time.Second).TS, posAt(2*time.Second).TS)
	}

	require.NoError(t, tl.reconcile(ctx, nil))

	assert.Empty(t, tl.unread)
}

// A pod joins a tail from 10:00:10 with a previous instance that finished at
// 10:00:05. The tail does not read that instance, as at its open, and reads the one
// that runs (G22).
func TestAPodThatJoinsReadsNoPreviousLogFinishedBeforeTheStart(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	tl, ctx := reconcilingTail(t, f, webServer(), TailRequest{Scope: webScope, Since: timeAt(10 * time.Second)})
	body := webPod("web-3", "node-a", container{name: "app", restarted: true})
	appStatus(body)["lastState"].(map[string]any)["terminated"].(map[string]any)["finishedAt"] = "2026-10-08T10:00:05Z"
	f.store.Apply(t, body)

	require.NoError(t, tl.reconcile(ctx, nil))

	previous, current := tailReaderOf(t, tl, appInstance("web-3", 0)), tailReaderOf(t, tl, appInstance("web-3", 1))
	assert.Equal(t, readerSkipped, previous.state, "the previous instance")
	assert.Nil(t, previous.syncer)
	assert.Equal(t, readerJoining, current.state, "the instance that runs")
}

// web-3 joins a tail while a page reads its log, and the kubelet holds that read. The
// joiner's follow waits behind the page's demand, and the tail goes on sending web-2's
// lines meanwhile. Once the read ends, web-3 is read too.
func TestAJoinerWhoseFollowWaitsHoldsUpNoOtherReader(t *testing.T) {
	t.Parallel()
	s := web3Server()
	reading, release := make(chan struct{}), make(chan struct{})
	held := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/web-3/") && r.URL.Query().Get("follow") != "true" {
			select {
			case reading <- struct{}{}:
			case <-release:
			case <-r.Context().Done():
				return
			}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		s.ServeHTTP(w, r)
	})
	f := webMirror(t)
	svc, resolves := movingService(t, f, held)
	// Registered after the server's close, so it runs first: a test that fails while
	// the read is held does not hang there.
	releaseRead := sync.OnceFunc(func() { close(release) })
	t.Cleanup(releaseRead)
	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})
	takeRecords(t, tl.Frames, 4)
	resolves.Drain()

	f.store.Apply(t, webPod("web-3", "node-a", container{name: "app"}))
	paged := make(chan error, 1)
	go func() {
		_, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: podSource("web-3", false, "app"), Since: timeAt(0), PageFrom: PageFromFirst})
		paged <- err
	}()
	select {
	case <-reading:
	case err := <-paged:
		t.Fatalf("the page ended before its read of web-3: %v", err)
	case <-time.After(testutil.Timeout): // coverage:ignore the failsafe arm: reaching it waits out Timeout
		t.Fatal("timed out waiting for the page's read of web-3")
	}
	joinWeb3(t, f)
	resolves.Await(t, "the resolve after web-3 joined")
	writeWeb(s, "web-2", 22)
	meanwhile := takeRecords(t, tl.Frames, 1)
	releaseRead()
	joined := takeRecords(t, tl.Frames, 3)

	assert.Equal(t, []string{"web-2"}, podsOfRecords(meanwhile))
	assert.Equal(t, []int{22}, secondsOf(meanwhile))
	assert.Equal(t, []string{"web-3", "web-3", "web-3"}, podsOfRecords(joined))
	assert.Equal(t, []int{0, 2, 8}, secondsOf(joined))
	require.NoError(t, testutil.Recv(t, paged, "the page"))
}

// joiningTail is a tail over svc's registry and its reader of web-1, which joined and
// asked for its follow, once the kubelet has the follow: the ask's answer waits for
// the tail's loop, which the test stands in for. end ends the tail's context, waits
// for its goroutines and closes it, once; the test's cleanup ends it too.
func joiningTail(t *testing.T, svc *Service, f *fakeService, s *logstest.Server) (tl *tail, tr *tailReader, ctx context.Context, end func()) {
	t.Helper()
	reg, err := svc.registry("7", f.active.Cache.ID, f.active.Cache.Spec.ServerUID)
	require.NoError(t, err)
	claim, err := kubelet.Open(t.Context(), svc.clusters, "7", f.active.Cache.Spec.ServerUID, svc.set.retry)
	require.NoError(t, err)
	tl = newTail(svc, "7", claim, reg, pageCursor{scope: webScope}, nil, TailRequest{})
	ids, err := reg.PutStreams(t.Context(), []logstore.Stream{rowOf("web-1", "app")})
	require.NoError(t, err)
	tr = tl.newReader(web1Stream(), ids[0])
	tl.byKey[web1A] = tr
	ctx, cancel := context.WithCancel(t.Context())
	end = sync.OnceFunc(func() {
		cancel()
		tl.running.Wait()
		tl.close()
	})
	t.Cleanup(end)
	require.NoError(t, tl.readLive(ctx, tr))
	require.Equal(t, readerJoining, tr.state)
	require.Eventually(t, func() bool { return s.FollowsOpened("prod/web-1/app") == 1 }, testutil.Timeout, time.Millisecond)
	return tl, tr, ctx, end
}

// followClosed waits until the kubelet has seen every follow of web-1's log close.
func followClosed(t *testing.T, s *logstest.Server) {
	t.Helper()
	const web1 = "prod/web-1/app"
	require.Eventually(t, func() bool {
		opened := s.FollowsOpened(web1)
		return opened > 0 && s.FollowsClosed(web1) == opened
	}, testutil.Timeout, time.Millisecond)
}

// A reader that leaves the view before its follow's answer comes back keeps its
// place and holds nothing, and the answer gives back the follow and the handle.
func TestAReaderThatLeavesWhileJoiningGivesBackItsFollow(t *testing.T) {
	t.Parallel()
	s := webServer()
	svc, f := followService(t, s)
	tl, tr, ctx, _ := joiningTail(t, svc, f, s)
	released := watchReleases(tl)
	h := tr.syncer

	tl.leave(tr)
	left := tr.state
	err := tl.followed(ctx, nil, recvFollow(t, tl))
	tl.running.Wait()

	require.NoError(t, err)
	assert.Equal(t, readerLeft, left)
	assert.Equal(t, readerLeft, tr.state)
	assert.Nil(t, tr.syncer)
	assert.Nil(t, tr.following)
	assert.Empty(t, tl.ready)
	assert.Zero(t, tl.sharing.Load())
	assert.True(t, released(h), "the handle")
	followClosed(t, s)
}

// A reader that leaves while joining and joins again before the first answer comes
// back reads over its new handle. The first answer gives back the old handle alone.
func TestAReaderThatRejoinsBeforeItsFollowComesBackReadsOverItsNewHandle(t *testing.T) {
	t.Parallel()
	s := webServer()
	svc, f := followService(t, s)
	tl, tr, ctx, _ := joiningTail(t, svc, f, s)
	released := watchReleases(tl)
	old := tr.syncer

	tl.leave(tr)
	require.NoError(t, tl.readLive(ctx, tr))
	joined := tr.syncer
	// The answers come in either order.
	takeFollows(t, ctx, tl, 2)

	assert.Equal(t, readerReading, tr.state)
	assert.Same(t, joined, tr.syncer)
	assert.NotNil(t, tr.following)
	assert.Equal(t, []*tailReader{tr}, tl.ready)
	assert.Equal(t, int64(1), tl.sharing.Load())
	require.Eventually(t, func() bool { return released(old) }, testutil.Timeout, time.Millisecond)
	assert.False(t, released(joined))
}

// A reader leaves while joining, and the tail ends before its loop takes the follow's
// answer, which alone holds the follow and the handle then. The answer gives both
// back, and the tail's close finds nothing of the reader's to give.
func TestATailThatEndsWhileAReaderJoinsGivesBackItsFollow(t *testing.T) {
	t.Parallel()
	s := webServer()
	svc, f := followService(t, s)
	tl, tr, _, end := joiningTail(t, svc, f, s)
	released := watchReleases(tl)
	h := tr.syncer

	tl.leave(tr)
	end()

	assert.True(t, released(h), "the handle")
	followClosed(t, s)
}

// A reader that read its instance to its end still holds its handle and its follow.
// Once its pod is deleted, the tail drops it and gives both back.
func TestATailGivesBackWhatADeletedPodsDoneReaderHolds(t *testing.T) {
	t.Parallel()
	s := webServer()
	f := webMirror(t)
	tl, ctx := reconcilingTail(t, f, s, TailRequest{Scope: webScope, Since: timeAt(0)})
	released := watchReleases(tl)
	require.NoError(t, tl.reconcile(ctx, nil))
	takeFollows(t, ctx, tl, 2)
	tr := tailReaderOf(t, tl, web1A)
	h := tr.syncer
	require.Eventually(t, func() bool { return s.FollowsOpened("prod/web-1/app") > 0 }, testutil.Timeout, time.Millisecond)
	// As send leaves a reader at its instance's end.
	tr.state = readerEnded
	tl.sharing.Add(-1)
	tr.unlisten()

	f.store.Delete(t, webPod("web-1", "node-a", container{name: "app"}, container{name: "istio-proxy"}))
	require.NoError(t, tl.reconcile(ctx, nil))

	assert.NotContains(t, tl.byKey, web1A)
	require.Eventually(t, func() bool { return released(h) }, testutil.Timeout, time.Millisecond)
	followClosed(t, s)
}

// A tail drops the readers of a pod once the mirror no longer holds it, so a tail of
// pods that come and go keeps only those it may read again. It keeps the readers of a
// pod that left its view and is still in the mirror, and every one while the mirror
// cannot say which pods are gone.
func TestATailDropsTheReadersOfADeletedPod(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	tl, ctx := reconcilingTail(t, f, webServer(), TailRequest{Scope: zoneScope, Since: timeAt(0)})
	instances := func() []InstanceKey { return slices.SortedFunc(maps.Keys(tl.byKey), compareInstances) }
	require.NoError(t, tl.reconcile(ctx, nil))
	require.Equal(t, []InstanceKey{web1A}, instances())

	// node-a leaves the zone and node-b enters it: web-1 is out of the view, and in
	// the mirror.
	f.store.Apply(t, node("node-a", "eu", "eu-1c", "linux", "amd64"))
	f.store.Apply(t, node("node-b", "eu", "eu-1a", "linux", "arm64"))
	require.NoError(t, tl.reconcile(ctx, nil))
	assert.Equal(t, []InstanceKey{web1A, web2A}, instances())
	assert.Equal(t, readerLeft, tailReaderOf(t, tl, web1A).state)

	f.store.Delete(t, webPod("web-1", "node-a", container{name: "app"}, container{name: "istio-proxy"}))
	f.set(func() { f.queryErr, f.queryErrOn = errors.New("db closed"), "AND uid IN (SELECT value FROM json_each" })
	require.NoError(t, tl.reconcile(ctx, nil))
	assert.Equal(t, []InstanceKey{web1A, web2A}, instances(), "a mirror that cannot say")

	f.set(func() { f.queryErr = nil })
	require.NoError(t, tl.reconcile(ctx, nil))
	assert.Equal(t, []InstanceKey{web2A}, instances())
}

// web-1 is named twice under a zone filter, and its app is excluded. Once its node
// leaves the zone, the excluded reader counts for no source, so the tail does not end
// as one whose every instance is excluded: the pod reads on when its node is back
// (G39, G42).
func TestAnExcludedReaderOutOfTheViewDoesNotEndTheTail(t *testing.T) {
	t.Parallel()
	istio := web1A
	istio.ContainerName, istio.ContainerID = "istio-proxy", containerID("uid-web-1", "istio-proxy", 0)
	scope := Scope{Filters: zoneScope.Filters, Sources: []ScopeSource{
		{Namespace: "prod", Kind: SourcePod, Name: "web-1", Containers: []string{"app"}},
		{Namespace: "prod", Kind: SourcePod, Name: "web-1", Containers: []string{"app", "istio-proxy"}},
	}}
	f := webMirror(t)
	tl, ctx := reconcilingTail(t, f, webServer(), TailRequest{Scope: scope, Since: timeAt(0)})
	require.NoError(t, tl.reconcile(ctx, nil))
	app := tailReaderOf(t, tl, web1A)
	require.Equal(t, []int{0, 1}, app.r.st.sources)
	tl.stop(app, readerEnded)
	app.exclude(exclusionOf(app.r.st), nil)
	require.NoError(t, tl.viewEnding())

	f.store.Apply(t, node("node-a", "eu", "eu-1c", "linux", "amd64"))
	require.NoError(t, tl.reconcile(ctx, nil))

	assert.Equal(t, readerExcluded, app.state)
	assert.Equal(t, readerLeft, tailReaderOf(t, tl, istio).state)
	assert.NoError(t, tl.viewEnding())

	f.store.Apply(t, node("node-a", "eu", "eu-1a", "linux", "amd64"))
	require.NoError(t, tl.reconcile(ctx, nil))

	assert.Equal(t, []int{0, 1}, app.r.st.sources)
	assert.Equal(t, readerJoining, tailReaderOf(t, tl, istio).state)
	assert.NoError(t, tl.viewEnding())
}

// The cluster refuses web-1's log, live or while the tail catches up, and the tail
// excludes the instance. Its node leaves the zone, the cluster serves the log again,
// and the node comes back. The tail asks for no line of the instance (G29, G32).
func TestAnExclusionOutlivesItsReadersPlaceInTheView(t *testing.T) {
	t.Parallel()
	live := func(t *testing.T, f *fakeService, s *logstest.Server) (*tail, context.Context) {
		s.SetRefusal("prod/web-1/app", &logstest.Denial{Code: http.StatusForbidden, Message: "no"})
		tl, ctx := reconcilingTail(t, f, s, TailRequest{Scope: zoneScope, Since: timeAt(0)})
		require.NoError(t, tl.reconcile(ctx, nil))
		takeFollows(t, ctx, tl, 1)
		web1 := tailReaderOf(t, tl, web1A)
		require.Eventually(t, func() bool { return web1.following.State().Ended }, testutil.Timeout, time.Millisecond)
		excluded, err := tl.followEnded(ctx, nil, web1)
		require.NoError(t, err)
		require.True(t, excluded)
		tl.takeSettle(testutil.Recv(t, tl.settles, "web-1's settle"))
		tl.ready = nil
		out := make(chan TailFrame, 8)
		require.NoError(t, tl.takeTurn(ctx, out, web1))
		close(out)
		_, notices := linesOf(framesIn(out))
		require.Equal(t, []refusal.Code{refusal.CodeStreamExcluded}, notices)
		return tl, ctx
	}
	catchingUpPage := func(t *testing.T, f *fakeService, s *logstest.Server) (*tail, context.Context) {
		svc, _ := movingService(t, f, s)
		tl := catchingUp(t, svc, zoneScope, 0)
		// The probe worked, and the page's read is refused.
		s.SetRefusal("prod/web-1/app", &logstest.Denial{Code: http.StatusForbidden, Message: "no"})
		_, notices := linesOf(caughtUp(t, tl))
		require.Equal(t, []refusal.Code{refusal.CodeStreamExcluded}, notices)
		return tl, t.Context()
	}
	for name, exclude := range map[string]func(*testing.T, *fakeService, *logstest.Server) (*tail, context.Context){
		"live":        live,
		"catching up": catchingUpPage,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := webMirror(t)
			s := webServer()
			tl, ctx := exclude(t, f, s)
			web1 := tailReaderOf(t, tl, web1A)
			require.Equal(t, readerExcluded, web1.state)
			e := web1.exclusion
			out := make(chan TailFrame, 8)

			f.store.Apply(t, node("node-a", "eu", "eu-1c", "linux", "amd64"))
			require.NoError(t, tl.reconcile(ctx, out))
			s.SetRefusal("prod/web-1/app", nil)
			writeWeb(s, "web-1", 21)
			asked := len(s.RequestsOf("prod/web-1/app"))
			f.store.Apply(t, node("node-a", "eu", "eu-1a", "linux", "amd64"))
			require.NoError(t, tl.reconcile(ctx, out))

			assert.Same(t, web1, tailReaderOf(t, tl, web1A))
			assert.Equal(t, readerExcluded, web1.state)
			assert.Equal(t, e, web1.exclusion)
			assert.Zero(t, tl.joins)
			assert.Empty(t, tl.ready)
			assert.Len(t, s.RequestsOf("prod/web-1/app"), asked)
			require.Equal(t, ErrTooMany, tl.end(ctx, out, ErrTooMany))
			assert.Empty(t, out)
		})
	}
}

// A reconcile that fails while the tail is live ends the tail with its error: here
// the log file refuses web-3's row.
func TestAReconcileThatFailsEndsTheLiveTail(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	f := webMirror(t)
	svc, _ := serviceIn(t, f, web3Server(), dir, testRetention)
	svc.set.timing.Flush = testutil.Timeout
	svc.set.settle = 0
	svc.set.now = func() time.Time { return at(20 * time.Second) }
	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})
	takeRecords(t, tl.Frames, 4)
	db, err := sql.Open("sqlite", filepath.Join(dir, fmt.Sprint(f.active.Cache.ID)+".db"))
	require.NoError(t, err)
	_, err = db.Exec(`CREATE TRIGGER refuse_streams BEFORE INSERT ON streams BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	// One frame: the tail that fails takes no other.
	f.store.Apply(t, webPod("web-3", "node-a", container{name: "app"}))
	tell(t, f.pods, bookmark)
	for range tl.Frames.Frames {
	}

	assert.ErrorContains(t, tl.Frames.Err(), "refused")
}

// watching is a tail of scope over f's mirror with its view's watches open, and
// nothing else of it built.
func watching(t *testing.T, f *fakeService, scope Scope) *tail {
	t.Helper()
	svc, _ := serviceOver(t, f, twoWebs())
	tl := &tail{s: svc, id: "7"}
	tl.start.scope = scope
	require.NoError(t, tl.watch(t.Context(), f.active.Cache.ID))
	t.Cleanup(tl.view.stop)
	return tl
}

// watchOf is the view's watch of resource: of a workload's, web's replica sets,
// watched after its deployments.
func watchOf(v *view, resource string) objectWatch {
	switch resource {
	case "pods":
		return v.pods
	case "nodes":
		return v.nodes
	}
	return v.workloads[1]
}

// endWatch ends the fake's watch of resource with err.
func endWatch(f *fakeService, resource string, err error) {
	var old chan cluster.ClusterCachedDataObjectCollectionWatchFrame
	f.set(func() {
		switch resource {
		case "pods":
			old, f.podsErr = f.pods, err
		case "nodes":
			old, f.nodesErr = f.nodes, err
		default:
			old, f.workloadsErr = f.workloadLocked(resource), err
		}
	})
	close(old)
}

// A watch that ends clean, as its cache's clear or removal ends it, ends the tail as
// one whose cache was cleared. One that fails ends it with its reason (cases 12 and 13,
// G42).
func TestAWatchThatEndsEndsTheTail(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	for _, resource := range []string{"pods", "replicasets", "nodes"} {
		for _, tc := range []struct {
			name string
			err  error
			want error
		}{
			{"clean", nil, errCacheCleared},
			{"failed", boom, boom},
		} {
			t.Run(resource+" "+tc.name, func(t *testing.T) {
				t.Parallel()
				f := sharedMirror(t)
				// A watch ends with the error it was opened with.
				f.podsErr, f.nodesErr, f.workloadsErr = tc.err, tc.err, tc.err
				tl := watching(t, f, zoneScope)
				w := watchOf(tl.view, resource)
				endWatch(f, resource, tc.err)

				ended := testutil.Recv(t, tl.view.ended, "the watch's end")

				assert.Same(t, w, ended)
				assert.ErrorIs(t, watchEnd(t.Context(), ended), tc.want)
			})
		}
	}
}

// A tail that ends, which ends its watches clean, ends with its own cancel.
func TestAnEndedTailsWatchEndsItWithItsCancel(t *testing.T) {
	t.Parallel()
	f := sharedMirror(t)
	tl := watching(t, f, web1Scope)
	w := tl.view.pods
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	tl.view.stop()
	testutil.WaitClosed(t, w.Frames, "the watch's end")

	assert.ErrorIs(t, watchEnd(ctx, w), context.Canceled)
}

// A view's stop returns only once its watches' forwards have, each having told the
// view that its watch ended.
func TestAViewsStopWaitsForItsForwards(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		held := make(chan struct{})
		// The watch stays open past its context's end until held closes, as one still
		// draining does.
		w := cluster.NewStream(ctx, func(ctx context.Context, _ chan<- objectFrame) error {
			<-ctx.Done()
			<-held
			return nil
		})
		v := &view{cancel: cancel, ended: make(chan objectWatch, 1)}
		v.forwardMoves(w, make(chan struct{}, 1))
		stopped := make(chan struct{})
		go func() {
			v.stop()
			close(stopped)
		}()

		synctest.Wait()
		select {
		case <-stopped:
			t.Fatal("stop returned while a forward was running")
		default:
		}

		close(held)
		<-stopped
		assert.Same(t, w, <-v.ended)
	})
}

// web3 is a third pod under web's replica set, on node-a.
func web3() map[string]any {
	return pod("web-3", "uid-web-3", "node-a", webReplicaSet(), container{name: "app"})
}

// A pod that joins while the mirror is syncing is followed once the mirror is ready,
// with no frame after (case 11, G39).
func TestAPodThatJoinsWhileTheMirrorSyncsIsFollowedOnceItIsReady(t *testing.T) {
	t.Parallel()
	s := twoWebs()
	s.Add("prod/web-3/app", logstest.Stamped(20*time.Second, "e"))
	f := webMirror(t)
	svc, f := serviceOver(t, f, s)
	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})
	takeRecords(t, tl.Frames, 4)
	syncing := testutil.NewProbe[cluster.ClusterCacheHealth](8)
	f.set(func() {
		f.health = cluster.ClusterCacheHealth{Reason: "Connecting"}
		f.healthRead = syncing
	})
	f.store.Apply(t, web3())
	tell(t, f.pods, bookmark)
	sendPod(t, f, "web-3")
	for {
		if h := syncing.Await(t, "a resolve of the syncing mirror"); !h.Trusted() {
			break
		}
	}

	f.set(func() { f.health = cluster.ClusterCacheHealth{Reason: "Watching"} })

	rec := takeRecords(t, tl.Frames, 1)[0]
	assert.Equal(t, "web-3", rec.Stream.PodName)
	assert.Equal(t, "e", rec.Message)
}

// A pods watch that ends clean ends the tail as replaced: its cache is gone, and the
// caller's resume reads on (case 12, G42).
func TestATailWhosePodsWatchEndsCleanEndsAsReplaced(t *testing.T) {
	t.Parallel()
	svc, f := serviceOver(t, sharedMirror(t), twoWebs())
	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})
	takeRecords(t, tl.Frames, 4)

	endWatch(f, "pods", nil)

	assert.Equal(t, &errCacheCleared, endOf(t, tl.Frames.Frames))
	assert.NoError(t, tl.Frames.Err())
}

// A mirror watch that fails ends the tail with the watch's reason (case 13, G42).
func TestATailWhoseWatchFailsEndsWithItsReason(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	f := sharedMirror(t)
	f.podsErr = boom
	svc, f := serviceOver(t, f, twoWebs())
	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})
	takeRecords(t, tl.Frames, 4)

	endWatch(f, "pods", boom)

	assert.Nil(t, endOf(t, tl.Frames.Frames))
	assert.ErrorIs(t, tl.Frames.Err(), boom)
}

// A mirror still syncing, with no cache open, or with no node for a label filter, is
// asked again after the retry. A cluster whose identity moved ends the tail as
// revoked, and any other failure as it is.
func TestAMirrorThatCannotBeReadIsAskedAgainOrEndsTheTail(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	for _, tc := range []struct {
		name  string
		err   error
		retry bool
		want  error
	}{
		{"syncing", ErrSyncing, true, nil},
		{"no cache", ErrNoCache, true, nil},
		{"no nodes", refusal.NoNodes{Refusal: refusal.New(refusal.CodeNoNodes, "no nodes")}, true, nil},
		{"identity moved", fmt.Errorf("%w: another cluster", cluster.ErrIdentityMismatch), false, errIdentityMoved},
		{"too many", ErrTooMany, false, ErrTooMany},
		{"cut", errCut, false, errCut},
		{"a failure", boom, false, boom},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tl := &tail{s: &Service{set: settings{retry: time.Hour}}}

			err := tl.retryResolve(tc.err)

			assert.Equal(t, tc.want, err)
			assert.Equal(t, tc.retry, tl.retry != nil)
		})
	}
	assert.Equal(t, refusal.CodeRevoked, errIdentityMoved.Code)
}

// A tail under a zone filter whose mirror briefly holds no nodes, as while it syncs
// them, reads nothing and asks again after the retry. Once the nodes are back, with no
// frame naming them, it goes on (G39).
func TestATailWhoseMirrorBrieflyHoldsNoNodesGoesOn(t *testing.T) {
	t.Parallel()
	s := webServer()
	f := webMirror(t)
	svc, resolves := movingService(t, f, s)
	tl, _ := tailOf(t, svc, TailRequest{Scope: zoneScope, Since: timeAt(0)})
	takeRecords(t, tl.Frames, 2)
	resolves.Drain()

	f.betweenReadings(func() {
		for _, n := range webNodes() {
			f.store.Delete(t, n)
		}
	})
	tell(t, f.nodes, bookmark)
	resolves.Await(t, "the resolve that finds no nodes")
	writeWeb(s, "web-1", 21)
	noFrame(t, tl.Frames)
	f.betweenReadings(func() {
		for _, n := range webNodes() {
			f.store.Apply(t, n)
		}
	})

	assert.Equal(t, []int{21}, secondsOf(takeRecords(t, tl.Frames, 1)))
	noFrame(t, tl.Frames)
}

// A tail whose mirror holds no nodes for its zone filter waits for the retry. A pod
// source deleted meanwhile, with no frame naming it, ends the tail at the retry
// (G42).
func TestATailWaitingToResolveEndsOnceItsSourceIsGone(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	svc, resolves := movingService(t, f, webServer())
	tl, _ := tailOf(t, svc, TailRequest{Sources: web1Scope.Sources, Filters: zoneScope.Filters, Since: timeAt(0)})
	takeRecords(t, tl.Frames, 2)
	resolves.Drain()

	f.betweenReadings(func() {
		for _, n := range webNodes() {
			f.store.Delete(t, n)
		}
	})
	tell(t, f.nodes, bookmark)
	resolves.Await(t, "the resolve that finds no nodes")
	f.betweenReadings(func() { f.store.Delete(t, webObjects()[2]) })

	assert.Equal(t, new(refusal.New(refusal.CodeFinished, "pods/web-1 in prod was deleted")), endOf(t, tl.Frames.Frames))
	assert.NoError(t, tl.Frames.Err())
}

// A tail whose cluster now answers as another server ends as revoked.
func TestATailWhoseClusterIdentityMovesEndsAsRevoked(t *testing.T) {
	t.Parallel()
	f := sharedMirror(t)
	svc, f := serviceOver(t, f, twoWebs())
	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})
	takeRecords(t, tl.Frames, 4)

	f.set(func() { f.active.Cluster = recordAt("uid-2") })
	tell(t, f.pods, bookmark)

	assert.Equal(t, &errIdentityMoved, endOf(t, tl.Frames.Frames))
	assert.NoError(t, tl.Frames.Err())
}

// A second restart makes C join and A leave in one reconcile. C shares no query
// while its follow is asked for: only B, still read, counts.
func TestAReaderThatJoinsAsAnotherLeavesSharesNoQueryYet(t *testing.T) {
	t.Parallel()
	s := webServer()
	s.Restart("prod/web-1/app")
	f := webMirror(t)
	f.store.Apply(t, web1At(1))
	svc, _ := movingService(t, f, s)
	reg, err := svc.registry("7", f.active.Cache.ID, f.active.Cache.Spec.ServerUID)
	require.NoError(t, err)
	// A joiner that reads a previous log probes it over the claim.
	claim, err := kubelet.Open(t.Context(), svc.clusters, "7", f.active.Cache.Spec.ServerUID, svc.set.retry)
	require.NoError(t, err)
	tl := newTail(svc, "7", claim, reg, pageCursor{scope: web1Scope}, nil, TailRequest{})
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(func() {
		cancel()
		tl.running.Wait()
		claim.Close()
		for tr := range tl.readers() {
			tl.releaseNow(tr.following, tr.syncer)
		}
	})
	require.NoError(t, tl.reconcile(ctx, nil))
	takeFollows(t, ctx, tl, 2)
	require.Equal(t, int64(2), tl.sharing.Load())
	f.store.Apply(t, web1At(2))
	s.Restart("prod/web-1/app")

	require.NoError(t, tl.reconcile(ctx, nil))

	require.Len(t, tl.byKey, 3)
	assert.Equal(t, readerLeft, tailReaderOf(t, tl, web1A).state)
	assert.Equal(t, readerReading, tailReaderOf(t, tl, web1B).state)
	assert.Equal(t, readerJoining, tailReaderOf(t, tl, appInstance("web-1", 2)).state)
	assert.Equal(t, int64(1), tl.sharing.Load())
}

// A reader that left joins again when the view shows its instance, though a later
// instance of its container reads meanwhile. The later one reads on.
func TestAReaderThatLeftJoinsAgainBesideALaterInstance(t *testing.T) {
	t.Parallel()
	s := webServer()
	s.Restart("prod/web-1/app")
	f := webMirror(t)
	f.store.Apply(t, web1At(1))
	svc, _ := movingService(t, f, s)
	reg, err := svc.registry("7", f.active.Cache.ID, f.active.Cache.Spec.ServerUID)
	require.NoError(t, err)
	claim, err := kubelet.Open(t.Context(), svc.clusters, "7", f.active.Cache.Spec.ServerUID, svc.set.retry)
	require.NoError(t, err)
	tl := newTail(svc, "7", claim, reg, pageCursor{scope: web1Scope}, nil, TailRequest{})
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(func() {
		cancel()
		tl.running.Wait()
		claim.Close()
		for tr := range tl.readers() {
			tl.releaseNow(tr.following, tr.syncer)
		}
	})
	require.NoError(t, tl.reconcile(ctx, nil))
	takeFollows(t, ctx, tl, 2)
	earlier, later := tailReaderOf(t, tl, web1A), tailReaderOf(t, tl, web1B)
	tl.leave(earlier)

	require.NoError(t, tl.reconcile(ctx, nil))

	assert.Equal(t, readerJoining, earlier.state)
	assert.Equal(t, readerReading, later.state)
}

// web-3 joins the Deployment after a restart: its previous instance finished at
// 10:00:05, before the tail's start. The tail reads web-3's current instance, and
// asks for no previous log (G36).
func TestAPodThatJoinsAfterARestartIsNotAskedForAPreviousLogBeforeTheStart(t *testing.T) {
	t.Parallel()
	s := web3Server()
	f := webMirror(t)
	svc, resolves := movingService(t, f, s)
	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(10 * time.Second)})
	takeRecords(t, tl.Frames, 1)
	resolves.Drain()

	body := pod("web-3", "uid-web-3", "node-a", webReplicaSet(), container{name: "app", restarted: true})
	appStatus(body)["lastState"].(map[string]any)["terminated"].(map[string]any)["finishedAt"] = "2026-10-08T10:00:05Z"
	f.store.Apply(t, body)
	tell(t, f.pods, bookmark)
	tell(t, f.pods, podFrame(cluster.CollectionWatchFrameAdded, "web-3"))
	resolves.Await(t, "the resolve after web-3 joined")
	writeWeb(s, "web-3", 21)

	live := takeRecords(t, tl.Frames, 1)
	assert.Equal(t, []string{"web-3"}, podsOfRecords(live))
	assert.Equal(t, []int{21}, secondsOf(live))
	assert.Empty(t, s.RequestsOf("prod/web-3/app/previous"))
}

// web-3 joins the Deployment after a restart, its previous instance finished at
// 10:00:15, after the tail's start, and the node has removed that log. The tail names
// web-3's previous log and reads its current instance, in either order (G22).
func TestAPodThatJoinsWithItsPreviousLogRemovedIsNamedAndReadOn(t *testing.T) {
	t.Parallel()
	s := web3Server()
	f := webMirror(t)
	svc, resolves := movingService(t, f, s)
	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(10 * time.Second)})
	takeRecords(t, tl.Frames, 1)
	resolves.Drain()

	body := pod("web-3", "uid-web-3", "node-a", webReplicaSet(), container{name: "app", restarted: true})
	appStatus(body)["lastState"].(map[string]any)["terminated"].(map[string]any)["finishedAt"] = "2026-10-08T10:00:15Z"
	f.store.Apply(t, body)
	tell(t, f.pods, bookmark)
	tell(t, f.pods, podFrame(cluster.CollectionWatchFrameAdded, "web-3"))
	resolves.Await(t, "the resolve after web-3 joined")
	writeWeb(s, "web-3", 21)

	frames := []TailFrame{takeFrame(t, tl.Frames), takeFrame(t, tl.Frames)}
	notices := noticesIn(frames)
	require.Len(t, notices, 1)
	assert.Equal(t, refusal.CodeStreamSkipped, notices[0].Code)
	assert.Equal(t, &refusal.Stream{Namespace: "prod", PodName: "web-3", ContainerName: "app", Previous: true}, notices[0].Stream)
	assert.Equal(t, []int{21}, secondsOfInstance(recordsOfFrames(frames), appInstance("web-3", 1)))
	assert.NotEmpty(t, s.RequestsOf("prod/web-3/app/previous"))
	assert.Zero(t, s.FollowsOpened("prod/web-3/app/previous"))
}

// web-3 joins after a restart, and the cluster answers 401 for its previous log: the
// tail ends as unauthorized, as a tail that opens on that answer does (G42).
func TestAJoinerWhosePreviousLogIsUnauthorizedEndsTheTail(t *testing.T) {
	t.Parallel()
	s := web3Server()
	refusing := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/web-3/") && r.URL.Query().Get("previous") == "true" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		s.ServeHTTP(w, r)
	})
	f := webMirror(t)
	svc, resolves := movingService(t, f, refusing)
	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(10 * time.Second)})
	takeRecords(t, tl.Frames, 1)
	resolves.Drain()

	body := pod("web-3", "uid-web-3", "node-a", webReplicaSet(), container{name: "app", restarted: true})
	appStatus(body)["lastState"].(map[string]any)["terminated"].(map[string]any)["finishedAt"] = "2026-10-08T10:00:15Z"
	f.store.Apply(t, body)
	tell(t, f.pods, bookmark)
	tell(t, f.pods, podFrame(cluster.CollectionWatchFrameAdded, "web-3"))

	ended := endedFrame(t, tl.Frames)
	assert.Equal(t, refusal.CodeUnauthorized, ended.Code)
	assert.Zero(t, s.FollowsOpened("prod/web-3/app/previous"))
}

// A reader that left the view before it sent a line joins again, and its probe finds
// its previous log removed: its next walk looks below its start again. So does one
// whose probe answers only after it left, since it probes no more when it joins again.
// One that has yet to look keeps the look it owes.
func TestARejoiningReaderFoundUnservedLooksBelowItsStartAgain(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name             string
		looked, lookFrom *logstore.Pos
		left             bool
	}{
		{"it looked before it left", new(posAt(3 * time.Second)), nil, false},
		{"it has yet to look", nil, new(posAt(3 * time.Second)), false},
		{"the answer comes after it left", new(posAt(3 * time.Second)), nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, posAt(3*time.Second)))
			tl.reg = logsync.NewRegistry(file, nil, nil, logsync.DefaultTiming)
			t.Cleanup(func() { _ = tl.reg.Close() })
			tr := tailReaderOf(t, tl, web1A)
			tr.r.looked, tr.r.lookFrom = tc.looked, tc.lookFrom
			a := followAnswer{reader: tr, unserved: errSkipped}
			if tc.left {
				// The answer's handle is no longer the reader's.
				tr.state, tr.syncer = readerLeft, new(logsync.Handle)
			}

			require.NoError(t, tl.followed(t.Context(), nil, a))
			tr.unlisten()

			assert.Equal(t, new(posAt(3*time.Second)), tr.r.lookFrom)
			assert.NotNil(t, tr.r.unserved)
		})
	}
}

// web-1's app has finished, in a pod that runs on. A tail reads it to its end once,
// and reads it no more when the pod changes for another reason (case 13, G42).
func TestAFinishedContainerIsReadToItsEndOnce(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	s := newLogServer()
	s.Add(key, stampedLines(0, 1)...)
	s.End(key)
	f := webMirror(t)
	stopped := func() map[string]any {
		return finished(webPod("web-1", "node-a", container{name: "app"}, container{name: "istio-proxy"}))
	}
	f.store.Apply(t, stopped())
	svc, resolves := movingService(t, f, s)
	tl, _ := tailOf(t, svc, TailRequest{Scope: web1Scope, Since: timeAt(0)})
	assert.Equal(t, []int{0, 1}, secondsOf(takeRecords(t, tl.Frames, 2)))
	// The follow's end wakes the reader, whose read past the follow finds the end.
	require.Eventually(t, func() bool {
		asked := s.RequestsOf(key)
		return s.FollowsOpened(key) == 1 && s.FollowsClosed(key) == 1 && asked[len(asked)-1].Get("follow") == ""
	}, testutil.Timeout, time.Millisecond)
	resolves.Drain()
	asked := len(s.RequestsOf(key))

	labelled := stopped()
	labelled["metadata"].(map[string]any)["labels"] = map[string]any{"tier": "web"}
	f.store.Apply(t, labelled)
	tell(t, f.pods, bookmark)
	tell(t, f.pods, podFrame(cluster.CollectionWatchFrameModified, "web-1"))
	resolves.Await(t, "the resolve after web-1's labels moved")

	noFrame(t, tl.Frames)
	assert.Len(t, s.RequestsOf(key), asked)
	assert.Equal(t, 1, s.FollowsOpened(key))
}

// web-1 is excluded, and its pod is deleted before its turn comes. The reconcile that
// sees the deletion sends what the file holds of it and its notice, then drops its
// reader.
func TestAnExcludedInstanceWhosePodIsDeletedSendsAtOnce(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	tl, ctx := reconcilingTail(t, f, webServer(), TailRequest{Scope: zoneScope, Since: timeAt(0)})
	require.NoError(t, tl.reconcile(ctx, nil))
	takeFollows(t, ctx, tl, 1)
	web1 := tailReaderOf(t, tl, web1A)
	e := exclusionOf(web1.r.st)
	tl.exclude(ctx, web1, e)
	tl.takeSettle(testutil.Recv(t, tl.settles, "web-1's settle"))
	out := make(chan TailFrame, 8)

	f.store.Delete(t, webPod("web-1", "node-a", container{name: "app"}, container{name: "istio-proxy"}))
	require.NoError(t, tl.reconcile(ctx, out))

	close(out)
	frames := framesIn(out)
	require.NotEmpty(t, frames)
	assert.Equal(t, new(excludedNotice(e)), frames[len(frames)-1].Notice)
	assert.NotContains(t, tl.byKey, web1A)
	assert.NotContains(t, tl.ready, web1)
}

// web-1 is excluded, and its node leaves the zone before its turn comes. A pod out of
// the view sends no more lines (G39): the reconcile sends the notice alone. The reader
// keeps its exclusion, and the hole it owes, which the tail names as it ends (G21).
func TestAnExcludedInstanceWhosePodLeavesTheViewSendsItsNoticeAlone(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	tl, ctx := reconcilingTail(t, f, webServer(), TailRequest{Scope: zoneScope, Since: timeAt(0)})
	require.NoError(t, tl.reconcile(ctx, nil))
	takeFollows(t, ctx, tl, 1)
	web1 := tailReaderOf(t, tl, web1A)
	e := exclusionOf(web1.r.st)
	hole := &logline.Gap{After: at(-3 * time.Second), Before: at(-time.Second)}
	web1.r.hole = hole
	tl.exclude(ctx, web1, e)
	out := make(chan TailFrame, 8)

	f.store.Apply(t, node("node-a", "eu", "eu-1c", "linux", "amd64"))
	require.NoError(t, tl.reconcile(ctx, out))

	close(out)
	assert.Equal(t, []TailFrame{{Notice: new(excludedNotice(e))}}, framesIn(out))
	assert.Equal(t, readerExcluded, web1.state)
	assert.Equal(t, e, web1.exclusion)
	assert.Equal(t, hole, web1.r.hole)
	assert.NotContains(t, tl.ready, web1)
}

// web-1 is excluded with its demand's read still to return, and its pod is deleted
// meanwhile. The reconcile leaves it to its turn, which comes once its reads have
// settled and sends what the file holds of it, then its notice.
func TestAnExcludedInstanceWhosePodIsDeletedAsItSettlesSendsAtItsTurn(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	tl, ctx := reconcilingTail(t, f, webServer(), TailRequest{Scope: zoneScope, Since: timeAt(0)})
	require.NoError(t, tl.reconcile(ctx, nil))
	takeFollows(t, ctx, tl, 1)
	web1 := tailReaderOf(t, tl, web1A)
	require.Eventually(t, func() bool {
		saved, err := tl.newestSaved(ctx, web1)
		return err == nil && saved.at != logstore.Oldest
	}, testutil.Timeout, time.Millisecond)
	demandDone := make(chan struct{})
	web1.demandDone = demandDone
	e := exclusionOf(web1.r.st)
	tl.exclude(ctx, web1, e)
	out := make(chan TailFrame, 8)

	f.store.Delete(t, webPod("web-1", "node-a", container{name: "app"}, container{name: "istio-proxy"}))
	require.NoError(t, tl.reconcile(ctx, out))
	assert.Empty(t, out)
	assert.Equal(t, readerLeaving, web1.state)

	close(demandDone)
	tl.takeSettle(testutil.Recv(t, tl.settles, "web-1's settle"))
	require.Contains(t, tl.ready, web1)
	require.NoError(t, tl.takeTurn(ctx, out, web1))

	close(out)
	frames := framesIn(out)
	require.NotEmpty(t, frames)
	assert.NotEmpty(t, recordsOfFrames(frames))
	assert.Equal(t, new(excludedNotice(e)), frames[len(frames)-1].Notice)
	assert.Equal(t, readerExcluded, web1.state)
}

// web-1's follow ends by a 403 and its pod is deleted, both before one reconcile, while
// the file holds a line the tail has not sent. The line goes out, then the instance's
// notice: a deleted pod's saved lines are sent (G39), and the notice follows every line
// of its instance (G32, G40).
func TestAnInstanceExcludedAsItsPodIsDeletedSendsItsLinesThenItsNotice(t *testing.T) {
	t.Parallel()
	tl, ctx, f, web1 := refusedFollowTail(t, http.StatusForbidden)
	_, err := web1.r.file.(*logstore.Store).Write(ctx, []logstore.Fill{web1Fill(web1.r.row, 3, 3)}, false)
	require.NoError(t, err)
	// No turn but the one the settle queues.
	tl.ready = nil
	out := make(chan TailFrame, 8)

	f.store.Delete(t, webPod("web-1", "node-a", container{name: "app"}, container{name: "istio-proxy"}))
	require.NoError(t, tl.reconcile(ctx, out))
	assert.Empty(t, out)
	assert.Equal(t, readerLeaving, web1.state)
	tl.takeSettle(testutil.Recv(t, tl.settles, "web-1's settle"))
	require.Equal(t, []*tailReader{web1}, tl.ready)
	require.NoError(t, tl.takeTurn(ctx, out, web1))

	close(out)
	frames := framesIn(out)
	require.Len(t, frames, 2)
	assert.Equal(t, []int{3}, secondsOf(frameRecords(t, frames[:1])))
	assert.Equal(t, new(excludedNotice(web1.exclusion)), frames[1].Notice)
	assert.Equal(t, refusal.CodeDenied, web1.exclusion.Reason)
}

// web-1 is excluded with its demand's read still to return, and its pod is deleted
// meanwhile. The mirror trims the deletion's record before the read returns, and a
// later resolve no longer finds it, whether the resolve that saw it went on or retried
// for want of nodes. The reader still sends what the file holds of it at its turn
// (G39).
func TestAnExcludedInstanceKeepsItsPodsDeletionTheMirrorForgets(t *testing.T) {
	t.Parallel()
	for _, retries := range []bool{false, true} {
		t.Run(fmt.Sprintf("retries=%v", retries), func(t *testing.T) {
			t.Parallel()
			f := webMirror(t)
			tl, ctx := reconcilingTail(t, f, webServer(), TailRequest{Scope: zoneScope, Since: timeAt(0)})
			require.NoError(t, tl.reconcile(ctx, nil))
			takeFollows(t, ctx, tl, 1)
			web1 := tailReaderOf(t, tl, web1A)
			require.Eventually(t, func() bool {
				saved, err := tl.newestSaved(ctx, web1)
				return err == nil && saved.at != logstore.Oldest
			}, testutil.Timeout, time.Millisecond)
			demandDone := make(chan struct{})
			web1.demandDone = demandDone
			e := exclusionOf(web1.r.st)
			tl.exclude(ctx, web1, e)
			out := make(chan TailFrame, 8)
			f.store.Delete(t, webPod("web-1", "node-a", container{name: "app"}, container{name: "istio-proxy"}))
			if retries {
				for _, n := range webNodes() {
					f.store.Delete(t, n)
				}
			}
			require.NoError(t, tl.reconcile(ctx, out))
			if retries {
				require.NotNil(t, tl.retry, "the resolve retries for want of nodes")
				for _, n := range webNodes() {
					f.store.Apply(t, n)
				}
			}

			trimDeleted(t, f, "uid-web-1")
			require.NoError(t, tl.reconcile(ctx, out))
			assert.Empty(t, out)
			assert.Equal(t, readerLeaving, web1.state)

			close(demandDone)
			tl.takeSettle(testutil.Recv(t, tl.settles, "web-1's settle"))
			require.NoError(t, tl.takeTurn(ctx, out, web1))
			close(out)
			frames := framesIn(out)
			require.NotEmpty(t, frames)
			assert.NotEmpty(t, recordsOfFrames(frames))
			assert.Equal(t, new(excludedNotice(e)), frames[len(frames)-1].Notice)
		})
	}
}

// web-1 leaves the view, joins again and is excluded while its first join's answer is
// still out. That answer's refusal is older than the exclusion: the reader keeps its
// own.
func TestALeavingReaderKeepsItsExclusionOverAnOlderRefusal(t *testing.T) {
	t.Parallel()
	tl, ctx, _, tr := refusedFollowTail(t, http.StatusForbidden)
	following := tr.following
	e := Exclusion{Stream: tr.r.st.lineKey(), Instance: tr.r.st.gen.instance, Reason: refusal.CodeUnauthorized, Message: "401"}
	tl.exclude(ctx, tr, e)
	out := make(chan TailFrame, 1)

	require.NoError(t, tl.excludeLeft(ctx, out, tr, following))

	assert.Empty(t, out)
	assert.Equal(t, readerLeaving, tr.state)
	assert.Equal(t, e, tr.exclusion)
}

// web-1 restarted, and its pod is deleted with both instances read. One reconcile sends
// what the file holds of each, by the instance's key, the same on every run (G39).
func TestADeletedPodsInstancesGoOutInOneOrder(t *testing.T) {
	t.Parallel()
	s := webServer()
	s.Restart("prod/web-1/app", stampedLines(7)...)
	f := webMirror(t)
	f.store.Apply(t, web1At(1))
	tl, ctx := reconcilingTail(t, f, s, TailRequest{Scope: zoneScope, Since: timeAt(0)})
	require.NoError(t, tl.reconcile(ctx, nil))
	takeFollows(t, ctx, tl, 2)
	awaitSaved(t, tailReaderOf(t, tl, web1A).r, 5)
	awaitSaved(t, tailReaderOf(t, tl, web1B).r, 7)
	out := make(chan TailFrame, 8)

	f.store.Delete(t, web1At(1))
	require.NoError(t, tl.reconcile(ctx, out))

	close(out)
	assert.Equal(t, []int{0, 5, 7}, secondsOf(frameRecords(t, framesIn(out))))
}

// web-1 restarted, and its earlier instance is excluded with its demand's read still
// to return. Its pod is deleted meanwhile, and the mirror may forget that before the
// read returns. Its later instance, read or still joining, sends its lines and leaves
// at once. The earlier's lines and notice go out once its reads settle, at its turn or
// as the tail ends (G39).
func TestADeletedPodsInstanceLeavesWhileAnEarlierOneSettles(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                   string
		trimmed, joining, ends bool
	}{
		{"read", false, false, false},
		{"read, its deletion trimmed", true, false, false},
		{"joining", false, true, false},
		{"the tail ends", false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := webServer()
			s.Restart("prod/web-1/app", stampedLines(7)...)
			f := webMirror(t)
			f.store.Apply(t, web1At(1))
			tl, ctx := reconcilingTail(t, f, s, TailRequest{Scope: zoneScope, Since: timeAt(0)})
			require.NoError(t, tl.reconcile(ctx, nil))
			earlier, later := tailReaderOf(t, tl, web1A), tailReaderOf(t, tl, web1B)
			// The later's join, held back from the loop when it still joins.
			var join *followAnswer
			for range tl.joins {
				a := recvFollow(t, tl)
				if tc.joining && a.reader == later {
					join = &a
					continue
				}
				require.NoError(t, tl.followed(ctx, nil, a))
			}
			// Each instance's log is saved whole: a tail that ends drains each reader up to
			// the newest line the file holds then.
			require.Eventually(t, func() bool {
				for tr, last := range map[*tailReader]int{earlier: 5, later: 7} {
					saved, err := tl.newestSaved(ctx, tr)
					if err != nil || saved.at.TS != at(time.Duration(last)*time.Second).UnixNano() {
						return false
					}
				}
				return true
			}, testutil.Timeout, time.Millisecond)
			demandDone := make(chan struct{})
			earlier.demandDone = demandDone
			e := exclusionOf(earlier.r.st)
			tl.exclude(ctx, earlier, e)
			deleted, out := make(chan TailFrame, 16), make(chan TailFrame, 16)

			f.store.Delete(t, web1At(1))
			require.NoError(t, tl.reconcile(ctx, deleted))
			close(deleted)
			assert.Equal(t, []int{7}, secondsOf(frameRecords(t, framesIn(deleted))))
			assert.Equal(t, readerLeft, later.state)
			if tc.trimmed {
				trimDeleted(t, f, "uid-web-1")
				require.NoError(t, tl.reconcile(ctx, out))
			}
			assert.Empty(t, out)
			assert.Equal(t, readerLeaving, earlier.state)

			close(demandDone)
			if tc.ends {
				require.ErrorIs(t, tl.end(ctx, out, ErrTooMany), ErrTooMany)
			} else {
				tl.takeSettle(testutil.Recv(t, tl.settles, "the earlier instance's settle"))
				require.NoError(t, tl.takeTurn(ctx, out, earlier))
				assert.Equal(t, readerExcluded, earlier.state)
			}
			if join != nil {
				// The join's answer gives back its own follow and handle.
				require.NoError(t, tl.followed(ctx, out, *join))
			}

			close(out)
			var sent []string
			for _, fr := range framesIn(out) {
				switch {
				case fr.Record != nil:
					sent = append(sent, fmt.Sprint(secondsOf([]logline.Record{*fr.Record})[0]))
				case fr.Notice != nil && fr.Notice.Code == refusal.CodeStreamExcluded:
					sent = append(sent, "excluded")
				}
			}
			assert.Equal(t, []string{"0", "5", "excluded"}, sent)
		})
	}
}

// web-1's join is refused 403, and its pod is deleted before the loop takes the answer.
// The reconcile sends what the file holds of it, and the reader leaves. The answer then
// excludes the instance, and its notice follows its lines (G29, G32).
func TestADeletedJoinersRefusalIsSentAfterItsLines(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	s := webServer()
	s.SetRefusal("prod/web-1/app", &logstest.Denial{Code: http.StatusForbidden, Message: "no"})
	tl, ctx := reconcilingTail(t, f, s, TailRequest{Scope: zoneScope, Since: timeAt(0)})
	require.NoError(t, tl.reconcile(ctx, nil))
	web1 := tailReaderOf(t, tl, web1A)
	refused := recvFollow(t, tl)
	require.NotNil(t, refused.following)
	require.Eventually(t, func() bool { return refused.following.State().Ended }, testutil.Timeout, time.Millisecond)
	_, err := web1.r.file.(*logstore.Store).Write(ctx, []logstore.Fill{web1Fill(web1.r.row, 3, 3)}, false)
	require.NoError(t, err)
	out := make(chan TailFrame, 8)

	f.store.Delete(t, webPod("web-1", "node-a", container{name: "app"}, container{name: "istio-proxy"}))
	require.NoError(t, tl.reconcile(ctx, out))
	assert.Equal(t, readerLeft, web1.state)
	require.NoError(t, tl.takeFollow(ctx, out, refused))

	close(out)
	frames := framesIn(out)
	require.Len(t, frames, 2)
	assert.Equal(t, []int{3}, secondsOf(frameRecords(t, frames[:1])))
	assert.Equal(t, new(excludedNotice(web1.exclusion)), frames[1].Notice)
	assert.Equal(t, refusal.CodeDenied, web1.exclusion.Reason)
	assert.Equal(t, readerExcluded, web1.state)
}

// web-1 is excluded with its demand's read still to return, and its node leaves the
// zone meanwhile. The reconcile sends its notice alone at once, without waiting for
// the read (G39).
func TestAnExcludedInstanceWhosePodLeavesTheViewAsItSettlesSendsItsNoticeAtOnce(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	tl, ctx := reconcilingTail(t, f, webServer(), TailRequest{Scope: zoneScope, Since: timeAt(0)})
	require.NoError(t, tl.reconcile(ctx, nil))
	takeFollows(t, ctx, tl, 1)
	web1 := tailReaderOf(t, tl, web1A)
	// Never closed: the read does not return while the test runs.
	web1.demandDone = make(chan struct{})
	e := exclusionOf(web1.r.st)
	tl.exclude(ctx, web1, e)
	out := make(chan TailFrame, 8)

	f.store.Apply(t, node("node-a", "eu", "eu-1c", "linux", "amd64"))
	rctx, cancel := context.WithTimeout(ctx, testutil.Timeout)
	defer cancel()
	require.NoError(t, tl.reconcile(rctx, out))

	close(out)
	assert.Equal(t, []TailFrame{{Notice: new(excludedNotice(e))}}, framesIn(out))
	assert.Equal(t, readerExcluded, web1.state)
}

// A pod leaves the view before the loop takes its follow's end by a 401. The reconcile
// ends the tail as unauthorized.
func TestAReaderThatLeavesEndsTheTailItsFollowEnded(t *testing.T) {
	t.Parallel()
	tl, ctx, f, _ := refusedFollowTail(t, http.StatusUnauthorized)

	f.store.Apply(t, node("node-a", "eu", "eu-1c", "linux", "amd64"))
	err := tl.reconcile(ctx, nil)

	r, _ := refusal.As(err)
	assert.Equal(t, refusal.CodeUnauthorized, r.Code)
}

// refusedFollowTail is a tail of web-1 whose follow the node refuses with status, once
// the follow has ended, and its reader. The loop has taken no change of the follow.
func refusedFollowTail(t *testing.T, status int) (*tail, context.Context, *fakeService, *tailReader) {
	t.Helper()
	f := webMirror(t)
	s := webServer()
	s.SetRefusal("prod/web-1/app", &logstest.Denial{Code: status, Message: "no"})
	tl, ctx := reconcilingTail(t, f, s, TailRequest{Scope: zoneScope, Since: timeAt(0)})
	require.NoError(t, tl.reconcile(ctx, nil))
	takeFollows(t, ctx, tl, 1)
	tr := tailReaderOf(t, tl, web1A)
	require.Equal(t, readerReading, tr.state)
	require.Eventually(t, func() bool { return tr.following.State().Ended }, testutil.Timeout, time.Millisecond)
	require.Error(t, tr.following.State().EndedBy)
	return tl, ctx, f, tr
}

// A follow ends refused while its reader's demand is in flight. The reader is excluded
// at once, and its lines wait for the demand, which may still be writing: it queues for
// its turn once the demand's read has returned.
func TestAnExcludedReadersLinesWaitForItsDemand(t *testing.T) {
	t.Parallel()
	tl, ctx, _, tr := refusedFollowTail(t, http.StatusForbidden)
	done := make(chan struct{})
	tr.demand, tr.demandDone = &logsync.Demand{}, done

	excluded, err := tl.followEnded(ctx, nil, tr)

	require.NoError(t, err)
	require.True(t, excluded)
	assert.Equal(t, readerLeaving, tr.state)
	assert.NotContains(t, tl.ready, tr)
	select {
	case <-tr.settled:
		t.Fatal("the reader settled before its demand returned")
	case <-time.After(20 * time.Millisecond): // A bounded wait: the channel must stay open.
	}
	close(done)
	testutil.Wait(t, tr.settled, "the excluded reader's reads")
	tl.takeSettle(testutil.Recv(t, tl.settles, "the excluded reader's settle"))
	assert.Contains(t, tl.ready, tr)
}

// A tail ends while an excluded reader's demand has yet to return. Its drain waits no
// longer.
func TestAnExcludedReaderSettlesWhenItsTailEnds(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, logstore.Oldest))
	tr := tailReaderOf(t, tl, web1A)
	ctx, cancel := context.WithCancel(t.Context())

	settled := tl.settle(ctx, tr, nil, make(chan struct{}))
	cancel()

	testutil.Wait(t, settled, "the excluded reader's reads")
	tl.running.Wait()
}

// An excluded reader's follow meets a 401 while its reads settle. The loop is woken
// by the settle's end, and the tail ends with the follow's failure.
func TestAnExcludedReadersFatalFollowWakesTheLoop(t *testing.T) {
	t.Parallel()
	tl, ctx, _, tr := refusedFollowTail(t, http.StatusUnauthorized)

	settled := tl.settle(ctx, tr, tr.following, nil)

	testutil.Wait(t, settled, "the excluded reader's reads")
	assert.Same(t, tr, testutil.Recv(t, tl.settles, "the excluded reader's settle"))
	assert.True(t, isUnauthorized(tl.followsFailure()))
}

// An instance excluded while its follow still reads settles without the follow's end:
// the file's writer answers for what it was handed. It then queues for its turn.
func TestAnExcludedReaderSettlesThoughItsFollowReadsOn(t *testing.T) {
	t.Parallel()
	tl, ctx := reconcilingTail(t, webMirror(t), webServer(), TailRequest{Scope: zoneScope, Since: timeAt(0)})
	require.NoError(t, tl.reconcile(ctx, nil))
	takeFollows(t, ctx, tl, 1)
	tr := tailReaderOf(t, tl, web1A)
	require.False(t, tr.following.State().Ended)

	tl.exclude(ctx, tr, readExclusion(tr.r.st, &kubelet.StatusError{Code: http.StatusForbidden}))

	assert.Equal(t, readerLeaving, tr.state)
	testutil.Wait(t, tr.settled, "the excluded reader's reads")
	tl.takeSettle(testutil.Recv(t, tl.settles, "the excluded reader's settle"))
	assert.Contains(t, tl.ready, tr)
}

// A follow ends refused while its reader's demand is in flight, and the pod leaves the
// view before the demand answers. A pod out of the view sends no more lines, so the
// instance is excluded at once: back in the view, it is not read again.
func TestAReaderThatLeavesWithItsExclusionWaitingIsExcluded(t *testing.T) {
	t.Parallel()
	tl, ctx, f, tr := refusedFollowTail(t, http.StatusForbidden)
	tr.demand = &logsync.Demand{}
	out := make(chan TailFrame, 8)

	f.store.Apply(t, node("node-a", "eu", "eu-1c", "linux", "amd64"))
	require.NoError(t, tl.reconcile(ctx, out))

	close(out)
	frames := framesIn(out)
	require.Len(t, frames, 1)
	require.NotNil(t, frames[0].Notice)
	assert.Equal(t, refusal.CodeDenied, frames[0].Notice.Exclusion.Reason)
	assert.Equal(t, readerExcluded, tr.state)
}

// A demand answers 403 after a 401 ended its reader's follow. The 401 ends the tail:
// the exclusion would let the follow go unread.
func TestAFatalFollowEndOutranksItsReadersDemandAnswer(t *testing.T) {
	t.Parallel()
	tl, ctx, _, tr := refusedFollowTail(t, http.StatusUnauthorized)
	d := &logsync.Demand{}
	tr.demand = d
	denied := fmt.Errorf("%w: %w", refusal.New(refusal.CodeDenied, "the cluster refused to show this log"), &kubelet.StatusError{Code: http.StatusForbidden})

	err := tl.takeAnswer(ctx, nil, demandAnswer{reader: tr, demand: d, outcome: logsync.Outcome{Ending: logsync.Ended, Cause: denied}})

	r, _ := refusal.As(err)
	assert.Equal(t, refusal.CodeUnauthorized, r.Code)
	assert.Equal(t, readerReading, tr.state)
}

// A reader's turn comes before the loop takes its follow's end, as when the row's wake
// wins. The reader looks at its follow first: it asks the cluster nothing and is
// excluded as denied.
func TestAReaderActsOnItsFollowsEndBeforeItWalks(t *testing.T) {
	t.Parallel()
	tl, ctx, _, tr := refusedFollowTail(t, http.StatusForbidden)
	out := make(chan TailFrame, 8)

	require.NoError(t, tl.takeTurn(ctx, out, tr))

	assert.Equal(t, readerLeaving, tr.state)
	assert.Nil(t, tr.demand)
	tl.takeSettle(testutil.Recv(t, tl.settles, "the excluded reader's settle"))
	require.Equal(t, []*tailReader{tr}, tl.ready)
	require.NoError(t, tl.takeTurn(ctx, out, tr))
	close(out)
	frames := framesIn(out)
	require.NotEmpty(t, frames)
	n := frames[len(frames)-1].Notice
	require.NotNil(t, n)
	assert.Equal(t, refusal.CodeDenied, n.Exclusion.Reason)
}

// A pod leaves the view before the loop takes its follow's end. The reconcile looks at
// the follow before it lets it go: the instance is excluded as denied, and the notice
// is sent.
func TestAReaderThatLeavesActsOnItsFollowsEndFirst(t *testing.T) {
	t.Parallel()
	tl, ctx, f, tr := refusedFollowTail(t, http.StatusForbidden)
	out := make(chan TailFrame, 8)

	f.store.Apply(t, node("node-a", "eu", "eu-1c", "linux", "amd64"))
	require.NoError(t, tl.reconcile(ctx, out))

	close(out)
	frames := framesIn(out)
	require.Len(t, frames, 1)
	require.NotNil(t, frames[0].Notice)
	assert.Equal(t, refusal.CodeDenied, frames[0].Notice.Exclusion.Reason)
	assert.Equal(t, readerExcluded, tr.state)
}

// A joiner's follow is answered 403, and its reader leaves the view before the loop
// takes the follow. The answer that comes late excludes the instance, in a
// stream-excluded notice, so the view reads it no more when it comes back.
func TestAJoinerThatLeavesBeforeItsFollowIsTakenKeepsItsRefusal(t *testing.T) {
	t.Parallel()
	opened, reply := make(chan struct{}), make(chan struct{})
	var once sync.Once
	svc, f := serviceOver(t, webMirror(t), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(opened) })
		select {
		case <-reply:
		case <-r.Context().Done():
			return
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	reg, err := svc.registry("7", f.active.Cache.ID, f.active.Cache.Spec.ServerUID)
	require.NoError(t, err)
	claim, err := kubelet.Open(t.Context(), svc.clusters, "7", f.active.Cache.Spec.ServerUID, svc.set.retry)
	require.NoError(t, err)
	tl := newTail(svc, "7", claim, reg, pageCursor{scope: webScope}, nil, TailRequest{})
	tl.outlooks[0] = outlookMore
	ids, err := reg.PutStreams(t.Context(), []logstore.Stream{rowOf("web-1", "app")})
	require.NoError(t, err)
	tr := tl.newReader(web1Stream(), ids[0])
	tl.byKey[web1A] = tr
	ctx, cancel := context.WithCancel(t.Context())
	defer func() { cancel(); tl.running.Wait(); tl.close() }()
	require.NoError(t, tl.readLive(ctx, tr))
	testutil.Wait(t, opened, "the joiner's GET")
	// A second holder of the follow, to see its failure before the reader leaves.
	observer, err := tr.syncer.Follow(ctx, nil)
	require.NoError(t, err)
	defer observer.Release()
	close(reply)
	require.Eventually(t, func() bool { return observer.State().Ended }, testutil.Timeout, time.Millisecond)

	tl.leave(tr)
	a := recvFollow(t, tl)
	require.NotNil(t, a.following)
	out := make(chan TailFrame, 1)
	require.NoError(t, tl.followed(ctx, out, a))

	assert.Equal(t, readerExcluded, tr.state)
	assert.Equal(t, refusal.CodeDenied, tr.exclusion.Reason)
	assert.Equal(t, new(excludedNotice(tr.exclusion)), (<-out).Notice)
	// A second late answer excludes nothing more.
	require.NoError(t, tl.followed(ctx, out, followAnswer{reader: tr, syncer: a.syncer, following: observer}))
	assert.Empty(t, out)
}

// web-1's join is refused 403, and its node leaves the zone and comes back before the
// loop takes the answer. The second join works. The first one's refusal, delivered
// then, excludes nothing and sends no notice: the reader reads on.
func TestAnOldJoinsRefusalLeavesAWorkingReaderAlone(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	s := webServer()
	s.SetRefusal("prod/web-1/app", &logstest.Denial{Code: http.StatusForbidden, Message: "no"})
	tl, ctx := reconcilingTail(t, f, s, TailRequest{Scope: zoneScope, Since: timeAt(0)})
	require.NoError(t, tl.reconcile(ctx, nil))
	web1 := tailReaderOf(t, tl, web1A)
	refused := recvFollow(t, tl)
	require.NotNil(t, refused.following)
	require.Eventually(t, func() bool { return refused.following.State().Ended }, testutil.Timeout, time.Millisecond)
	require.Equal(t, kubelet.FailDenied, kubelet.FailureKind(refused.following.State().EndedBy))
	out := make(chan TailFrame, 8)

	f.store.Apply(t, node("node-a", "eu", "eu-1c", "linux", "amd64"))
	require.NoError(t, tl.reconcile(ctx, out))
	require.Equal(t, readerLeft, web1.state)
	s.SetRefusal("prod/web-1/app", nil)
	f.store.Apply(t, node("node-a", "eu", "eu-1a", "linux", "amd64"))
	require.NoError(t, tl.reconcile(ctx, out))
	takeFollows(t, ctx, tl, 1)
	require.NoError(t, tl.takeFollow(ctx, out, refused))

	assert.Equal(t, readerReading, web1.state)
	assert.Zero(t, web1.exclusion)
	assert.Empty(t, out)
	awaitSaved(t, web1.r, 5)
	require.NoError(t, tl.takeTurn(ctx, out, web1))
	close(out)
	assert.Equal(t, []int{0, 5}, secondsOf(frameRecords(t, framesIn(out))))
}

// web-1 has no follow, and the outage its demands hold has run out. Its pod is deleted
// before the view's next resolve, which drains web-1 and excludes nothing; one that
// still shows it excludes it (case 12, G27).
func TestAResolveExcludesAnInstanceWhoseOutageRanOutOnlyWhileTheViewShowsIt(t *testing.T) {
	t.Parallel()
	for name, deleted := range map[string]bool{"shown": false, "deleted": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tl, f := heldWeb1(t, webScope)
			tr := tailReaderOf(t, tl, web1A)
			tl.release(tr.following, nil)
			tr.following = nil
			tr.outage = outage{holder: demandsHold, ranOut: true, cause: errBroken}
			if deleted {
				f.store.Delete(t, webObjects()[2])
			}

			reconciled(t, tl)

			assert.Equal(t, !deleted, tr.state == readerLeaving, "state %v", tr.state)
		})
	}
}
