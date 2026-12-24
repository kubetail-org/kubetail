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
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// bookmark closes a mirror watch's snapshot.
var bookmark = cluster.ClusterCachedDataObjectCollectionWatchFrame{Type: cluster.CollectionWatchFrameBookmark}

// watchStreams opens a stream collection watch of scope over f, ended with the test.
func watchStreams(t *testing.T, f *fakeService, scope Scope) *cluster.Stream[StreamCollectionWatchFrame] {
	t.Helper()
	svc := New(f, t.TempDir(), testRetention)
	t.Cleanup(func() { assert.NoError(t, svc.Close()) })
	st, err := svc.WatchStreamCollection(t.Context(), "7", scope)
	require.NoError(t, err)
	return st
}

// nextStream is the watch's next frame, as its id and stream, the id empty on a Bookmark.
func nextStream(t *testing.T, st *cluster.Stream[StreamCollectionWatchFrame]) (cluster.CollectionWatchFrameType, string, ScopeStream) {
	t.Helper()
	frame := testutil.Recv(t, st.Frames, "a stream frame")
	if frame.Stream == nil {
		assert.Nil(t, frame.ID())
		return frame.Type, "", ScopeStream{}
	}
	return frame.Type, *frame.ID(), *frame.Stream
}

// syncWatches closes the pods' and the nodes' watches' snapshots.
func syncWatches(f *fakeService) {
	f.pods <- bookmark
	f.nodes <- bookmark
}

var placeA = logline.Place{NodeName: "node-a", Region: "eu", Zone: "eu-1a", OS: "linux", Arch: "amd64"}

// The snapshot is each container the sources lead to, once, the scope's filters
// dropped, with the source that led to it and where it runs, then a Bookmark.
func TestTheStreamSnapshotIsEveryContainerOnce(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	f.store.Apply(t, pod("web-1", "uid-web-1", "node-a", webReplicaSet(), container{name: "app", restarted: true}, container{name: "istio-proxy"}))
	scope := Scope{
		Sources: []ScopeSource{
			{Namespace: "prod", Kind: SourcePod, Name: "job-1"},
			{Namespace: "prod", Kind: SourceDeployment, Name: "web", AllContainers: true},
			{Namespace: "prod", Kind: SourcePod, Name: "web-1", AllContainers: true},
		},
		Filters: []ScopeFilter{{Field: FilterStream, Values: []string{"prod/web-1/app"}}},
	}
	st := watchStreams(t, f, scope)

	var got []ScopeStream
	for {
		typ, id, s := nextStream(t, st)
		if typ == cluster.CollectionWatchFrameBookmark {
			break
		}
		assert.Equal(t, cluster.CollectionWatchFrameAdded, typ)
		assert.Equal(t, s.Namespace+"/"+s.PodName+"/"+s.ContainerName, id)
		got = append(got, s)
	}
	assert.Equal(t, []ScopeStream{
		{Namespace: "prod", PodName: "job-1", ContainerName: "main", Source: 0},
		{Namespace: "prod", PodName: "web-1", ContainerName: "app", Source: 1, Place: placeA},
		{Namespace: "prod", PodName: "web-1", ContainerName: "istio-proxy", Source: 1, Place: placeA},
		{Namespace: "prod", PodName: "web-2", ContainerName: "app", Source: 1, Place: logline.Place{NodeName: "node-b", Region: "eu", Zone: "eu-1b", OS: "linux", Arch: "arm64"}},
		{Namespace: "prod", PodName: "web-2", ContainerName: "istio-proxy", Source: 1, Place: logline.Place{NodeName: "node-b", Region: "eu", Zone: "eu-1b", OS: "linux", Arch: "arm64"}},
	}, got)
}

// A pod that comes is Added, and one that goes is Deleted, carrying its last state.
func TestAStreamComesAndGoesWithItsPod(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	st := watchStreams(t, f, webScope)
	for range 2 {
		nextStream(t, st)
	}
	typ, _, _ := nextStream(t, st)
	require.Equal(t, cluster.CollectionWatchFrameBookmark, typ)
	syncWatches(f)

	web3 := pod("web-3", "uid-web-3", "node-a", webReplicaSet(), container{name: "app"})
	f.store.Apply(t, web3)
	f.pods <- podFrame(cluster.CollectionWatchFrameAdded, "web-3")
	typ, id, s := nextStream(t, st)
	assert.Equal(t, cluster.CollectionWatchFrameAdded, typ)
	assert.Equal(t, "prod/web-3/app", id)
	assert.Equal(t, placeA, s.Place)

	f.store.Delete(t, web3)
	f.pods <- podFrame(cluster.CollectionWatchFrameDeleted, "web-3")
	typ, id, s = nextStream(t, st)
	assert.Equal(t, cluster.CollectionWatchFrameDeleted, typ)
	assert.Equal(t, "prod/web-3/app", id)
	assert.Equal(t, placeA, s.Place, "its last state")
}

// A stream's node moving a label it carries modifies it; a node no stream runs
// on, and a node frame that moves nothing, read nothing again.
func TestAStreamFollowsItsNodesLabels(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	st := watchStreams(t, f, webScope)
	for range 3 {
		nextStream(t, st)
	}
	syncWatches(f)
	readings := f.readings.Load()

	f.nodes <- nodeFrame(cluster.CollectionWatchFrameAdded, node("node-z", "us", "us-1a", "linux", "amd64"))
	f.nodes <- nodeFrame(cluster.CollectionWatchFrameModified, node("node-a", "eu", "eu-1a", "linux", "amd64"))
	moved := node("node-a", "eu", "eu-1c", "linux", "amd64")
	f.store.Apply(t, moved)
	f.nodes <- nodeFrame(cluster.CollectionWatchFrameModified, moved)

	typ, id, s := nextStream(t, st)
	assert.Equal(t, cluster.CollectionWatchFrameModified, typ)
	assert.Equal(t, "prod/web-1/app", id)
	assert.Equal(t, "eu-1c", s.Place.Zone)
	assert.Equal(t, readings+1, f.readings.Load(), "only the moved node is read again")
}

