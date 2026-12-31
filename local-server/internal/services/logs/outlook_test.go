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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// viewTail is a tail of scope, its sources noted from a resolve over f, as open leaves
// them.
func viewTail(t *testing.T, f *fakeService, scope Scope) *tail {
	t.Helper()
	tl := newTail(nil, "7", &kubelet.Claim{}, nil, pageCursor{scope: scope}, nil, TailRequest{Scope: scope})
	noteAgain(t, tl, f)
	return tl
}

// noteAgain resolves tl's view over f, as a reconcile does, notes its sources, and
// answers the streams the view reads now.
func noteAgain(t *testing.T, tl *tail, f *fakeService) []logline.StreamKey {
	t.Helper()
	resolved, err := resolveWith(t.Context(), f, "7", "", tl.start.scope, true, tl.podsHeld())
	require.NoError(t, err)
	tl.noteSources(resolved)
	return keysOf(resolved)
}

// web1Web2 is a view of the pods web-1 and web-2, each named by itself.
var web1Web2 = Scope{Sources: []ScopeSource{
	{Namespace: "prod", Kind: SourcePod, Name: "web-1", Containers: []string{"app"}},
	{Namespace: "prod", Kind: SourcePod, Name: "web-2", Containers: []string{"app"}},
}}

// A pod named by itself is bound to its UID once the mirror shows it. Deleted, it is
// gone and the view reads the other; a pod recreated under its name is another pod,
// and is not read in its place. Once both are gone, every source is (step 14, cases 2,
// 7 and 9, G39, G42).
func TestAPodSourceIsGoneOnceItsUIDIs(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	objects := webObjects()
	tl := viewTail(t, f, web1Web2)

	assert.Equal(t, "uid-web-1", tl.start.scope.Sources[0].UID)
	assert.Equal(t, "uid-web-2", tl.start.scope.Sources[1].UID)
	assert.Empty(t, tl.req.Scope.Sources[0].UID, "the request's scope is the caller's")
	assert.Equal(t, []bool{false, false}, goneOf(tl))

	f.store.Delete(t, objects[2])
	keys := noteAgain(t, tl, f)
	assert.Equal(t, []bool{true, false}, goneOf(tl))
	assert.Equal(t, []logline.StreamKey{{Namespace: "prod", PodName: "web-2", ContainerName: "app"}}, keys)
	assert.NotEqual(t, outlookGone, tl.outlooks[1])

	f.store.Apply(t, pod("web-1", "uid-web-1b", "node-a", nil, container{name: "app"}))
	keys = noteAgain(t, tl, f)
	assert.Equal(t, []bool{true, false}, goneOf(tl))
	assert.Equal(t, []logline.StreamKey{{Namespace: "prod", PodName: "web-2", ContainerName: "app"}}, keys)

	f.store.Delete(t, objects[3])
	assert.Empty(t, noteAgain(t, tl, f))
	assert.Equal(t, []outlook{outlookGone, outlookGone}, tl.outlooks)
}

// A pod named by itself that the mirror does not show yet is not gone: the tail waits
// for it, and binds it once it comes (step 14, case 10, G39).
func TestAPodSourceNotYetShownIsNotGone(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	tl := viewTail(t, f, podSource("web-3", false, "app"))

	assert.Equal(t, []bool{false}, goneOf(tl))
	assert.Empty(t, tl.start.scope.Sources[0].UID)

	f.store.Apply(t, pod("web-3", "uid-web-3", "node-a", nil, container{name: "app"}))
	assert.Len(t, noteAgain(t, tl, f), 1)
	assert.Equal(t, "uid-web-3", tl.start.scope.Sources[0].UID)
	assert.Equal(t, []bool{false}, goneOf(tl))
}

// A workload is never gone. One whose pods all leave is waited for. Deleted, one named
// by itself is read again once recreated under its name; one bound to its UID is
// deleted, and reads nothing of its namesake (step 14, case 8, G42).
func TestAWorkloadIsNeverGone(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	objects := webObjects()
	byName := ScopeSource{Namespace: "prod", Kind: SourceDeployment, Name: "web", Containers: []string{"app"}}
	bound := byName
	bound.UID = "dep-web"
	tl := viewTail(t, f, Scope{Sources: []ScopeSource{byName, bound}})

	assert.Empty(t, tl.start.scope.Sources[0].UID, "a workload is not bound by the tail")

	f.store.Delete(t, objects[2])
	f.store.Delete(t, objects[3])
	assert.Empty(t, noteAgain(t, tl, f))
	assert.Equal(t, []bool{false, false}, tl.deleted)

	f.store.Delete(t, objects[0])
	noteAgain(t, tl, f)
	assert.Equal(t, []bool{false, true}, tl.deleted)
	assert.Equal(t, []bool{false, false}, goneOf(tl))

	f.store.Apply(t, workload("apps/v1", "Deployment", "web", "dep-web-2", nil))
	f.store.Apply(t, workload("apps/v1", "ReplicaSet", "web-8c2a", "rs-web-2", controller("apps/v1", "Deployment", "web", "dep-web-2")))
	f.store.Apply(t, pod("web-3", "uid-web-3", "node-a", controller("apps/v1", "ReplicaSet", "web-8c2a", "rs-web-2"), container{name: "app"}))
	keys := noteAgain(t, tl, f)
	assert.Equal(t, []logline.StreamKey{{Namespace: "prod", PodName: "web-3", ContainerName: "app"}}, keys)
	assert.Equal(t, []bool{false, true}, tl.deleted)
	assert.NotContains(t, tl.outlooks, outlookGone)
}

