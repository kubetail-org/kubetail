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
			caught := takeRecords(t, tl.Frames.Frames, len(tc.caught))
			joinWeb3(t, f)
			joined := takeRecords(t, tl.Frames.Frames, len(tc.web3))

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
	takeRecords(t, tl.Frames.Frames, 4)
	// A line of web-1 sent live: its follow found it in the mirror. One that looks
	// once the pod is gone ends, and its reader's demand is step 15's.
	writeWeb(s, "web-1", 21)
	takeRecords(t, tl.Frames.Frames, 1)
	resolves.Drain()

	f.store.Delete(t, webPod("web-1", "node-a", container{name: "app"}, container{name: "istio-proxy"}))
	tell(t, f.pods, bookmark)
	tell(t, f.pods, podFrame(cluster.CollectionWatchFrameDeleted, "web-1"))
	resolves.Await(t, "the resolve after web-1's deletion")
	writeWeb(s, "web-1", 22)
	writeWeb(s, "web-2", 23)

	live := takeRecords(t, tl.Frames.Frames, 1)
	assert.Equal(t, []string{"web-2"}, podsOfRecords(live))
	assert.Equal(t, []int{23}, secondsOf(live))
	noFrame(t, tl.Frames.Frames)
}

// web-3 joins the mirror after the tail resolved its view and before its pods watch
// opened, so it is in the watch's snapshot and no frame past it names it. The tail
// reads it once the snapshot closes (case 3, G39).
func TestAPodThatJoinedBeforeTheWatchIsReadOnceItsSnapshotCloses(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	svc, _ := movingService(t, f, web3Server())
	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})
	takeRecords(t, tl.Frames.Frames, 4)

	f.store.Apply(t, webPod("web-3", "node-a", container{name: "app"}))
	tell(t, f.pods, podFrame(cluster.CollectionWatchFrameAdded, "web-3"))
	tell(t, f.pods, bookmark)

	assert.Equal(t, []int{0, 2, 8}, secondsOf(takeRecords(t, tl.Frames.Frames, 3)))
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
	takeRecords(t, tl.Frames.Frames, 4)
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
	require.Equal(t, []int{0, 5}, secondsOf(takeRecords(t, tl.Frames.Frames, 2)))
	resolves.Drain()

	moveNode(t, f, node("node-a", "eu", "eu-1c", "linux", "amd64"))
	resolves.Await(t, "the resolve after node-a left the zone")
	writeWeb(s, "web-1", 21)
	noFrame(t, tl.Frames.Frames)
	moveNode(t, f, node("node-a", "eu", "eu-1a", "linux", "amd64"))
	back := takeRecords(t, tl.Frames.Frames, 1)
	writeWeb(s, "web-1", 22)
	more := takeRecords(t, tl.Frames.Frames, 1)

	assert.Equal(t, []int{21}, secondsOf(back))
	assert.Equal(t, []int{22}, secondsOf(more))
	noFrame(t, tl.Frames.Frames)
}

// Under a filter on eu-1a, node-a leaves the zone and node-b enters it. web-1's stream
// ends, and web-2's opens, read from the tail's start (case 6, G39).
func TestANodeThatMovesZoneMovesItsPodsStreams(t *testing.T) {
	t.Parallel()
	s := webServer()
	f := webMirror(t)
	svc, _ := movingService(t, f, s)
	tl, _ := tailOf(t, svc, TailRequest{Scope: zoneScope, Since: timeAt(0)})
	takeRecords(t, tl.Frames.Frames, 2)

	f.store.Apply(t, node("node-a", "eu", "eu-1c", "linux", "amd64"))
	moveNode(t, f, node("node-b", "eu", "eu-1a", "linux", "arm64"))
	joined := takeRecords(t, tl.Frames.Frames, 2)
	writeWeb(s, "web-1", 21)
	writeWeb(s, "web-2", 22)
	live := takeRecords(t, tl.Frames.Frames, 1)

	assert.Equal(t, []int{3, 12}, secondsOf(joined))
	assert.Equal(t, []string{"web-2", "web-2"}, podsOfRecords(joined))
	assert.Equal(t, []string{"web-2"}, podsOfRecords(live))
	assert.Equal(t, []int{22}, secondsOf(live))
	noFrame(t, tl.Frames.Frames)
}

