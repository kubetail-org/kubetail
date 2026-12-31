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

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// viewTail is a tail of scope, its sources noted from a resolve over f, as open leaves
// them.
func viewTail(t *testing.T, f *fakeService, scope Scope) *tail {
	t.Helper()
	tl := newTail(nil, "7", nil, nil, pageCursor{scope: scope}, nil, TailRequest{Scope: scope})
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
	assert.Empty(t, newTail(nil, "7", nil, nil, pageCursor{}, nil, TailRequest{}).outlooks)
}

// The ending of a view whose sources finished or are gone names each once: those that
// finished, then those gone.
func TestTheFinishedEndingNamesEachSourceOnce(t *testing.T) {
	t.Parallel()
	web1 := ScopeSource{Namespace: "prod", Kind: SourcePod, Name: "web-1"}
	for _, tc := range []struct {
		name           string
		sources        []ScopeSource
		gone, finished []bool
		reason         string
	}{
		{"one gone", []ScopeSource{web1}, []bool{true}, []bool{false}, "pods/web-1 in prod was deleted"},
		{"the same gone twice", []ScopeSource{web1, web1}, []bool{true, true}, []bool{false, false}, "pods/web-1 in prod was deleted"},
		{"two gone", web1Web2.Sources, []bool{true, true}, []bool{false, false}, "pods/web-1 in prod, pods/web-2 in prod were deleted"},
		{"one finished", []ScopeSource{web1}, []bool{false}, []bool{true}, "pods/web-1 in prod finished"},
		{"the same finished twice", []ScopeSource{web1, web1}, []bool{false, false}, []bool{true, true}, "pods/web-1 in prod finished"},
		{"two finished", web1Web2.Sources, []bool{false, false}, []bool{true, true}, "pods/web-1 in prod, pods/web-2 in prod finished"},
		{"one gone, then one finished", web1Web2.Sources, []bool{true, false}, []bool{false, true}, "pods/web-2 in prod finished; pods/web-1 in prod was deleted"},
		{"one finished and then gone", []ScopeSource{web1}, []bool{true}, []bool{true}, "pods/web-1 in prod was deleted"},
		{"one finished, one excluded", web1Web2.Sources, []bool{false, false}, []bool{true, false}, "pods/web-1 in prod finished"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, refusal.New(refusal.CodeFinished, tc.reason), finishedEnding(tc.sources, outlooksOf(Scope{Sources: tc.sources}, tc.gone, tc.finished)))
		})
	}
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
	tl := newTail(nil, "7", nil, nil, pageCursor{dir: logline.Newer, start: logline.Bound{At: logline.Cursor{Timestamp: at(time.Minute)}}, excluded: []Exclusion{excluded}}, nil, TailRequest{Since: timeAt(time.Minute)})
	current, old := &tailReader{r: &reader{st: st}}, &tailReader{r: &reader{st: previous}}

	tl.add(current, []stream{previous, st})
	tl.add(old, []stream{previous, st})

	assert.Equal(t, readerExcluded, current.state)
	assert.Equal(t, excluded, current.exclusion)
	assert.Equal(t, readerSkipped, old.state)
}

// A previous instance that finished before the tail's start is skipped though the
// start excludes it, at its add and where catching up stands it: the tail was never
// going to read it, so its old exclusion decides no ending. A finished pod whose only
// other instance is denied then ends the tail as unauthorized, not read-failed (G42).
func TestAnExcludedInstanceTheTailIsPastIsSkipped(t *testing.T) {
	t.Parallel()
	st := sourced(web1Stream(), 0)
	previous := st
	previous.gen.instance, previous.last = containerID("uid-web-1", "app", 9), containerID("uid-web-1", "app", 9)
	previous.finishedAt = at(time.Second).UnixNano()
	failed, denied := exclusionOf(previous), exclusionOf(st)
	failed.Reason, denied.Reason = refusal.CodeReadFailed, refusal.CodeDenied
	start := pageCursor{scope: web1Scope, dir: logline.Newer, start: logline.Bound{At: logline.Cursor{Timestamp: at(time.Minute)}}, excluded: []Exclusion{failed, denied}}
	tl := newTail(nil, "7", nil, nil, start, nil, TailRequest{Scope: web1Scope, Since: timeAt(time.Minute)})
	tl.outlooks = outlooksOf(web1Scope, nil, []bool{true})
	current, old := &tailReader{r: &reader{st: st}}, &tailReader{r: &reader{st: previous}}
	streams := []stream{previous, st}

	tl.add(old, streams)
	tl.add(current, streams)
	tl.stand(start, streams, true)

	assert.Equal(t, readerSkipped, old.state)
	assert.Equal(t, readerExcluded, current.state)
	assert.Equal(t, refusal.New(refusal.CodeUnauthorized, "the cluster refused to show any log of this view"), tl.viewEnding())
}