// A workload bound to its UID is deleted with its object. The view reads the pods it
// leaves until each is deleted, and the workload is not gone once they are: the tail
// waits (step 14, G42).
func TestADeletedWorkloadIsReadWhileItsPodsStandAndIsNotGone(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	objects := webObjects()
	tl := viewTail(t, f, Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourceDeployment, Name: "web", UID: "dep-web", Containers: []string{"app"}}}})
	web2 := logline.StreamKey{Namespace: "prod", PodName: "web-2", ContainerName: "app"}

	f.store.Delete(t, objects[0])
	assert.Equal(t, []logline.StreamKey{{Namespace: "prod", PodName: "web-1", ContainerName: "app"}, web2}, noteAgain(t, tl, f))
	assert.Equal(t, []bool{true}, tl.deleted)

	f.store.Delete(t, objects[2])
	assert.Equal(t, []logline.StreamKey{web2}, noteAgain(t, tl, f))

	f.store.Delete(t, objects[3])
	assert.Empty(t, noteAgain(t, tl, f))
	assert.Equal(t, []bool{true}, tl.deleted)
	assert.NotContains(t, tl.outlooks, outlookGone)
}

// A deleted workload of the view is named in one source-deleted notice, however many
// resolves find it deleted. A deleted pod is not: its tail ends, or goes on with the
// view's other sources.
func TestADeletedWorkloadIsNamedInOneNotice(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	objects := webObjects()
	tl := viewTail(t, f, Scope{Sources: []ScopeSource{
		{Namespace: "prod", Kind: SourceDeployment, Name: "web", UID: "dep-web", Containers: []string{"app"}},
		web1Web2.Sources[0],
	}})
	out := make(chan TailFrame, 10)
	require.NoError(t, tl.sendDeleted(t.Context(), out))
	assert.Empty(t, out)

	f.store.Delete(t, objects[0])
	f.store.Delete(t, objects[2])
	noteAgain(t, tl, f)
	require.NoError(t, tl.sendDeleted(t.Context(), out))
	noteAgain(t, tl, f)
	require.NoError(t, tl.sendDeleted(t.Context(), out))
	close(out)

	var frames []TailFrame
	for f := range out {
		frames = append(frames, f)
	}
	assert.Equal(t, []TailFrame{{Notice: &Notice{Code: refusal.CodeSourceDeleted, Message: "deployments/web in prod was deleted"}}}, frames)
}

// A notice of a deleted workload that cannot be sent, its caller gone, fails with the
// cancel, and fails the tail that opens on one.
func TestANoticeOfADeletedWorkloadThatCannotBeSentFails(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	tl := viewTail(t, f, Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourceDeployment, Name: "web", UID: "dep-web", Containers: []string{"app"}}}})
	f.store.Delete(t, webObjects()[0])
	noteAgain(t, tl, f)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	assert.ErrorIs(t, tl.sendDeleted(ctx, make(chan TailFrame)), context.Canceled)
	tl.told[0] = false
	assert.ErrorIs(t, tl.run(ctx, make(chan TailFrame)), context.Canceled)
}

// trimDeleted is the mirror past the janitor's trim of the deleted object uid: its
// deleted_objects row goes, and its links to its owners with it.
func trimDeleted(t *testing.T, f *fakeService, uid string) {
	t.Helper()
	f.store.Exec(t, `DELETE FROM deleted_objects WHERE uid = ?`, uid)
	f.store.Exec(t, `DELETE FROM owner_refs WHERE child_uid = ?`, uid)
}