// node-a's architecture label moves under a tail filtered on its zone. web-1 keeps
// its reader, sends no line again, and its next line carries the new label (G39).
func TestAPodWhoseNodesLabelsMoveKeepsItsReader(t *testing.T) {
	t.Parallel()
	s := webServer()
	f := webMirror(t)
	svc, resolves := movingService(t, f, s)
	tl, _ := tailOf(t, svc, TailRequest{Scope: zoneScope, Since: timeAt(0)})
	takeRecords(t, tl.Frames.Frames, 2)
	resolves.Drain()

	moveNode(t, f, node("node-a", "eu", "eu-1a", "linux", "arm64"))
	resolves.Await(t, "the resolve after node-a's labels moved")
	writeWeb(s, "web-1", 21)
	live := takeRecords(t, tl.Frames.Frames, 1)

	assert.Equal(t, []int{21}, secondsOf(live))
	assert.Equal(t, "arm64", live[0].Place.Arch)
	noFrame(t, tl.Frames.Frames)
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
	noFrame(t, tl.Frames.Frames)

	for _, second := range []int{0, 2, 8} {
		writeWeb(s, "web-1", second)
	}
	f.store.Apply(t, webPod("web-1", "node-a", container{name: "app"}))
	tell(t, f.pods, bookmark)
	tell(t, f.pods, podFrame(cluster.CollectionWatchFrameAdded, "web-1"))

	assert.Equal(t, []int{2, 8}, secondsOf(takeRecords(t, tl.Frames.Frames, 2)))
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
	takeRecords(t, tl.Frames.Frames, 4)
	resolves.Drain()

	joinWeb3(t, f)
	resolves.Await(t, "the resolve after web-3 joined")
	writeWeb(s, "web-2", 22)

	assert.Equal(t, []int{22}, secondsOf(takeRecords(t, tl.Frames.Frames, 1)))
	noFrame(t, tl.Frames.Frames)
}

// A pod that joins whose follow cannot claim the cluster fails the tail.
func TestAPodThatJoinsWithNoFollowFailsTheTail(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	s := web3Server()
	svc, _ := movingService(t, f, s)
	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})
	takeRecords(t, tl.Frames.Frames, 4)
	// A line sent live: the tail's own follows hold their claims.
	writeWeb(s, "web-2", 21)
	takeRecords(t, tl.Frames.Frames, 1)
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
	tl := newTail(svc, "7", nil, reg, pageCursor{scope: webScope}, nil, TailRequest{})
	require.NoError(t, svc.Clear(int64(f.active.Cache.ID)))

	assert.ErrorIs(t, tl.reconcile(t.Context()), logstore.ErrClosed)
}

// A joiner whose handle cannot be taken, its log file cleared after its row was
// filed, fails the tail with the file's error: it reads nothing.
func TestAJoinerWhoseHandleCannotBeTakenFailsTheTail(t *testing.T) {
	t.Parallel()
	svc, f := followService(t, webServer())
	reg, err := svc.registry("7", f.active.Cache.ID, f.active.Cache.Spec.ServerUID)
	require.NoError(t, err)
	tl := newTail(svc, "7", nil, reg, pageCursor{scope: webScope}, nil, TailRequest{})
	ids, err := reg.PutStreams(t.Context(), []logstore.Stream{rowOf("web-1", "app")})
	require.NoError(t, err)
	tr := tl.newReader(web1Stream(), ids[0])
	require.NoError(t, svc.Clear(int64(f.active.Cache.ID)))

	require.ErrorIs(t, tl.readLive(t.Context(), tr), logstore.ErrClosed)
	assert.Nil(t, tr.syncer)
	assert.Empty(t, tl.ready)
}

// A reader that leaves the view with a demand in flight cancels it, gives back its
// follow and its handle, and the demand's answer is dropped.
func TestAReaderThatLeavesCancelsItsDemand(t *testing.T) {
	t.Parallel()
	s := webServer()
	svc, f := followService(t, s)
	tl := followedTail(t, svc, f, s)
	tr := tl.containers[web1App].readers[0]
	cancelled := make(chan struct{})
	tr.r.syncer = liveCoverer{cover: func(ctx context.Context, _ logsync.Demand) (logsync.Outcome, error) {
		<-ctx.Done()
		close(cancelled)
		return logsync.Outcome{}, ctx.Err()
	}}
	require.NoError(t, tl.demand(t.Context(), tr, logsync.Demand{}))

	tl.leave(tr)
	testutil.Wait(t, cancelled, "the demand's cancel")
	walk, err := tl.answered(testutil.Recv(t, tl.answers, "the demand's answer"))
	tl.running.Wait()

	require.NoError(t, err)
	assert.False(t, walk)
	assert.Equal(t, readerLeft, tr.state)
	assert.Nil(t, tr.following)
	assert.Nil(t, tr.syncer)
}