// A reader the tail does not read keeps the hole the start cursor owes its instance,
// which none of its lines will carry, and the tail names it as it ends (G21).
func TestAReaderTheTailDoesNotReadKeepsTheHoleItsCursorOwes(t *testing.T) {
	t.Parallel()
	st := sourced(web1Stream(), 0)
	hole := &logline.Gap{After: at(time.Second), Before: at(2 * time.Second)}
	start := pageCursor{scope: web1Scope, dir: logline.Newer, positions: map[InstanceKey]position{keyOf(st): {hole: hole}}, excluded: []Exclusion{exclusionOf(st)}}
	tl := newTail(nil, "7", nil, nil, start, nil, TailRequest{Scope: web1Scope, Since: timeAt(0)})
	tl.outlooks = outlooksOf(web1Scope, nil, nil)
	tr := &tailReader{r: &reader{st: st}}
	// As newReader leaves it: the hole is the reader's from there.
	delete(tl.unread, keyOf(st))

	tl.add(tr, []stream{st})

	require.Equal(t, readerExcluded, tr.state)
	assert.Equal(t, hole, tr.r.hole)
	assert.Empty(t, tl.unread)

	out := make(chan TailFrame, 10)
	err := tl.end(t.Context(), out, nil)
	close(out)
	got, _ := refusal.As(err)
	assert.Equal(t, refusal.CodeReadFailed, got.Code)
	assert.Equal(t, new(holeNotice(st.lineKey(), *hole)), (<-out).Notice)
	assert.Empty(t, out)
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

// A tail ends once nothing more can come from its view: each source is gone, or no
// reader of it still reads and it is finished or a pod whose instances are all
// excluded. A view whose every instance is excluded ends unauthorized or read-failed,
// naming each container once; any other ends finished. A workload that can get new
// pods never ends it (G42).
func TestATailEndsOnceNothingMoreCanComeFromItsView(t *testing.T) {
	t.Parallel()
	web1, web2 := sourced(web1Stream(), 0), sourced(web2Running(), 1)
	web1Previous := web1
	web1Previous.gen.instance = containerID("uid-web-1", "app", 9)
	// web-1's app waits to restart: a plain request serves its last instance.
	web1Waiting := web1
	web1Waiting.current, web1Waiting.last = "", web1.gen.instance
	web1Sidecar := web1
	web1Sidecar.key.ContainerName = "istio-proxy"
	readFailed := refusal.New(refusal.CodeReadFailed, "no container of this view could be read: prod/web-1/app, prod/web-2/app")
	job := Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourceJob, Name: "batch"}}}
	// web-1 named by itself, then by its container.
	web1Twice := Scope{Sources: []ScopeSource{web1Web2.Sources[0], web1Web2.Sources[0]}}
	web1Twice.Sources[0].Containers = nil
	for _, tc := range []struct {
		name           string
		scope          Scope
		gone, finished []bool
		readers        []endingReader
		want           error
	}{
		{"both excluded", web1Web2, nil, nil, []endingReader{{web1, readerExcluded, refusal.CodeReadFailed}, {web2, readerExcluded, refusal.CodeReadFailed}}, readFailed},
		{"one denied, one failed", web1Web2, nil, nil, []endingReader{{web1, readerExcluded, refusal.CodeDenied}, {web2, readerExcluded, refusal.CodeReadFailed}}, readFailed},
		{"both denied", web1Web2, nil, nil, []endingReader{{web1, readerExcluded, refusal.CodeDenied}, {web2, readerExcluded, refusal.CodeDenied}}, refusal.New(refusal.CodeUnauthorized, "the cluster refused to show any log of this view")},
		{"one excluded, one reading", web1Web2, nil, nil, []endingReader{{web1, readerExcluded, refusal.CodeReadFailed}, {web2, readerReading, ""}}, nil},
		{"a previous instance read to its end", web1Web2, nil, nil, []endingReader{{web1Previous, readerEnded, ""}, {web1, readerExcluded, refusal.CodeReadFailed}, {web2, readerExcluded, refusal.CodeReadFailed}}, readFailed},
		{"a previous instance excluded too", web1Web2, nil, nil, []endingReader{{web1Previous, readerExcluded, refusal.CodeReadFailed}, {web1, readerExcluded, refusal.CodeReadFailed}, {web2, readerExcluded, refusal.CodeReadFailed}}, readFailed},
		{"a workload's pods all excluded", webScope, nil, nil, []endingReader{{sourced(web1, 0), readerExcluded, refusal.CodeReadFailed}, {sourced(web2, 0), readerExcluded, refusal.CodeReadFailed}}, nil},
		{"both finished", web1Web2, nil, []bool{true, true}, []endingReader{{web1, readerEnded, ""}, {web2, readerEnded, ""}}, refusal.New(refusal.CodeFinished, "pods/web-1 in prod, pods/web-2 in prod finished")},
		{"finished, one still reading", web1Web2, nil, []bool{true, true}, []endingReader{{web1, readerEnded, ""}, {web2, readerReading, ""}}, nil},
		{"a container waiting to restart, read to its end, beside an excluded one", web1Scope, nil, nil, []endingReader{{web1Waiting, readerEnded, ""}, {web1Sidecar, readerExcluded, refusal.CodeReadFailed}}, nil},
		{"a stopped container in a running pod", web1Web2, nil, []bool{false, true}, []endingReader{{web1, readerEnded, ""}, {web2, readerEnded, ""}}, nil},
		{"both gone", web1Web2, []bool{true, true}, nil, []endingReader{{web1, readerReading, ""}, {web2, readerReading, ""}}, refusal.New(refusal.CodeFinished, "pods/web-1 in prod, pods/web-2 in prod were deleted")},
		{"one finished, one gone", web1Web2, []bool{false, true}, []bool{true, false}, []endingReader{{web1, readerEnded, ""}, {web2, readerLeft, ""}}, refusal.New(refusal.CodeFinished, "pods/web-1 in prod finished; pods/web-2 in prod was deleted")},
		{"one excluded, one gone", web1Web2, []bool{false, true}, nil, []endingReader{{web1, readerExcluded, refusal.CodeReadFailed}, {web2, readerReading, ""}}, refusal.New(refusal.CodeFinished, "pods/web-2 in prod was deleted")},
		{"a finished pod's earlier instance read, its current one excluded", web1Web2, nil, []bool{true, true}, []endingReader{{web1Previous, readerEnded, ""}, {web1, readerExcluded, refusal.CodeDenied}, {web2, readerExcluded, refusal.CodeDenied}}, refusal.New(refusal.CodeFinished, "pods/web-1 in prod, pods/web-2 in prod finished")},
		{"finished pods whose instances are all excluded", web1Web2, nil, []bool{true, true}, []endingReader{{web1, readerExcluded, refusal.CodeReadFailed}, {web2, readerExcluded, refusal.CodeReadFailed}}, readFailed},
		{"one excluded, one finished", web1Web2, nil, []bool{false, true}, []endingReader{{web1, readerExcluded, refusal.CodeReadFailed}, {web2, readerEnded, ""}}, refusal.New(refusal.CodeFinished, "pods/web-2 in prod finished")},
		{"a finished Job", job, nil, []bool{true}, []endingReader{{web1, readerEnded, ""}}, refusal.New(refusal.CodeFinished, "jobs/batch in prod finished")},
		{"a Job not finished", job, nil, nil, []endingReader{{web1, readerEnded, ""}}, nil},
		{"no source", Scope{}, nil, nil, []endingReader{{web1, readerEnded, ""}}, nil},
		{"a pod named twice, its instance excluded", web1Twice, nil, nil, []endingReader{{sourced(web1, 0, 1), readerExcluded, refusal.CodeReadFailed}}, refusal.New(refusal.CodeReadFailed, "no container of this view could be read: prod/web-1/app")},
		{"a pod named twice, its instance reading", web1Twice, nil, []bool{true, true}, []endingReader{{sourced(web1, 0, 1), readerReading, ""}}, nil},
		{"a pod named twice, finished and read", web1Twice, nil, []bool{true, true}, []endingReader{{sourced(web1, 0, 1), readerEnded, ""}}, refusal.New(refusal.CodeFinished, "pods/web-1 in prod finished")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tl := endingTail(tc.scope, tc.gone, tc.finished, tc.readers)

			assert.Equal(t, tc.want, tl.viewEnding())
		})
	}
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
	tl := newTail(nil, "7", nil, nil, pageCursor{scope: scope}, nil, TailRequest{Scope: scope})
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