// web's Deployment, bound to its UID, is deleted while its pods stand. Once the
// mirror trims its record, nothing ties its pods to it: the view reads none (G42).
func TestADeletedWorkloadWhoseRecordIsTrimmedReadsNothing(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	objects := webObjects()
	tl := viewTail(t, f, Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourceDeployment, Name: "web", UID: "dep-web", Containers: []string{"app"}}}})

	f.store.Delete(t, objects[0])
	assert.Len(t, noteAgain(t, tl, f), 2)
	assert.Equal(t, []bool{true}, tl.deleted)

	trimDeleted(t, f, "dep-web")
	assert.Empty(t, noteAgain(t, tl, f))
	assert.Equal(t, []bool{false}, tl.deleted)
}

// A source bound to a UID the mirror has not listed yet, as after a cache clear, is
// not deleted: only the mirror's record of a deletion says so (G42).
func TestABoundSourceTheMirrorHasNotListedIsNotDeleted(t *testing.T) {
	t.Parallel()
	f := newMirror(t, append(webObjects()[1:], webNodes()...)...)
	f.store.Mirror(t, "apps/v1", "Deployment")
	tl := viewTail(t, f, Scope{Sources: []ScopeSource{
		{Namespace: "prod", Kind: SourceDeployment, Name: "web", UID: "dep-web", Containers: []string{"app"}},
		{Namespace: "prod", Kind: SourcePod, Name: "web-3", UID: "uid-web-3", Containers: []string{"app"}},
	}})

	assert.Equal(t, []bool{false, false}, tl.deleted)
	assert.Equal(t, []bool{false, false}, goneOf(tl))
}

// A pod its workload's ReplicaSet releases, and another adopts, leaves a view of the
// workload bound to its UID, which reads the pods its controllers hold now (G39).
func TestAPodItsWorkloadReleasesLeavesTheView(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	tl := viewTail(t, f, Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourceDeployment, Name: "web", UID: "dep-web", Containers: []string{"app"}}}})

	f.store.Apply(t, workload("apps/v1", "ReplicaSet", "other", "rs-other", nil))
	f.store.Apply(t, pod("web-1", "uid-web-1", "node-a", controller("apps/v1", "ReplicaSet", "other", "rs-other"), container{name: "app"}))

	assert.Equal(t, []logline.StreamKey{{Namespace: "prod", PodName: "web-2", ContainerName: "app"}}, noteAgain(t, tl, f))
	assert.Equal(t, []bool{false}, goneOf(tl))
}

// A relist that finds web-1 missing records no deletion the cluster made: the cache
// may have pruned an object it could not write. web-1 is gone only once a watch's
// delete confirms it (G42).
func TestAPrunedPodIsGoneOnlyOnceADeleteConfirmsIt(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	tl := viewTail(t, f, web1Web2)

	f.store.Delete(t, webObjects()[2])
	f.store.Exec(t, `UPDATE deleted_objects SET is_relisted = 1 WHERE uid = 'uid-web-1'`)
	noteAgain(t, tl, f)
	assert.Equal(t, []bool{false, false}, goneOf(tl))

	f.store.Exec(t, `UPDATE deleted_objects SET confirmed_at = 1 WHERE uid = 'uid-web-1'`)
	noteAgain(t, tl, f)
	assert.Equal(t, []bool{true, false}, goneOf(tl))
}

// Each resolve judges the sources afresh: web-1, deleted, then written again under its
// UID, as the cache revives an object it pruned, is not gone (G39, G42).
func TestASourceTheMirrorShowsAgainIsNotGone(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	objects := webObjects()
	tl := viewTail(t, f, web1Web2)

	f.store.Delete(t, objects[2])
	noteAgain(t, tl, f)
	assert.Equal(t, []bool{true, false}, goneOf(tl))

	f.store.Apply(t, objects[2])
	assert.Len(t, noteAgain(t, tl, f), 2)
	assert.Equal(t, []bool{false, false}, tl.deleted)
	assert.Equal(t, []bool{false, false}, goneOf(tl))
}

// A view with no source never has every source gone.
func TestAViewWithNoSourceIsNotAllGone(t *testing.T) {
	t.Parallel()
	assert.Empty(t, newTail(nil, "7", &kubelet.Claim{}, nil, pageCursor{}, nil, TailRequest{}).outlooks)
}