// A view the stream list cannot be read for is refused before the first frame.
func TestAStreamWatchIsRefusedAsTheViewIs(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	addPods(t, f, MaxStreams-1)
	svc := New(f, t.TempDir(), testRetention)
	t.Cleanup(func() { assert.NoError(t, svc.Close()) })

	_, err := svc.WatchStreamCollection(t.Context(), "7", webScope)
	assert.ErrorIs(t, err, ErrTooMany)

	f.set(func() { f.watchObjectsErr = errors.New("no watch") })
	_, err = svc.WatchStreamCollection(t.Context(), "7", Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourcePod, Name: "job-1"}}})
	assert.EqualError(t, err, "no watch")
}

// A refusal once the snapshot is out ends the stream with it.
func TestAStreamWatchEndsOnALaterRefusal(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	st := watchStreams(t, f, webScope)
	for range 3 {
		nextStream(t, st)
	}
	syncWatches(f)

	addPods(t, f, MaxStreams)
	f.pods <- podFrame(cluster.CollectionWatchFrameAdded, "many-0")
	testutil.RecvClosed(t, st.Frames, "the stream's end")
	r, ok := refusal.As(st.Err())
	require.True(t, ok)
	assert.Equal(t, refusal.CodeTooMany, r.Code)
}

// A mirror watch's end ends the stream: cleanly for a clean one, the cache gone,
// else with its error.
func TestAStreamWatchEndsWithItsMirrorWatch(t *testing.T) {
	t.Parallel()
	for _, want := range []error{nil, errors.New("watch broke")} {
		f := webMirror(t)
		f.nodesErr = want
		st := watchStreams(t, f, webScope)
		for range 3 {
			nextStream(t, st)
		}
		close(f.nodes)
		testutil.RecvClosed(t, st.Frames, "the stream's end")
		assert.Equal(t, want, st.Err())
	}
}

// A node gone from under a stream reads the view again; a node frame with no node
// reads nothing.
func TestAStreamFollowsItsNodesDeletion(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	st := watchStreams(t, f, webScope)
	for range 3 {
		nextStream(t, st)
	}
	syncWatches(f)
	readings := f.readings.Load()

	f.nodes <- bookmark
	gone := node("node-a", "eu", "eu-1a", "linux", "amd64")
	f.store.Delete(t, gone)
	f.nodes <- nodeFrame(cluster.CollectionWatchFrameDeleted, gone)

	typ, id, s := nextStream(t, st)
	assert.Equal(t, cluster.CollectionWatchFrameModified, typ)
	assert.Equal(t, "prod/web-1/app", id)
	assert.Equal(t, logline.Place{NodeName: "node-a"}, s.Place)
	assert.Equal(t, readings+1, f.readings.Load(), "the bookmark reads nothing")
}

// The second reading, made once the mirror's watches listen, refuses the watch as
// the first would, and a mirror watch that cannot open refuses it too.
func TestAStreamWatchIsRefusedAsItsWatchesOpen(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	f.opening = func(resource string) error {
		if resource == "nodes" {
			addPods(t, f, MaxStreams)
		}
		return nil
	}
	svc := New(f, t.TempDir(), testRetention)
	t.Cleanup(func() { assert.NoError(t, svc.Close()) })
	_, err := svc.WatchStreamCollection(t.Context(), "7", webScope)
	assert.ErrorIs(t, err, ErrTooMany)

	for _, refused := range []string{"nodes", "replicasets"} {
		f := webMirror(t)
		f.opening = func(resource string) error {
			if resource == refused {
				return errors.New("no " + refused)
			}
			return nil
		}
		svc := New(f, t.TempDir(), testRetention)
		t.Cleanup(func() { assert.NoError(t, svc.Close()) })
		_, err := svc.WatchStreamCollection(t.Context(), "7", webScope)
		assert.EqualError(t, err, "no "+refused)
	}
}

// A consumer gone stops the changes where they are: a send fails once ctx ends.
func TestStreamChangesStopWithTheirConsumer(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	out := make(chan StreamCollectionWatchFrame)
	a := ScopeStream{Namespace: "prod", PodName: "web-1", ContainerName: "app"}

	held := map[string]ScopeStream{}
	assert.False(t, sendChanges(ctx, out, held, []ScopeStream{a}))
	assert.Equal(t, map[string]ScopeStream{a.id(): a}, held)
	assert.False(t, sendChanges(ctx, out, held, nil))
	assert.Empty(t, held)
}

// A burst of mirror changes is one reading when any of it can move a stream.
func TestABurstOfMirrorChangesIsReadOnce(t *testing.T) {
	t.Parallel()
	held := map[string]ScopeStream{"prod/web-1/app": {Namespace: "prod", PodName: "web-1", ContainerName: "app", Place: placeA}}
	elsewhere := mirrorChange{frame: nodeFrame(cluster.CollectionWatchFrameDeleted, node("node-z", "us", "us-1a", "linux", "amd64")), node: true}
	pod := mirrorChange{frame: podFrame(cluster.CollectionWatchFrameAdded, "web-2")}

	moved := make(chan mirrorChange, 2)
	moved <- pod
	assert.True(t, anyRelevant(elsewhere, moved, held))
	assert.Empty(t, moved, "the burst is taken whole")

	moved <- elsewhere
	assert.False(t, anyRelevant(elsewhere, moved, held))
}