// A reader that leaves the view gives up the turn it waits for, and its share of a
// query.
func TestAReaderThatLeavesGivesUpItsTurn(t *testing.T) {
	t.Parallel()
	s := webServer()
	svc, f := followService(t, s)
	tl := followedTail(t, svc, f, s)
	tr := tl.containers[web1App].readers[0]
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
	tl := newTail(svc, "7", nil, reg, start, nil, req)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(func() {
		cancel()
		tl.running.Wait()
	})
	return tl, ctx
}

// takeFollows takes n joiners' follows as the loop does.
func takeFollows(t *testing.T, ctx context.Context, tl *tail, n int) {
	t.Helper()
	for range n {
		require.NoError(t, tl.followed(ctx, testutil.Recv(t, tl.follows, "a joiner's follow")))
	}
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

	require.NoError(t, tl.reconcile(ctx))

	web3 := tl.containers[podContainer{podUID: "uid-web-3", container: "app"}].readers
	require.Len(t, web3, 2)
	for _, tr := range web3 {
		if tr.r.st.ask() == askPrevious {
			assert.Equal(t, readerDone, tr.state, "the previous instance")
			assert.Nil(t, tr.syncer)
		} else {
			assert.Equal(t, readerJoining, tr.state, "the instance that runs")
		}
	}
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
	takeRecords(t, tl.Frames.Frames, 4)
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
	meanwhile := takeRecords(t, tl.Frames.Frames, 1)
	releaseRead()
	joined := takeRecords(t, tl.Frames.Frames, 3)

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
	tl.containers[web1App] = &instances{readers: []*tailReader{tr}}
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
	err := tl.followed(ctx, testutil.Recv(t, tl.follows, "the follow's answer"))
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
	require.NoError(t, tl.reconcile(ctx))
	takeFollows(t, ctx, tl, 2)
	tr := tl.containers[web1App].readers[0]
	h := tr.syncer
	require.Eventually(t, func() bool { return s.FollowsOpened("prod/web-1/app") > 0 }, testutil.Timeout, time.Millisecond)
	// As send leaves a reader at its instance's end.
	tr.state = readerDone
	tl.sharing.Add(-1)
	tr.unlisten()

	f.store.Delete(t, webPod("web-1", "node-a", container{name: "app"}, container{name: "istio-proxy"}))
	require.NoError(t, tl.reconcile(ctx))

	assert.NotContains(t, tl.containers, web1App)
	require.Eventually(t, func() bool { return released(h) }, testutil.Timeout, time.Millisecond)
	followClosed(t, s)
}

// A tail drops the readers of a pod once the mirror no longer holds it, so a tail of
// pods that come and go keeps only those it may read again. It keeps the readers of a
// pod that left its view and is still in the mirror, and every one while the mirror
// cannot say which pods are gone.
func TestATailDropsTheReadersOfADeletedPod(t *testing.T) {
	t.Parallel()
	web2App := podContainer{podUID: "uid-web-2", container: "app"}
	f := webMirror(t)
	tl, ctx := reconcilingTail(t, f, webServer(), TailRequest{Scope: zoneScope, Since: timeAt(0)})
	containers := func() []podContainer {
		return slices.SortedFunc(maps.Keys(tl.containers), func(a, b podContainer) int { return strings.Compare(a.podUID, b.podUID) })
	}
	require.NoError(t, tl.reconcile(ctx))
	require.Equal(t, []podContainer{web1App}, containers())

	// node-a leaves the zone and node-b enters it: web-1 is out of the view, and in
	// the mirror.
	f.store.Apply(t, node("node-a", "eu", "eu-1c", "linux", "amd64"))
	f.store.Apply(t, node("node-b", "eu", "eu-1a", "linux", "arm64"))
	require.NoError(t, tl.reconcile(ctx))
	assert.Equal(t, []podContainer{web1App, web2App}, containers())
	assert.Equal(t, readerLeft, tl.containers[web1App].readers[0].state)

	f.store.Delete(t, webPod("web-1", "node-a", container{name: "app"}, container{name: "istio-proxy"}))
	f.set(func() { f.queryErr, f.queryErrOn = errors.New("db closed"), "AND uid IN (SELECT value FROM json_each" })
	require.NoError(t, tl.reconcile(ctx))
	assert.Equal(t, []podContainer{web1App, web2App}, containers(), "a mirror that cannot say")

	f.set(func() { f.queryErr = nil })
	require.NoError(t, tl.reconcile(ctx))
	assert.Equal(t, []podContainer{web2App}, containers())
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
	takeRecords(t, tl.Frames.Frames, 4)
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