// A resolve says of each source what can still come from it: nothing from a deleted
// pod, whatever else it shows; nothing it can judge where it could not apply the
// view's filters; no new line from a finished source; an instance no reader reads yet
// from a workload or a pod with a container starting; and from any other pod only an
// instance a restart makes.
func TestAResolveSaysWhatCanStillComeFromASource(t *testing.T) {
	t.Parallel()
	pod := ScopeSource{Namespace: "prod", Kind: SourcePod, Name: "web-1"}
	deployment := ScopeSource{Namespace: "prod", Kind: SourceDeployment, Name: "web"}
	noNodes := refusal.NoNodes{Refusal: refusal.New(refusal.CodeNoNodes, "no nodes")}
	for _, tc := range []struct {
		name                        string
		src                         ScopeSource
		deleted, finished, starting bool
		noNodes                     error
		want                        outlook
	}{
		{"a running pod", pod, false, false, false, nil, outlookRestarts},
		{"a pod with a container starting", pod, false, false, true, nil, outlookMore},
		{"a finished pod", pod, false, true, false, nil, outlookFinished},
		{"a finished pod with a container that never started", pod, false, true, true, nil, outlookFinished},
		{"a deleted pod", pod, true, true, false, nil, outlookGone},
		{"a pod under filters that could not be applied", pod, false, true, false, noNodes, outlookUnknown},
		{"a deleted pod under filters that could not be applied", pod, true, false, false, noNodes, outlookGone},
		{"a workload", deployment, false, false, false, nil, outlookMore},
		{"a deleted workload", deployment, true, false, false, nil, outlookMore},
		{"a finished Job", ScopeSource{Namespace: "prod", Kind: SourceJob, Name: "batch"}, false, true, false, nil, outlookFinished},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			resolved := resolvedScope{deleted: []bool{tc.deleted}, finished: []bool{tc.finished}, starting: []bool{tc.starting}, noNodes: tc.noNodes}

			assert.Equal(t, tc.want, resolved.outlook(0, tc.src))
		})
	}
}

// A reader new to the tail is excluded where the start excludes its instance, with
// the start's exclusion, and skipped where the tail does not read it otherwise.
func TestAReaderTheTailDoesNotReadSaysWhy(t *testing.T) {
	t.Parallel()
	st := web1Stream()
	excluded := exclusionOf(st)
	previous := st
	previous.gen.instance, previous.last = containerID("uid-web-1", "app", 9), containerID("uid-web-1", "app", 9)
	previous.finishedAt = at(time.Second).UnixNano()
	tl := newTail(nil, "7", &kubelet.Claim{}, nil, pageCursor{dir: logline.Newer, start: logline.Bound{At: logline.Cursor{Timestamp: at(time.Minute)}}, excluded: []Exclusion{excluded}}, nil, TailRequest{Since: timeAt(time.Minute)})
	current, old := &tailReader{r: &reader{st: st}}, &tailReader{r: &reader{st: previous}}

	tl.add(current, []stream{previous, st})
	tl.add(old, []stream{previous, st})

	assert.Equal(t, readerExcluded, current.state)
	assert.Equal(t, excluded, current.exclusion)
	assert.Equal(t, readerSkipped, old.state)
}

// endingReader is one reader of a tail whose ending a test reads: its instance, its
// state, and why the instance is excluded, for a readerExcluded one.
type endingReader struct {
	st       stream
	state    readerState
	excluded refusal.Code
}

// sourced is st read through the sources at each index of is.
func sourced(st stream, is ...int) stream {
	st.sources = is
	return st
}

// outlooksOf is the outlook of each source of scope, with no container starting,
// where gone and finished say which are deleted and which finished, by index.
func outlooksOf(scope Scope, gone, finished []bool) []outlook {
	n := len(scope.Sources)
	resolved := resolvedScope{deleted: make([]bool, n), finished: make([]bool, n), starting: make([]bool, n)}
	copy(resolved.deleted, gone)
	copy(resolved.finished, finished)
	out := make([]outlook, n)
	for i, src := range scope.Sources {
		out[i] = resolved.outlook(i, src)
	}
	return out
}

// goneOf is whether each source of tl's view is gone.
func goneOf(tl *tail) []bool {
	out := make([]bool, len(tl.outlooks))
	for i, o := range tl.outlooks {
		out[i] = o == outlookGone
	}
	return out
}

// endingTail is a tail of scope whose sources gone and finished say so, by index,
// with readers.
func endingTail(scope Scope, gone, finished []bool, readers []endingReader) *tail {
	tl := newTail(nil, "7", &kubelet.Claim{}, nil, pageCursor{scope: scope}, nil, TailRequest{Scope: scope})
	tl.outlooks = outlooksOf(scope, gone, finished)
	for _, r := range readers {
		pc := podContainer{podUID: r.st.gen.uid, container: r.st.key.ContainerName}
		if tl.containers[pc] == nil {
			tl.containers[pc] = &instances{}
		}
		tr := &tailReader{r: &reader{st: r.st}, state: r.state}
		if r.excluded != "" {
			tr.exclusion = exclusionOf(r.st)
			tr.exclusion.Reason = r.excluded
		}
		tl.containers[pc].readers = append(tl.containers[pc].readers, tr)
	}
	return tl
}