// A pod named by itself whose one container is excluded and another not yet started
// does not end the tail: the second's instance will be read (G42).
func TestATailOfAPodWithAContainerStartingDoesNotEnd(t *testing.T) {
	t.Parallel()
	tl := endingTail(web1Scope, nil, nil, []endingReader{{sourced(web1Stream(), 0), readerExcluded, refusal.CodeReadFailed}})
	tl.outlooks[0] = outlookMore

	assert.NoError(t, tl.viewEnding())
}

// A previous instance the tail does not read, as one that finished before its start,
// was not read: a finished pod whose only other instance is denied ends the tail as
// unauthorized, not finished (G42).
func TestAnInstanceTheTailSkipsIsNotRead(t *testing.T) {
	t.Parallel()
	web1 := sourced(web1Stream(), 0)
	previous := web1
	previous.gen.instance = containerID("uid-web-1", "app", 9)
	tl := endingTail(web1Scope, nil, []bool{true}, []endingReader{{previous, readerSkipped, ""}, {web1, readerExcluded, refusal.CodeDenied}})

	assert.Equal(t, refusal.New(refusal.CodeUnauthorized, "the cluster refused to show any log of this view"), tl.viewEnding())
}

// A resolve that could not apply the view's filters, for want of nodes, shows no
// instance, so a source that finished meanwhile does not end the tail: its lines may
// match once the nodes are back. A source that is gone still does (G39, G42).
func TestAFinishedSourceDoesNotEndATailWhoseFiltersCouldNotBeApplied(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	tl := viewTail(t, f, Scope{Sources: web1Scope.Sources, Filters: zoneScope.Filters})
	require.Equal(t, []outlook{outlookRestarts}, tl.outlooks)

	for _, n := range webNodes() {
		f.store.Delete(t, n)
	}
	f.store.Apply(t, inPhase(webPod("web-1", "node-a", container{name: "app"}, container{name: "istio-proxy"}), "Succeeded"))
	noteAgain(t, tl, f)

	assert.Equal(t, []outlook{outlookUnknown}, tl.outlooks)
	assert.NoError(t, tl.viewEnding())

	for _, n := range webNodes() {
		f.store.Apply(t, n)
	}
	noteAgain(t, tl, f)

	assert.Equal(t, refusal.New(refusal.CodeFinished, "pods/web-1 in prod finished"), tl.viewEnding())

	for _, n := range webNodes() {
		f.store.Delete(t, n)
	}
	f.store.Delete(t, webObjects()[2])
	noteAgain(t, tl, f)

	assert.Equal(t, []outlook{outlookGone}, tl.outlooks)
	assert.Equal(t, refusal.New(refusal.CodeFinished, "pods/web-1 in prod was deleted"), tl.viewEnding())
}
