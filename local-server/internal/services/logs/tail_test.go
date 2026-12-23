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
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amorey/gochan/mpsc"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ===== The tail =====

// webPod is a pod under web's replica set on node, running containers.
func webPod(name, node string, containers ...container) map[string]any {
	return pod(name, "uid-"+name, node, webReplicaSet(), containers...)
}

// web3 is a third pod of web, on node-a, running app.
func web3() map[string]any { return webPod("web-3", "node-a", container{name: "app"}) }

// web1 and web2 are web's pods as webObjects has them.
func web1() map[string]any {
	return webPod("web-1", "node-a", container{name: "app"}, container{name: "istio-proxy"})
}

func web2() map[string]any {
	return webPod("web-2", "node-b", container{name: "app"}, container{name: "istio-proxy"})
}

// podView reads the default container of the pod name in prod.
func podView(name string) Scope {
	return Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourcePod, Name: name}}}
}

// donePod is a pod of no workload whose one container, app, has finished: its log
// is whole.
func donePod() map[string]any {
	return finished(pod("done", "uid-done", "node-a", nil, container{name: "app"}))
}

// bookmark closes a watch's snapshot.
var bookmark = cluster.ClusterCachedDataObjectCollectionWatchFrame{Type: cluster.CollectionWatchFrameBookmark}

// A view of more containers than Kubetail reads at once is refused before any is
// read.
func TestATailOfTooManyContainersIsRefused(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	addPods(t, f, 99)
	svc, _ := serviceOver(t, f, s)

	_, err := svc.TailFromCursor(t.Context(), "7", TailRequest{Scope: webScope})
	assert.ErrorIs(t, err, ErrTooMany)
	assert.Empty(t, s.Requests())
}

// A tail is refused before it opens: a bad page cursor, a view the mirror
// refuses, a cluster that cannot be claimed, and a pods watch that cannot be
// opened, which releases the claim.
func TestTailIsRefusedBeforeItOpens(t *testing.T) {
	t.Parallel()
	bad := "yesterday"
	svc, _ := serviceOver(t, webMirror(t), newLogServer())
	_, err := svc.TailFromCursor(t.Context(), "7", TailRequest{Cursor: &bad})
	assert.Equal(t, errBadPageCursor, err)

	svc, f := serviceOver(t, webMirror(t), newLogServer())
	f.active.Cache = nil
	_, err = svc.TailFromCursor(t.Context(), "7", TailRequest{Scope: webScope})
	assert.ErrorIs(t, err, ErrNoCache)

	svc, f = serviceOver(t, webMirror(t), newLogServer())
	f.acquireErr = cluster.ErrNotConnectable
	_, err = svc.TailFromCursor(t.Context(), "7", TailRequest{Scope: webScope})
	assert.ErrorIs(t, err, kubelet.ErrRevoked)

	svc, f = serviceOver(t, webMirror(t), newLogServer())
	f.watchObjectsErr = errors.New("no watch")
	_, err = svc.TailFromCursor(t.Context(), "7", TailRequest{Scope: webScope})
	assert.EqualError(t, err, "no watch")
	assert.Equal(t, int32(1), f.lease.released.Load())
}

// keyIn is where the start cursor c seeds pod's app stream.
func keyIn(c pageCursor, pod string) logstore.Pos { return c.keyFor(psOf(pod, "app")) }

// fromMoment and pastLine are an app stream's key from the moment d past 10:00,
// and past its first line there.
func fromMoment(d time.Duration) logstore.Pos { return pos(d, -1) }
func pastLine(d time.Duration) logstore.Pos   { return pos(d, 0) }

// A tail starts from now, or from Since, its moment's lines in, and Seen names
// where each stream it names picks up: past its line, never before Since, the
// newer of two standing, whatever their order (rules 1 and 2).
func TestATailStartsFromAMoment(t *testing.T) {
	t.Parallel()
	now := at(time.Hour)
	c, err := tailStartCursor(TailRequest{Scope: webScope}, now)
	require.NoError(t, err)
	assert.Equal(t, webScope, c.Scope)
	assert.Equal(t, fromMoment(time.Hour), keyIn(c, "web-1"), "from now")

	c, err = tailStartCursor(TailRequest{Scope: webScope, Since: moment(time.Second)}, now)
	require.NoError(t, err)
	assert.Equal(t, fromMoment(time.Second), keyIn(c, "web-1"), "from since, its lines in")

	c, err = tailStartCursor(TailRequest{Scope: webScope, Since: moment(time.Second), Seen: slices.Concat(seenAt("web-1", "app", 3*time.Second), seenAt("web-2", "app", 0), seenAt("web-9", "app", 5*time.Second))}, now)
	require.NoError(t, err)
	assert.Equal(t, pastLine(3*time.Second), keyIn(c, "web-1"), "past its line")
	assert.Equal(t, fromMoment(time.Second), keyIn(c, "web-2"), "a line older than since reads from since")
	assert.Equal(t, fromMoment(time.Second), keyIn(c, "web-3"), "a stream not named, from since")

	for _, seen := range [][]string{
		slices.Concat(seenAt("web-1", "app", 3*time.Second), seenAt("web-1", "app", 2*time.Second)),
		slices.Concat(seenAt("web-1", "app", 2*time.Second), seenAt("web-1", "app", 3*time.Second)),
	} {
		c, err = tailStartCursor(TailRequest{Scope: webScope, Since: moment(0), Seen: seen}, now)
		require.NoError(t, err)
		assert.Equal(t, pastLine(3*time.Second), keyIn(c, "web-1"), "the newer stands")
	}
}

// A tail from a page's Next or Follow takes the cursor's scope and entries, the
// request's Seen merged in, the newer line standing; an entry is clipped to the
// window's start, and a counted Before still to be found seeds from Since. Its
// Until and After are cleared (rules 1 to 3).
func TestATailStartsFromAPageCursor(t *testing.T) {
	t.Parallel()
	now := at(time.Hour)
	entry := lineAt(web1Key(), 4*time.Second, 0)
	page := pageCursor{
		Scope: webScope, newer: true,
		Since: moment(time.Second), Until: moment(time.Minute), After: Padding{Lines: 5},
		ResolvedAt: now, Start: logline.MomentAt(at(time.Second)),
		seen:  map[logline.ContainerKey]logline.RunPlace{entry.ContainerKey: entry.RunPlace},
		after: 2,
	}
	cursor := encodePageCursor(page)

	c, err := tailStartCursor(TailRequest{Cursor: &cursor}, now)
	require.NoError(t, err)
	assert.Equal(t, webScope, c.Scope)
	assert.Equal(t, pastLine(4*time.Second), keyIn(c, "web-1"), "its entry")
	assert.Equal(t, fromMoment(time.Second), keyIn(c, "web-2"), "no entry, from the window's start")
	assert.Nil(t, c.Until)
	assert.Equal(t, Padding{}, c.Window.After)
	assert.Zero(t, c.after)
	assert.True(t, c.live(at(48*time.Hour)), "the window's end is open")

	c, err = tailStartCursor(TailRequest{Cursor: &cursor, Seen: slices.Concat(seenAt("web-1", "app", 3*time.Second), seenAt("web-2", "app", 6*time.Second))}, now)
	require.NoError(t, err)
	assert.Equal(t, pastLine(4*time.Second), keyIn(c, "web-1"), "an older request entry yields")
	assert.Equal(t, pastLine(6*time.Second), keyIn(c, "web-2"), "a request entry stands")
	c, err = tailStartCursor(TailRequest{Cursor: &cursor, Seen: slices.Concat(seenAt("web-1", "app", 5*time.Second), seenAt("web-2", "app", 0))}, now)
	require.NoError(t, err)
	assert.Equal(t, pastLine(5*time.Second), keyIn(c, "web-1"), "a newer request entry stands")
	assert.Equal(t, fromMoment(time.Second), keyIn(c, "web-2"), "clipped to the window's start")

	counted := page
	counted.Window.Before, counted.Start, counted.seen = Padding{Lines: 3}, logline.Cursor{}, nil
	cursor = encodePageCursor(counted)
	c, err = tailStartCursor(TailRequest{Cursor: &cursor}, now)
	require.NoError(t, err)
	assert.Equal(t, fromMoment(time.Second), keyIn(c, "web-1"), "a count still to be found, from since")
}

// web1Key is web-1's app stream.
func web1Key() logline.StreamKey {
	return logline.StreamKey{Namespace: "prod", PodName: "web-1", ContainerName: "app"}
}

// A tail's start that does not go together is refused before it opens.
func TestATailsStartIsChecked(t *testing.T) {
	t.Parallel()
	page := pageCursor{Scope: webScope, newer: true, ResolvedAt: at(time.Hour)}
	next := encodePageCursor(page)
	page.newer = false
	prev := encodePageCursor(page)
	other := pageCursorOfJSON(t, strings.Replace(rawPageCursor(t, next), `"v":1`, `"v":2`, 1))
	notALine := logline.Encode(logline.MomentAt(at(0)))
	for name, tc := range map[string]struct {
		q    TailRequest
		code refusal.Code
	}{
		"a cursor beside since":   {TailRequest{Cursor: &next, Since: moment(0)}, refusal.CodeConflictingParameters},
		"seen alone":              {TailRequest{Scope: webScope, Seen: seenAt("web-1", "app", 0)}, refusal.CodeConflictingParameters},
		"a scope beside a cursor": {TailRequest{Scope: webScope, Cursor: &next}, refusal.CodeConflictingParameters},
		"no scope and no cursor":  {TailRequest{Since: moment(0)}, refusal.CodeConflictingParameters},
		"a prev":                  {TailRequest{Cursor: &prev}, refusal.CodeCursorInvalid},
		"another version":         {TailRequest{Cursor: &other}, refusal.CodeCursorInvalid},
		"a seen not a line":       {TailRequest{Scope: webScope, Since: moment(0), Seen: []string{notALine}}, refusal.CodeCursorInvalid},
		"a seen not a cursor":     {TailRequest{Cursor: &next, Seen: []string{"yesterday"}}, refusal.CodeCursorInvalid},
	} {
		_, err := tailStartCursor(tc.q, at(time.Hour))
		assert.Equal(t, tc.code, codeOf(err), name)
	}
}

// openTail opens a tail of webScope over f, failing the test on an error, and
// closes the pods watch's snapshot, returning once the tail has resolved the
// view against it.
func openTail(t *testing.T, svc *Service, f *fakeService) (*cluster.Stream[TailFrame], context.CancelFunc) {
	t.Helper()
	return openTailOf(t, svc, f, webScope)
}

// openEarly has svc's tails open before any fixture line is stamped, so a tail of any
// start has nothing to catch up on and every line of it is live.
func openEarly(svc *Service) { svc.now = func() time.Time { return at(-time.Hour) } }

// startTail opens a tail of q on ctx, which must open, and answers its frames.
func startTail(t *testing.T, ctx context.Context, svc *Service, q TailRequest) *cluster.Stream[TailFrame] {
	t.Helper()
	opened, err := svc.TailFromCursor(ctx, "7", q)
	require.NoError(t, err)
	return opened.Frames
}

// openTailOf is openTail of view.
func openTailOf(t *testing.T, svc *Service, f *fakeService, view Scope) (*cluster.Stream[TailFrame], context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	stream := startTail(t, ctx, svc, TailRequest{Scope: view})
	closeSnapshot(t, f, f.pods)
	return stream, cancel
}

// openEndingTail opens a tail of webScope over f that ends on its own. It
// leaves the pods watch's snapshot open: the tail opens its streams before the
// snapshot closes and can end before the test could close it, after which nothing
// reads the watch.
func openEndingTail(t *testing.T, svc *Service) *cluster.Stream[TailFrame] {
	t.Helper()
	stream := startTail(t, t.Context(), svc, TailRequest{Scope: webScope})
	return stream
}

// closeSnapshot closes watch's snapshot and returns once the resolve that starts
// has read the mirror, so a change the test makes next cannot race that read. A
// tail that retries, as one with no nodes does, can read the mirror on a retry
// first, and then the snapshot's resolve may read after that change.
func closeSnapshot(t *testing.T, f *fakeService, watch chan<- cluster.ClusterCachedDataObjectCollectionWatchFrame) {
	t.Helper()
	read := testutil.NewProbe[struct{}](1)
	f.set(func() { f.mirrorRead = read })
	watch <- bookmark
	read.Await(t, "the snapshot's resolve")
	f.set(func() { f.mirrorRead = nil })
}

// A tail on a deployment picks up a pod added to the mirror after it opened,
// from the tail's start, and goes on after one is deleted.
func TestATailTracksTheDeploymentsPods(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	stream, _ := openTail(t, svc, f)

	s.Add("prod/web-1/app", logstest.Stamped(time.Hour+time.Second, "from web-1"))
	assert.Equal(t, "from web-1", recvLine(t, stream, "web-1's line").Message)

	f.store.Apply(t, web3())
	f.pods <- podFrame(cluster.CollectionWatchFrameAdded, "web-3")
	s.Add("prod/web-3/app", logstest.Stamped(time.Hour+2*time.Second, "from web-3"))
	assert.Equal(t, "from web-3", recvLine(t, stream, "web-3's line").Message)

	f.store.Delete(t, web1())
	f.pods <- podFrame(cluster.CollectionWatchFrameDeleted, "web-1")
	s.Add("prod/web-2/app", logstest.Stamped(time.Hour+3*time.Second, "from web-2"))
	assert.Equal(t, "from web-2", recvLine(t, stream, "web-2's line").Message)

	var sinces []string
	for _, q := range s.Requests() {
		if q.Get("sinceTime") != "" {
			sinces = append(sinces, q.Get("sinceTime"))
		}
	}
	assert.Equal(t, []string{"2026-10-08T11:00:00Z", "2026-10-08T11:00:00Z", "2026-10-08T11:00:00Z"}, sinces)
}

// A tail with no cursor reads each log from the moment it started.
func TestATailOpensAtItsStart(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", logstest.Stamped(0, "old"))
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	stream, _ := openTail(t, svc, f)

	s.Add("prod/web-1/app", logstest.Stamped(time.Hour, "new"))

	assert.Equal(t, "new", recvLine(t, stream, "the new line").Message)
	assert.Equal(t, "2026-10-08T11:00:00Z", s.Requests()[0].Get("sinceTime"))
}

// A stream Seen names reads past its line, and every other from Since: the
// named line's moment is delivered for the other stream alone.
func TestATailReadsEachSeenStreamPastItsLine(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", logstest.Stamped(time.Second, "a1"), logstest.Stamped(2*time.Second, "a2"))
	s.Add("prod/web-2/app", logstest.Stamped(time.Second, "b1"), logstest.Stamped(2*time.Second, "b2"))
	svc, _ := serviceOver(t, webMirror(t), s)

	stream := startTail(t, t.Context(), svc, TailRequest{Scope: webScope, Since: moment(0), Seen: seenAt("web-1", "app", time.Second)})

	assert.ElementsMatch(t, []string{"a2", "b1", "b2"}, recvLines(t, stream, 3))
}

// A tail from a page's Follow reads each stream where the page left it: one
// the page passed past its last line, one it did not from the window's start.
func TestATailFromAPagesFollow(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", logstest.Stamped(time.Second, "a1"))
	svc, _ := serviceOver(t, webMirror(t), s)
	page := fetch(t, svc, FetchRequest{Scope: webScope, Since: moment(0), PageFrom: PageFromFirst})
	require.Equal(t, []string{"a1"}, messages(page.Records))
	s.Add("prod/web-1/app", logstest.Stamped(2*time.Second, "a2"))
	s.Add("prod/web-2/app", logstest.Stamped(500*time.Millisecond, "b0"))

	stream := startTail(t, t.Context(), svc, TailRequest{Cursor: page.Page.Follow})

	assert.ElementsMatch(t, []string{"b0", "a2"}, recvLines(t, stream, 2))
}

// A tail takes a cursor's start and ignores its end: from a Follow whose
// window's Until is past, from one whose counted After is met, and from a Next of
// a bounded window, it delivers the lines past the window's end (rule 3).
func TestATailIgnoresItsCursorsEnd(t *testing.T) {
	t.Parallel()
	bounded := Window{Since: moment(0), Until: moment(time.Second)}
	follow := func(w Window, after int) func(*Service) *string {
		return func(*Service) *string {
			return encoded(pageCursor{
				Scope: web1Scope, newer: true, after: after,
				Window: w, ResolvedAt: at(time.Hour), Start: logline.MomentAt(at(0)),
			})
		}
	}
	next := func(svc *Service) *string {
		return fetch(t, svc, FetchRequest{Scope: web1Scope, Window: bounded, PageFrom: PageFromFirst, PageSize: 1}).Page.Next
	}
	for name, tc := range map[string]struct {
		cursor func(*Service) *string
		want   []string
	}{
		"an until in the past":       {follow(bounded, 0), []string{"0", "1", "2", "3"}},
		"a counted after met":        {follow(Window{Since: moment(0), Until: moment(time.Second), After: Padding{Lines: 1}}, 1), []string{"0", "1", "2", "3"}},
		"a next of a bounded window": {next, []string{"1", "2", "3"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add("prod/web-1/app", logstest.Stamped(0, "0"), logstest.Stamped(time.Second, "1"), logstest.Stamped(2*time.Second, "2"), logstest.Stamped(3*time.Second, "3"))
			svc, _ := serviceOver(t, webMirror(t), s)

			stream := startTail(t, t.Context(), svc, TailRequest{Cursor: tc.cursor(svc)})

			assert.Equal(t, tc.want, recvLines(t, stream, len(tc.want)))
		})
	}
}

// A tail echoes its request as it ran: from a cursor, the cursor's scope and
// its first page's clock; from a moment, its own scope and the service's clock.
func TestATailEchoesItsRequest(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", logstest.Stamped(0, "0"), logstest.Stamped(time.Second, "1"))
	svc, _ := serviceOver(t, webMirror(t), s)
	page := fetch(t, svc, FetchRequest{Scope: web1Scope, Since: moment(0), PageFrom: PageFromFirst, PageSize: 1})
	require.NotNil(t, page.Page.Next)
	svc.now = func() time.Time { return at(2 * time.Hour) }

	resp, err := svc.TailFromCursor(t.Context(), "7", TailRequest{Cursor: page.Page.Next, ForModel: true})
	require.NoError(t, err)
	assert.Equal(t, TailRequest{Scope: web1Scope, Cursor: page.Page.Next, MaxMessageBytes: MaxMessageBytesCap, ForModel: true}, resp.Request)
	assert.Equal(t, at(time.Hour), resp.ResolvedAt)
	assert.Equal(t, []string{"1"}, recvLines(t, resp.Frames, 1))

	resp, err = svc.TailFromCursor(t.Context(), "7", TailRequest{Scope: web1Scope, Since: moment(0), MaxMessageBytes: 10})
	require.NoError(t, err)
	assert.Equal(t, TailRequest{Scope: web1Scope, Since: moment(0), MaxMessageBytes: 10}, resp.Request)
	assert.Equal(t, at(2*time.Hour), resp.ResolvedAt)
}

// A tail greps every line it sends: a padding line on either side of the
// cursor's range that fails the grep, which a poll passes, is not sent.
func TestATailGrepsTheCursorsPadding(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", logstest.Stamped(0, "pad 0"), logstest.Stamped(time.Second, "keep 1"), logstest.Stamped(2*time.Second, "pad 2"), logstest.Stamped(3*time.Second, "keep 3"))
	svc, _ := serviceOver(t, webMirror(t), s)
	scope := web1Scope
	scope.Grep = "^keep"
	w := Window{Since: moment(time.Second), Until: moment(time.Second), Before: Padding{Span: time.Second}, After: Padding{Span: time.Second}}
	poll := fetch(t, svc, FetchRequest{Scope: scope, Window: w, PageFrom: PageFromFirst, PageSize: 1})
	require.Equal(t, []string{"pad 0"}, messages(poll.Records), "a poll passes padding")
	c := encodePageCursor(pageCursor{Scope: scope, newer: true, resolvedWindow: cursorIn(t, poll.Page.Next).resolvedWindow})

	stream := startTail(t, t.Context(), svc, TailRequest{Cursor: &c})

	assert.Equal(t, []string{"keep 1", "keep 3"}, recvLines(t, stream, 2))
}

// A tail cuts each message at MaxMessageBytes, saying the bytes cut; 0 is the
// service's own cap, past which none is wider, and a negative is bad-page (rule 4).
func TestATailCutsItsMessages(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 100)
	for name, tc := range map[string]struct {
		max  int
		want []string
		cut  []int
	}{
		"a cap":      {3, []string{"xxx", "ab"}, []int{97, 0}},
		"no cap":     {0, []string{long, "ab"}, []int{0, 0}},
		"over a cap": {MaxMessageBytesCap + 1, []string{long, "ab"}, []int{0, 0}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add("prod/web-1/app", logstest.Stamped(0, long), logstest.Stamped(time.Second, "ab"))
			svc, _ := serviceOver(t, webMirror(t), s)

			stream := startTail(t, t.Context(), svc, TailRequest{Scope: web1Scope, Since: moment(0), MaxMessageBytes: tc.max})

			recs := recvRecords(t, stream, 2)
			assert.Equal(t, tc.want, messages(recs))
			assert.Equal(t, tc.cut, []int{recs[0].TruncatedBytes, recs[1].TruncatedBytes})
		})
	}

	svc, _ := serviceOver(t, webMirror(t), newLogServer())
	_, err := svc.TailFromCursor(t.Context(), "7", TailRequest{Scope: web1Scope, MaxMessageBytes: -1})
	assert.Equal(t, refusal.CodeBadPage, codeOf(err))
}

// A tail for the model redacts each message before it cuts it, as a page does;
// one for the viewer cuts the stored line.
func TestATailRedactsAMessageBeforeItIsCut(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", logstest.Stamped(0, "xxxxxxxxxx \x1b[31msk-"+strings.Repeat("A", 30)+"\x1b[0m"))
	svc, _ := serviceOver(t, webMirror(t), s)

	stream := startTail(t, t.Context(), svc, TailRequest{Scope: web1Scope, Since: moment(0), MaxMessageBytes: 20, ForModel: true})
	recs := recvRecords(t, stream, 1)
	assert.Equal(t, "xxxxxxxxxx [redacted", recs[0].Message)
	assert.Equal(t, 1, recs[0].TruncatedBytes)

	stream = startTail(t, t.Context(), svc, TailRequest{Scope: web1Scope, Since: moment(0), MaxMessageBytes: 20})
	assert.Equal(t, "xxxxxxxxxx \x1b[31msk-A", recvRecords(t, stream, 1)[0].Message)
}

// A tail's walk stamps nothing: what it sends is in the viewer's window, so the file
// keeps it only while the budget allows.
func TestATailStampsNothing(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	svc, _ := serviceIn(t, f, newLogServer(), t.TempDir(), testRetention)
	openEarly(svc)
	seedUnread(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: fileLines(0, time.Second), AtBeginning: true})

	stream := startTail(t, t.Context(), svc, TailRequest{Scope: web1Scope, Since: moment(-time.Second)})
	assert.Equal(t, "0", recvLine(t, stream, "the first line").Message)
	assert.Equal(t, "1", recvLine(t, stream, "the second line").Message)

	assert.Zero(t, chunksOf(t, svc, f, "web-1", "app")[0].ReadAt)
}

// Catching up stamps nothing either, of what it reads in or walks.
func TestCatchingUpStampsNothing(t *testing.T) {
	t.Parallel()
	f, s := webMirror(t), newLogServer()
	s.Add(web1Log, logstest.Stamped(time.Second, "a1"), logstest.Stamped(2*time.Second, "a2"))
	svc, _ := serviceIn(t, f, s, t.TempDir(), testRetention)

	stream := startTail(t, t.Context(), svc, TailRequest{Scope: web1Scope, Since: moment(0)})
	assert.Equal(t, []string{"a1", "a2"}, recvLines(t, stream, 2))

	chunks := chunksOf(t, svc, f, "web-1", "app")
	require.NotEmpty(t, chunks)
	for _, c := range chunks {
		assert.Zero(t, c.ReadAt)
	}
}

// A tail and its tailers hold the rows of the streams they read until they end, so
// a sweep while the tail runs leaves a row with nothing in it yet; once they have
// ended, the sweep takes it.
func TestATailHoldsItsRows(t *testing.T) {
	t.Parallel()
	backend := newFakeBackend()
	backend.set("web-1/app", fakeRead{wait: never})
	svc, f := serviceOn(t, backend)
	everyPodGone(svc)
	_, cancel := openTailOf(t, svc, f, web1Scope)
	backend.opened.Await(t, "the tailer's read")

	sweepFile(t, svc, f)
	assert.Len(t, rowsOf(t, svc, f, "web-1"), 1, "held while the tail runs")

	cancel()
	require.Eventually(t, func() bool {
		sweepFile(t, svc, f)
		return len(rowsOf(t, svc, f, "web-1")) == 0
	}, testutil.Timeout, time.Millisecond, "let go once the tail and its tailer end")
}

// A tail from a moment reads every line from it first, a line stamped at the
// moment included.
func TestATailFromAMoment(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", logstest.Stamped(0, "before"), logstest.Stamped(time.Second, "at"), logstest.Stamped(2*time.Second, "after"))
	svc, _ := serviceOver(t, webMirror(t), s)

	stream := startTail(t, t.Context(), svc, TailRequest{Scope: webScope, Since: moment(time.Second)})

	assert.Equal(t, []string{"at", "after"}, recvLines(t, stream, 2))
}

// A tail sends only the lines its grep matches: the kubelet reads every line,
// and the grep runs where the lines are read.
func TestATailGrepsWhatItSends(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	view := webScope
	view.Grep = "^keep"
	stream, _ := openTailOf(t, svc, f, view)

	s.Add("prod/web-1/app", logstest.Stamped(time.Hour, "skip me"), logstest.Stamped(time.Hour+time.Second, "keep me"))

	assert.Equal(t, "keep me", recvLine(t, stream, "the matching line").Message)
	assert.Empty(t, s.RequestsOf("prod/web-1/app")[0].Get("grep"))
}

// recvLine waits for stream's next frame, a line, and answers it.
func recvLine(t *testing.T, stream *cluster.Stream[TailFrame], what string) logline.Record {
	t.Helper()
	frame := testutil.Recv(t, stream.Frames, what)
	require.NotNil(t, frame.Record, "%s: %+v", what, frame)
	return *frame.Record
}

// endedWith waits for stream's next frame, its Ended, then for it to end clean,
// and answers the Ended refusal.
func endedWith(t *testing.T, stream *cluster.Stream[TailFrame]) refusal.Refusal {
	t.Helper()
	frame := testutil.Recv(t, stream.Frames, "the tail's end")
	require.NotNil(t, frame.Ended, "%+v", frame)
	testutil.RecvClosed(t, stream.Frames, "the tail to end")
	require.NoError(t, stream.Err())
	return *frame.Ended
}

// failsWith waits for stream to end with no Ended frame and answers its Err.
func failsWith(t *testing.T, stream *cluster.Stream[TailFrame]) error {
	t.Helper()
	testutil.RecvClosed(t, stream.Frames, "the tail to end")
	return stream.Err()
}

// awaitClosed waits for key's first tail to end, and awaitReadAgain for a read of
// key from since.
func awaitClosed(t *testing.T, s *logstest.Server, key string) {
	t.Helper()
	require.Eventually(t, func() bool { return s.FollowsClosed(key) >= 1 },
		testutil.Timeout, time.Millisecond, key+"'s stream to end")
}

func awaitReadAgain(t *testing.T, s *logstest.Server, key, since string) {
	t.Helper()
	require.Eventually(t, func() bool {
		return slices.ContainsFunc(s.RequestsOf(key), func(q url.Values) bool { return q.Get("sinceTime") == since })
	}, testutil.Timeout, time.Millisecond, "a read of "+key+" again from "+since)
}

// A cluster disabled under a tail ends it, saying so.
func TestATailEndsWhenTheClusterIsDisabled(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())
	f.frames = make(chan cluster.ClusterCollectionWatchFrame)
	stream, _ := openTail(t, svc, f)

	disabled := enabledCluster()
	disabled.Spec.Enabled = false
	f.frames <- cluster.ClusterCollectionWatchFrame{Type: cluster.CollectionWatchFrameModified, Cluster: disabled}

	assert.Equal(t, kubelet.ErrRevoked, endedWith(t, stream))
}

// A 401 on a stream the tail opens ends it: the user's credentials, not a pod's
// state.
func TestATailEndsOnAnUnauthorizedStream(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Refuse["prod/web-1/app"] = logstest.Denial{Code: http.StatusUnauthorized, Message: "unauthorized"}
	svc, _ := serviceOver(t, webMirror(t), s)
	stream := openEndingTail(t, svc)

	assert.Equal(t, refusal.New(refusal.CodeUnauthorized, "the cluster refused to show this log: unauthorized"), endedWith(t, stream))
}

// A 403 is one namespace's, so it ends its own stream alone, and the tail ends
// with it only once every stream has: then tailing again would end the same way.
func TestAForbiddenStreamEndsItselfAlone(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Refuse["prod/web-2/app"] = logstest.Denial{Code: http.StatusForbidden, Message: "forbidden"}
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	stream, _ := openTail(t, svc, f)

	s.Add("prod/web-1/app", logstest.Stamped(time.Hour+time.Second, "from web-1"))
	// web-2's refusal and web-1's line race each other.
	var got []string
	for range 2 {
		frame := testutil.Recv(t, stream.Frames, "web-2's refusal and web-1's line")
		switch {
		case frame.Record != nil:
			got = append(got, frame.Record.Message)
		case frame.Notice != nil:
			got = append(got, frame.Notice.Message)
		}
	}
	assert.ElementsMatch(t, []string{"from web-1", "prod/web-2/app: forbidden"}, got)

	s.SetRefusal("prod/web-1/app", &logstest.Denial{Code: http.StatusForbidden, Message: "forbidden"})
	s.End("prod/web-1/app")
	recvNotice(t, stream, "web-1's refusal")
	assert.Equal(t, refusal.New(refusal.CodeUnauthorized, "the cluster refused to show this log: forbidden"), endedWith(t, stream))
}

// A tail that ends on its own, with its caller still waiting, ends its pods
// watch too, and keeps the reason it ended.
func TestATailThatEndsReleasesItsWatch(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Refuse["prod/web-1/app"] = logstest.Denial{Code: http.StatusForbidden, Message: "forbidden"}
	s.Refuse["prod/web-2/app"] = logstest.Denial{Code: http.StatusForbidden, Message: "forbidden"}
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	f.podsDone = make(chan struct{})
	stream := openEndingTail(t, svc)

	recvNotice(t, stream, "one stream's refusal")
	recvNotice(t, stream, "the other's")
	assert.Equal(t, refusal.New(refusal.CodeUnauthorized, "the cluster refused to show this log: forbidden"), endedWith(t, stream))
	testutil.Wait(t, f.podsDone, "the pods watch to end")
}

// A tail whose every container has finished ends, saying so.
func TestATailEndsWhenEveryStreamIsGone(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	stream, _ := openTail(t, svc, f)

	f.store.Apply(t, finished(web1()))
	f.store.Apply(t, finished(web2()))
	s.End("prod/web-1/app")
	s.End("prod/web-2/app")

	assert.Equal(t, errStopped, endedWith(t, stream))
}

// A tail whose containers have all finished reads each to its end, sends their
// lines, then says every container stopped. Each fills on its own, so the order is
// per container alone.
func TestATailDeliversWhatItHeldBeforeItEnds(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", logstest.Stamped(time.Second, "a"))
	s.Add("prod/web-2/app", logstest.Stamped(0, "b"))
	f := newMirror(t, append(webObjects(), finished(web1()), finished(web2()))...)
	svc, _ := serviceOver(t, f, s)
	s.End("prod/web-1/app")
	s.End("prod/web-2/app")

	stream := startTail(t, t.Context(), svc, TailRequest{Scope: webScope, Since: moment(-time.Second)})

	assert.ElementsMatch(t, []string{"a", "b"}, recvLines(t, stream, 2))
	assert.Equal(t, errStopped, endedWith(t, stream))
}

// A pod that joined the view between its resolving and the pods watch opening is
// followed once the watch's snapshot closes, though no frame names it after.
func TestATailReconcilesTheSnapshot(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	stream := startTail(t, t.Context(), svc, TailRequest{Scope: webScope})

	f.store.Apply(t, web3())
	f.pods <- podFrame(cluster.CollectionWatchFrameAdded, "web-3")
	f.pods <- bookmark

	s.Add("prod/web-3/app", logstest.Stamped(time.Hour+time.Second, "from web-3"))
	assert.Equal(t, "from web-3", recvLine(t, stream, "web-3's line").Message)
}

// A tail whose last pods leave the view waits for the next, as a Deployment
// scaled to zero and back has it.
func TestATailWaitsWhenItsLastPodsLeave(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	stream, _ := openTail(t, svc, f)

	f.store.Delete(t, web1())
	f.store.Delete(t, web2())
	f.pods <- podFrame(cluster.CollectionWatchFrameDeleted, "web-1")

	f.store.Apply(t, web3())
	f.pods <- podFrame(cluster.CollectionWatchFrameAdded, "web-3")
	s.Add("prod/web-3/app", logstest.Stamped(time.Hour+time.Second, "from web-3"))
	assert.Equal(t, "from web-3", recvLine(t, stream, "web-3's line").Message)
}

// A tail of a view with no container yet waits for its pods rather than being
// refused, and reads them from the moment it started.
func TestATailOfAnEmptyViewWaitsForItsPods(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	f.store.Mirror(t, "batch/v1", "Job")
	svc, _ := serviceOver(t, f, s)
	stream, _ := openTailOf(t, svc, f, Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourceJob, Name: "batch"}}})

	f.store.Apply(t, workload("batch/v1", "Job", "batch", "uid-batch", nil))
	f.store.Apply(t, pod("batch-1", "uid-batch-1", "", controller("batch/v1", "Job", "batch", "uid-batch"), container{name: "main"}))
	f.pods <- podFrame(cluster.CollectionWatchFrameAdded, "batch-1")
	s.Add("prod/batch-1/main", logstest.Stamped(time.Hour+time.Second, "started"))

	assert.Equal(t, "started", recvLine(t, stream, "batch-1's line").Message)
	assert.Equal(t, "2026-10-08T11:00:00Z", s.Requests()[0].Get("sinceTime"))
}

// A stream that ends clean on a container the view sees running is opened again
// past its last line: a proxy or the API server can close an idle stream.
func TestATailReopensAStreamClosedOnARunningContainer(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	stream, _ := openTail(t, svc, f)
	s.Add("prod/web-1/app", logstest.Stamped(time.Hour+time.Second, "before"))
	recvLine(t, stream, "web-1's line")

	s.End("prod/web-1/app")

	awaitReadAgain(t, s, "prod/web-1/app", "2026-10-08T11:00:01Z")
}

// A tail narrows its pods watch to the view's namespaces.
func TestATailWatchesOnlyItsNamespaces(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())
	view := Scope{Sources: []ScopeSource{
		{Namespace: "prod", Kind: SourcePod, Name: "web-1"},
		{Namespace: "prod", Kind: SourcePod, Name: "web-2"},
		{Namespace: "staging", Kind: SourcePod, Name: "web-1"},
	}}
	_, err := svc.TailFromCursor(t.Context(), "7", TailRequest{Scope: view})
	require.NoError(t, err)

	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Equal(t, []string{"prod", "staging"}, f.podNamespaces)
}

// A tail of a pod ends when the pod is deleted, and when a pod of the same name
// with another UID stands in its place.
func TestATailOfAPodEndsWithThePod(t *testing.T) {
	t.Parallel()
	for name, replacement := range map[string]map[string]any{
		"gone":     nil,
		"replaced": pod("web-1", "uid-other", "node-a", nil, container{name: "app"}),
	} {
		t.Run(name, func(t *testing.T) {
			f := webMirror(t)
			svc, _ := serviceOver(t, f, newLogServer())
			stream, _ := openTailOf(t, svc, f, podView("web-1"))

			f.store.Delete(t, web1())
			if replacement != nil {
				f.store.Apply(t, replacement)
			}
			f.pods <- uidFrame(cluster.CollectionWatchFrameDeleted, "web-1", "uid-web-1")

			assert.Equal(t, refusal.New(refusal.CodeFinished, "pod prod/web-1 was deleted"), endedWith(t, stream))
		})
	}
}

// A pod deleted under a view that names other sources leaves them followed, and a
// pod of its name with another UID is not read in its place.
func TestADeletedPodLeavesItsViewsOtherSources(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	soloOpens := testutil.NewProbe[string](4)
	s.OnOpen = func(key string) {
		if key == "prod/solo/app" {
			soloOpens.Fire(key)
		}
	}
	solo := pod("solo", "uid-a", "node-a", nil, container{name: "app"})
	f := newMirror(t, append(append(webObjects(), webNodes()...), solo)...)
	svc, _ := serviceOver(t, f, s)
	view := webScope
	view.Sources = append(slices.Clone(view.Sources), ScopeSource{Namespace: "prod", Kind: SourcePod, Name: "solo"})
	stream, _ := openTailOf(t, svc, f, view)
	soloOpens.Await(t, "solo's first tail")

	f.store.Delete(t, solo)
	f.store.Apply(t, pod("solo", "uid-b", "node-a", nil, container{name: "app"}))
	f.pods <- uidFrame(cluster.CollectionWatchFrameDeleted, "solo", "uid-a")
	// The API server ends a deleted pod's stream.
	s.End("prod/solo/app")
	f.store.Apply(t, web3())
	f.pods <- podFrame(cluster.CollectionWatchFrameAdded, "web-3")

	s.Add("prod/web-3/app", logstest.Stamped(time.Hour+time.Second, "from web-3"))
	assert.Equal(t, "from web-3", recvLine(t, stream, "web-3's line").Message)
	// A negative assertion, so a bounded window: a reopen would follow the stream's
	// end after one retry, and a hundred retries is far past a local request's round trip.
	testutil.NoRecv(t, soloOpens.Chan(), 100*svc.retry, "a tail of the pod that took solo's name")
}

// A pod deleted under a view that also reads it through its workload leaves the
// workload reading the pod that takes its name.
func TestADeletedPodLeavesItsWorkloadReadingItsReplacement(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	db := controller("apps/v1", "StatefulSet", "db", "uid-db")
	first := pod("db-0", "uid-db-0", "node-a", db, container{name: "app"})
	f := newMirror(t, append(webNodes(), workload("apps/v1", "StatefulSet", "db", "uid-db", nil), first)...)
	svc, _ := serviceOver(t, f, s)
	stream, _ := openTailOf(t, svc, f, Scope{Sources: []ScopeSource{
		{Namespace: "prod", Kind: SourceStatefulSet, Name: "db"},
		{Namespace: "prod", Kind: SourcePod, Name: "db-0"},
	}})
	s.Add("prod/db-0/app", logstest.Stamped(time.Hour+time.Second, "from db-0"))
	recvLine(t, stream, "db-0's line")

	// On another node, so the tail ends the first pod's stream and opens the
	// replacement's at once.
	f.store.Delete(t, first)
	f.store.Apply(t, pod("db-0", "uid-db-0b", "node-b", db, container{name: "app"}))
	f.pods <- uidFrame(cluster.CollectionWatchFrameDeleted, "db-0", "uid-db-0")

	require.Eventually(t, func() bool { return s.FollowsOpened("prod/db-0/app") >= 2 },
		testutil.Timeout, time.Millisecond, "the replacement's stream to open")
}

// A tail of a pod ends when the pod is deleted, or a pod of its name with
// another UID stands in its place, with no Deleted frame naming it: before the
// pods watch opened, or while a cache's clear had it closed.
func TestATailOfAPodEndsWhenNoFrameNamesItsEnd(t *testing.T) {
	t.Parallel()
	for name, replacement := range map[string]map[string]any{
		"deleted":  nil,
		"replaced": pod("web-1", "uid-other", "node-a", nil, container{name: "app"}),
	} {
		end := func(f *fakeService) {
			f.store.Delete(t, web1())
			if replacement != nil {
				f.store.Apply(t, replacement)
			}
		}
		t.Run(name+" before the watch", func(t *testing.T) {
			f := webMirror(t)
			svc, _ := serviceOver(t, f, newLogServer())
			stream := startTail(t, t.Context(), svc, TailRequest{Scope: podView("web-1")})

			end(f)
			f.pods <- bookmark

			assert.Equal(t, refusal.New(refusal.CodeFinished, "pod prod/web-1 was deleted"), endedWith(t, stream))
		})
		t.Run(name+" across a cache clear", func(t *testing.T) {
			f := webMirror(t)
			svc, _ := serviceOver(t, f, newLogServer())
			// No snapshot closes before the clear, so no resolve it starts races the end.
			stream := startTail(t, t.Context(), svc, TailRequest{Scope: podView("web-1")})
			pods := make(chan cluster.ClusterCachedDataObjectCollectionWatchFrame)
			var ended chan cluster.ClusterCachedDataObjectCollectionWatchFrame
			f.set(func() { ended, f.pods = f.pods, pods })

			end(f)
			close(ended)
			// A replacement ends the tail at the resolve after the retry, before the
			// watches open again; a pod missing is only gone once a snapshot says so.
			if replacement == nil {
				pods <- bookmark
			}

			assert.Equal(t, refusal.New(refusal.CodeFinished, "pod prod/web-1 was deleted"), endedWith(t, stream))
		})
	}
}

// A tail of a source bound to a UID the mirror no longer holds ends at the next
// snapshot, though it never saw that object: a reload after a pod was replaced,
// or after a workload was deleted, follows nothing that could come back.
func TestATailOfASourceBoundToAGoneUIDEnds(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		src   ScopeSource
		ended string
	}{
		"a replaced pod":     {ScopeSource{Namespace: "prod", Kind: SourcePod, Name: "web-1", UID: "uid-web-1-before"}, "pod prod/web-1 was deleted"},
		"a deleted workload": {ScopeSource{Namespace: "prod", Kind: SourceDeployment, Name: "web", UID: "dep-web-before"}, "deployment prod/web was deleted"},
	} {
		t.Run(name, func(t *testing.T) {
			f := webMirror(t)
			svc, _ := serviceOver(t, f, newLogServer())
			stream := startTail(t, t.Context(), svc, TailRequest{Sources: []ScopeSource{c.src}})

			f.pods <- bookmark

			assert.Equal(t, refusal.New(refusal.CodeFinished, c.ended), endedWith(t, stream))
		})
	}
}

// A view whose sources are all gone names each by its kind, a workload's included.
func TestATailEndsNamingEachGoneSource(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())
	view := Scope{Sources: []ScopeSource{
		{Namespace: "prod", Kind: SourcePod, Name: "web-1", UID: "uid-web-1-before"},
		{Namespace: "prod", Kind: SourceDeployment, Name: "web", UID: "dep-web-before"},
	}}
	stream := startTail(t, t.Context(), svc, TailRequest{Scope: view})

	f.pods <- bookmark

	assert.Equal(t, refusal.New(refusal.CodeFinished, "pod prod/web-1, deployment prod/web were deleted"), endedWith(t, stream))
}

// tailOfWebWithNoNodes is a tail of the web Deployment, bound to its UID and filtered by
// zone, that read a line before the mirror lost its nodes.
func tailOfWebWithNoNodes(t *testing.T, svc *Service, f *fakeService, s *logstest.Server) *cluster.Stream[TailFrame] {
	t.Helper()
	stream := startTail(t, t.Context(), svc, TailRequest{
		Since:   moment(0),
		Sources: []ScopeSource{{Namespace: "prod", Kind: SourceDeployment, Name: "web", UID: "dep-web"}},
		Filters: []ScopeFilter{{Field: FilterZone, Values: []string{"eu-1a"}}},
	})
	s.Add(web1Log, logstest.Stamped(time.Second, "from web-1"))
	recvLine(t, stream, "web-1's line")
	for _, n := range webNodes() {
		f.store.Delete(t, n)
	}
	return stream
}

// A tail of a workload bound to a UID ends once it is deleted while the tail
// runs: by the workload watch's Deleted frame, or by a snapshot that lacks it.
// With a zone filter and no nodes left the tail reads no stream, and still ends.
func TestATailOfABoundWorkloadEndsWhenItIsDeletedLater(t *testing.T) {
	t.Parallel()
	view := Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourceDeployment, Name: "web", UID: "dep-web"}}}
	// Each starts a tail over f and returns once it reads a line.
	withNodes := func(t *testing.T, f *fakeService, s *logstest.Server, svc *Service) *cluster.Stream[TailFrame] {
		stream, _ := openTailOf(t, svc, f, view)
		s.Add("prod/web-1/app", logstest.Stamped(time.Hour+time.Second, "from web-1"))
		recvLine(t, stream, "web-1's line")
		return stream
	}
	withNoNodes := func(t *testing.T, f *fakeService, s *logstest.Server, svc *Service) *cluster.Stream[TailFrame] {
		return tailOfWebWithNoNodes(t, svc, f, s)
	}
	for name, c := range map[string]struct {
		open func(*testing.T, *fakeService, *logstest.Server, *Service) *cluster.Stream[TailFrame]
		// end is what says the workload is gone: its Deleted frame, the pods
		// watch's snapshot, or the deployments watch's own, which opens after
		// the deletion.
		end string
	}{
		"by a frame":                             {withNodes, "frame"},
		"at the pods' snapshot":                  {withNodes, "pods"},
		"at the deployments' snapshot":           {withNodes, "deployments"},
		"by a frame with no nodes":               {withNoNodes, "frame"},
		"at the pods' snapshot with no nodes":    {withNoNodes, "pods"},
		"at the deployments' snapshot, no nodes": {withNoNodes, "deployments"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			f := webMirror(t)
			svc, _ := serviceOver(t, f, s)
			stream := c.open(t, f, s, svc)
			deployments := f.workload("deployments")
			if c.end != "deployments" {
				closeSnapshot(t, f, deployments)
			}

			f.store.Delete(t, workload("apps/v1", "Deployment", "web", "dep-web", nil))
			switch c.end {
			case "frame":
				deployments <- webDeleted
			case "pods":
				f.pods <- bookmark
			case "deployments":
				deployments <- bookmark
			}

			assert.Equal(t, refusal.New(refusal.CodeFinished, "deployment prod/web was deleted"), endedWith(t, stream))
		})
	}
}

// A workload bound to a UID deleted while a zone filter has no nodes stops every
// stream, since no read can say which the view's other sources read. Once nodes
// return, those sources go on, with what they wrote meanwhile.
func TestABoundWorkloadDeletedWithNoNodesPausesTheView(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	solo := pod("solo", "uid-solo", "node-a", nil, container{name: "app"})
	f := newMirror(t, append(append(webObjects(), webNodes()...), solo)...)
	svc, _ := serviceOver(t, f, s)
	stream, _ := openTailOf(t, svc, f, Scope{
		Sources: []ScopeSource{
			{Namespace: "prod", Kind: SourceDeployment, Name: "web", UID: "dep-web"},
			{Namespace: "prod", Kind: SourcePod, Name: "solo"},
		},
		Filters: []ScopeFilter{{Field: FilterZone, Values: []string{"eu-1a"}}},
	})
	s.Add("prod/web-1/app", logstest.Stamped(time.Hour+time.Second, "from web-1"))
	assert.Equal(t, "from web-1", recvLine(t, stream, "web-1's line").Message)
	f.nodes <- bookmark
	// node-b first: with node-a alone left, the zone filter still reads both streams.
	for _, n := range slices.Backward(webNodes()) {
		f.store.Delete(t, n)
		f.nodes <- nodeFrame(cluster.CollectionWatchFrameDeleted, n)
	}
	deployments := f.workload("deployments")
	closeSnapshot(t, f, deployments)

	f.store.Delete(t, workload("apps/v1", "Deployment", "web", "dep-web", nil))
	deployments <- webDeleted

	require.Eventually(t, func() bool {
		return s.FollowsClosed("prod/web-1/app") > 0 && s.FollowsClosed("prod/solo/app") > 0
	}, testutil.Timeout, time.Millisecond, "every stream to close")
	s.Add("prod/solo/app", logstest.Stamped(time.Hour+2*time.Second, "while paused"))
	s.Mu.Lock()
	s.Logs["prod/solo/app/previous"] = s.Logs["prod/solo/app"]
	s.Logs["prod/solo/app"] = []string{logstest.Stamped(time.Hour+3*time.Second, "after restart")}
	s.Mu.Unlock()
	f.store.Apply(t, pod("solo", "uid-solo", "node-a", nil, container{name: "app", restarted: true}))
	nodeA := webNodes()[0]
	f.store.Apply(t, nodeA)
	f.nodes <- nodeFrame(cluster.CollectionWatchFrameAdded, nodeA)

	assert.Equal(t, "while paused", recvLine(t, stream, "solo's line").Message)
	assert.Equal(t, "after restart", recvLine(t, stream, "solo's new instance").Message)
}

// A workload bound to a UID judged gone stops every stream when the view then
// cannot be read, its mirror syncing, and the other sources go on once it can.
func TestABoundWorkloadGoneWhileTheMirrorSyncsPausesTheView(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	solo := pod("solo", "uid-solo", "node-a", nil, container{name: "app"})
	f := newMirror(t, append(append(webObjects(), webNodes()...), solo)...)
	svc, _ := serviceOver(t, f, s)
	stream, _ := openTailOf(t, svc, f, Scope{Sources: []ScopeSource{
		{Namespace: "prod", Kind: SourceDeployment, Name: "web", UID: "dep-web"},
		{Namespace: "prod", Kind: SourcePod, Name: "solo"},
	}})
	s.Add("prod/web-1/app", logstest.Stamped(time.Hour+time.Second, "from web-1"))
	assert.Equal(t, "from web-1", recvLine(t, stream, "web-1's line").Message)
	deployments := f.workload("deployments")
	closeSnapshot(t, f, deployments)

	// The reading that judges the deployment gone is the last before the mirror syncs.
	// closeSnapshot can return before the snapshot's resolve does, and a delete in
	// the middle of it has the mirror sync before any reading sees the deployment gone.
	f.betweenReadings(func() {
		f.store.Delete(t, workload("apps/v1", "Deployment", "web", "dep-web", nil))
		f.set(func() {
			f.beforeStatement = func(text string) {
				if strings.Contains(text, "dep-web") {
					f.set(func() { f.health = cluster.ClusterCacheHealth{Reason: cluster.ReasonConnecting} })
				}
			}
		})
	})
	deployments <- webDeleted

	require.Eventually(t, func() bool {
		return s.FollowsClosed("prod/web-1/app") > 0 && s.FollowsClosed("prod/solo/app") > 0
	}, testutil.Timeout, time.Millisecond, "every stream to close")
	s.Add("prod/solo/app", logstest.Stamped(time.Hour+2*time.Second, "while syncing"))
	f.set(func() { f.beforeStatement, f.health = nil, cluster.ClusterCacheHealth{Reason: "Watching"} })

	assert.Equal(t, "while syncing", recvLine(t, stream, "solo's line").Message)
}

// A cache cleared while a zone filter has no nodes opens the tail's watches
// again, so the snapshot after it ends a tail of a workload deleted meanwhile.
func TestATailWithNoNodesWatchesAgainAfterACacheClear(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	svc, f := serviceOver(t, webMirror(t), s)
	stream := tailOfWebWithNoNodes(t, svc, f, s)
	closeSnapshot(t, f, f.pods)
	pods := make(chan cluster.ClusterCachedDataObjectCollectionWatchFrame)
	opened := testutil.NewProbe[struct{}](1)
	var cleared chan cluster.ClusterCachedDataObjectCollectionWatchFrame
	f.set(func() { cleared, f.pods, f.podsOpened = f.pods, pods, opened })

	close(cleared)
	opened.Await(t, "the pods watch to open again")
	// Deleted only once the watch has opened again: closeSnapshot can return before
	// the old snapshot's resolve, which would then judge the deployment gone itself.
	f.store.Delete(t, workload("apps/v1", "Deployment", "web", "dep-web", nil))
	select {
	case pods <- bookmark:
	case <-time.After(testutil.Timeout):
		t.Fatal("the new pods watch never read its snapshot")
	}

	assert.Equal(t, refusal.New(refusal.CodeFinished, "deployment prod/web was deleted"), endedWith(t, stream))
}

// webDeleted is the deployments watch's frame deleting web's deployment.
var webDeleted = cluster.ClusterCachedDataObjectCollectionWatchFrame{Type: cluster.CollectionWatchFrameDeleted, Object: &cluster.ClusterCachedDataObject{
	UID: "dep-web", APIVersion: "apps/v1", Kind: "Deployment", Namespace: "prod", Name: "web",
}}

// noNodesMirror is web's deployment, and pods mirrored with none held and no node.
func noNodesMirror(t testing.TB) *fakeService {
	t.Helper()
	f := newMirror(t, workload("apps/v1", "Deployment", "web", "dep-web", nil))
	f.store.Mirror(t, "v1", "Pod")
	return f
}

// A source bound to a UID gone leaves the view's source bound to the UID of the
// same name now, which is followed on.
func TestABoundSourceGoneLeavesTheSourceOfItsNamesCurrentUID(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		kind        SourceKind
		name        string
		before, now string
	}{
		"a pod":        {SourcePod, "web-1", "uid-web-1-before", "uid-web-1"},
		"a deployment": {SourceDeployment, "web", "dep-web-before", "dep-web"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			f := webMirror(t)
			svc, _ := serviceOver(t, f, s)
			stream, _ := openTailOf(t, svc, f, Scope{Sources: []ScopeSource{
				{Namespace: "prod", Kind: c.kind, Name: c.name, UID: c.before},
				{Namespace: "prod", Kind: c.kind, Name: c.name, UID: c.now},
			}})

			s.Add("prod/web-1/app", logstest.Stamped(time.Hour+time.Second, "from web-1"))

			assert.Equal(t, "from web-1", recvLine(t, stream, "web-1's line").Message)
		})
	}
}

// A view of one workload under two UIDs, both gone, names it once.
func TestATailEndsNamingAGoneSourceOnce(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())
	view := Scope{Sources: []ScopeSource{
		{Namespace: "prod", Kind: SourceDeployment, Name: "web", UID: "dep-web-before"},
		{Namespace: "prod", Kind: SourceDeployment, Name: "web", UID: "dep-web-older"},
	}}
	stream := startTail(t, t.Context(), svc, TailRequest{Scope: view})

	f.pods <- bookmark

	assert.Equal(t, refusal.New(refusal.CodeFinished, "deployment prod/web was deleted"), endedWith(t, stream))
}

// A Deleted frame is kept for each live source it names, by UID or, on the pods
// watch, by an unbound Pod source's name, and never for a source already gone.
func TestNoteDeletedKeepsEachLiveSourcesDeletion(t *testing.T) {
	t.Parallel()
	f := &cursorTail{
		scope: Scope{Sources: []ScopeSource{
			{Namespace: "prod", Kind: SourcePod, Name: "web-1", UID: "uid-web-1"},
			{Namespace: "prod", Kind: SourcePod, Name: "web-2"},
		}},
		gone:    map[int]bool{0: true},
		deleted: map[int]string{},
	}

	f.noteDeleted(uidFrame(cluster.CollectionWatchFrameDeleted, "web-1", "uid-web-1"), true)
	f.noteDeleted(uidFrame(cluster.CollectionWatchFrameDeleted, "web-2", "uid-web-2"), true)

	assert.Equal(t, map[int]string{1: "uid-web-2"}, f.deleted)
}

// A view of several pods ends once every one of them is deleted, naming them.
func TestATailOfPodsEndsWhenEveryPodIsDeleted(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())
	view := Scope{Sources: []ScopeSource{
		{Namespace: "prod", Kind: SourcePod, Name: "web-1"},
		{Namespace: "prod", Kind: SourcePod, Name: "web-2"},
	}}
	stream, _ := openTailOf(t, svc, f, view)

	f.store.Delete(t, web1())
	f.store.Delete(t, web2())
	f.pods <- podFrame(cluster.CollectionWatchFrameDeleted, "web-1")
	f.pods <- podFrame(cluster.CollectionWatchFrameDeleted, "web-2")

	assert.Equal(t, refusal.New(refusal.CodeFinished, "pods prod/web-1, prod/web-2 were deleted"), endedWith(t, stream))
}

// A pod the watch deletes and the mirror still holds, as a cache's clear and
// relist send it, is followed on.
func TestATailOfAPodOutlastsAResync(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	stream, _ := openTailOf(t, svc, f, podView("web-1"))

	f.pods <- uidFrame(cluster.CollectionWatchFrameDeleted, "web-1", "uid-web-1")
	f.pods <- uidFrame(cluster.CollectionWatchFrameAdded, "web-1", "uid-web-1")
	s.Add("prod/web-1/app", logstest.Stamped(time.Hour+time.Second, "still here"))

	assert.Equal(t, "still here", recvLine(t, stream, "web-1's line").Message)
}

// A crash-looping container, waiting to start again, keeps the tail open after
// its stream is refused, says nothing of the refusal, and is read once it runs.
func TestATailWaitsForAWaitingContainer(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Refuse["prod/crash/app"] = logstest.Denial{Code: http.StatusBadRequest, Message: "container is waiting to start"}
	f := newMirror(t, append(webObjects(), waiting(pod("crash", "uid-crash", "node-a", nil, container{name: "app", restarted: true})))...)
	svc, _ := serviceOver(t, f, s)
	stream, _ := openTailOf(t, svc, f, podView("crash"))
	require.Eventually(t, func() bool { return len(s.RequestsOf("prod/crash/app")) >= 1 }, testutil.Timeout, time.Millisecond, "crash asked")
	// A negative assertion, so a bounded window: the tail would end or send the
	// notice at once, and a hundred retries is far past it.
	testutil.NoRecv(t, stream.Frames, 100*svc.retry, "a frame for the refusal")

	s.SetRefusal("prod/crash/app", nil)
	f.store.Apply(t, pod("crash", "uid-crash", "node-a", nil, container{name: "app", restarted: true}))
	f.pods <- podFrame(cluster.CollectionWatchFrameModified, "crash")
	s.Add("prod/crash/app", logstest.Stamped(time.Hour+time.Second, "started"))

	assert.Equal(t, "started", recvLine(t, stream, "crash's line").Message)
}

// An init container that finishes while the main one has yet to start does not
// end the tail of their pod: the main container has no log yet, but will.
func TestAFinishedInitContainerLeavesItsPodFollowed(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	boot := func() map[string]any { return pod("boot", "uid-boot", "node-a", nil, container{name: "app"}) }
	f := newMirror(t, append(webObjects(), withInit(waiting(boot()), "init"))...)
	svc, _ := serviceOver(t, f, s)
	stream, _ := openTailOf(t, svc, f, Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourcePod, Name: "boot", AllContainers: true}}})
	require.Eventually(t, func() bool { return len(s.RequestsOf("prod/boot/init")) >= 1 }, testutil.Timeout, time.Millisecond, "init read to its end")
	// A negative assertion, so a bounded window: the tail would end on the init
	// container's end at once, and a hundred retries is far past it.
	testutil.NoRecv(t, stream.Frames, 100*svc.retry, "the tail to end")

	f.store.Apply(t, withInit(boot(), "init"))
	f.pods <- podFrame(cluster.CollectionWatchFrameModified, "boot")
	s.Add("prod/boot/app", logstest.Stamped(time.Hour+time.Second, "started"))

	assert.Equal(t, "started", recvLine(t, stream, "app's line").Message)
}

// A resolve reads one state of the mirror, whatever commits between its statements:
// a container that starts while the tail asks whether any is starting is still
// waiting to it, never a container that neither runs nor starts, which would end
// the tail.
func TestAResolveReadsOneStateOfTheMirror(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	boot := func() map[string]any { return pod("boot", "uid-boot", "node-a", nil, container{name: "app"}) }
	f := newMirror(t, append(webObjects(), withInit(waiting(boot()), "init"))...)
	svc, _ := serviceOver(t, f, s)
	// The finished init container is read once, by a fill that ends on its own. Held at
	// the gate, the fill's end, and the resolve it starts, wait for the hook.
	gate := make(chan struct{})
	p := &logstest.Pauser{Gate: gate}
	svc.backends = []namedBackend{{"kubelet", func(get kubelet.Getter) kubelet.Backend { return kubelet.New(p.On(get)) }}}
	stream, _ := openTailOf(t, svc, f, Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourcePod, Name: "boot", AllContainers: true}}})
	var started sync.Once
	read := testutil.NewProbe[struct{}](1)
	f.set(func() {
		f.beforeStatement = func(text string) {
			if strings.Contains(text, "coalesce(c.container_id, '') = ''") {
				started.Do(func() {
					f.store.Apply(t, withInit(boot(), "init"))
					// Armed here, since the fill checks its lines against the mirror
					// first: the resolve this statement is part of is the reading in
					// flight, so the first to return.
					f.set(func() { f.mirrorRead = read })
				})
			}
		}
	})

	close(gate)
	// Once that resolve has read the mirror, the tail either ends or waits on its
	// watches.
	read.Await(t, "the resolve after init's read")
	select {
	case f.pods <- podFrame(cluster.CollectionWatchFrameModified, "boot"):
	case frame := <-stream.Frames:
		t.Fatalf("the tail sent %+v while its pod was starting", frame)
	}
	s.Add("prod/boot/app", logstest.Stamped(time.Hour+time.Second, "started"))

	assert.Equal(t, "started", recvLine(t, stream, "app's line").Message)
}

// A mirror answer cut at its bounds ends the tail, since asking again would be
// cut the same way.
func TestATailEndsOnACutMirrorAnswer(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())
	stream, _ := openTail(t, svc, f)

	f.set(func() { f.moreOn = "FROM objects p" })
	f.pods <- podFrame(cluster.CollectionWatchFrameAdded, "web-3")

	assert.Equal(t, errCut, endedWith(t, stream))
}

// A mirror watch that ends clean, as a cache's clear ends it, is opened again after
// the retry, and the tail goes on with what its new snapshot shows.
func TestATailOutlastsACacheClear(t *testing.T) {
	t.Parallel()
	for _, watch := range []string{"pods", "nodes"} {
		t.Run(watch, func(t *testing.T) {
			s := newLogServer()
			f := webMirror(t)
			svc, _ := serviceOver(t, f, s)
			stream, _ := openTail(t, svc, f)

			pods := make(chan cluster.ClusterCachedDataObjectCollectionWatchFrame)
			var ended chan cluster.ClusterCachedDataObjectCollectionWatchFrame
			f.set(func() {
				ended = f.nodes
				if watch == "pods" {
					ended, f.pods = f.pods, pods
				} else {
					f.pods, f.nodes = pods, make(chan cluster.ClusterCachedDataObjectCollectionWatchFrame)
				}
			})
			f.store.Apply(t, web3())
			close(ended)
			pods <- bookmark

			s.Add("prod/web-3/app", logstest.Stamped(time.Hour+time.Second, "from web-3"))
			assert.Equal(t, "from web-3", recvLine(t, stream, "web-3's line").Message)
		})
	}
}

// A tail ends when a mirror watch fails, with the watch's reason.
func TestATailEndsWithAFailedWatch(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())
	f.podsErr = errors.New("watch failed")
	stream, _ := openTail(t, svc, f)
	close(f.pods)
	assert.EqualError(t, failsWith(t, stream), "watch failed")
}

// A tail ends when a workload kind's watch fails, with the watch's reason.
func TestATailEndsWithAFailedWorkloadWatch(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())
	f.workloadsErr = errors.New("watch failed")
	stream, _ := openTail(t, svc, f)
	close(f.workload("replicasets"))
	assert.EqualError(t, failsWith(t, stream), "watch failed")
}

// A deployment's pod that reaches the mirror before its replica set is followed
// once the replica set arrives, though no pod frame says so.
func TestATailWatchesTheWorkloadsBetweenASourceAndItsPods(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := newMirror(t, append([]map[string]any{workload("apps/v1", "Deployment", "web", "dep-web", nil), web1()}, webNodes()...)...)
	svc, _ := serviceOver(t, f, s)
	stream, _ := openTail(t, svc, f)
	replicaSets := f.workload("replicasets")
	closeSnapshot(t, f, replicaSets)

	f.store.Apply(t, workload("apps/v1", "ReplicaSet", "web-7d9f", "rs-web", controller("apps/v1", "Deployment", "web", "dep-web")))
	replicaSets <- cluster.ClusterCachedDataObjectCollectionWatchFrame{Type: cluster.CollectionWatchFrameAdded, Object: &cluster.ClusterCachedDataObject{
		APIVersion: "apps/v1", Kind: "ReplicaSet", Namespace: "prod", Name: "web-7d9f",
	}}

	s.Add("prod/web-1/app", logstest.Stamped(time.Hour+time.Second, "from web-1"))
	assert.Equal(t, "from web-1", recvLine(t, stream, "web-1's line").Message)
}

// A pod change the mirror cannot be read over leaves the tail as it is, while
// a mirror that fails ends it, and a cluster whose identity moved is one Kubetail no
// longer connects to.
func TestATailOnAMirrorThatChangesUnderIt(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	view := webScope
	view.Filters = []ScopeFilter{{Field: FilterZone, Values: []string{"eu-1a"}}}
	stream, _ := openTailOf(t, svc, f, view)

	// node-b goes first: the snapshot's resolve can land between the deletes, and
	// with node-a gone and node-b kept, web-1 would leave the view as filtered out.
	nodes := webNodes()
	f.store.Delete(t, nodes[1])
	f.store.Delete(t, nodes[0])
	f.pods <- podFrame(cluster.CollectionWatchFrameAdded, "web-3")
	s.Add("prod/web-1/app", logstest.Stamped(time.Hour, "still here"))
	assert.Equal(t, "still here", recvLine(t, stream, "web-1's line").Message)

	f = webMirror(t)
	svc, _ = serviceOver(t, f, newLogServer())
	stream, _ = openTail(t, svc, f)
	f.set(func() { f.queryErr = errors.New("db closed") })
	f.pods <- podFrame(cluster.CollectionWatchFrameAdded, "web-3")
	assert.EqualError(t, failsWith(t, stream), "db closed")

	f = webMirror(t)
	svc, _ = serviceOver(t, f, newLogServer())
	stream, _ = openTail(t, svc, f)
	f.set(func() {
		moved := *f.active.Cache
		moved.Spec.ServerUID = "uid-2"
		f.active.Cache = &moved
	})
	f.pods <- podFrame(cluster.CollectionWatchFrameAdded, "web-3")
	assert.Equal(t, kubelet.ErrRevoked, endedWith(t, stream))
}

// A frame with no object moves nothing: the tail resolves the view again only
// for a pod.
func TestAFrameWithNoObjectIsIgnored(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	stream, _ := openTail(t, svc, f)

	f.pods <- cluster.ClusterCachedDataObjectCollectionWatchFrame{Type: cluster.CollectionWatchFrameModified}
	f.store.Apply(t, web3())
	f.pods <- podFrame(cluster.CollectionWatchFrameAdded, "web-3")

	s.Add("prod/web-3/app", logstest.Stamped(time.Hour+time.Second, "from web-3"))
	assert.Equal(t, "from web-3", recvLine(t, stream, "web-3's line").Message)
}

// A tail cancelled by its context ends clean.
func TestACancelledTailEndsClean(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())
	stream, cancel := openTail(t, svc, f)

	cancel()

	assert.NoError(t, failsWith(t, stream))
}

// A tail whose context ends as it opens ends clean too, though the call it was
// in failed on the cancel.
func TestATailCancelledAsItOpensEndsClean(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	f.acquireErr = fmt.Errorf("acquire: %w", context.Canceled)
	f.onAcquire = cancel

	stream := startTail(t, ctx, svc, TailRequest{Scope: webScope})

	assert.NoError(t, failsWith(t, stream))
}

func TestPreviousLogFillPropagatesCredentialFailure(t *testing.T) {
	t.Parallel()
	f, rd := tailReading(&instanceReader{st: stream{key: web1Key(), gen: generation{instance: "a"}, current: "b", last: "a"}, row: 1, looked: true, begun: true})
	rd.fill = &gapFill{rd: rd, ask: askPrevious}
	released := false
	err := f.filledGap(t.Context(), fillDone{
		fill:    rd.fill,
		out:     streamFill{err: &kubelet.StatusError{Code: http.StatusUnauthorized}},
		release: func() { released = true },
	})
	require.Error(t, err)
	assert.True(t, released)
	assert.Nil(t, rd.c.missingAfter)
}

// A previous-log read that fails is spent though the view let its stream go
// meanwhile: the stream is not read again when the view takes it back.
func TestPreviousLogFillThatFailsOutOfTheViewIsSpent(t *testing.T) {
	t.Parallel()
	f, rd := tailReading(&instanceReader{st: stream{key: web1Key(), gen: generation{uid: "uid", instance: "a"}, current: "b", last: "a"}, row: 1, looked: true, begun: true})
	f.wanted = nil
	rd.fill = &gapFill{rd: rd, ask: askPrevious}
	require.NoError(t, f.filledGap(t.Context(), fillDone{
		fill:    rd.fill,
		out:     streamFill{err: &kubelet.StatusError{Code: http.StatusServiceUnavailable}},
		release: func() {},
	}))
	assert.Equal(t, readerPastGaps, rd.state)
	assert.NotNil(t, rd.c.missingAfter)
}

// A fill whose reader's ask moved is thrown away: the walk after starts one with the
// request that serves the instance now.
func TestAFillWhoseAskMovedIsThrownAway(t *testing.T) {
	t.Parallel()
	f, rd := tailReading(&instanceReader{st: runningAs("a", "a", ""), row: 1})
	cancelled, released := false, false
	old := &gapFill{rd: rd, ask: askPlain, cancel: func() { cancelled = true }}
	rd.fill = old

	rd.see(runningAs("b", "b", "a"))
	next := &gapFill{rd: rd, ask: askPrevious}
	rd.fill = next

	require.NoError(t, f.filledGap(t.Context(), fillDone{fill: old, release: func() { released = true }}))
	assert.True(t, cancelled)
	assert.True(t, released)
	assert.Same(t, next, rd.fill)
}

// tailReading is a tail whose view holds one container, which rd alone reads.
func tailReading(rd *instanceReader) (*cursorTail, *instanceReader) {
	c := &containerTail{}
	c.add(rd)
	return &cursorTail{containers: map[podContainer]*containerTail{{rd.st.gen.uid, rd.st.key.ContainerName}: c}, wanted: []*containerTail{c}}, rd
}

// An old instance with more lines than one read brings is read on to its end.
func TestARestartDuringBackoffReadsALongPreviousLogWhole(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	svc.retry, svc.retryCap = time.Hour, time.Hour
	stream, _ := openTail(t, svc, f)
	const key, missed = "prod/web-1/app", MaxPageSize + 150
	s.Add(key, logstest.Stamped(time.Hour+time.Second, "before"))
	require.Equal(t, "before", recvLine(t, stream, "initial line").Message)
	dropWeb1IntoBackoff(t, svc, f, s)
	for i := range missed {
		s.Add(key, logstest.Stamped(time.Hour+2*time.Second+time.Duration(i)*time.Millisecond, strconv.Itoa(i)))
	}
	restartWeb1(t, f, s, logstest.Stamped(time.Hour+3*time.Second, "after"))
	sendPod(t, f, "web-1")
	for i := range missed {
		require.Equal(t, strconv.Itoa(i), recvLine(t, stream, "old instance's line").Message)
	}
	rec := recvLine(t, stream, "new instance")
	assert.Equal(t, "after", rec.Message)
	assert.Nil(t, rec.Gap)
	assert.Greater(t, len(s.RequestsOf(key+"/previous")), 1)
}

// A view that reads a container's previous log too reads on to the end of a restarted
// instance once: both sources lead to its one reader.
func TestARestartDuringBackoffIsRecoveredBesideAPreviousSource(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	svc.retry, svc.retryCap = time.Hour, time.Hour
	view := Scope{Sources: []ScopeSource{webScope.Sources[0], webScope.Sources[0]}}
	view.Sources[1].Previous = true
	stream, _ := openTailOf(t, svc, f, view)
	const key = "prod/web-1/app"
	s.Add(key, logstest.Stamped(time.Hour+time.Second, "before"))
	require.Equal(t, "before", recvLine(t, stream, "initial line").Message)
	dropWeb1IntoBackoff(t, svc, f, s)
	s.Add(key, logstest.Stamped(time.Hour+2*time.Second, "during backoff"))
	restartWeb1(t, f, s, logstest.Stamped(time.Hour+3*time.Second, "after"))
	sendPod(t, f, "web-1")
	recs := recvRecords(t, stream, 2)
	assert.Equal(t, []string{"during backoff", "after"}, messages(recs))
	assert.Nil(t, recs[0].Gap)
	assert.Nil(t, recs[1].Gap)
	s.Add(key, logstest.Stamped(time.Hour+4*time.Second, "next"))
	assert.Equal(t, "next", recvLine(t, stream, "the line after, nothing repeated before it").Message)
}

// dropWeb1IntoBackoff ends web-1's follow, which leaves its first instance's reader
// held for its backoff.
func dropWeb1IntoBackoff(t *testing.T, svc *Service, f *fakeService, s *logstest.Server) {
	t.Helper()
	endWeb1sTailer(t, svc, f, s, 0)
	s.Resume("prod/web-1/app")
}

// endWeb1sTailer ends web-1's follow and waits for the tail to let the tailer of
// its given instance go: the HTTP follow and the registry's entry can disappear before
// the tail handles the end.
func endWeb1sTailer(t *testing.T, svc *Service, f *fakeService, s *logstest.Server, instance int) {
	t.Helper()
	row := rowID(t, svc, f, "web-1", "app", instance)
	svc.tailsMu.Lock()
	r := svc.tails[f.active.Cache.ID]
	svc.tailsMu.Unlock()
	require.NotNil(t, r)
	r.mu.Lock()
	old := r.tailers[row]
	r.mu.Unlock()
	require.NotNil(t, old)
	s.End("prod/web-1/app")
	awaitClosed(t, s, "prod/web-1/app")
	require.Eventually(t, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return old.refs == 0
	}, testutil.Timeout, time.Millisecond, "the tail to let the old tailer go")
}

func TestRestartDuringBackoff(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"previous", "rotated", "unavailable", "clock set back", "second restart", "unauthorized", "cache failure"} {
		t.Run(scenario, func(t *testing.T) {
			s := newLogServer()
			f := webMirror(t)
			dir := t.TempDir()
			svc, _ := serviceIn(t, f, s, dir, testRetention)
			svc.retry, svc.retryCap = time.Hour, time.Hour
			stream, _ := openTail(t, svc, f)
			const key = "prod/web-1/app"
			s.Add(key, logstest.Stamped(time.Hour+time.Second, "before"))
			first := recvLine(t, stream, "initial line")
			require.Equal(t, "before", first.Message)
			dropWeb1IntoBackoff(t, svc, f, s)
			s.Add(key, logstest.Stamped(time.Hour+2*time.Second, "during backoff"))
			switch scenario {
			case "unavailable", "clock set back", "unauthorized":
				denial := logstest.Denial{Code: http.StatusNotFound, Message: "gone"}
				if scenario == "unauthorized" {
					denial = logstest.Denial{Code: http.StatusUnauthorized, Message: "unauthorized"}
				}
				s.Mu.Lock()
				s.Refuse[key+"/previous"] = denial
				s.Mu.Unlock()
			case "cache failure":
				breakFile(t, dir, f, `DROP TABLE chunks`)
			}
			after := time.Hour + 3*time.Second
			if scenario == "clock set back" {
				after = time.Hour + 500*time.Millisecond
			}
			restartWeb1(t, f, s, logstest.Stamped(after, "after"))
			if scenario == "rotated" {
				s.Mu.Lock()
				s.Logs[key+"/previous"] = nil
				s.Mu.Unlock()
			}
			if scenario == "second restart" {
				f.store.Apply(t, web1At(2))
				// The previous log is the middle instance's now, which wrote nothing.
				s.Mu.Lock()
				s.Logs[key+"/previous"] = nil
				s.Mu.Unlock()
			}
			sendPod(t, f, "web-1")
			switch scenario {
			case "cache failure":
				assert.ErrorContains(t, failsWith(t, stream), "no such table: chunks")
				return
			case "unauthorized":
				assert.Equal(t, refusal.CodeUnauthorized, endedWith(t, stream).Code)
				return
			case "previous":
				rec := recvLine(t, stream, "last old line")
				require.Equal(t, "during backoff", rec.Message)
				assert.Equal(t, containerID("uid-web-1", "app", 0), rec.ContainerID)
				assert.True(t, rec.Stream.Previous)
			case "unavailable", "clock set back":
				assert.Equal(t, refusal.CodeStreamSkipped, recvNotice(t, stream, "the previous log named").Code)
			}
			rec := recvLine(t, stream, "new instance")
			assert.Equal(t, "after", rec.Message)
			if scenario != "second restart" {
				assert.Len(t, s.RequestsOf(key+"/previous"), 1, "a read that brought nothing is not made again")
			}
			switch scenario {
			case "previous":
				assert.Nil(t, rec.Gap)
			case "clock set back":
				require.NotNil(t, rec.Gap)
				assert.Equal(t, rec.Timestamp, rec.Gap.After)
				assert.Equal(t, rec.Timestamp, rec.Gap.Before)
			default:
				require.NotNil(t, rec.Gap)
				assert.Equal(t, first.Timestamp, rec.Gap.After)
				assert.Equal(t, rec.Timestamp, rec.Gap.Before)
			}
		})
	}
}

// An empty previous log of an instance the tail read no line of is no hole: nothing
// shows the instance wrote one.
func TestAnEmptyPreviousLogOfAnUnreadInstanceIsNoGap(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	svc.retry, svc.retryCap = time.Hour, time.Hour
	stream, _ := openTail(t, svc, f)
	const key = "prod/web-1/app"
	require.Eventually(t, func() bool { return s.FollowsOpened(key) > 0 }, testutil.Timeout, time.Millisecond, "the first instance's tailer")
	dropWeb1IntoBackoff(t, svc, f, s)
	restartWeb1(t, f, s, logstest.Stamped(time.Hour+3*time.Second, "after"))
	sendPod(t, f, "web-1")

	rec := recvLine(t, stream, "new instance")

	assert.Equal(t, "after", rec.Message)
	assert.Nil(t, rec.Gap)
	assert.Len(t, s.RequestsOf(key+"/previous"), 1)
}

// A previous log that rotated up to a chunk the file holds leaves the hole before that
// chunk alone, though the grep passes none of the chunk's lines.
func TestAPreviousLogRotatedUpToAChunkIsAGapBeforeIt(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	svc.retry, svc.retryCap = time.Hour, time.Hour
	view := webScope
	view.Grep = "match"
	stream, _ := openTailOf(t, svc, f, view)
	const key = "prod/web-1/app"
	s.Add(key, logstest.Stamped(time.Hour+time.Second, "match before"))
	first := recvLine(t, stream, "initial line")
	dropWeb1IntoBackoff(t, svc, f, s)
	chunk := time.Hour + 3*time.Second
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: fileLines(chunk)})
	restartWeb1(t, f, s, logstest.Stamped(time.Hour+5*time.Second, "match after"))
	s.Mu.Lock()
	s.Logs[key+"/previous"] = []string{logstest.Stamped(chunk, strconv.Itoa(int(chunk/time.Second)))}
	s.Mu.Unlock()
	sendPod(t, f, "web-1")

	rec := recvLine(t, stream, "new instance")

	assert.Equal(t, "match after", rec.Message)
	require.NotNil(t, rec.Gap)
	assert.Equal(t, first.Timestamp, rec.Gap.After)
	assert.Equal(t, at(chunk), rec.Gap.Before)
}

// A container that restarts is tailed again as its new instance once the old
// instance's stream ends, whether the restart reaches the mirror before that end or
// after it, and the new instance's lines go out under its own id. The old instance's
// tailer runs on meanwhile, and a line it writes reaches the tail at once.
func TestARestartedContainerIsTailedAgain(t *testing.T) {
	t.Parallel()
	for name, frameFirst := range map[string]bool{"frame first": true, "end first": false} {
		t.Run(name, func(t *testing.T) {
			s := newLogServer()
			f := webMirror(t)
			svc, _ := serviceOver(t, f, s)
			stream, _ := openTail(t, svc, f)
			s.Add("prod/web-1/app", logstest.Stamped(time.Hour+time.Second, "before"))
			recvLine(t, stream, "web-1's line")

			restarted := func() {
				restartWeb1(t, f, s, logstest.Stamped(time.Hour+500*time.Millisecond, "new"))
				f.pods <- podFrame(cluster.CollectionWatchFrameModified, "web-1")
			}
			if frameFirst {
				read := testutil.NewProbe[cluster.ClusterCacheHealth](8)
				f.set(func() { f.healthRead = read })
				restarted()
				read.Await(t, "the tail to resolve the view again")
				// The old read is past one line, so the line added lands in front of it.
				s.Add("prod/web-1/app", logstest.Stamped(time.Hour+1500*time.Millisecond, "meanwhile"))
				rec := recvLine(t, stream, "the old instance's line")
				assert.Equal(t, "meanwhile", rec.Message)
				assert.Equal(t, containerID("uid-web-1", "app", 0), rec.ContainerID)
				s.End("prod/web-1/app")
				awaitClosed(t, s, "prod/web-1/app")
			} else {
				s.End("prod/web-1/app")
				awaitClosed(t, s, "prod/web-1/app")
				restarted()
			}
			// The server ends every read of web-1 until the tail reads the new
			// instance alone: one of the old instance opened meanwhile would read the
			// new one's log.
			old, current := rowID(t, svc, f, "web-1", "app", 0), rowID(t, svc, f, "web-1", "app", 1)
			require.Eventually(t, func() bool {
				// The new instance's log holds the lines added since the restart too, which
				// the tail sends under its id meanwhile and must not wait on.
				select {
				case <-stream.Frames:
				default:
				}
				return tailStart(svc, f.active.Cache.ID, old) == nil && tailStart(svc, f.active.Cache.ID, current) != nil
			}, testutil.Timeout, time.Millisecond, "the new instance tailed alone")
			s.Resume("prod/web-1/app")

			s.Add("prod/web-1/app", logstest.Stamped(time.Hour+2*time.Second, "after"))
			rec := recvLine(t, stream, "the new instance's line")
			for rec.Message != "after" {
				rec = recvLine(t, stream, "the new instance's line")
			}
			assert.Equal(t, containerID("uid-web-1", "app", 1), rec.ContainerID)
		})
	}
}

// A container that has finished is read to its end once, and not again when its pod
// changes for another reason.
func TestAFinishedContainerIsNotReadAgain(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	web1Reads := testutil.NewProbe[string](4)
	s.OnRequest = func(n int) {
		s.Mu.Lock()
		key := s.Keys[n]
		s.Mu.Unlock()
		if key == "prod/web-1/app" {
			web1Reads.Fire(key)
		}
	}
	f := newMirror(t, append(webObjects(), finished(web1()))...)
	svc, _ := serviceOver(t, f, s)
	stream, _ := openTail(t, svc, f)
	web1Reads.Await(t, "web-1 read to its end")

	f.pods <- podFrame(cluster.CollectionWatchFrameModified, "web-1")
	s.Add("prod/web-2/app", logstest.Stamped(time.Hour+time.Second, "from web-2"))

	assert.Equal(t, "from web-2", recvLine(t, stream, "web-2's line").Message)
	// A negative assertion, so a bounded window: a read would follow the pod frame's
	// resolve at once, and a hundred retries is far past a local request's round trip.
	testutil.NoRecv(t, web1Reads.Chan(), 100*svc.retry, "a read of web-1 again")
}

// A pod whose node's labels move keeps its tailer, and its next line carries the
// new labels.
func TestATailKeepsItsPlaceWhenANodesLabelsMove(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	stream, _ := openTail(t, svc, f)
	closeSnapshot(t, f, f.nodes)
	s.Add("prod/web-1/app", logstest.Stamped(time.Hour+time.Second, "before"))
	recvLine(t, stream, "web-1's line")

	moved := node("node-a", "eu", "eu-1c", "linux", "amd64")
	f.store.Apply(t, moved)
	f.nodes <- nodeFrame(cluster.CollectionWatchFrameModified, moved)

	// The node frame and a line's commit ping race into the tail's select, so a
	// line may still carry the old zone; keep writing until one carries the new.
	deadline := time.Now().Add(testutil.Timeout)
	for i := 2; ; i++ {
		s.Add("prod/web-1/app", logstest.Stamped(time.Hour+time.Duration(i)*time.Second, "after"))
		if recvLine(t, stream, "web-1's next line").Place.Zone == "eu-1c" {
			break
		}
		require.True(t, time.Now().Before(deadline), "a line carrying the new zone")
	}
	assert.Equal(t, 1, s.FollowsOpened("prod/web-1/app"))
}

// A node that leaves the zone a view filters on ends its pod's stream, and one
// that enters it opens one, with no pod frame between.
func TestATailTracksItsNodesLabels(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	view := webScope
	view.Filters = []ScopeFilter{{Field: FilterZone, Values: []string{"eu-1a"}}}
	stream, _ := openTailOf(t, svc, f, view)
	for _, n := range webNodes() {
		f.nodes <- nodeFrame(cluster.CollectionWatchFrameAdded, n)
	}
	closeSnapshot(t, f, f.nodes)
	s.Add("prod/web-1/app", logstest.Stamped(time.Hour+time.Second, "from web-1"))
	recvLine(t, stream, "web-1's line")

	a, b := node("node-a", "eu", "eu-1c", "linux", "amd64"), node("node-b", "eu", "eu-1a", "linux", "arm64")
	f.store.Apply(t, a)
	f.store.Apply(t, b)
	f.nodes <- nodeFrame(cluster.CollectionWatchFrameModified, a)
	f.nodes <- nodeFrame(cluster.CollectionWatchFrameModified, b)

	awaitClosed(t, s, "prod/web-1/app")
	s.Add("prod/web-2/app", logstest.Stamped(time.Hour+2*time.Second, "from web-2"))
	rec := recvLine(t, stream, "web-2's line")
	assert.Equal(t, "from web-2", rec.Message)
	assert.Equal(t, "eu-1a", rec.Place.Zone)
}

// Under a filter on a label, the nodes watch resolves the view again when its
// snapshot closes, and past it for a node that came, went, moved a label a line
// carries, or whose body did not load; a node whose other fields moved resolves
// nothing.
func TestANodeFrameMovesTheViewOnlyForItsLabels(t *testing.T) {
	t.Parallel()
	a := node("node-a", "eu", "eu-1a", "linux", "amd64")
	unloaded := nodeFrame(cluster.CollectionWatchFrameModified, a)
	unloaded.Object.RawJSON = ""
	unlabelled := nodeFrame(cluster.CollectionWatchFrameModified, a)
	unlabelled.Object.UID = "another field"
	for name, tc := range map[string]struct {
		frame cluster.ClusterCachedDataObjectCollectionWatchFrame
		moves bool
	}{
		"its snapshot closing": {bookmark, true},
		"the same labels":      {unlabelled, false},
		"a label moved":        {nodeFrame(cluster.CollectionWatchFrameModified, node("node-a", "eu", "eu-1a", "linux", "arm64")), true},
		"a new node":           {nodeFrame(cluster.CollectionWatchFrameAdded, node("node-b", "eu", "eu-1b", "linux", "amd64")), true},
		"a node gone":          {nodeFrame(cluster.CollectionWatchFrameDeleted, a), true},
		"a body not loaded":    {unloaded, true},
		"no object":            {cluster.ClusterCachedDataObjectCollectionWatchFrame{Type: cluster.CollectionWatchFrameModified}, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := &cursorTail{nodes: map[string]logline.Place{}, scope: Scope{Filters: []ScopeFilter{{Field: FilterZone, Values: []string{"eu-1a"}}}}}
			done := make(chan cluster.ClusterCachedDataObjectCollectionWatchFrame)
			close(done)
			f.nodesMoved(nodeFrame(cluster.CollectionWatchFrameAdded, a), done)
			if tc.frame.Type != cluster.CollectionWatchFrameBookmark {
				require.True(t, f.nodesMoved(bookmark, done))
			}

			assert.Equal(t, tc.moves, f.nodesMoved(tc.frame, done))
		})
	}
}

// With no filter on a label, only a node a stream runs on can move the view: a
// frame for any other is not read.
func TestANodeNoStreamRunsOnIsNotRead(t *testing.T) {
	t.Parallel()
	a, b := node("node-a", "eu", "eu-1a", "linux", "amd64"), node("node-b", "eu", "eu-1b", "linux", "arm64")
	key := logline.StreamKey{PodName: "web-1", ContainerName: "app"}
	f, _ := tailReading(&instanceReader{st: stream{key: key, place: logline.Place{NodeName: "node-a"}}, h: &handle{}})
	f.nodes, f.nodesSynced = map[string]logline.Place{}, true
	done := make(chan cluster.ClusterCachedDataObjectCollectionWatchFrame)
	close(done)

	assert.False(t, f.nodesMoved(nodeFrame(cluster.CollectionWatchFrameAdded, b), done))
	assert.NotContains(t, f.nodes, "node-b")
	assert.True(t, f.nodesMoved(nodeFrame(cluster.CollectionWatchFrameAdded, a), done))
	b = node("node-b", "eu", "eu-1c", "linux", "arm64")
	assert.False(t, f.nodesMoved(nodeFrame(cluster.CollectionWatchFrameModified, b), done))
}

// A pod that joins while the mirror is syncing is followed once it is ready
// again, with no frame after.
func TestATailAsksASyncingMirrorAgain(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	stream, _ := openTail(t, svc, f)

	read := testutil.NewProbe[cluster.ClusterCacheHealth](8)
	f.set(func() { f.health, f.healthRead = cluster.ClusterCacheHealth{Reason: "Connecting"}, read })
	f.store.Apply(t, web3())
	f.pods <- podFrame(cluster.CollectionWatchFrameAdded, "web-3")
	read.Await(t, "the tail to read the syncing cache")
	f.set(func() { f.health = cluster.ClusterCacheHealth{Reason: "Watching"} })

	s.Add("prod/web-3/app", logstest.Stamped(time.Hour+time.Second, "from web-3"))
	assert.Equal(t, "from web-3", recvLine(t, stream, "web-3's line").Message)
}

// A pod that leaves the view and comes back is read again, past the last line its
// stream sent.
func TestATailReopensAPodThatCameBack(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	stream, _ := openTail(t, svc, f)
	s.Add("prod/web-1/app", logstest.Stamped(time.Hour+time.Second, "before"))
	recvLine(t, stream, "web-1's first line")

	f.store.Delete(t, web1())
	f.pods <- podFrame(cluster.CollectionWatchFrameDeleted, "web-1")
	awaitClosed(t, s, "prod/web-1/app")
	f.store.Apply(t, web1())
	f.pods <- podFrame(cluster.CollectionWatchFrameAdded, "web-1")

	awaitReadAgain(t, s, "prod/web-1/app", "2026-10-08T11:00:01Z")
}

// A pod that joins a tail opened after a cursor is read from the cursor, like
// the pods it opened with, not from the moment the tail began.
func TestATailAfterACursorReadsANewPodFromIt(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	openEarly(svc)
	_, err := svc.TailFromCursor(t.Context(), "7", TailRequest{Scope: webScope, Since: moment(30 * time.Minute)})
	require.NoError(t, err)
	closeSnapshot(t, f, f.pods)

	f.store.Apply(t, web3())
	f.pods <- podFrame(cluster.CollectionWatchFrameAdded, "web-3")

	require.Eventually(t, func() bool { return len(s.Requests()) == 3 }, testutil.Timeout, time.Millisecond, "web-3's read")
	for _, q := range s.Requests() {
		assert.Equal(t, "2026-10-08T10:30:00Z", q.Get("sinceTime"))
	}
}

// A stream the server failed is opened again after the retry, and the tail
// goes on; one the server refused for the log's sake is not.
func TestATailReopensADroppedStream(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Refuse["prod/web-1/app"] = logstest.Denial{Code: http.StatusInternalServerError, Message: "kubelet restarting"}
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	stream, _ := openTail(t, svc, f)
	require.Eventually(t, func() bool { return len(s.RequestsOf("prod/web-1/app")) >= 2 }, testutil.Timeout, time.Millisecond, "web-1 asked again")

	s.SetRefusal("prod/web-1/app", nil)
	require.Eventually(t, func() bool { return s.FollowsOpened("prod/web-1/app") == 1 }, testutil.Timeout, time.Millisecond, "web-1 open")
	s.Add("prod/web-1/app", logstest.Stamped(time.Hour+time.Second, "back"))

	recvNotice(t, stream, "the failure")
	assert.Equal(t, "back", recvLine(t, stream, "web-1's line").Message)
}

// resolvedTail is a tail of scope that has read nothing yet, and what scope resolves
// to, filed.
func resolvedTail(t *testing.T, ctx context.Context, svc *Service, fake *fakeService, scope Scope) (*cursorTail, target, []logstore.Stream) {
	t.Helper()
	c, err := kubelet.Acquire(ctx, fake, "7", "uid-1")
	require.NoError(t, err)
	tg, err := resolve(ctx, svc.clusters, "7", "", scope, true)
	require.NoError(t, err)
	f := &cursorTail{
		s: svc, id: "7", scope: scope, start: startAt(t, scope, time.Hour), claim: c, file: fileOf(t, svc, fake), tails: svc.registryFor("7", tg),
		target: target{serverUID: "uid-1"}, out: make(chan TailFrame, 16), containers: map[podContainer]*containerTail{},
		nodes: map[string]logline.Place{}, deleted: map[int]string{}, podUIDs: map[int]string{}, gone: map[int]bool{}, listed: map[string]bool{},
		dueHub: mpsc.New[*wait](0, mpsc.WithKeepOpen()), endedHub: mpsc.New[*handle](0, mpsc.WithKeepOpen()),
	}
	rows, err := fileStreams(ctx, f.file, tg.streams)
	require.NoError(t, err)
	return f, tg, rows
}

// A stream whose tailer dropped is held for its backoff: a reconcile leaves it
// untailed, and keeps the tail open while it is the view's only stream, then
// tails it once the hold is over.
func TestAHeldStreamWaitsOutItsBackoff(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	svc, fake := serviceOver(t, webMirror(t), s)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f, tg, rows := resolvedTail(t, ctx, svc, fake, web1Scope)
	// Held as a dropped stream is: at the row and instance the view wants.
	c1 := &containerTail{}
	rd := &instanceReader{st: tg.streams[0], row: rows[0].ID}
	c1.add(rd)
	f.containers[podContainer{"uid-web-1", "app"}] = c1
	rd.hold = &wait{rd: rd}
	t.Cleanup(rd.detach)

	require.NoError(t, f.reconcile(ctx))
	assert.Nil(t, rd.h)

	rd.hold = nil
	require.NoError(t, f.reconcile(ctx))
	assert.NotNil(t, rd.h)
}

// A stream let go while it filled takes nothing of its fill to the view: not its
// lines, nor a notice of its failure. Only the cluster refusing the user's
// credentials still ends the tail.
func TestADroppedStreamsFillReachesNothing(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		out   streamFill
		fatal bool
	}{
		"its lines":          {out: streamFill{fromKey: true}},
		"a refusal":          {out: streamFill{err: &kubelet.StatusError{Code: http.StatusForbidden}}},
		"the user's refusal": {out: streamFill{err: &kubelet.StatusError{Code: http.StatusUnauthorized}}, fatal: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, finished := tailReading(&instanceReader{st: stream{key: web1Key(), gen: generation{state: stateTerminated}}, row: 1, asked: true})
			f.out = make(chan TailFrame, 1)
			finished.fill = &gapFill{rd: finished}

			require.NoError(t, f.dropReaders())

			assert.Empty(t, f.wanted)
			released := false
			err := f.filledGap(t.Context(), fillDone{fill: finished.fill, out: c.out, release: func() { released = true }})
			assert.Equal(t, c.fatal, err != nil, "%v", err)
			assert.True(t, released, "the fill's hold let go")
			assert.Nil(t, finished.release, "no walk took the fill's lines")
			assert.Empty(t, f.out, "no notice")
		})
	}
}

// A pause that finds a tailer ended by the cluster refusing the user's credentials
// ends the tail, though letting the tailer go unhooks its end from the loop.
func TestAPauseKeepsATailersFatalEnd(t *testing.T) {
	t.Parallel()
	done := make(chan struct{})
	close(done)
	h := &handle{t: &tailer{done: done, err: kubelet.ErrRevoked}}
	f, _ := tailReading(&instanceReader{st: stream{key: web1Key()}, h: h})

	assert.ErrorIs(t, f.dropReaders(), kubelet.ErrRevoked)
}

// A watch's end drops what its snapshots said: its replacement lists the mirror
// anew, so a workload missing then is gone only once that one says so.
func TestAWatchsEndDropsItsSnapshots(t *testing.T) {
	t.Parallel()
	ended := cluster.NewStream(t.Context(), func(context.Context, chan<- cluster.ClusterCachedDataObjectCollectionWatchFrame) error { return nil })
	// Drained, so its Err is its end's.
	for range ended.Frames {
	}
	f := &cursorTail{
		s: &Service{retry: time.Hour}, w: &watches{stop: func() {}}, nodes: map[string]logline.Place{},
		snapshot: true, listed: map[string]bool{"deployments": true},
	}

	require.NoError(t, f.watchEnded(ended))

	assert.False(t, f.snapshot)
	assert.Empty(t, f.listed)
}

// A dropped stream waits the retry, doubled for each drop in a row up to the cap;
// a stream that ran for the cap, or a line sent from it, starts the count again.
func TestADroppingStreamBacksOff(t *testing.T) {
	t.Parallel()
	f := &cursorTail{s: &Service{retry: time.Second, retryCap: time.Minute}, out: make(chan TailFrame, 2)}
	rd := &instanceReader{}

	var waits []time.Duration
	for range 8 {
		waits = append(waits, f.backoff(rd, 0))
	}
	assert.Equal(t, []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 32 * time.Second, time.Minute, time.Minute}, waits)
	assert.Equal(t, time.Second, f.backoff(rd, time.Minute))

	f.batch = []walkedLine{{rd: rd}}
	require.True(t, f.flush(t.Context()))
	assert.Zero(t, rd.drops)
}

// A tail whose view grows past what Kubetail reads at once ends, saying so.
func TestATailEndsWhenItsViewGrowsTooLarge(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())
	stream, _ := openTail(t, svc, f)

	addPods(t, f, 99)
	f.pods <- podFrame(cluster.CollectionWatchFrameAdded, "many-0")

	assert.Equal(t, ErrTooMany, endedWith(t, stream))
}

// Every refusal ends a tail with its words, bare or inside the refusals that
// carry one.
func TestAsRefusalReadsEveryRefusal(t *testing.T) {
	t.Parallel()
	for _, err := range []error{
		ErrSyncing,
		refusal.Unmirrored{Refusal: ErrSyncing, Source: 1},
		refusal.NoNodes{Refusal: ErrSyncing},
		fmt.Errorf("wrapped: %w", ErrSyncing),
	} {
		r, ok := refusal.As(err)
		assert.True(t, ok, err)
		assert.Equal(t, ErrSyncing, r)
	}
	_, ok := refusal.As(errors.New("db closed"))
	assert.False(t, ok)
}

// A pod frame resolves the view at once with no settle; with one, the first frame
// arms one wait that the frames after it share, and a resolve clears it.
func TestAPodFrameSettles(t *testing.T) {
	t.Parallel()
	f := &cursorTail{s: &Service{}}
	assert.True(t, f.settle())

	f.s.settle = time.Hour
	assert.False(t, f.settle())
	armed := f.settled
	require.NotNil(t, armed)
	assert.False(t, f.settle())
	assert.Equal(t, armed, f.settled)
}

// A pod frame under a settle is followed once the settle has passed.
func TestATailResolvesOnceThePodFramesSettle(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	svc.settle = time.Millisecond
	stream, _ := openTail(t, svc, f)

	f.store.Apply(t, web3())
	f.pods <- podFrame(cluster.CollectionWatchFrameAdded, "web-3")
	s.Add("prod/web-3/app", logstest.Stamped(time.Hour+time.Second, "from web-3"))

	assert.Equal(t, "from web-3", recvLine(t, stream, "web-3's line").Message)
}

// tailWeb1 opens q, a tail of web-1's default container from its start.
// Its pods watch's snapshot stays open: the tail walks the file before it reads the
// watch, and a walk with lines to send waits on the test.
func tailWeb1(t *testing.T, svc *Service, q TailRequest) (*cluster.Stream[TailFrame], context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	q.Scope = podView("web-1")
	stream := startTail(t, ctx, svc, q)
	return stream, cancel
}

// recvLines waits for stream's next n lines and answers their messages.
func recvLines(t *testing.T, stream *cluster.Stream[TailFrame], n int) []string {
	t.Helper()
	return messages(recvRecords(t, stream, n))
}

// A tail's lines come from the file, on the ping of the commit that wrote them, and
// a tail of a stream whose tailer has written nothing yet asks the kubelet for
// nothing but the tail.
func TestATailReadsItsTailersCommits(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	stream, _ := tailWeb1(t, svc, TailRequest{})

	s.Add("prod/web-1/app", logstest.Stamped(time.Hour+time.Second, "first"))

	assert.Equal(t, "first", recvLine(t, stream, "the first commit's line").Message)
	assert.Zero(t, fills(s, "prod/web-1/app"))
}

// A tail reopened from its first's start, with the last line it got as Seen,
// sends every line written past it and none before it: inside the grace from the
// file the tailer kept writing, and after it over a fresh tailer.
func TestAReopenWithSeenMissesNothing(t *testing.T) {
	t.Parallel()
	for name, grace := range map[string]time.Duration{"inside the grace": time.Hour, "after it": 0} {
		t.Run(name, func(t *testing.T) {
			s := newLogServer()
			f := webMirror(t)
			svc, _ := serviceOver(t, f, s)
			svc.grace = grace
			first, cancel := tailWeb1(t, svc, TailRequest{Since: moment(time.Hour)})
			s.Add("prod/web-1/app", logstest.Stamped(time.Hour+time.Second, "a"))
			a := recvLine(t, first, "a")
			cancel()
			if grace == 0 {
				awaitClosed(t, s, "prod/web-1/app")
			}

			s.Add("prod/web-1/app", logstest.Stamped(time.Hour+2*time.Second, "b"), logstest.Stamped(time.Hour+3*time.Second, "c"))
			second, _ := tailWeb1(t, svc, TailRequest{Since: moment(time.Hour), Seen: []string{a.Cursor()}})

			assert.Equal(t, []string{"b", "c"}, recvLines(t, second, 2))
			if grace > 0 {
				assert.Equal(t, 1, s.FollowsOpened("prod/web-1/app"), "the tailer read on")
			}
		})
	}
}

// A line a page writes below a tail's watermark is never sent.
func TestABackfillBelowTheWatermarkIsNotSent(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	stream, _ := tailWeb1(t, svc, TailRequest{})

	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: fileLines(time.Second)})
	s.Add("prod/web-1/app", logstest.Stamped(time.Hour+time.Second, "tailed"))

	assert.Equal(t, "tailed", recvLine(t, stream, "the tailer's line").Message)
}

// liveGap is a tail of web-1, and its cancel, from 10:00 over a file holding web-1's line at 10:30,
// which its tailer resumes from, the kubelet holding lines between: a live gap past
// the watermark. atBeginning marks the line the kubelet's oldest, which loses the gap.
func liveGap(t *testing.T, s *logstest.Server, atBeginning bool, between ...string) (*Service, *fakeService, *cluster.Stream[TailFrame], context.CancelFunc) {
	t.Helper()
	s.Add("prod/web-1/app", between...)
	s.Add("prod/web-1/app", logstest.Stamped(30*time.Minute, "1800"))
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	openEarly(svc)
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: fileLines(30 * time.Minute), AtBeginning: atBeginning})
	stream, cancel := tailWeb1(t, svc, TailRequest{Since: moment(0)})
	return svc, f, stream, cancel
}

// A tail that meets a live gap fills it and sends its lines before the tailer's
// past it.
func TestATailFillsALiveGapBeforeItGoesOn(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	_, _, stream, _ := liveGap(t, s, false, logstest.Stamped(10*time.Minute, "in the gap"))

	s.Add("prod/web-1/app", logstest.Stamped(40*time.Minute, "tailed"))

	assert.Equal(t, []string{"in the gap", "1800", "tailed"}, recvLines(t, stream, 3))
	assert.Equal(t, 1, fills(s, "prod/web-1/app"))
}

// holdFill holds key's first gap fill open on s until release is closed: asked
// fires once the fill has asked. Set it before any request.
func holdFill(t *testing.T, s *logstest.Server, key string) (asked *testutil.Signal, release chan struct{}) {
	asked, release = testutil.NewSignal(), make(chan struct{})
	var held atomic.Bool
	s.OnRequest = func(n int) {
		s.Mu.Lock()
		k, q := s.Keys[n], s.Queries[n]
		s.Mu.Unlock()
		if k != key || q.Get("follow") == "true" || !held.CompareAndSwap(false, true) {
			return
		}
		asked.Fire()
		select {
		case <-release:
		case <-t.Context().Done():
		}
	}
	return asked, release
}

// A gap fill held open holds up no other stream: the view's other container's lines
// arrive while it waits, and the gap's lines come once the fill ends.
func TestASlowFillHoldsUpNoOtherStream(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", logstest.Stamped(10*time.Minute, "in the gap"), logstest.Stamped(30*time.Minute, "1800"))
	asked, release := holdFill(t, s, "prod/web-1/app")
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	openEarly(svc)
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: fileLines(30 * time.Minute)})
	stream := startTail(t, t.Context(), svc, TailRequest{Scope: webScope, Since: moment(0)})
	asked.Wait(t, "web-1's gap fill")

	s.Add("prod/web-2/app", logstest.Stamped(40*time.Minute, "from web-2"))
	assert.Equal(t, "from web-2", recvLine(t, stream, "web-2's line while web-1 fills").Message)

	close(release)
	assert.Equal(t, []string{"in the gap", "1800"}, recvLines(t, stream, 2))
}

// A container that finishes while its gap fill waits, the fill then failing on a
// transient error, is held, not ended: after its backoff the gap is filled again and
// its lines are sent before the tail ends.
func TestAFillThatFailsAfterItsContainerFinishedIsRetried(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", logstest.Stamped(10*time.Minute, "in the gap"), logstest.Stamped(30*time.Minute, "1800"))
	asked, release := holdFill(t, s, "prod/web-1/app")
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	openEarly(svc)
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: fileLines(30 * time.Minute)})
	stream, _ := tailWeb1(t, svc, TailRequest{Since: moment(0)})
	closeSnapshot(t, f, f.pods)
	asked.Wait(t, "web-1's gap fill")

	f.store.Apply(t, finished(web1()))
	read := testutil.NewProbe[struct{}](1)
	f.set(func() { f.mirrorRead = read })
	f.pods <- podFrame(cluster.CollectionWatchFrameModified, "web-1")
	read.Await(t, "the finished pod's resolve")
	f.set(func() { f.mirrorRead = nil })
	endWeb1sTailer(t, svc, f, s, 0)

	s.Mu.Lock()
	s.RefuseReads["prod/web-1/app"] = logstest.Denial{Code: http.StatusServiceUnavailable, Message: "busy"}
	s.Mu.Unlock()
	close(release)
	require.Eventually(t, func() bool { return fills(s, "prod/web-1/app") >= 2 },
		testutil.Timeout, time.Millisecond, "the fill retried")
	s.Mu.Lock()
	delete(s.RefuseReads, "prod/web-1/app")
	s.Mu.Unlock()

	recvNotice(t, stream, "the failure")
	assert.Equal(t, []string{"in the gap", "1800"}, recvLines(t, stream, 2))
	assert.Equal(t, errStopped, endedWith(t, stream))
}

// A tail cancelled while a gap fill is in flight ends clean once the fill returns,
// and lets go of what the fill wrote.
func TestATailCancelledWhileItFillsEndsClean(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	asked, release := holdFill(t, s, "prod/web-1/app")
	_, _, stream, cancel := liveGap(t, s, false, logstest.Stamped(10*time.Minute, "in the gap"))
	asked.Wait(t, "web-1's gap fill")

	cancel()
	close(release)

	testutil.RecvClosed(t, stream.Frames, "the tail to end")
	assert.NoError(t, stream.Err())
}

// A gap fill the cluster refuses the user's credentials for ends the tail.
func TestAFillUnauthorizedEndsTheTail(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.RefuseReads["prod/web-1/app"] = logstest.Denial{Code: http.StatusUnauthorized, Message: "unauthorized"}
	_, _, stream, _ := liveGap(t, s, false, logstest.Stamped(10*time.Minute, "in the gap"))

	ended := endedWith(t, stream)
	assert.Equal(t, refusal.CodeUnauthorized, ended.Code)
	assert.Contains(t, ended.Reason, "unauthorized")
}

// A stream that leaves the view while its gap fill is in flight sends nothing of what
// the fill read; the view's other streams go on.
func TestAFillOfAStreamThatLeftTheViewIsNotSent(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", logstest.Stamped(10*time.Minute, "in the gap"), logstest.Stamped(30*time.Minute, "1800"))
	asked, release := holdFill(t, s, "prod/web-1/app")
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	openEarly(svc)
	filled := testutil.NewSignal()
	svc.afterFill = func() { filled.Fire() }
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: fileLines(30 * time.Minute)})
	stream := startTail(t, t.Context(), svc, TailRequest{Scope: webScope, Since: moment(0)})
	closeSnapshot(t, f, f.pods)
	asked.Wait(t, "web-1's gap fill")

	// Its pod runs on under another owner, so the fill's instance check passes.
	f.store.Apply(t, pod("web-1", "uid-web-1", "node-a", controller("apps/v1", "ReplicaSet", "other", "uid-other"), container{name: "app"}))
	read := testutil.NewProbe[struct{}](1)
	f.set(func() { f.mirrorRead = read })
	f.pods <- podFrame(cluster.CollectionWatchFrameModified, "web-1")
	read.Await(t, "the resolve without web-1")
	f.set(func() { f.mirrorRead = nil })
	close(release)
	filled.Wait(t, "web-1's fill to end")

	s.Add("prod/web-2/app", logstest.Stamped(40*time.Minute, "from web-2"))
	assert.Equal(t, "from web-2", recvLine(t, stream, "web-2's line").Message)
}

// The previous log recovers the old lines while the original fill is still
// blocked, whether the old instance's tailer dropped or the instance had finished
// and was draining. Releasing that stale fill must not send the same lines again.
func TestAFillOfARestartedInstanceIsThrownAway(t *testing.T) {
	t.Parallel()
	for name, terminated := range map[string]bool{"dropped": false, "terminated": true} {
		t.Run(name, func(t *testing.T) { fillOfARestartedInstance(t, terminated) })
	}
}

func fillOfARestartedInstance(t *testing.T, terminated bool) {
	s := newLogServer()
	s.Add("prod/web-1/app", logstest.Stamped(10*time.Minute, "in the gap"), logstest.Stamped(30*time.Minute, "1800"))
	asked, release := holdFill(t, s, "prod/web-1/app")
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	openEarly(svc)
	// The old instance's dropped tailer is held for the hour, never tailed again.
	svc.retry, svc.retryCap = time.Hour, time.Hour
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: fileLines(30 * time.Minute)})
	if terminated {
		f.store.Apply(t, finished(web1()))
	}
	stream, _ := tailWeb1(t, svc, TailRequest{Since: moment(0)})
	closeSnapshot(t, f, f.pods)
	asked.Wait(t, "web-1's gap fill")

	if !terminated {
		dropWeb1IntoBackoff(t, svc, f, s)
	}
	restartWeb1(t, f, s)
	sendPod(t, f, "web-1")
	require.Equal(t, "in the gap", recvLine(t, stream, "previous log").Message)
	require.Equal(t, "1800", recvLine(t, stream, "previous cached line").Message)
	follows := 2
	if terminated {
		follows = 1
	}
	require.Eventually(t, func() bool { return s.FollowsOpened("prod/web-1/app") >= follows },
		testutil.Timeout, time.Millisecond, "the new instance's tailer")
	close(release)

	s.Add("prod/web-1/app", logstest.Stamped(40*time.Minute, "new"))
	rec := recvLine(t, stream, "the new instance's line")
	assert.Equal(t, "new", rec.Message)
	assert.Equal(t, containerID("uid-web-1", "app", 1), rec.ContainerID)
}

// A gap fill whose check of the mirror fails ends the tail with the mirror's error.
func TestAFillWhoseInstanceCheckFailsEndsTheTail(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	asked, release := holdFill(t, s, "prod/web-1/app")
	_, f, stream, _ := liveGap(t, s, false, logstest.Stamped(10*time.Minute, "in the gap"))
	asked.Wait(t, "web-1's gap fill")

	broken := errors.New("mirror broken")
	f.set(func() { f.readActiveErr = broken })
	close(release)

	assert.ErrorIs(t, failsWith(t, stream), broken)
}

// A tail's gap fill is not stamped, since what it fetched is in the viewer's window,
// but it is held until the tail's walk returns: a sweep over budget between the
// fill's commit and the walk leaves the tail's lines whole, and the chunk keeps no
// stamp after.
func TestATailsGapFillIsHeldUntilItsWalk(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", logstest.Stamped(10*time.Minute, "in the gap"), logstest.Stamped(30*time.Minute, "1800"))
	f := webMirror(t)
	ret := testRetention
	ret.Bytes = 0
	svc, _ := serviceIn(t, f, s, t.TempDir(), ret)
	openEarly(svc)
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: fileLines(30 * time.Minute)})
	svc.afterFill = func() { sweepFile(t, svc, f) }
	stream, _ := tailWeb1(t, svc, TailRequest{Since: moment(0)})

	assert.Equal(t, []string{"in the gap", "1800"}, recvLines(t, stream, 2))
	for _, c := range chunksOf(t, svc, f, "web-1", "app") {
		if c.From.TS == at(10*time.Minute).UnixNano() {
			assert.Zero(t, c.ReadAt, "the gap fill's chunk")
		}
	}
}

// A tail's gap fill goes to the file a batch at a time, each held until the walk:
// its first batch is in the file while the fill's GET is still read, and the gap's
// lines then arrive whole, in order, none stamped.
func TestATailsGapFillIsWrittenAsItArrives(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	var gap []string
	for i := range 5 {
		gap = append(gap, strconv.Itoa(10+i))
		s.Add("prod/web-1/app", logstest.Stamped(time.Duration(10+i)*time.Minute, gap[i]))
	}
	s.Add("prod/web-1/app", logstest.Stamped(30*time.Minute, "1800"))
	f := webMirror(t)
	ret := testRetention
	ret.WriteBatch = 2
	svc, _ := serviceIn(t, f, s, t.TempDir(), ret)
	openEarly(svc)
	gate := make(chan struct{})
	p := &logstest.Pauser{N: 3, Gate: gate}
	svc.backends = []namedBackend{{"kubelet", func(get kubelet.Getter) kubelet.Backend { return kubelet.New(p.On(get)) }}}
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: fileLines(30 * time.Minute)})
	stream, _ := tailWeb1(t, svc, TailRequest{Since: moment(0)})

	first := logstore.Pos{TS: at(10 * time.Minute).UnixNano()}
	require.Eventually(t, func() bool {
		for _, c := range chunksOf(t, svc, f, "web-1", "app") {
			if c.From == first && c.To.TS == at(11*time.Minute).UnixNano() {
				return true
			}
		}
		return false
	}, testutil.Timeout, time.Millisecond, "the first batch while the fill reads on")
	close(gate)

	assert.Equal(t, append(gap, "1800"), recvLines(t, stream, 6))
	for _, c := range chunksOf(t, svc, f, "web-1", "app") {
		if c.From == first {
			assert.Zero(t, c.ReadAt, "the gap fill's chunk")
		}
	}
}

// A gap read whole with no line in it is crossed, and not filled again on the next
// ping.
func TestAnEmptyGapIsFilledOnce(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	_, _, stream, _ := liveGap(t, s, false)

	s.Add("prod/web-1/app", logstest.Stamped(40*time.Minute, "tailed"))
	assert.Equal(t, []string{"1800", "tailed"}, recvLines(t, stream, 2))
	s.Add("prod/web-1/app", logstest.Stamped(50*time.Minute, "again"))
	assert.Equal(t, "again", recvLine(t, stream, "the next line").Message)

	assert.Equal(t, 1, fills(s, "prod/web-1/app"))
}

// A fill its limits cut short goes on at once from its last line, waiting on no
// ping.
func TestAFillCutByItsLimitsGoesOn(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	var gap []string
	for i := range 6 {
		gap = append(gap, logstest.Stamped(time.Duration(10+i)*time.Minute, fmt.Sprintf("gap line %d", i)))
	}
	s.Add("prod/web-1/app", gap...)
	s.Add("prod/web-1/app", logstest.Stamped(30*time.Minute, "1800"))
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	// A read is charged per read off the wire.
	f.chunk(40)
	svc.caps = capsOf(150)
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: fileLines(30 * time.Minute)})
	stream, _ := tailWeb1(t, svc, TailRequest{Since: moment(0)})

	assert.Equal(t, append(messages(linesOf(gap)), "1800"), recvLines(t, stream, 7))
	assert.Greater(t, fills(s, "prod/web-1/app"), 1)
}

// A fill the cluster refuses ends the stream until its generation moves, and the
// lines past the gap are not sent: here the view's one stream, so the tail ends.
func TestAFillRefusedEndsItsStream(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.RefuseReads["prod/web-1/app"] = logstest.Denial{Code: http.StatusForbidden, Message: "no"}
	_, _, stream, _ := liveGap(t, s, false, logstest.Stamped(10*time.Minute, "in the gap"))

	recvNotice(t, stream, "web-1's refusal")
	assert.Equal(t, refusal.New(refusal.CodeUnauthorized, "the cluster refused to show this log: no"), endedWith(t, stream))
}

// A lost gap is crossed with no fill.
func TestATailCrossesALostGap(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	_, _, stream, _ := liveGap(t, s, true, logstest.Stamped(10*time.Minute, "rotated away"))

	s.Add("prod/web-1/app", logstest.Stamped(40*time.Minute, "tailed"))

	assert.Equal(t, []string{"1800", "tailed"}, recvLines(t, stream, 2))
	assert.Zero(t, fills(s, "prod/web-1/app"))
}

// The log file closing under a tail, as a cache's clear closes it, ends the tail
// with an error and no frame: tailing again would not end the same way. A tail
// with no stream yet sees it as its pings ending, with no tailer to end first.
func TestATailWhoseFileClosesFails(t *testing.T) {
	t.Parallel()
	idle := Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourceDeployment, Name: "idle"}}}
	for name, view := range map[string]Scope{"tailing": webScope, "with no stream": idle} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := webMirror(t)
			f.store.Apply(t, workload("apps/v1", "Deployment", "idle", "dep-idle", nil))
			svc, _ := serviceOver(t, f, newLogServer())
			stream, _ := openTailOf(t, svc, f, view)

			require.NoError(t, svc.Clear(int64(f.active.Cache.ID)))

			assert.ErrorIs(t, failsWith(t, stream), logstore.ErrClosed)
		})
	}
}

// A span past what the tailer has committed is a page's, cached while the tailer still
// had lines before it to write: the walk waits before it, and goes on once the tailer
// has committed up to it, whether or not its chunk is still open.
func TestAWalkWaitsForTheTailerBeforeAPagesSpan(t *testing.T) {
	t.Parallel()
	start := web1Since(0)
	tl := &tailer{}
	tl.start.Store(&start)
	f := &cursorTail{names: []string{"kubelet"}}
	rd := &instanceReader{wm: start, h: &handle{t: tl}}
	pos := func(d time.Duration) logstore.Pos { return logstore.Pos{TS: at(d).UnixNano()} }
	page := logstore.Chunk{From: pos(10 * time.Second), To: pos(10 * time.Second), Backend: "kubelet"}
	cov := func(chunks ...logstore.Chunk) logstore.Coverage {
		return logstore.CoverageOf(chunks, f.names, rd.tail())
	}

	reach, gap := f.reach(cov(page), rd, &start)
	assert.Equal(t, start, reach, "nothing committed past the start")
	assert.Nil(t, gap)

	tailed := logstore.Chunk{From: pos(time.Second), To: pos(time.Second), Backend: "kubelet"}
	first := pos(time.Second)
	reach, _ = f.reach(cov(tailed, page), rd, &first)
	assert.Equal(t, pos(time.Second), reach, "the tailer's line, and no further")

	tailed.To = pos(10 * time.Second)
	last := pos(10 * time.Second)
	reach, _ = f.reach(cov(tailed, page), rd, &last)
	assert.Equal(t, pos(10*time.Second), reach, "the tailer has reached the page's span")
}

// A backlog the fills bring in over more than two batches is sent whole, in order.
func TestABackfillIsSentABatchAtATime(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	var backlog []string
	for i := range 2*tailBatch + 500 {
		backlog = append(backlog, logstest.Stamped(10*time.Minute+time.Duration(i)*time.Millisecond, strconv.Itoa(i)))
	}
	_, _, stream, _ := liveGap(t, s, false, backlog...)

	got := recvLines(t, stream, len(backlog)+1)
	assert.Equal(t, messages(linesOf(backlog)), got[:len(backlog)])
	assert.Equal(t, "1800", got[len(backlog)])
}

// Two backlogs that share the send's allowance are each sent whole, in order.
func TestBackfillsOfSeveralStreamsShareOneBatch(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	total := 0
	for _, key := range []string{"prod/web-1/app", "prod/web-2/app"} {
		for i := range tailBatch + 200 {
			s.Add(key, logstest.Stamped(time.Duration(i)*time.Millisecond, strconv.Itoa(i)))
			total++
		}
		s.End(key)
	}
	f := newMirror(t, append(webObjects(), finished(web1()), finished(web2()))...)
	svc, _ := serviceOver(t, f, s)
	stream := startTail(t, t.Context(), svc, TailRequest{Scope: webScope, Since: moment(-time.Second)})

	next := map[string]int{}
	for range total {
		rec := recvLine(t, stream, "a line")
		require.Equal(t, strconv.Itoa(next[rec.Stream.PodName]), rec.Message, rec.Stream.PodName)
		next[rec.Stream.PodName]++
	}
}

// A tailer that has ended owns no gap: the walk after its end fills what the file
// lacks past its last line and reads on through a page's span past that, so a
// finished container's cached last lines reach the tail before it is judged ended.
func TestAnEndedTailersGapsAreWalkedAsLive(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	stream, _ := tailWeb1(t, svc, TailRequest{Since: moment(0)})
	closeSnapshot(t, f, f.pods)
	s.Add("prod/web-1/app", logstest.Stamped(time.Second, "tailed"))
	assert.Equal(t, "tailed", recvLine(t, stream, "the tailer's line").Message)

	// A page's chunk past everything the tailer committed, of a line the server does
	// not serve, and the container finished before the tailer's log ends.
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: fileLines(5 * time.Second)})
	f.store.Apply(t, finished(web1()))
	read := testutil.NewProbe[struct{}](1)
	f.set(func() { f.mirrorRead = read })
	f.pods <- podFrame(cluster.CollectionWatchFrameModified, "web-1")
	read.Await(t, "the finished pod's resolve")
	s.End("prod/web-1/app")

	assert.Equal(t, "5", recvLine(t, stream, "the page's line").Message)
	assert.Equal(t, errStopped, endedWith(t, stream))
}

// A container's restart is not a drop: once the view sees the new instance, the old
// tailer's end is its log's, and the new instance is tailed with no backoff waited
// out, whether the restart reached the mirror before that end or after it.
func TestARestartIsNotADrop(t *testing.T) {
	t.Parallel()
	for name, frameFirst := range map[string]bool{"frame first": true, "end first": false} {
		t.Run(name, func(t *testing.T) {
			s := newLogServer()
			f := webMirror(t)
			svc, _ := serviceOver(t, f, s)
			svc.retry, svc.retryCap = time.Hour, time.Hour
			stream, _ := openTail(t, svc, f)
			closeSnapshot(t, f, f.pods)
			s.Add("prod/web-1/app", logstest.Stamped(time.Hour+time.Second, "before"))
			recvLine(t, stream, "web-1's line")

			restarted := func() {
				restartWeb1(t, f, s)
				read := testutil.NewProbe[struct{}](1)
				f.set(func() { f.mirrorRead = read })
				f.pods <- podFrame(cluster.CollectionWatchFrameModified, "web-1")
				read.Await(t, "the restart's resolve")
			}
			if frameFirst {
				restarted()
				s.End("prod/web-1/app")
			} else {
				s.End("prod/web-1/app")
				awaitClosed(t, s, "prod/web-1/app")
				restarted()
			}

			// The server ends the new instance's read too, which is a drop held for the
			// hour: the read opening at all is the new instance tailed without one.
			require.Eventually(t, func() bool { return s.FollowsOpened("prod/web-1/app") >= 2 },
				testutil.Timeout, time.Millisecond, "the new instance's read")
		})
	}
}

// tailHoles files twoHoles as web-1's stream, the kubelet serving its newest
// moments, and follows it under grep as q has it.
func tailHoles(t *testing.T, s *logstest.Server, grep string, q TailRequest) *cluster.Stream[TailFrame] {
	t.Helper()
	s.Add("prod/web-1/app", logstest.Stamped(9*time.Second, "y9"), logstest.Stamped(10*time.Second, "x10"))
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	seed(t, svc, f, rowOf("web-1", "app"), twoHoles...)
	view := podView("web-1")
	view.Grep = grep
	q.Scope = view
	stream := startTail(t, t.Context(), svc, q)
	return stream
}

// A tail's first line on a stream looks back past where the tail started for the
// holes before it, as a page's first does: opened past the last line a page sent, or
// from a moment past the hole, it carries them. Its next line carries none.
func TestATailsFirstLineCarriesTheHolesBeforeIt(t *testing.T) {
	t.Parallel()
	for name, after := range map[string]TailRequest{
		"past the page's last match": {Since: moment(0), Seen: []string{*lineCursorFor("web-1", "app", 0, 0)}},
		"from a moment past it":      {Since: moment(9*time.Second + time.Nanosecond)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			stream := tailHoles(t, s, "x", after)

			assert.Equal(t, "x10 (1s-9s)", marks([]logline.Record{recvLine(t, stream, "the first match")})[0])
			s.Add("prod/web-1/app", logstest.Stamped(11*time.Second, "x11"))
			assert.Equal(t, "x11", marks([]logline.Record{recvLine(t, stream, "the next match")})[0])
		})
	}
}

// A hole the tail crosses after its first line waits on the stream for the next
// line it sends, across walks the send's allowance cuts.
func TestATailKeepsAHoleItCrossesForItsNextLine(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	var quiet []logstore.Line
	var served []string
	for i := range tailBatch + 100 {
		d := 5*time.Second + time.Duration(i)*time.Millisecond
		quiet = append(quiet, logstore.Line{TS: at(d).UnixNano(), Message: "y"})
		served = append(served, logstest.Stamped(d, "y"))
	}
	s.Add("prod/web-1/app", served...)
	s.Add("prod/web-1/app", logstest.Stamped(7*time.Second, "x7"))
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: []logstore.Line{said(0, "x0"), said(1, "y1")}},
		logstore.Fill{Lines: quiet, AtBeginning: true})
	view := podView("web-1")
	view.Grep = "x"
	stream := startTail(t, t.Context(), svc, TailRequest{Scope: view, Since: moment(-time.Second)})

	assert.Equal(t, "x0", marks([]logline.Record{recvLine(t, stream, "the first match")})[0])
	assert.Equal(t, "x7 (1s-5s)", marks([]logline.Record{recvLine(t, stream, "the match past the hole")})[0])
}

// A tailer that resumes from a cached line the kubelet has rotated away writes an
// at-beginning chunk past its start, and the lost gap between is the hole: once the tailer has
// committed past it, the tail's first line carries it, and so does a page while the
// tailer runs.
func TestAHoleBehindAResumedTailerIsMarked(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", logstest.Stamped(5*time.Second, "x5"))
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: []logstore.Line{said(0, "x0"), said(1, "y1")}})
	stream := startTail(t, t.Context(), svc, TailRequest{Scope: podView("web-1"), Since: moment(time.Second), Seen: []string{*lineCursorFor("web-1", "app", time.Second, 0)}})

	assert.Equal(t, "x5 (1s-5s)", marks([]logline.Record{recvLine(t, stream, "the first line past the hole")})[0])
	page, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: podView("web-1"), PageFrom: PageFromLast, PageSize: 10})
	require.NoError(t, err)
	assert.Equal(t, []string{"x0", "y1", "x5 (1s-5s)"}, marks(page.Records))
}

// A hole a tail crosses before its first match rides on that match even when the
// match's look back runs out of bytes before reaching it.
func TestATailsFirstLineKeepsAHoleItsLookCannotReach(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", logstest.Stamped(5*time.Second, "y5"), logstest.Stamped(6*time.Second, "y6"), logstest.Stamped(7*time.Second, "x7"))
	f := webMirror(t)
	ret := testRetention
	ret.LookBytes = 1
	svc, _ := serviceIn(t, f, s, t.TempDir(), ret)
	openEarly(svc)
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: []logstore.Line{said(0, "y0"), said(1, "y1")}},
		logstore.Fill{Lines: []logstore.Line{said(5, "y5"), said(6, "y6")}, AtBeginning: true})
	view := podView("web-1")
	view.Grep = "x"
	stream := startTail(t, t.Context(), svc, TailRequest{Scope: view, Since: moment(-time.Second)})

	assert.Equal(t, "x7 (1s-5s)", marks([]logline.Record{recvLine(t, stream, "the first match")})[0])
}

// A tail's fill reads every second whole, so a second that alone spends the
// fill's share, louder than a page reads, is read and passed: from a watermark
// before it, and from its last line, where the fill is cut after its first line
// past it and the tail walks on.
func TestAFillReadsABigSecondWhole(t *testing.T) {
	t.Parallel()
	var big []string
	for i := range 20 {
		big = append(big, logstest.Stamped(10*time.Minute+time.Duration(i)*time.Millisecond, fmt.Sprintf("big %d %s", i, strings.Repeat("x", 2<<10))))
	}
	after := []string{logstest.Stamped(11*time.Minute, "a"), logstest.Stamped(12*time.Minute, "b"), logstest.Stamped(13*time.Minute, "c")}
	for name, tc := range map[string]struct {
		from TailRequest
		want []string
	}{
		"before it": {TailRequest{Since: moment(0)}, append(append(messages(linesOf(big)), messages(linesOf(after))...), "1800")},
		"its last line": {
			TailRequest{Since: moment(0), Seen: []string{*lineCursorFor("web-1", "app", 10*time.Minute+19*time.Millisecond, 0)}},
			append(messages(linesOf(after)), "1800"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add("prod/web-1/app", big...)
			s.Add("prod/web-1/app", after...)
			s.Add("prod/web-1/app", logstest.Stamped(30*time.Minute, "1800"))
			f := webMirror(t)
			svc, _ := serviceOver(t, f, s)
			svc.caps = capsOf(1 << 10)
			svc.caps.Second = 1 << 10
			seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: fileLines(30 * time.Minute)})
			stream, _ := tailWeb1(t, svc, tc.from)

			assert.Equal(t, tc.want, recvLines(t, stream, len(tc.want)))
		})
	}
}

// ===== The previous instance =====

// whole is one fill holding lines, its instance's whole log.
func whole(lines []logstore.Line) []logstore.Fill {
	return []logstore.Fill{{Lines: lines, AtBeginning: true}}
}

// recvRecords waits for stream's next n lines and answers them.
func recvRecords(t *testing.T, stream *cluster.Stream[TailFrame], n int) []logline.Record {
	t.Helper()
	out := make([]logline.Record, n)
	for i := range out {
		out[i] = recvLine(t, stream, "a line")
	}
	return out
}

// A tail reads each container's previous instance, then its current one, and none the
// file holds of one before them, nor of a deleted pod.
func TestATailReadsThePreviousAndCurrentInstancesAlone(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add(web1Previous, logstest.Stamped(time.Minute, "a1"))
	s.Add(web1Log, logstest.Stamped(2*time.Minute, "a2"))
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	f.store.Apply(t, web1At(2))
	earlier(t, svc, f, 0)
	seed(t, svc, f, rowOf("old-1", "app"), logstore.Fill{Lines: fileLines(0)})

	stream := startTail(t, t.Context(), svc, TailRequest{Scope: webScope, Since: moment(0)})

	assert.Equal(t, []string{"a1", "a2"}, recvLines(t, stream, 2))
}

// A tail from now asks for no previous log that finished before now, and for one with
// no finish time it does.
func TestATailFromNowAsksForNoPreviousLogFinishedBefore(t *testing.T) {
	t.Parallel()
	for name, finished := range map[string]bool{"finished before": true, "no finish time": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add(web1Previous, logstest.Stamped(time.Second, "a1"))
			f := webMirror(t)
			svc, _ := serviceOver(t, f, s)
			body := web1At(1)
			if finished {
				body = restartedWeb1()
			}
			f.store.Apply(t, body)
			stream, _ := tailWeb1(t, svc, TailRequest{})
			s.Add(web1Log, logstest.Stamped(time.Hour+time.Second, "b1"))

			assert.Equal(t, "b1", recvLine(t, stream, "the current instance's line").Message)
			assert.Equal(t, finished, len(s.RequestsOf(web1Previous)) == 0)
		})
	}
}

// A tail always says why a previous log could not be read, whatever the refusal and
// whether or not the file holds part of it, which goes out after the notice.
func TestATailAlwaysNamesAPreviousLogItCannotRead(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		refusal  logstest.Denial
		saved    bool
		previous bool
		want     []string
	}{
		"lost, none saved":   {refusal: previousLost, want: []string{"b1"}},
		"lost, part saved":   {refusal: previousLost, saved: true, want: []string{"1", "b1"}},
		"late, none saved":   {refusal: previousLostLate, want: []string{"b1"}},
		"late, part saved":   {refusal: previousLostLate, saved: true, want: []string{"1", "b1"}},
		"asked for, in part": {refusal: previousLost, saved: true, previous: true, want: []string{"1"}},
		"asked for, in none": {refusal: previousLost, previous: true, want: []string{}},
		"forbidden":          {refusal: logstest.Denial{Code: http.StatusForbidden, Message: "forbidden"}, want: []string{"b1"}},
		"refused":            {refusal: logstest.Denial{Code: http.StatusMethodNotAllowed, Message: "not allowed"}, want: []string{"b1"}},
		"refused, saved":     {refusal: logstest.Denial{Code: http.StatusMethodNotAllowed, Message: "not allowed"}, saved: true, want: []string{"1", "b1"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add(web1Log, logstest.Stamped(time.Minute, "b1"))
			s.SetRefusal(web1Previous, &c.refusal)
			f := webMirror(t)
			svc, _ := serviceOver(t, f, s)
			f.store.Apply(t, web1At(1))
			if c.saved {
				seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: fileLines(time.Second)})
			}

			stream := startTail(t, t.Context(), svc, TailRequest{Scope: podSource("web-1", c.previous, "app"), Since: moment(0)})

			assert.Contains(t, recvNotice(t, stream, "the notice").Message, c.refusal.Message)
			assert.Equal(t, c.want, recvLines(t, stream, len(c.want)))
		})
	}
}

// A previous log the tail opened on, some of whose saved lines it has sent, still says why
// the rest could not be read, and the hole goes on the next line.
func TestAPreviousLogThatFailsPartWaySaysSo(t *testing.T) {
	t.Parallel()
	for name, refusal := range map[string]logstest.Denial{
		"lost":      previousLost,
		"forbidden": {Code: http.StatusForbidden, Message: "forbidden"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add(web1Log, logstest.Stamped(time.Minute, "b1"))
			s.SetRefusal(web1Previous, &refusal)
			stream := tailPastSavedStart(t, s)

			assert.Equal(t, "1", recvLine(t, stream, "the saved line").Message)
			assert.Contains(t, recvNotice(t, stream, "the notice").Message, refusal.Message)
			next := recvLine(t, stream, "the current instance's line")
			assert.Equal(t, "b1", next.Message)
			gapped(t, next, at(time.Second))
		})
	}
}

// Catching up over a previous log the server stops serving part way marks the hole on the
// current instance's first line, as the live part does.
func TestCatchingUpOverAPreviousLogThatFailsPartWaySaysSo(t *testing.T) {
	t.Parallel()
	for name, refusal := range map[string]logstest.Denial{
		"lost":      previousLost,
		"forbidden": {Code: http.StatusForbidden, Message: "forbidden"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add(web1Log, logstest.Stamped(time.Minute, "b1"))
			s.SetRefusal(web1Previous, &refusal)
			f := newMirror(t, append(webObjects(), web1At(1))...)
			svc, _ := serviceOver(t, f, s)
			svc.now = func() time.Time { return at(time.Hour) }
			seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: fileLines(time.Second), AtBeginning: true})

			stream := startTail(t, t.Context(), svc, TailRequest{Scope: web1Scope, Since: moment(0)})

			// A page's notices come ahead of its lines.
			assert.Contains(t, recvNotice(t, stream, "the notice").Message, refusal.Message)
			assert.Equal(t, "1", recvLine(t, stream, "the saved line").Message)
			next := recvLine(t, stream, "the current instance's line")
			assert.Equal(t, "b1", next.Message)
			gapped(t, next, at(time.Second))
		})
	}
}

// A previous log the tail opened on is asked for again after a failure that passes, though
// some of its saved lines were sent.
func TestAPreviousLogThatFailsPartWayIsReadAgain(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add(web1Previous, logstest.Stamped(time.Second, "1"), logstest.Stamped(2*time.Second, "2"))
	s.SetRefusal(web1Previous, &logstest.Denial{Code: http.StatusServiceUnavailable, Message: "busy"})
	stream := tailPastSavedStart(t, s)
	require.Equal(t, "1", recvLine(t, stream, "the saved line").Message)
	require.Eventually(t, func() bool { return len(s.RequestsOf(web1Previous)) >= 2 }, testutil.Timeout, time.Millisecond, "the previous log asked for again")

	s.SetRefusal(web1Previous, nil)

	recvNotice(t, stream, "the failure")
	next := recvLine(t, stream, "the rest of the previous log")
	assert.Equal(t, "2", next.Message)
	assert.Nil(t, next.Gap)
}

// A previous log that breaks off after lines a tail read of it is named, and the lines
// are sent.
func TestATailNamesAPreviousLogThatBreaksOffPartWay(t *testing.T) {
	t.Parallel()
	const broken = `failed to read log file "/var/log/pods/app/0.log": input/output error`
	s := newLogServer()
	s.Add(web1Previous, logstest.Stamped(time.Minute, "a1"))
	s.Add(web1Log, logstest.Stamped(2*time.Minute, "b1"))
	s.SetRefusal(web1Previous, &logstest.Denial{Late: true, Message: broken})
	svc, _ := serviceOver(t, newMirror(t, append(webObjects(), web1At(1))...), s)

	stream := startTail(t, t.Context(), svc, TailRequest{Scope: web1Scope, Since: moment(0)})

	assert.Equal(t, "prod/web-1/app (previous): "+broken, recvNotice(t, stream, "the broken log").Message)
	assert.Equal(t, "a1", recvLine(t, stream, "the line read before the break").Message)
	assert.Equal(t, "b1", recvLine(t, stream, "the current run's line").Message)
}

// tailPastSavedStart tails web-1's app container from the start, once restarted, over a
// file that holds the first line of its previous log and not the rest.
func tailPastSavedStart(t *testing.T, s *logstest.Server) *cluster.Stream[TailFrame] {
	t.Helper()
	f := newMirror(t, append(webObjects(), web1At(1))...)
	svc, _ := serviceOver(t, f, s)
	openEarly(svc)
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: fileLines(time.Second), AtBeginning: true})
	return startTail(t, t.Context(), svc, TailRequest{Scope: web1Scope, Since: moment(0)})
}

// A run the tail opened on as the previous one is left where it stands once another
// restart takes it out of the view: the lines saved past its hole are not sent, and the
// next line carries the hole.
func TestAnOvertakenPreviousLogSendsNoMoreSavedLines(t *testing.T) {
	t.Parallel()
	for name, begun := range map[string]bool{"some of it sent": true, "none of it sent": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			asked, release := holdFill(t, s, web1Previous)
			t.Cleanup(func() { close(release) })
			s.Add(web1Log, logstest.Stamped(time.Hour, "b1"))
			f := newMirror(t, append(webObjects(), web1At(1))...)
			svc, _ := serviceOver(t, f, s)
			openEarly(svc)
			if begun {
				seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: fileLines(time.Second), AtBeginning: true})
			}
			seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: fileLines(time.Minute)})
			stream := startTail(t, t.Context(), svc, TailRequest{Scope: web1Scope, Since: moment(0)})
			closeSnapshot(t, f, f.pods)
			if begun {
				require.Equal(t, "1", recvLine(t, stream, "the saved line").Message)
			}
			asked.Wait(t, "the previous log's fill")
			current := rowID(t, svc, f, "web-1", "app", 1)
			require.Eventually(t, func() bool {
				chunks, err := fileOf(t, svc, f).Chunks(t.Context(), current, "")
				return err == nil && slices.ContainsFunc(chunks, func(c logstore.Chunk) bool { return c.To.TS >= at(time.Hour).UnixNano() })
			}, testutil.Timeout, time.Millisecond, "the current instance's line saved")

			restartWeb1To(t, f, s, 2, logstest.Stamped(2*time.Hour, "c1"))

			next := recvLine(t, stream, "the line of the run after it")
			assert.Equal(t, "b1", next.Message)
			if begun {
				gapped(t, next, at(time.Second))
			} else {
				assert.Nil(t, next.Gap, "the tail sent no line before")
			}
		})
	}
}

// A previous log that never answers holds the current instance's lines up only for
// instanceWait, and is named.
func TestAPreviousLogThatNeverAnswersIsSkipped(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	_, release := holdFill(t, s, web1Previous)
	t.Cleanup(func() { close(release) })
	s.Add(web1Previous, logstest.Stamped(0, "a1"))
	s.Add(web1Log, logstest.Stamped(time.Minute, "b1"))
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	openEarly(svc)
	svc.instanceWait = 100 * time.Millisecond
	f.store.Apply(t, web1At(1))

	stream := startTail(t, t.Context(), svc, TailRequest{Scope: web1Scope, Since: moment(0)})

	assert.Contains(t, recvNotice(t, stream, "the notice").Message, errStalled.Error())
	assert.Equal(t, "b1", recvLine(t, stream, "the current instance's line").Message)
}

// A tail from a cursor whose last line is of an instance no longer current or previous
// goes on with the two that are, the first line carrying the hole that instance's end may
// have left.
func TestATailGoesOnFromALineOfAnInstanceNoLongerRead(t *testing.T) {
	t.Parallel()
	svc, page := pageThenTwoRestarts(t)

	stream := startTail(t, t.Context(), svc, TailRequest{Cursor: page.Page.Follow})

	recs := recvRecords(t, stream, 2)
	assert.Equal(t, []string{"b1", "c1"}, messages(recs))
	gapped(t, recs[0], at(0))
	assert.Nil(t, recs[1].Gap)
}

// A tail that goes on from a line of an instance out of reach marks a hole only for what
// the view missed of that pod: none for a pod replaced under its name, nor when the
// instance after it finished before the tail starts. The hole begins no earlier than the
// tail does.
func TestATailMarksOnlyWhatItMissedOfAnInstanceOutOfReach(t *testing.T) {
	t.Parallel()
	const start = time.Hour
	for name, c := range map[string]struct {
		created  time.Duration
		finished time.Duration
		seen     time.Duration
		after    time.Duration
		want     bool
	}{
		"in the tail's range":               {seen: start + time.Minute, finished: start + 2*time.Minute, after: start + time.Minute, want: true},
		"before the tail's range":           {seen: time.Minute, finished: start + 2*time.Minute, after: start, want: true},
		"all of it before the tail's range": {seen: time.Minute, finished: 2 * time.Minute},
		"another pod's":                     {created: start + 90*time.Second, seen: start + time.Minute, finished: start + 2*time.Minute},
	} {
		// Opened at its start, the tail reads c1 live; opened after c1, its catch-up pages do.
		for opened, at1 := range map[string]time.Duration{"live": start, "caught up": start + 4*time.Minute} {
			t.Run(name+", "+opened, func(t *testing.T) {
				t.Parallel()
				s := newLogServer()
				s.Add(web1Log, logstest.Stamped(start+3*time.Minute, "c1"))
				pod := web1At(2)
				pod["metadata"].(map[string]any)["creationTimestamp"] = at(c.created).Format(time.RFC3339)
				appStatus(pod)["lastState"].(map[string]any)["terminated"].(map[string]any)["finishedAt"] = at(c.finished).Format(time.RFC3339)
				svc, _ := serviceOver(t, newMirror(t, append(webObjects(), pod)...), s)
				svc.now = func() time.Time { return at(at1) }

				stream := startTail(t, t.Context(), svc, TailRequest{Scope: web1Scope, Since: moment(start), Seen: seenAt("web-1", "app", c.seen)})

				rec := recvLine(t, stream, "the current instance's line")
				require.Equal(t, "c1", rec.Message)
				if c.want {
					gapped(t, rec, at(c.after))
				} else {
					assert.Nil(t, rec.Gap)
				}
			})
		}
	}
}

// A tail whose label filter has no nodes to apply it over is refused at its open.
func TestATailWithNoNodesIsRefused(t *testing.T) {
	t.Parallel()
	svc, _ := serviceOver(t, noNodesMirror(t), newLogServer())
	view := webScope
	view.Filters = []ScopeFilter{{Field: FilterZone, Values: []string{"eu-1a"}}}

	_, err := svc.TailFromCursor(t.Context(), "7", TailRequest{Scope: view, Since: moment(0)})

	assert.Equal(t, refusal.CodeNoNodes, codeOf(err))
}

// A previous instance's read neither ends a tail nor keeps it open: once the
// current instance has stopped, the tail sends both and ends.
func TestAPreviousInstanceDoesNotHoldTheTailOpen(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add(web1Previous, logstest.Stamped(0, "0"))
	s.Add(web1Log, logstest.Stamped(time.Second, "1"))
	s.End(web1Log)
	f := webMirror(t)
	f.store.Apply(t, finished(web1At(1)))
	svc, _ := serviceOver(t, f, s)

	stream := startTail(t, t.Context(), svc, TailRequest{Scope: podView("web-1"), Since: moment(0)})

	assert.Equal(t, []string{"0", "1"}, recvLines(t, stream, 2))
	assert.Equal(t, refusal.CodeFinished, endedWith(t, stream).Code)
}

// A tail from a cursor over a scope whose one container is still starting
// waits for it rather than ending at open.
func TestATailFromACursorWaitsForAStartingContainer(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := newMirror(t, waiting(pod("boot", "uid-boot", "node-a", nil, container{name: "app"})))
	svc, _ := serviceOver(t, f, s)
	page := fetch(t, svc, FetchRequest{Scope: podView("boot"), Since: moment(0), PageFrom: PageFromFirst})

	stream := startTail(t, t.Context(), svc, TailRequest{Cursor: page.Page.Follow})
	closeSnapshot(t, f, f.pods)
	f.store.Apply(t, pod("boot", "uid-boot", "node-a", nil, container{name: "app"}))
	f.pods <- podFrame(cluster.CollectionWatchFrameModified, "boot")
	s.Add("prod/boot/app", logstest.Stamped(time.Hour+time.Second, "started"))

	assert.Equal(t, "started", recvLine(t, stream, "app's line").Message)
}

// ===== The registry =====

// filed is webScope's first stream, web-1's app, resolved on svc and filed in its file,
// with its row's id.
func filed(t *testing.T, svc *Service, f *fakeService) (target, stream, int64) {
	t.Helper()
	tg, err := resolve(t.Context(), svc.clusters, "7", "", webScope, true)
	require.NoError(t, err)
	rows, err := fileStreams(t.Context(), fileOf(t, svc, f), tg.streams)
	require.NoError(t, err)
	return tg, tg.streams[0], rows[0].ID
}

// attach attaches to web-1's app's tailer from watermark, failing the test on an
// error; the handle is released when the test ends.
func attach(t *testing.T, svc *Service, f *fakeService, watermark logstore.Pos) *handle {
	t.Helper()
	tg, st, row := filed(t, svc, f)
	h, err := svc.registryFor("7", tg).attach(t.Context(), st, row, watermark)
	require.NoError(t, err)
	t.Cleanup(h.Release)
	return h
}

// rowID is the file row of pod/container's instance-th instance, of a fixture pod,
// once a resolve has filed it.
func rowID(t *testing.T, svc *Service, f *fakeService, pod, container string, instance int) int64 {
	t.Helper()
	var id int64
	require.Eventually(t, func() bool {
		rows, err := fileOf(t, svc, f).PodStreams(t.Context(), "prod", pod, "")
		require.NoError(t, err)
		for _, row := range rows {
			if row.ContainerName == container && row.ContainerID == containerID("uid-"+pod, container, instance) {
				id = row.ID
				return true
			}
		}
		return false
	}, testutil.Timeout, time.Millisecond, "the instance filed")
	return id
}

// web1Since is the watermark at d past 10:00 in web-1's app: every line of that moment.
func web1Since(d time.Duration) logstore.Pos { return logstore.Pos{TS: at(d).UnixNano(), Ord: -1} }

// Two tails of one stream share its tailer: one read of the backend.
func TestTwoTailsShareOneTailer(t *testing.T) {
	t.Parallel()
	backend := newFakeBackend()
	backend.set("web-1/app", fakeRead{wait: never})
	svc, f := serviceOn(t, backend)

	attach(t, svc, f, web1Since(0))
	attach(t, svc, f, web1Since(0))

	backend.opened.Await(t, "the tailer's read")
	_, again := backend.opened.TryAwait()
	assert.False(t, again, "a second read")
}

// A tailer whose last tail lets go runs on through its grace, and a tail that
// attaches inside it reads nothing new; one that attaches after it starts a tailer
// afresh.
func TestATailerOutlivesItsTailsByItsGrace(t *testing.T) {
	t.Parallel()
	for name, grace := range map[string]time.Duration{"inside": time.Hour, "after": 0} {
		t.Run(name, func(t *testing.T) {
			backend := newFakeBackend()
			backend.set("web-1/app", fakeRead{wait: never})
			svc, f := serviceOn(t, backend)
			svc.grace = grace
			first := attach(t, svc, f, web1Since(0))
			backend.opened.Await(t, "the first tailer's read")

			first.Release()
			if grace == 0 {
				testutil.Wait(t, first.Done(), "the tailer to end")
			}
			attach(t, svc, f, web1Since(0))

			_, again := backend.opened.TryAwait()
			assert.Equal(t, grace == 0, again, "a read afresh")
		})
	}
}

// A tailer in its grace that ends is dropped, and the next tail asking for its
// stream starts one afresh.
func TestATailerThatEndsInItsGraceIsDropped(t *testing.T) {
	t.Parallel()
	backend := newFakeBackend()
	stop := make(chan struct{})
	backend.set("web-1/app", fakeRead{wait: stop})
	svc, f := serviceOn(t, backend)
	svc.grace = time.Hour
	first := attach(t, svc, f, web1Since(0))
	backend.opened.Await(t, "the first tailer's read")
	first.Release()

	close(stop)
	testutil.Wait(t, first.Done(), "the tailer to end")
	attach(t, svc, f, web1Since(0))

	backend.opened.Await(t, "a read afresh")
}

// pinged waits for a commit of lines to the stream row of the file behind svc.
func pinged(t *testing.T, svc *Service, f *fakeService, row int64) func() {
	t.Helper()
	rx, err := fileOf(t, svc, f).ListenForStreamChanges(row)
	require.NoError(t, err)
	t.Cleanup(rx.Close)
	return func() {
		t.Helper()
		testutil.Recv(t, rx.Chan(), "a commit of the tailer's lines")
	}
}

// A tailer reads from the later of its stream's newest line and the watermark of the
// follow that started it, so it never reads what lies below every watermark.
func TestATailerStartsAtItsNewestLineOrItsWatermark(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: fileLines(0, time.Second)})

	h := attach(t, svc, f, web1Since(time.Hour))
	require.Eventually(t, func() bool { return len(s.RequestsOf("prod/web-1/app")) == 1 }, testutil.Timeout, time.Millisecond, "the tailer's read")
	assert.Equal(t, "2026-10-08T11:00:00Z", s.RequestsOf("prod/web-1/app")[0].Get("sinceTime"))
	h.Release()
	testutil.Wait(t, h.Done(), "the tailer to end")

	attach(t, svc, f, web1Since(-time.Hour))
	require.Eventually(t, func() bool { return len(s.RequestsOf("prod/web-1/app")) == 2 }, testutil.Timeout, time.Millisecond, "the next tailer's read")
	assert.Equal(t, "2026-10-08T10:00:01Z", s.RequestsOf("prod/web-1/app")[1].Get("sinceTime"))
}

// A tailer resumed at its stream's newest line extends that line's chunk when its
// read returns the line's moment whole. When the kubelet has rotated that moment away
// it opens an at-beginning chunk linked to nothing, which leaves the hole a lost gap.
func TestATailerResumesTheChunkItContinues(t *testing.T) {
	t.Parallel()
	for name, rotated := range map[string]bool{"whole": false, "rotated": true} {
		t.Run(name, func(t *testing.T) {
			s := newLogServer()
			if !rotated {
				s.Add("prod/web-1/app", logstest.Stamped(0, "0"), logstest.Stamped(time.Second, "1"))
			}
			s.Add("prod/web-1/app", logstest.Stamped(2*time.Second, "2"))
			f := webMirror(t)
			svc, _ := serviceOver(t, f, s)
			row := seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: fileLines(0, time.Second)})
			committed := pinged(t, svc, f, row)

			attach(t, svc, f, web1Since(0))
			committed()

			first, second, third := logstore.Pos{TS: at(0).UnixNano()}, logstore.Pos{TS: at(time.Second).UnixNano()}, logstore.Pos{TS: at(2 * time.Second).UnixNano()}
			chunks := chunksOf(t, svc, f, "web-1", "app")
			if rotated {
				require.Len(t, chunks, 2)
				assert.Equal(t, []logstore.Pos{first, second}, []logstore.Pos{chunks[0].From, chunks[0].To})
				assert.Equal(t, []logstore.Pos{third, third}, []logstore.Pos{chunks[1].From, chunks[1].To})
				assert.Nil(t, chunks[1].Prev)
				assert.True(t, chunks[1].AtBeginning)
				assert.True(t, logstore.CoverageOf(chunks, kubeletOnly, nil).Gaps[1].Lost)
			} else {
				require.Len(t, chunks, 1)
				assert.Equal(t, []logstore.Pos{first, third}, []logstore.Pos{chunks[0].From, chunks[0].To})
			}
			assert.True(t, chunks[len(chunks)-1].Open, "the tailer's chunk is open")
		})
	}
}

// A tailer's read that fails ends it, and its holders learn how through Done: the
// user's credentials refused, the namespace's log denied, or a server's failure.
func TestATailersFailureReachesItsHolders(t *testing.T) {
	t.Parallel()
	for code, kind := range map[int]kubelet.Failure{401: kubelet.FailFatal, 403: kubelet.FailDenied, 500: kubelet.FailTransient} {
		s := newLogServer()
		s.Refuse["prod/web-1/app"] = logstest.Denial{Code: code, Message: "no"}
		f := webMirror(t)
		svc, _ := serviceOver(t, f, s)

		h := attach(t, svc, f, web1Since(0))

		testutil.Wait(t, h.Done(), "the tailer to end")
		assert.Equal(t, kind, kubelet.FailureKind(h.Err()), code)
	}
}

// The kubelet closes a log when its container ends, and the tailer ends with it, its
// chunk closed at its last line with no at_end, since a tailer cannot tell the log's
// end from a dropped connection. The next page's forward fill reads nothing more and
// marks it.
func TestAFinishedInstancesTailerEndsWithItsChunkClosed(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	_, _, row := filed(t, svc, f)
	committed := pinged(t, svc, f, row)
	h := attach(t, svc, f, web1Since(0))
	s.Add("prod/web-1/app", logstest.Stamped(time.Second, "last"))
	committed()

	f.store.Apply(t, finished(web1()))
	s.End("prod/web-1/app")
	testutil.Wait(t, h.Done(), "the tailer to end")
	require.NoError(t, h.Err())
	chunks := chunksOf(t, svc, f, "web-1", "app")
	require.Len(t, chunks, 1)
	assert.False(t, chunks[0].Open)
	assert.Equal(t, chunks[0].To, h.Committed(), "what it committed outlives its chunk's close")
	assert.False(t, chunks[0].AtEnd)

	_, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: podView("web-1"), Seen: seenAt("web-1", "app", time.Second), PageFrom: PageFromFirst, PageSize: 10})
	require.NoError(t, err)
	assert.True(t, chunksOf(t, svc, f, "web-1", "app")[0].AtEnd)
}

// stallWriter holds the writer of the file in dir inside SQLite's busy wait, through
// another connection's exclusive lock, while web-1's app writes until its tailer
// falls behind and stops its read, then lets the writer go.
func stallWriter(t *testing.T, s *logstest.Server, dir string) {
	t.Helper()
	locker, err := sql.Open("sqlite", filepath.Join(dir, "11.db"))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, locker.Close()) })
	lock, err := locker.Conn(t.Context())
	require.NoError(t, err)
	_, err = lock.ExecContext(t.Context(), "BEGIN EXCLUSIVE")
	require.NoError(t, err)
	// The writer's flush takes every batch queued by the time it blocks on the lock, so
	// lines go in until one finds the queue full.
	i := 0
	require.Eventually(t, func() bool {
		i++
		s.Add("prod/web-1/app", logstest.Stamped(time.Duration(1+i)*time.Second, "behind"))
		return s.FollowsClosed("prod/web-1/app") >= 1
	}, testutil.Timeout, time.Millisecond, "prod/web-1/app's stream to end")
	_, err = lock.ExecContext(t.Context(), "ROLLBACK")
	require.NoError(t, err)
	require.NoError(t, lock.Close())
}

// A tailer whose batch the writer cannot take within WriteTick closes its chunk at
// its last committed line and reads again from now: the lines between are a live gap
// below its new start.
func TestATailerTheWriterCannotKeepUpWithReadsFromNow(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	dir := t.TempDir()
	ret := testRetention
	ret.WriteBatch, ret.WriteQueue = 1, 1
	svc, _ := serviceIn(t, f, s, dir, ret)
	_, _, row := filed(t, svc, f)
	committed := pinged(t, svc, f, row)
	attach(t, svc, f, web1Since(0))
	s.Add("prod/web-1/app", logstest.Stamped(time.Second, "kept"))
	committed()

	stallWriter(t, s, dir)

	awaitReadAgain(t, s, "prod/web-1/app", "2026-10-08T11:00:00Z")
	start := tailStart(svc, f.active.Cache.ID, row)
	require.NotNil(t, start)
	assert.Equal(t, logstore.Pos{TS: at(time.Hour).UnixNano(), Ord: -1}, *start)
	for _, c := range chunksOf(t, svc, f, "web-1", "app") {
		assert.False(t, c.Open, "the chunk the writer fell behind on is closed")
	}
}

// A tailer in its grace that falls behind the writer ends instead of reading again
// from now, its grace timer stopped: nobody is reading it, so it stops competing for
// the writer. The next tail asking for its stream starts a tailer afresh.
func TestATailerInItsGraceThatFallsBehindEnds(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	dir := t.TempDir()
	ret := testRetention
	ret.WriteBatch, ret.WriteQueue = 1, 1
	svc, _ := serviceIn(t, f, s, dir, ret)
	svc.grace = time.Hour
	_, _, row := filed(t, svc, f)
	committed := pinged(t, svc, f, row)
	h := attach(t, svc, f, web1Since(0))
	s.Add("prod/web-1/app", logstest.Stamped(time.Second, "kept"))
	committed()
	h.Release()

	stallWriter(t, s, dir)

	testutil.Wait(t, h.Done(), "the tailer to end")
	require.NoError(t, h.Err())
	assert.Nil(t, tailStart(svc, f.active.Cache.ID, row), "no tailer reads on")
	h.t.r.mu.Lock()
	assert.Nil(t, h.t.grace, "its grace timer is stopped")
	h.t.r.mu.Unlock()
	attach(t, svc, f, web1Since(0))
	assert.NotNil(t, tailStart(svc, f.active.Cache.ID, row), "a tailer afresh")
}

// A tailer in its grace holds its stream's row, so a sweep that reads the pod as gone
// leaves it while the tailer may still write to it.
func TestATailerInItsGraceHoldsItsRow(t *testing.T) {
	t.Parallel()
	backend := newFakeBackend()
	backend.set("web-1/app", fakeRead{wait: never})
	svc, f := serviceOn(t, backend)
	svc.grace = time.Hour
	everyPodGone(svc)
	h := attach(t, svc, f, web1Since(0))
	backend.opened.Await(t, "the tailer's read")
	h.Release()

	sweepFile(t, svc, f)

	assert.Len(t, rowsOf(t, svc, f, "web-1"), 1)
}

// A tailer whose write fails ends with the failure, so the lines the writer lost are a
// live gap a page fills rather than a range the tailer would cover as its own.
func TestATailerWhoseWriteFailsEnds(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	dir := t.TempDir()
	svc, _ := serviceIn(t, f, s, dir, testRetention)
	_, _, row := filed(t, svc, f)
	committed := pinged(t, svc, f, row)
	h := attach(t, svc, f, web1Since(0))
	s.Add("prod/web-1/app", logstest.Stamped(time.Second, "kept"))
	committed()

	db, err := sql.Open("sqlite", filepath.Join(dir, "11.db"))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, db.Close()) })
	_, err = db.ExecContext(t.Context(), `CREATE TRIGGER refuse BEFORE INSERT ON lines BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	require.NoError(t, err)
	s.Add("prod/web-1/app", logstest.Stamped(2*time.Second, "lost"))
	testutil.Wait(t, h.Done(), "the tailer to end")
	require.Error(t, h.Err())
	assert.Equal(t, kubelet.FailTransient, kubelet.FailureKind(h.Err()))
	assert.Nil(t, tailStart(svc, f.active.Cache.ID, row), "no tailer holds the stream")

	_, err = db.ExecContext(t.Context(), `DROP TRIGGER refuse`)
	require.NoError(t, err)
	page, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: podView("web-1"), PageFrom: PageFromFirst, PageSize: 10})
	require.NoError(t, err)
	assert.Equal(t, []string{"kept", "lost"}, messages(page.Records))
}

// A tail's walk reads a tailer's start holding one of the file's reader connections,
// and the registry holds its lock while a start reads the file, so reading the start
// takes no lock.
func TestATailersStartIsReadWithoutTheRegistrysLock(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	h := attach(t, svc, f, web1Since(0))

	h.t.r.mu.Lock()
	defer h.t.r.mu.Unlock()
	read := make(chan logstore.Pos, 1)
	go func() { read <- h.Start() }()
	assert.Equal(t, web1Since(0), testutil.Recv(t, read, "the start"))
}

// fills is every request for key that reads no tail: a page's or a tail's fill.
func fills(s *logstest.Server, key string) int {
	n := 0
	for _, q := range s.RequestsOf(key) {
		if q.Get("follow") != "true" {
			n++
		}
	}
	return n
}

// A page crosses every gap past a running tailer's start, filling none of them, and
// fills the range below the start, which the tailer never reads: before the tailer has
// written it ends at the start, and once the tailer has written, it reads to the
// tailer's last line.
func TestAPageCrossesWhatATailerHolds(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", logstest.Stamped(0, "0"), logstest.Stamped(time.Second, "1"), logstest.Stamped(5*time.Second, "below the start"))
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	row := seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: fileLines(0, time.Second), AtBeginning: true})
	committed := pinged(t, svc, f, row)
	attach(t, svc, f, web1Since(time.Hour))
	first := FetchRequest{Scope: podView("web-1"), PageFrom: PageFromFirst, PageSize: 10}

	page, err := svc.Fetch(t.Context(), "7", first)
	require.NoError(t, err)
	assert.Equal(t, []string{"0", "1", "below the start"}, messages(page.Records))
	assert.Equal(t, 1, fills(s, "prod/web-1/app"), "the range below the start filled")
	committed() // the fill's

	s.Add("prod/web-1/app", logstest.Stamped(time.Hour+time.Second, "tailed"))
	committed()
	page, err = svc.Fetch(t.Context(), "7", first)
	require.NoError(t, err)
	assert.Equal(t, []string{"0", "1", "below the start", "tailed"}, messages(page.Records))
	assert.Equal(t, 2, fills(s, "prod/web-1/app"), "the range below the start filled again, and nothing past it")
}

// A Tail page from the end crosses the range past a quiet tailer's start and fills the
// history below it, which the tailer never reads.
func TestATailPageFillsBelowAQuietTailersStart(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", logstest.Stamped(0, "0"), logstest.Stamped(time.Second, "1"), logstest.Stamped(5*time.Second, "below the start"))
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: fileLines(0, time.Second), AtBeginning: true})
	attach(t, svc, f, web1Since(time.Hour))

	page, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: podView("web-1"), PageFrom: PageFromLast, PageSize: 10})
	require.NoError(t, err)
	assert.Equal(t, []string{"0", "1", "below the start"}, messages(page.Records))
}

// A Tail page cut by its limit inside the range below a quiet tailer's start still
// answers the newest lines of that range.
func TestATailPageCutBelowAQuietTailersStart(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", logstest.Stamped(0, "0"), logstest.Stamped(time.Second, "1"), logstest.Stamped(3*time.Second, "3"), logstest.Stamped(4*time.Second, "4"), logstest.Stamped(5*time.Second, "5"))
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: fileLines(0, time.Second), AtBeginning: true})
	attach(t, svc, f, web1Since(time.Hour))

	page, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: podView("web-1"), PageFrom: PageFromLast, PageSize: 1})
	require.NoError(t, err)
	assert.Equal(t, []string{"5"}, messages(page.Records))
}

// heldBackend is a fake backend whose following reads begin only once open closes, and
// end only once done closes, their cancel ignored, so a test can hold a tailer in
// its start or in its stop. entered fires as each read is asked for.
type heldBackend struct {
	*fakeBackend
	entered    *testutil.Probe[struct{}]
	open, done chan struct{}
}

func newHeldBackend() *heldBackend {
	b := &heldBackend{fakeBackend: newFakeBackend(), entered: testutil.NewProbe[struct{}](8), open: make(chan struct{}), done: make(chan struct{})}
	b.set("web-1/app", fakeRead{wait: b.done})
	return b
}

func (b *heldBackend) Forward(ctx context.Context, st kubelet.Log, opts kubelet.Options) *kubelet.Read {
	if !opts.Follow {
		return b.fakeBackend.Forward(ctx, st, opts)
	}
	b.entered.Fire(struct{}{})
	<-b.open
	return b.fakeBackend.Forward(context.WithoutCancel(ctx), st, opts)
}

// attachment is what one attach answered.
type attachment struct {
	h   *handle
	err error
}

// attachAsync attaches to st's tailer on r from watermark on a goroutine, answering
// on the channel returned.
func attachAsync(ctx context.Context, r *registry, st stream, row int64, watermark logstore.Pos) <-chan attachment {
	out := make(chan attachment, 1)
	go func() {
		h, err := r.attach(ctx, st, row, watermark)
		out <- attachment{h, err}
	}()
	return out
}

// A tail attaching while another starts the stream's tailer waits for that start
// and joins the tailer it made, and one whose context ends meanwhile gives up.
func TestAnAttachWaitsOnTheStartInProgress(t *testing.T) {
	t.Parallel()
	backend := newHeldBackend()
	svc, f := serviceOn(t, backend)
	// Ends the tailer before the file closes under it.
	t.Cleanup(func() { close(backend.done) })
	tg, st, row := filed(t, svc, f)
	r := svc.registryFor("7", tg)

	first := attachAsync(t.Context(), r, st, row, web1Since(0))
	backend.entered.Await(t, "the first attach to start the tailer")
	second := attachAsync(t.Context(), r, st, row, web1Since(0))
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	third := testutil.Recv(t, attachAsync(cancelled, r, st, row, web1Since(0)), "the cancelled attach")
	assert.ErrorIs(t, third.err, context.Canceled)

	close(backend.open)
	a, b := testutil.Recv(t, first, "the first attach"), testutil.Recv(t, second, "the second attach")
	require.NoError(t, a.err)
	require.NoError(t, b.err)
	t.Cleanup(a.h.Release)
	t.Cleanup(b.h.Release)
	assert.Same(t, a.h.t, b.h.t, "one tailer")
	backend.opened.Await(t, "the tailer's read")
	_, again := backend.opened.TryAwait()
	assert.False(t, again, "a second read")
}

// A tail attaching to a tailer that is stopping waits for it to end and starts
// one afresh, since a tailer started beside it would race its chunk's close; one
// whose context ends meanwhile gives up.
func TestAnAttachWaitsOnAStoppingTailer(t *testing.T) {
	t.Parallel()
	backend := newHeldBackend()
	close(backend.open)
	svc, f := serviceOn(t, backend)
	tg, st, row := filed(t, svc, f)
	r := svc.registryFor("7", tg)

	first := attach(t, svc, f, web1Since(0))
	backend.opened.Await(t, "the first tailer's read")
	first.Release()
	// The read ignores its cancel, so the tailer stays stopping until done closes.
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	third := testutil.Recv(t, attachAsync(cancelled, r, st, row, web1Since(0)), "the cancelled attach")
	assert.ErrorIs(t, third.err, context.Canceled)
	second := attachAsync(t.Context(), r, st, row, web1Since(0))

	close(backend.done)
	testutil.Wait(t, first.Done(), "the stopping tailer to end")
	b := testutil.Recv(t, second, "the second attach")
	require.NoError(t, b.err)
	t.Cleanup(b.h.Release)
	assert.NotSame(t, first.t, b.h.t, "a tailer afresh")
	backend.opened.Await(t, "a read afresh")
}

// A start that cannot take the registry's claims — the cluster's, or the file's —
// fails the attach, drops the tailer and gives back whatever it took, so the next
// attach starts afresh.
func TestAStartThatCannotHoldItsClaimsFails(t *testing.T) {
	t.Parallel()
	t.Run("cluster", func(t *testing.T) {
		t.Parallel()
		backend := newFakeBackend()
		backend.set("web-1/app", fakeRead{wait: never})
		svc, f := serviceOn(t, backend)
		tg, st, row := filed(t, svc, f)
		r := svc.registryFor("7", tg)
		f.set(func() { f.acquireErr = cluster.ErrNotConnectable })

		_, err := r.attach(t.Context(), st, row, web1Since(0))
		require.ErrorIs(t, err, kubelet.ErrRevoked)
		assert.Empty(t, r.tailers)
		assert.Nil(t, r.file, "the file given back")

		f.set(func() { f.acquireErr = nil })
		h, err := r.attach(t.Context(), st, row, web1Since(0))
		require.NoError(t, err)
		t.Cleanup(h.Release)
		backend.opened.Await(t, "the tailer's read")
	})
	t.Run("file", func(t *testing.T) {
		t.Parallel()
		backend := newFakeBackend()
		backend.set("web-1/app", fakeRead{wait: never})
		svc, f := serviceOn(t, backend)
		tg, st, row := filed(t, svc, f)
		require.NoError(t, svc.files.Close())

		_, err := svc.registryFor("7", tg).attach(t.Context(), st, row, web1Since(0))
		require.ErrorIs(t, err, logstore.ErrClosed)
		_, opened := backend.opened.TryAwait()
		assert.False(t, opened, "a read")
	})
}

// A tailer let go of ends once its grace has passed with no tail holding it.
func TestATailerStopsAtTheEndOfItsGrace(t *testing.T) {
	t.Parallel()
	backend := newFakeBackend()
	backend.set("web-1/app", fakeRead{wait: never})
	svc, f := serviceOn(t, backend)
	// The grace is the cadence under test, shrunk from the file's TailGrace.
	svc.grace = time.Millisecond
	h := attach(t, svc, f, web1Since(0))
	backend.opened.Await(t, "the tailer's read")

	h.Release()
	testutil.Wait(t, h.Done(), "the tailer to end at its grace")
}

// tailStart is the start of the tailer running on the stream row of cacheID's file,
// nil with none.
func tailStart(svc *Service, cacheID cluster.ClusterCacheID, row int64) *logstore.Pos {
	start, _ := svc.tailOf(cacheID, row)
	return start
}

// A fatal tailer ends the tail, saying why.
func TestAFatalTailerEndsTheTail(t *testing.T) {
	t.Parallel()
	backend := webPair(fakeRead{err: &kubelet.StatusError{Code: http.StatusUnauthorized, Message: "Unauthorized"}}, fakeRead{wait: never})
	svc, _ := serviceOn(t, backend)

	stream := openEndingTail(t, svc)

	assert.Equal(t, refusal.New(refusal.CodeUnauthorized, "the cluster refused to show this log: Unauthorized"), endedWith(t, stream))
}

// A transient tailer is opened again once its backoff passes.
func TestATransientTailerIsReopened(t *testing.T) {
	t.Parallel()
	backend := webPair(fakeRead{err: errors.New("connection reset")}, fakeRead{wait: never})
	svc, f := serviceOn(t, backend)
	openTail(t, svc, f)

	for of := 0; of < 2; {
		if backend.opened.Await(t, "a read to open") == "web-1/app" {
			of++
		}
	}
}

// An ended tailer stays closed until the view sees a later generation of its log,
// then is read again.
func TestAnEndedTailerWaitsForItsGeneration(t *testing.T) {
	t.Parallel()
	backend := webPair(fakeRead{err: &kubelet.StatusError{Code: http.StatusForbidden, Message: "forbidden"}}, fakeRead{wait: never})
	svc, f := serviceOn(t, backend)
	stream, _ := openTail(t, svc, f)
	awaitOpens(t, backend, 2)
	recvNotice(t, stream, "web-1's end")
	// A negative assertion, so a bounded window: a hundred retries is far past the
	// backoff a dropped stream would wait.
	testutil.NoRecv(t, backend.opened.Chan(), 100*svc.retry, "web-1 to open again")

	backend.set("web-1/app", fakeRead{lines: []logline.Record{{Timestamp: at(time.Hour + time.Second), Message: "started"}}, wait: never})
	f.store.Apply(t, webPod("web-1", "node-a", container{name: "app", restarted: true}, container{name: "istio-proxy"}))
	f.pods <- podFrame(cluster.CollectionWatchFrameModified, "web-1")

	assert.Equal(t, "started", recvLine(t, stream, "web-1's line").Message)
}

// A denied tailer ends its stream alone, and is why the tail ends once every
// stream has.
func TestADeniedTailerEndsItsStreamAlone(t *testing.T) {
	t.Parallel()
	done := make(chan struct{})
	backend := webPair(fakeRead{err: &kubelet.StatusError{Code: http.StatusForbidden, Message: "forbidden"}}, fakeRead{err: &kubelet.StatusError{Code: http.StatusNotFound, PodGone: true}, wait: done})
	svc, f := serviceOn(t, backend)
	stream, _ := openTail(t, svc, f)
	awaitOpens(t, backend, 2)
	recvNotice(t, stream, "web-1's refusal")
	// A negative assertion, so a bounded window: the tail would end on the 403
	// at once, and a hundred retries is far past it.
	testutil.NoRecv(t, stream.Frames, 100*svc.retry, "the tail to end")

	close(done)

	assert.Equal(t, refusal.New(refusal.CodeUnauthorized, "the cluster refused to show this log: forbidden"), endedWith(t, stream))
}

// recvNotice waits for stream's next frame, a notice, and answers it.
func recvNotice(t *testing.T, stream *cluster.Stream[TailFrame], what string) Notice {
	t.Helper()
	frame := testutil.Recv(t, stream.Frames, what)
	require.NotNil(t, frame.Notice, "%s: %+v", what, frame)
	return *frame.Notice
}

// A stream that ends on an error says so in a stream-skipped notice naming it:
// the server's refusal, and a second too loud to read
// (rule 5).
func TestAStreamThatEndsOnAnErrorSaysSo(t *testing.T) {
	t.Parallel()
	for name, err := range map[string]error{
		"denied":   &kubelet.StatusError{Code: http.StatusForbidden, Message: "forbidden"},
		"too loud": kubelet.LoudAt(at(time.Hour)),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, f := serviceOn(t, webPair(fakeRead{err: err}, fakeRead{wait: never}))
			stream, _ := openTail(t, svc, f)

			notice := recvNotice(t, stream, "web-1's notice")

			assert.Equal(t, skippedNotice(web1Key(), err), notice)
		})
	}
}

// A stream whose pod is gone is finished, so it says nothing; another stream's
// failure still says so. The tail ends once both have ended, so every frame
// either sent comes before its end.
func TestAStreamWhosePodIsGoneSaysNothing(t *testing.T) {
	t.Parallel()
	denied := &kubelet.StatusError{Code: http.StatusForbidden, Message: "forbidden"}
	backend := webPair(fakeRead{err: &kubelet.StatusError{Code: http.StatusNotFound, Message: `pods "web-1" not found`, PodGone: true}}, fakeRead{err: denied})
	svc, _ := serviceOn(t, backend)
	stream := openEndingTail(t, svc)

	var notices []Notice
	for {
		frame := testutil.Recv(t, stream.Frames, "a frame")
		if frame.Ended != nil {
			break
		}
		require.NotNil(t, frame.Notice, "%+v", frame)
		notices = append(notices, *frame.Notice)
	}

	assert.Equal(t, []Notice{skippedNotice(logline.StreamKey{Namespace: "prod", PodName: "web-2", ContainerName: "app"}, denied)}, notices)
}

// A stream that keeps failing says so once, however often it is tried.
func TestAFailingStreamSaysSoOnce(t *testing.T) {
	t.Parallel()
	reset := errors.New("connection reset")
	backend := webPair(fakeRead{err: reset}, fakeRead{wait: never})
	svc, f := serviceOn(t, backend)
	stream, _ := openTail(t, svc, f)

	assert.Equal(t, skippedNotice(web1Key(), reset), recvNotice(t, stream, "the failure"))
	for of := 0; of < 4; {
		if backend.opened.Await(t, "a read to open") == "web-1/app" {
			of++
		}
	}

	select {
	case frame := <-stream.Frames:
		t.Fatalf("a failing stream sent %+v again", frame)
	default:
	}
}

// A stream that fails again at a later generation says so again.
func TestAStreamFailingAgainAtALaterGenerationSaysSoAgain(t *testing.T) {
	t.Parallel()
	backend := webPair(fakeRead{err: &kubelet.StatusError{Code: http.StatusForbidden, Message: "forbidden"}}, fakeRead{wait: never})
	svc, f := serviceOn(t, backend)
	stream, _ := openTail(t, svc, f)
	recvNotice(t, stream, "the first generation's end")

	f.store.Apply(t, webPod("web-1", "node-a", container{name: "app", restarted: true}, container{name: "istio-proxy"}))
	f.pods <- podFrame(cluster.CollectionWatchFrameModified, "web-1")

	recvNotice(t, stream, "the later generation's end")
}

// webPair is a backend whose read of web-1's app is web1 and of web-2's web2.
func webPair(web1, web2 fakeRead) *fakeBackend {
	backend := newFakeBackend()
	backend.set("web-1/app", web1)
	backend.set("web-2/app", web2)
	return backend
}

// awaitOpens waits for backend to open n reads.
func awaitOpens(t *testing.T, backend *fakeBackend, n int) {
	t.Helper()
	for range n {
		backend.opened.Await(t, "a read to open")
	}
}

// A tail is refused when its log file is closed as it opens.
func TestATailWhoseFileFailsAsItOpensIsRefused(t *testing.T) {
	t.Parallel()
	svc, _ := serviceOver(t, webMirror(t), newLogServer())
	require.NoError(t, svc.files.Close())
	_, err := svc.TailFromCursor(t.Context(), "7", TailRequest{Scope: webScope})
	assert.ErrorIs(t, err, logstore.ErrClosed)
}

// A tail fails with its log file wherever the file fails under it: starting a
// tailer, walking a finished instance, or walking on past what a fill wrote, its chunks or its lines.
func TestATailFailsWithItsFile(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		view      Scope
		afterFill bool
		table     string
	}{
		"starting a tailer":           {view: webScope},
		"walking a finished instance": {view: podView("done")},
		"walking past a fill":         {view: podView("done"), afterFill: true},
		"walking a fill's lines":      {view: podView("done"), afterFill: true, table: "lines"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add("prod/web-1/app", logstest.Stamped(time.Second, "a1"))
			s.Add("prod/done/app", logstest.Stamped(time.Second, "d1"))
			dir := t.TempDir()
			svc, f := serviceIn(t, webMirror(t), s, dir, testRetention)
			f.store.Apply(t, donePod())
			fileOf(t, svc, f)
			table := cmp.Or(c.table, "chunks")
			if c.afterFill {
				svc.afterFill = func() { breakFile(t, dir, f, `DROP TABLE `+table) }
			} else {
				breakFile(t, dir, f, `DROP TABLE `+table)
			}

			stream := startTail(t, t.Context(), svc, TailRequest{Scope: c.view})

			assert.ErrorContains(t, failsWith(t, stream), "no such table: "+table)
		})
	}
}

// A tail whose mirror watches ended clean and cannot open again fails with the
// reason.
func TestATailWhoseWatchesCannotOpenAgainFails(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())
	stream, _ := openTail(t, svc, f)

	f.set(func() { f.watchObjectsErr = errors.New("no watch") })
	close(f.pods)

	assert.EqualError(t, failsWith(t, stream), "no watch")
}

// A tail whose context ends while a walk sends ends there. The stream holds one frame,
// so with the first read and nothing more, the tail waits on the third when the cancel
// lands.
func TestATailEndsWhileItSends(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/done/app", logstest.Stamped(time.Second, "1"), logstest.Stamped(2*time.Second, "2"), logstest.Stamped(3*time.Second, "3"))
	svc, f := serviceOver(t, webMirror(t), s)
	f.store.Apply(t, donePod())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	released := f.lease.released.Load()
	stream := startTail(t, ctx, svc, TailRequest{Scope: podView("done"), Since: moment(0)})

	assert.Equal(t, "1", recvLine(t, stream, "the first line").Message)
	// The tail may still be between lines: cancelled then, it never sends the second.
	require.Eventually(t, func() bool { return len(stream.Frames) == 1 }, testutil.Timeout, time.Millisecond, "the second line to fill the buffer")
	cancel()
	// The tail lets its claim go once it has ended.
	require.Eventually(t, func() bool { return f.lease.released.Load() > released }, testutil.Timeout, time.Millisecond)

	assert.Equal(t, "2", recvLine(t, stream, "the line the stream held").Message)
	assert.NoError(t, failsWith(t, stream), "a cancel ends a tail with no error")
}

// A finished instance whose fill the connection's retirement cut before its first
// line is held and read again, as any transient failure is.
func TestAFillARetirementCutIsReadAgain(t *testing.T) {
	t.Parallel()
	backend := newRetiredBackend()
	svc, f := serviceOn(t, backend)
	f.store.Apply(t, donePod())

	startTail(t, t.Context(), svc, TailRequest{Scope: podView("done")})

	backend.reads.Await(t, "the fill")
	backend.reads.Await(t, "the fill again")
}

// A catch-up page the connection's retirement cut is read again: no container failed.
func TestACatchUpPageARetirementCutIsReadAgain(t *testing.T) {
	t.Parallel()
	backend := newRetiredBackend()
	svc, _ := serviceOn(t, backend)
	svc.retry = time.Millisecond

	startTail(t, t.Context(), svc, TailRequest{Scope: web1Scope, Since: moment(0)})

	// A page reads the stream three times, so a seventh read is the page read again.
	for i := range 7 {
		backend.reads.Await(t, fmt.Sprintf("read %d", i+1))
	}
}

// A walk of streams one at a time stops each later stream once an earlier one spent
// the send's allowance of lines, and walks them all on: every filed line arrives.
func TestAWalkPastItsAllowanceWalksTheRestOn(t *testing.T) {
	t.Parallel()
	svc, f := serviceOver(t, webMirror(t), newLogServer())
	moments := make([]time.Duration, tailBatch+1)
	for i := range moments {
		moments[i] = time.Duration(i) * time.Millisecond
	}
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: fileLines(moments...), AtBeginning: true})
	seed(t, svc, f, rowOf("web-2", "app"), logstore.Fill{Lines: fileLines(0), AtBeginning: true})

	stream := startTail(t, t.Context(), svc, TailRequest{Scope: webScope, Since: moment(0)})

	assert.Len(t, recvLines(t, stream, tailBatch+2), tailBatch+2)
}

// ===== A container's instances =====

const (
	web1Log      = "prod/web-1/app"
	web1Previous = web1Log + "/previous"
)

// firstWeb1Line has a tail of view, opened from now, deliver its first instance's
// first line, saying a1.
func firstWeb1Line(t *testing.T, svc *Service, f *fakeService, s *logstest.Server, view Scope) (*cluster.Stream[TailFrame], logline.Record) {
	t.Helper()
	stream, _ := openTailOf(t, svc, f, view)
	closeSnapshot(t, f, f.pods)
	s.Add(web1Log, logstest.Stamped(time.Hour+time.Second, "a1"))
	first := recvLine(t, stream, "the first instance's line")
	require.Equal(t, "a1", first.Message)
	return stream, first
}

// resolveWeb1 has the tail resolve its view with web-1 as body.
func resolveWeb1(t *testing.T, f *fakeService, body map[string]any) {
	t.Helper()
	read := testutil.NewProbe[struct{}](1)
	f.set(func() { f.mirrorRead = read })
	f.store.Apply(t, body)
	sendPod(t, f, "web-1")
	read.Await(t, "the pod's resolve")
	f.set(func() { f.mirrorRead = nil })
}

// gapped asserts rec carries a hole from the line stamped after to itself.
func gapped(t *testing.T, rec logline.Record, after time.Time) {
	t.Helper()
	require.NotNil(t, rec.Gap, "%s carries no gap", rec.Message)
	assert.Equal(t, logline.Gap{After: after, Before: rec.Timestamp}, *rec.Gap)
}

// A view of a container's current and previous logs, opened after a restart, reads
// each instance once and in restart order, whatever the instances' start times, rows
// and stamps say.
func TestATailReadsAContainersInstancesInRestartOrder(t *testing.T) {
	t.Parallel()
	start := func(state map[string]any, at string) {
		for _, times := range state {
			times.(map[string]any)["startedAt"] = at
		}
	}
	for name, c := range map[string]struct {
		started  bool
		rowFirst bool
		b1       time.Duration
	}{
		"started in one second":              {started: true, b1: 3 * time.Second},
		"no start time":                      {b1: 3 * time.Second},
		"the later row filed first":          {rowFirst: true, b1: 3 * time.Second},
		"the later's line is stamped before": {b1: 1500 * time.Millisecond},
	} {
		for _, previousFirst := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, previous first %t", name, previousFirst), func(t *testing.T) {
				t.Parallel()
				s := newLogServer()
				s.Add(web1Previous, logstest.Stamped(time.Second, "a1"), logstest.Stamped(2*time.Second, "a2"))
				s.Add(web1Log, logstest.Stamped(c.b1, "b1"))
				f := webMirror(t)
				body := web1At(1)
				if c.started {
					start(appStatus(body)["state"].(map[string]any), "2026-10-08T10:00:01Z")
					start(appStatus(body)["lastState"].(map[string]any), "2026-10-08T10:00:01Z")
				}
				f.store.Apply(t, body)
				svc, _ := serviceOver(t, f, s)
				openEarly(svc)
				if c.rowFirst {
					row := rowOf("web-1", "app")
					row.ContainerID = containerID("uid-web-1", "app", 1)
					seed(t, svc, f, row)
				}

				stream := startTail(t, t.Context(), svc, TailRequest{Scope: bothSources("web-1", previousFirst), Since: moment(0)})

				assert.Equal(t, []string{"a1", "a2", "b1"}, recvLines(t, stream, 3))
				s.Add(web1Log, logstest.Stamped(time.Hour, "b2"))
				assert.Equal(t, "b2", recvLine(t, stream, "the next line, nothing repeated before it").Message)
			})
		}
	}
}

// A tail over both runs of a container that restarted in the second it finished sends a
// line a lagging mirror filed under the old run once, under the new.
func TestATailRepeatsNoLineOfARestartInsideTheFinishSecond(t *testing.T) {
	t.Parallel()
	for name, lagging := range laggingWeb1 {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, s := restartInsideASecond(t, lagging())

			stream := startTail(t, t.Context(), svc, TailRequest{Scope: web1Scope, Since: moment(0)})

			assert.Equal(t, []string{"a0", "a1", "a2", "b1", "b2"}, recvLines(t, stream, 5))
			s.Add(web1Log, logstest.Stamped(time.Hour, "b3"))
			assert.Equal(t, "b3", recvLine(t, stream, "the next line, nothing repeated before it").Message)
		})
	}
}

// A tailer a lagging mirror left on the old run, following the new one's log, keeps no
// line of the old run from a page read after the restart is known.
func TestAPageReadsAPreviousRunPastTheTailerLeftOnIt(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add(web1Log, logstest.Stamped(0, "a0"), logstest.Stamped(5100*time.Millisecond, "a1"))
	svc, f := serviceOver(t, webMirror(t), s)
	f.store.Apply(t, web1At(0))
	s.Restart(web1Log, logstest.Stamped(5800*time.Millisecond, "b1"), logstest.Stamped(6*time.Second, "b2"))
	stream := startTail(t, t.Context(), svc, TailRequest{Scope: web1Scope, Since: moment(0)})
	require.Equal(t, []string{"b1", "b2"}, recvLines(t, stream, 2), "read as the old run's")

	caughtUp := restartedWeb1()
	appStatus(caughtUp)["state"] = map[string]any{"running": map[string]any{"startedAt": "2026-10-08T10:00:05Z"}}
	f.store.Apply(t, caughtUp)

	page := fetch(t, svc, FetchRequest{Scope: web1Scope, PageFrom: PageFromFirst, PageSize: 10})
	assert.Equal(t, []string{"a0", "a1", "b1", "b2"}, messages(page.Records))
}

// tailOfWaitingWeb1 opens a tail of both logs of web-1's app container while it waits
// to restart, from the start, and has it deliver the last instance's one line, a1.
func tailOfWaitingWeb1(t *testing.T, previousFirst bool) (*logstest.Server, *fakeService, *cluster.Stream[TailFrame]) {
	t.Helper()
	s := newLogServer()
	s.Add(web1Log, logstest.Stamped(time.Second, "a1"))
	f := newMirror(t, append(webObjects(), waiting(web1At(1)))...)
	svc, _ := serviceOver(t, f, s)
	openEarly(svc)
	stream := startTail(t, t.Context(), svc, TailRequest{Scope: bothSources("web-1", previousFirst), Since: moment(0)})
	closeSnapshot(t, f, f.pods)
	require.Equal(t, "a1", recvLine(t, stream, "the last instance's line").Message)
	return s, f, stream
}

// A waiting container two sources lead to keeps the tail open, whichever comes
// first, and its next instance is read.
func TestAWaitingContainerOfTwoSourcesKeepsTheTailOpen(t *testing.T) {
	t.Parallel()
	for _, previousFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("previous first %t", previousFirst), func(t *testing.T) {
			t.Parallel()
			s, f, stream := tailOfWaitingWeb1(t, previousFirst)

			restartWeb1To(t, f, s, 1, logstest.Stamped(time.Hour, "b1"))

			assert.Equal(t, "b1", recvLine(t, stream, "the next instance's line").Message)
			assert.Empty(t, s.RequestsOf(web1Previous), "read to its end already")
		})
	}
}

// An instance read to its end stays read: neither the next instance's start nor its
// end has it read again.
func TestAnInstanceReadToItsEndIsNotReadAgain(t *testing.T) {
	t.Parallel()
	s, f, stream := tailOfWaitingWeb1(t, true)
	restartWeb1To(t, f, s, 1, logstest.Stamped(time.Hour, "b1"))
	require.Equal(t, "b1", recvLine(t, stream, "the next instance's line").Message)

	f.store.Apply(t, finished(web1At(1)))
	sendPod(t, f, "web-1")
	s.End(web1Log)

	assert.Equal(t, errStopped, endedWith(t, stream))
	assert.Empty(t, s.RequestsOf(web1Previous))
}

// A previous log whose answer was empty while the view had let its pod go is not
// asked for again once the pod is back.
func TestAPreviousLogAnsweredOutOfTheViewIsAskedOnce(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	asked, release := holdFill(t, s, web1Previous)
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	svc.retry, svc.retryCap = time.Hour, time.Hour
	filled := testutil.NewSignal()
	stream, first := firstWeb1Line(t, svc, f, s, webScope)
	dropWeb1IntoBackoff(t, svc, f, s)
	svc.afterFill = func() { filled.Fire() }
	restartWeb1To(t, f, s, 1, logstest.Stamped(time.Hour+3*time.Second, "b1"))
	s.Clear(web1Previous)
	asked.Wait(t, "the previous log")

	orphan := web1At(1)
	orphan["metadata"].(map[string]any)["ownerReferences"] = []any{controller("apps/v1", "ReplicaSet", "other", "uid-other")}
	resolveWeb1(t, f, orphan)
	close(release)
	filled.Wait(t, "the previous log's answer")
	resolveWeb1(t, f, web1At(1))

	gapped(t, recvLine(t, stream, "the new instance's line"), first.Timestamp)
	assert.Len(t, s.RequestsOf(web1Previous), 1)
}

// tailOfAStalledRestart opens a tail of web-1's app container that sent a1 and lost
// a2, then restarts it: the previous log's answer waits for release, and b1, stamped
// before a2, is in the file.
func tailOfAStalledRestart(t *testing.T) (*logstest.Server, *fakeService, *Service, *cluster.Stream[TailFrame], chan struct{}) {
	t.Helper()
	s := newLogServer()
	asked, release := holdFill(t, s, web1Previous)
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	svc.retry, svc.retryCap = time.Hour, time.Hour
	stream, _ := firstWeb1Line(t, svc, f, s, webScope)
	dropWeb1IntoBackoff(t, svc, f, s)
	s.Add(web1Log, logstest.Stamped(time.Hour+2*time.Second, "a2"))
	restartWeb1To(t, f, s, 1, logstest.Stamped(time.Hour+1500*time.Millisecond, "b1"))
	asked.Wait(t, "the previous log")
	later := rowID(t, svc, f, "web-1", "app", 1)
	require.Eventually(t, func() bool {
		chunks, err := fileOf(t, svc, f).Chunks(t.Context(), later, "")
		return err == nil && len(chunks) > 0
	}, testutil.Timeout, time.Millisecond, "the new instance's line in the file")
	return s, f, svc, stream, release
}

// The new instance's lines wait for the old one's, though its tailer wrote them
// first.
func TestALaterInstanceWaitsForTheEarlier(t *testing.T) {
	t.Parallel()
	_, _, _, stream, release := tailOfAStalledRestart(t)
	// A negative assertion, so a bounded window: the walk follows the commit at once.
	testutil.NoRecv(t, stream.Frames, 100*time.Millisecond, "a line of the later instance")

	close(release)

	assert.Equal(t, []string{"a2", "b1"}, recvLines(t, stream, 2))
}

// An instance's lines sent before a restart are not previous and the ones after are,
// under one container's name.
func TestARestartMakesAnInstancesNextLinesPrevious(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	svc.retry, svc.retryCap = time.Hour, time.Hour
	stream, first := firstWeb1Line(t, svc, f, s, webScope)
	dropWeb1IntoBackoff(t, svc, f, s)
	s.Add(web1Log, logstest.Stamped(time.Hour+2*time.Second, "a2"))

	restartWeb1To(t, f, s, 1, logstest.Stamped(time.Hour+3*time.Second, "b1"))

	recs := recvRecords(t, stream, 2)
	require.Equal(t, []string{"a2", "b1"}, messages(recs))
	assert.Equal(t, web1Key(), first.Stream)
	after := web1Key()
	after.Previous = true
	assert.Equal(t, after, recs[0].Stream)
	assert.Equal(t, first.ContainerID, recs[0].ContainerID)
	assert.Equal(t, web1Key(), recs[1].Stream)
}

// A later instance whose read the cluster refuses while it waits its turn still sends
// what its tailer saved, then says why it stopped.
func TestARefusedLaterInstanceSendsItsSavedLines(t *testing.T) {
	t.Parallel()
	s, f, svc, stream, release := tailOfAStalledRestart(t)
	s.SetRefusal(web1Log, &logstest.Denial{Code: http.StatusForbidden, Message: "forbidden"})
	endWeb1sTailer(t, svc, f, s, 1)

	close(release)

	assert.Equal(t, []string{"a2", "b1"}, recvLines(t, stream, 2))
	assert.Contains(t, recvNotice(t, stream, "the running log's refusal").Message, "forbidden")
}

// tailOfTwoInstances is a tail of both logs of web-1's app container after a restart,
// from the start, its two readers made and nothing read. The previous log is a1, whole
// in the file, and the running one's b1 is in the file.
func tailOfTwoInstances(t *testing.T, s *logstest.Server) (f *cursorTail, previous, current *instanceReader, out chan TailFrame) {
	t.Helper()
	mirror := webMirror(t)
	mirror.store.Apply(t, web1At(1))
	svc, fake := serviceOver(t, mirror, s)
	f, tg, _ := resolvedTail(t, t.Context(), svc, fake, bothSources("web-1", true))
	for instance, message := range []string{"a1", "b1"} {
		row := rowOf("web-1", "app")
		row.ContainerID = containerID("uid-web-1", "app", instance)
		line := logstore.Line{TS: at(time.Hour + time.Duration(instance+1)*time.Second).UnixNano(), Message: message}
		seed(t, svc, fake, row, logstore.Fill{Lines: []logstore.Line{line}, AtBeginning: true, AtEnd: instance == 0})
	}
	require.NoError(t, f.admit(t.Context(), tg.streams))
	out = make(chan TailFrame, 8)
	f.out, f.maxMessage, f.names = out, 1024, []string{"kubelet"}
	readers := f.wanted[0].readers
	require.Len(t, readers, 2)
	t.Cleanup(func() {
		for _, rd := range readers {
			rd.letGo()
		}
	})
	return f, readers[0], readers[1], out
}

// A refusal of a later instance is kept for its turn, with no read made meanwhile: its
// saved lines go out first, then the notice.
func TestARefusalWaitsForTheReadersTurn(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f, previous, current, out := tailOfTwoInstances(t, s)
	previous.hold = &wait{rd: previous}
	saved := logstore.Pos{TS: at(time.Hour + 2*time.Second).UnixNano()}
	current.saved = &tailedStretch{start: current.wm, committed: saved}

	require.NoError(t, f.failed(t.Context(), current, &kubelet.StatusError{Code: http.StatusForbidden, Message: "forbidden"}))

	assert.Nil(t, current.hold)
	assert.Empty(t, out)
	require.NoError(t, f.reconcile(t.Context()))
	assert.Nil(t, current.h, "not asked for again")

	previous.hold = nil
	previous.finish()
	require.NoError(t, f.walkContainers(t.Context(), current.c))

	require.Len(t, out, 2)
	assert.Equal(t, "b1", (<-out).Record.Message)
	assert.Contains(t, (<-out).Notice.Message, "forbidden")
	assert.Equal(t, readerStopped, current.state)
	assert.Empty(t, s.RequestsOf(web1Log))
}

// A reader refused while it waits its turn is read again once the view sees its
// instance at another generation.
func TestAWaitingRefusalIsDroppedAtAnotherGeneration(t *testing.T) {
	t.Parallel()
	f, previous, current, _ := tailOfTwoInstances(t, newLogServer())
	previous.hold = &wait{rd: previous}
	current.saved = &tailedStretch{start: current.wm, committed: current.wm}
	require.NoError(t, f.failed(t.Context(), current, &kubelet.StatusError{Code: http.StatusForbidden}))
	require.Equal(t, readerRefused, current.state)

	terminated := current.st
	terminated.gen.state = stateTerminated
	current.c.see(terminated)
	current.resume()

	assert.Equal(t, readerAsking, current.state)
	assert.NoError(t, current.failure)
}

// A refused reader that comes to a stretch the file lacks before its saved lines fails
// there: the cluster refuses the read of that stretch too.
func TestAWaitingRefusalFailsAtAGapBeforeItsSavedLines(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f, previous, current, out := tailOfTwoInstances(t, s)
	previous.hold = &wait{rd: previous}
	late := logstore.Line{TS: at(2 * time.Hour).UnixNano(), Message: "b2"}
	row := rowOf("web-1", "app")
	row.ContainerID = current.st.gen.instance
	seed(t, f.s, f.s.clusters.(*fakeService), row, logstore.Fill{Lines: []logstore.Line{late}})
	current.wm = logstore.Pos{TS: at(time.Hour + 2*time.Second).UnixNano()}
	current.saved = &tailedStretch{start: late.Pos, committed: late.Pos}
	require.NoError(t, f.failed(t.Context(), current, &kubelet.StatusError{Code: http.StatusForbidden, Message: "forbidden"}))

	previous.hold = nil
	previous.finish()
	require.NoError(t, f.walkContainers(t.Context(), current.c))

	require.Len(t, out, 1)
	assert.Contains(t, (<-out).Notice.Message, "forbidden")
	assert.Equal(t, readerStopped, current.state)
	assert.Empty(t, s.RequestsOf(web1Log))
}

// A reader whose backoff ends as an earlier one is read to its end inside a reconcile
// is tailed, though nothing else happens.
func TestAReconcileThatPassesTheTurnTakesUpTheNext(t *testing.T) {
	t.Parallel()
	f, previous, current, out := tailOfTwoInstances(t, newLogServer())
	current.hold = &wait{rd: current}

	require.NoError(t, f.reconcile(t.Context()))

	require.Len(t, out, 2)
	assert.Equal(t, "a1", (<-out).Record.Message)
	assert.Equal(t, "b1", (<-out).Record.Message)
	assert.Equal(t, readerDone, previous.state)
	assert.Nil(t, current.hold)
	assert.NotNil(t, current.h)
}

// The running instance is read only while a source leads to it, though another leads
// to the instance before it.
func TestARunningInstanceNoSourceLeadsToIsNotRead(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := newMirror(t, append(webObjects(), web1At(1))...)
	svc, _ := serviceOver(t, f, s)
	scope := Scope{Sources: append(slices.Clone(webScope.Sources), bothSources("web-1", true).Sources[0])}
	stream, _ := openTailOf(t, svc, f, scope)
	s.Add(web1Log, logstest.Stamped(time.Hour+time.Second, "b1"))
	require.Equal(t, "b1", recvLine(t, stream, "the running instance's line").Message)

	orphan := web1At(1)
	orphan["metadata"].(map[string]any)["ownerReferences"] = []any{controller("apps/v1", "ReplicaSet", "other", "uid-other")}
	resolveWeb1(t, f, orphan)
	awaitClosed(t, s, web1Log)
	s.Add(web1Log, logstest.Stamped(time.Hour+2*time.Second, "b2"))
	s.Add("prod/web-2/app", logstest.Stamped(time.Hour+2*time.Second, "web-2"))
	assert.Equal(t, "web-2", recvLine(t, stream, "the other pod's line").Message)
	// A negative assertion, so a bounded window: the walk follows the commit at once.
	testutil.NoRecv(t, stream.Frames, 100*time.Millisecond, "a line of a log no source asks for")

	resolveWeb1(t, f, web1At(1))
	assert.Equal(t, "b2", recvLine(t, stream, "the line written meanwhile").Message)
}

// An instance the caller holds a line of leaves a hole when its end is lost, though
// this tail sent none of it, and the tail says why.
func TestTheLostEndOfAnInstanceTheCallerHoldsIsAGap(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	svc.retry, svc.retryCap = time.Hour, time.Hour
	stream := startTail(t, t.Context(), svc, TailRequest{Scope: webScope, Since: moment(0), Seen: seenAt("web-1", "app", time.Hour)})
	closeSnapshot(t, f, f.pods)
	require.Eventually(t, func() bool { return s.FollowsOpened(web1Log) == 1 }, testutil.Timeout, time.Millisecond, "the follow opened")
	dropWeb1IntoBackoff(t, svc, f, s)
	s.SetRefusal(web1Previous, &logstest.Denial{Code: http.StatusForbidden, Message: "forbidden"})

	restartWeb1To(t, f, s, 1, logstest.Stamped(time.Hour+3*time.Second, "b1"))

	assert.Contains(t, recvNotice(t, stream, "the notice").Message, "forbidden")
	gapped(t, recvLine(t, stream, "the new instance's line"), at(time.Hour))
}

// An old instance whose follow stays open and silent holds the new one up no longer
// than the service's instance wait, and what it may have written after its last line is a hole.
func TestASilentEarlierInstanceIsRetired(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	svc.instanceWait = 50 * time.Millisecond
	stream, first := firstWeb1Line(t, svc, f, s, webScope)

	restartWeb1To(t, f, s, 1, logstest.Stamped(time.Hour+3*time.Second, "b1"))

	gapped(t, recvLine(t, stream, "the new instance's line"), first.Timestamp)
	assert.Empty(t, s.RequestsOf(web1Previous), "a retired instance asks for nothing")
	s.Add(web1Log, logstest.Stamped(time.Hour+4*time.Second, "b2"))
	assert.Nil(t, recvLine(t, stream, "the next line").Gap)
}

// A reader's clock runs only while a later instance waits for it and no earlier one
// is being read, so neither its silence before a restart nor an earlier instance's
// read counts against it, and its progress starts the clock again.
func TestAReadersClockRunsWhileItHoldsUpALaterInstance(t *testing.T) {
	t.Parallel()
	f, a := tailReading(&instanceReader{st: runningAs("a", "a", ""), asked: true})
	f.s, f.dueHub = &Service{instanceWait: time.Hour}, mpsc.New[*wait](0, mpsc.WithKeepOpen())
	t.Cleanup(func() {
		for rd := range f.readers() {
			rd.letGo()
		}
	})
	b, c := &instanceReader{st: runningAs("b", "b", "a"), asked: true}, &instanceReader{st: runningAs("c", "c", "b"), asked: true}

	f.startClocks(t.Context())
	assert.Nil(t, a.clock, "alone")

	a.c.add(b)
	a.c.add(c)
	f.startClocks(t.Context())
	assert.NotNil(t, a.clock)
	assert.Nil(t, b.clock, "waiting for a")
	assert.Nil(t, c.clock)

	was := a.clock
	a.resetClock()
	f.startClocks(t.Context())
	assert.NotNil(t, a.clock)
	assert.NotSame(t, was, a.clock, "started again")

	b.state, c.state = readerStopped, readerStopped
	f.startClocks(t.Context())
	assert.Nil(t, a.clock, "every later one ended")
	b.state, c.state = readerAsking, readerAsking

	a.finish()
	f.startClocks(t.Context())
	assert.Nil(t, a.clock)
	assert.NotNil(t, b.clock)
	assert.Nil(t, c.clock, "the newest holds up none")
}

// tailOfARefusedPreviousLog opens a tail of both logs of web-1's app container after
// a restart, from the start. The cluster refuses its previous log, which holds a1,
// with code and message.
func tailOfARefusedPreviousLog(t *testing.T, code int, message string) (*logstest.Server, *fakeService, *cluster.Stream[TailFrame]) {
	t.Helper()
	s := newLogServer()
	s.Add(web1Previous, logstest.Stamped(time.Second, "a1"))
	s.SetRefusal(web1Previous, &logstest.Denial{Code: code, Message: message})
	f := newMirror(t, append(webObjects(), web1At(1))...)
	svc, _ := serviceOver(t, f, s)
	openEarly(svc)
	stream := startTail(t, t.Context(), svc, TailRequest{Scope: bothSources("web-1", true), Since: moment(0)})
	return s, f, stream
}

// A previous log the cluster denies says so, and is read from its start again once
// the view sees it at another generation, while no later instance has sent a line.
func TestADeniedPreviousLogIsReadAgainAtAnotherGeneration(t *testing.T) {
	t.Parallel()
	s, f, stream := tailOfARefusedPreviousLog(t, http.StatusForbidden, "forbidden")
	closeSnapshot(t, f, f.pods)
	require.Contains(t, recvNotice(t, stream, "the previous log's refusal").Message, "forbidden")

	s.SetRefusal(web1Previous, nil)
	f.store.Apply(t, finished(web1At(1)))
	sendPod(t, f, "web-1")

	assert.Equal(t, "a1", recvLine(t, stream, "the previous log's line").Message)
}

// Once a later instance has sent a line, a denied earlier one is never read again,
// whatever generation the view sees.
func TestADeniedPreviousLogIsDoneOnceALaterInstanceSends(t *testing.T) {
	t.Parallel()
	s, f, stream := tailOfARefusedPreviousLog(t, http.StatusForbidden, "forbidden")
	closeSnapshot(t, f, f.pods)
	recvNotice(t, stream, "the previous log's refusal")
	s.Add(web1Log, logstest.Stamped(time.Hour, "b1"))
	rec := recvLine(t, stream, "the running instance's line")
	require.Equal(t, "b1", rec.Message)
	assert.Nil(t, rec.Gap, "the tail sent no line of the instance before")

	s.SetRefusal(web1Previous, nil)
	f.store.Apply(t, finished(web1At(1)))
	sendPod(t, f, "web-1")
	s.End(web1Log)

	assert.Equal(t, errStopped, endedWith(t, stream))
	assert.Len(t, s.RequestsOf(web1Previous), 1)
}

// A previous log a source asks for is read again after a failure that passes.
func TestAFailingPreviousLogIsReadAgain(t *testing.T) {
	t.Parallel()
	s, _, stream := tailOfARefusedPreviousLog(t, http.StatusServiceUnavailable, "busy")
	require.Eventually(t, func() bool { return len(s.RequestsOf(web1Previous)) >= 2 }, testutil.Timeout, time.Millisecond, "the previous log asked for again")

	s.SetRefusal(web1Previous, nil)

	recvNotice(t, stream, "the failure")
	assert.Equal(t, "a1", recvLine(t, stream, "the previous log's line").Message)
}

// A previous log a source asks for that is retired after a failure says so, and the
// running instance's lines follow.
func TestARetiredPreviousLogThatFailedSaysSo(t *testing.T) {
	t.Parallel()
	mirror := webMirror(t)
	mirror.store.Apply(t, web1At(1))
	svc, fake := serviceOver(t, mirror, newLogServer())
	f, tg, _ := resolvedTail(t, t.Context(), svc, fake, bothSources("web-1", true))
	require.NoError(t, f.admit(t.Context(), tg.streams))
	previous := f.wanted[0].turn()
	previous.failure = &kubelet.StatusError{Code: http.StatusServiceUnavailable, Message: "busy"}
	previous.hold = &wait{rd: previous}
	out := make(chan TailFrame, 1)
	f.out, f.maxMessage = out, 1024
	f.out = out
	require.NoError(t, f.retire(t.Context(), previous))

	require.Len(t, out, 1)
	assert.Contains(t, (<-out).Notice.Message, "busy")
	assert.Equal(t, containerID("uid-web-1", "app", 1), f.wanted[0].turn().st.gen.instance)
}

// A previous log whose read fails after a line of it was sent is held for its retry, and
// says why once. Retired before that, it says nothing more, and the running instance's
// first line carries the hole. The test runs the tail's steps itself, so the failure always comes first.
func TestAPreviousLogThatFailsPartReadIsRetiredWithItsFailure(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.SetRefusal(web1Previous, &logstest.Denial{Code: http.StatusServiceUnavailable, Message: "busy"})
	mirror := webMirror(t)
	mirror.store.Apply(t, web1At(1))
	svc, fake := serviceOver(t, mirror, s)
	svc.retry, svc.retryCap = time.Hour, time.Hour
	for instance, message := range []string{"before", "after"} {
		row := rowOf("web-1", "app")
		row.ContainerID = containerID("uid-web-1", "app", instance)
		line := logstore.Line{TS: at(time.Hour + time.Duration(instance+1)*time.Second).UnixNano(), Message: message}
		seed(t, svc, fake, row, whole([]logstore.Line{line})...)
	}
	f, tg, _ := resolvedTail(t, t.Context(), svc, fake, bothSources("web-1", true))
	require.NoError(t, f.admit(t.Context(), tg.streams))
	out := make(chan TailFrame, 8)
	f.out, f.maxMessage, f.filled = out, 1024, make(chan fillDone)
	f.backends, f.names = []kubelet.Backend{kubelet.New(f.claim.Get)}, []string{"kubelet"}
	c := f.wanted[0]
	previous := c.turn()
	t.Cleanup(func() {
		for rd := range f.readers() {
			rd.letGo()
		}
	})

	require.NoError(t, f.walkContainers(t.Context(), c))
	require.NoError(t, f.filledGap(t.Context(), testutil.Recv(t, f.filled, "the previous log's failure")))
	require.NotNil(t, previous.hold, "held for its retry")
	require.NoError(t, f.outageDue(previous.outage.limit), "the running instance waits, so the outage's limit ends nothing")
	require.NoError(t, f.retire(t.Context(), previous))
	require.NoError(t, f.reconcile(t.Context()))

	first := testutil.Recv(t, out, "the line read before the failure").Record
	require.NotNil(t, first)
	assert.Equal(t, "before", first.Message)
	notice := testutil.Recv(t, out, "the outage's start, naming the previous log").Notice
	require.NotNil(t, notice)
	assert.Equal(t, refusal.CodeStreamSkipped, notice.Code)
	assert.Contains(t, notice.Message, "busy")
	next := testutil.Recv(t, out, "the running instance's line").Record
	require.NotNil(t, next)
	assert.Equal(t, "after", next.Message)
	gapped(t, *next, first.Timestamp)
	assert.Len(t, s.RequestsOf(web1Previous), 1)
}

// In an outage, a fill below a connected tailer's start is the try: the tailer's
// connection, or a new one's, is no recovery while the fill has not answered, so the
// limit ends the tail.
func TestAnOutagesFillBelowATailerIsItsTry(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.OnRequest = func(n int) {
		s.Mu.Lock()
		key, follow := s.Keys[n], s.Queries[n].Get("follow")
		s.Mu.Unlock()
		if key == web1Log && follow != "true" {
			<-t.Context().Done()
		}
	}
	svc, fake := serviceOver(t, webMirror(t), s)
	// The tailer starts at the file's newest line, past the reader's watermark.
	seed(t, svc, fake, rowOf("web-1", "app"), logstore.Fill{Lines: []logstore.Line{{TS: at(time.Hour + 5*time.Second).UnixNano(), Message: "newest"}}})
	f, tg, _ := resolvedTail(t, t.Context(), svc, fake, web1Scope)
	require.NoError(t, f.admit(t.Context(), tg.streams))
	f.out, f.maxMessage, f.filled = make(chan TailFrame, 8), 1024, make(chan fillDone)
	f.backends, f.names = []kubelet.Backend{kubelet.New(f.claim.Get)}, []string{"kubelet"}
	rd := f.wanted[0].turn()
	t.Cleanup(rd.letGo)
	rd.outage = &outage{limit: &wait{rd: rd}, failure: errors.New("busy"), from: rd.wm}

	require.NoError(t, f.attach(t.Context(), rd))
	testutil.Wait(t, rd.h.Opened(), "the tailer's connection")
	require.True(t, rd.outage.connected())
	f.lines, f.bytes = tailBatch, tailBatchBytes
	_, err := f.walk(t.Context(), rd)
	require.NoError(t, err)
	require.NotNil(t, rd.fill, "the fill below the tailer's start")
	assert.False(t, rd.outage.connected())

	// A tailer attached again while the fill waits is no recovery either.
	rd.dropTailer()
	require.NoError(t, f.attach(t.Context(), rd))
	testutil.Wait(t, rd.h.Opened(), "the new tailer's connection")

	assert.False(t, rd.outage.connected())
	assert.Equal(t, refusal.CodeReadFailed, codeOf(f.outageDue(rd.outage.limit)))
}

// A walk past lines is progress, whether the grep passes them or not.
func TestAWalkPastLinesStartsTheClockAgain(t *testing.T) {
	t.Parallel()
	mirror := webMirror(t)
	svc, fake := serviceOver(t, mirror, newLogServer())
	f, tg, _ := resolvedTail(t, t.Context(), svc, fake, web1Scope)
	f.scope.Grep, f.grep = "nothing", regexp.MustCompile("nothing")
	seed(t, svc, fake, rowOf("web-1", "app"), whole(fileLines(time.Hour+time.Second))...)
	require.NoError(t, f.admit(t.Context(), tg.streams))
	rd := f.wanted[0].turn()
	rd.clock = &wait{rd: rd}
	f.lines, f.bytes = tailBatch, tailBatchBytes

	_, err := f.walk(t.Context(), rd)

	require.NoError(t, err)
	assert.Empty(t, f.batch)
	assert.Nil(t, rd.clock)
}

// A wait or a fill its reader let go of, and the end of a tailer it let go of, change
// nothing when they come.
func TestALateAnswerChangesNothing(t *testing.T) {
	t.Parallel()
	f, a := tailReading(&instanceReader{st: runningAs("a", "a", "")})
	fill := &gapFill{rd: a, cancel: func() {}}
	a.fill, a.hold = fill, &wait{rd: a}
	a.letGo()
	a.state = readerDone
	released := false

	require.NoError(t, f.filledGap(t.Context(), fillDone{fill: fill, err: errors.New("cancelled"), release: func() { released = true }}))
	require.NoError(t, f.ended(t.Context(), &handle{}))

	assert.True(t, released)
	assert.Equal(t, readerDone, a.state)
	assert.Nil(t, a.hold)
}

// The middle one of two restarts is read though the tail never saw it run: its lines
// come before the newest instance's, and the hole before them is the lost end of the
// instance the tail was reading.
func TestATailReadsTheMiddleOfTwoRestarts(t *testing.T) {
	t.Parallel()
	const minute = time.Minute
	for name, seen := range map[string]bool{"never seen running": false, "seen while the first is read": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			f := webMirror(t)
			var asked *testutil.Signal
			var release chan struct{}
			if seen {
				asked, release = holdFill(t, s, web1Previous)
				t.Cleanup(func() { close(release) })
			}
			svc, _ := serviceOver(t, f, s)
			svc.retry, svc.retryCap = time.Hour, time.Hour
			stream, first := firstWeb1Line(t, svc, f, s, webScope)
			dropWeb1IntoBackoff(t, svc, f, s)
			middle := []string{logstest.Stamped(time.Hour+5*minute, "b1"), logstest.Stamped(time.Hour+9*minute, "b2")}
			if seen {
				restartWeb1To(t, f, s, 1, middle...)
				asked.Wait(t, "the first instance's previous log")
				// The middle instance's follow ends with it, not the newest's.
				endWeb1sTailer(t, svc, f, s, 1)
				s.Resume(web1Log)
			} else {
				s.Mu.Lock()
				s.Logs[web1Log] = middle
				s.Mu.Unlock()
			}
			restartWeb1To(t, f, s, 2, logstest.Stamped(time.Hour+15*minute, "c1"))

			recs := recvRecords(t, stream, 3)

			assert.Equal(t, []string{"b1", "b2", "c1"}, messages(recs))
			gapped(t, recs[0], first.Timestamp)
			assert.Nil(t, recs[1].Gap)
			assert.Nil(t, recs[2].Gap)
			assert.Equal(t, containerID("uid-web-1", "app", 1), recs[1].ContainerID)
		})
	}
}

// Lines another reader saved past a stretch the previous log could not serve are
// sent, the first carrying the hole, before the new instance's.
func TestSavedLinesPastAStretchNoReadServedAreSent(t *testing.T) {
	t.Parallel()
	const half = time.Hour + 30*time.Minute
	for name, stalled := range map[string]bool{"refused": false, "stalled": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			if stalled {
				_, release := holdFill(t, s, web1Previous)
				t.Cleanup(func() { close(release) })
			}
			f := webMirror(t)
			svc, _ := serviceOver(t, f, s)
			svc.retry, svc.retryCap = time.Hour, time.Hour
			if stalled {
				svc.instanceWait = 100 * time.Millisecond
			} else {
				s.SetRefusal(web1Previous, &logstest.Denial{Code: http.StatusNotFound, Message: "gone"})
			}
			stream, first := firstWeb1Line(t, svc, f, s, webScope)
			dropWeb1IntoBackoff(t, svc, f, s)
			seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: fileLines(half)})

			restartWeb1To(t, f, s, 1, logstest.Stamped(half+time.Minute, "b1"))

			if !stalled {
				assert.Contains(t, recvNotice(t, stream, "the notice").Message, "gone")
			}
			saved := recvLine(t, stream, "the saved line")
			assert.Equal(t, strconv.Itoa(int(half/time.Second)), saved.Message)
			gapped(t, saved, first.Timestamp)
			next := recvLine(t, stream, "the new instance's line")
			assert.Equal(t, "b1", next.Message)
			assert.Nil(t, next.Gap)
			if !stalled {
				assert.Len(t, s.RequestsOf(web1Previous), 1)
			}
		})
	}
}

// A tail lets go of the row of an instance it has read to its end, so a sweep can
// take a gone pod's while the tail runs.
func TestATailLetsGoOfTheRowOfAnInstanceItHasRead(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := newMirror(t, append(webObjects(), finished(web1()))...)
	svc, _ := serviceOver(t, f, s)
	stream, _ := openTail(t, svc, f)
	everyPodGone(svc)

	require.Eventually(t, func() bool {
		sweepFile(t, svc, f)
		return len(rowsOf(t, svc, f, "web-1")) == 0
	}, testutil.Timeout, time.Millisecond, "the row swept")
	assert.Len(t, rowsOf(t, svc, f, "web-2"), 1)
	s.Add("prod/web-2/app", logstest.Stamped(time.Hour+time.Second, "on"))
	assert.Equal(t, "on", recvLine(t, stream, "web-2's line").Message)
}

// A clock that runs out with the fill's answer on its way leaves the reader to take it:
// the answer is progress.
func TestAReadThatAnsweredIsNotRetired(t *testing.T) {
	t.Parallel()
	f, previous, _, out := tailOfTwoInstances(t, newLogServer())
	fill := &gapFill{rd: previous, ask: previous.st.ask(), cancel: func() {}}
	fill.answered.Store(true)
	previous.fill, previous.clock = fill, &wait{rd: previous}

	require.NoError(t, f.retire(t.Context(), previous))

	assert.Empty(t, out)
	assert.Same(t, fill, previous.fill)
	assert.Equal(t, readerAsking, previous.state)
	assert.Nil(t, previous.clock, "started afresh")
}

// A tail that goes on from a line of an instance reads none before it, though a clock
// set back stamped the one before later.
func TestATailFromALineOfAnInstanceReadsNoneBeforeIt(t *testing.T) {
	t.Parallel()
	for name, scope := range map[string]Scope{
		"previous first": bothSources("web-1", true),
		"current first":  bothSources("web-1", false),
		"a plain source": web1Scope,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add(web1Previous, logstest.Stamped(2*time.Second, "a2"))
			s.Add(web1Log, logstest.Stamped(time.Second, "b1"), logstest.Stamped(3*time.Second, "b3"))
			f := newMirror(t, append(webObjects(), web1At(1))...)
			svc, _ := serviceOver(t, f, s)
			openEarly(svc)
			a2 := logstore.Line{TS: at(2 * time.Second).UnixNano(), Message: "a2"}
			seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: []logstore.Line{a2}, AtBeginning: true, AtEnd: true})
			b1 := line("web-1", "app", time.Second, "b1")
			b1.ContainerID = containerID("uid-web-1", "app", 1)

			stream := startTail(t, t.Context(), svc, TailRequest{Scope: scope, Since: moment(0), Seen: []string{b1.Cursor()}})

			assert.Equal(t, "b3", recvLine(t, stream, "the line past the one seen").Message)
		})
	}
}

// A read given up before its first line says so when a source asked for it: nothing
// else would tell its log is missing.
func TestAReadThatNeverAnsweredIsRetiredWithANotice(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		asked, begun, filling, want bool
	}{
		"no answer":              {asked: true, filling: true, want: true},
		"no source leads to it":  {filling: true},
		"a line of it was sent":  {asked: true, begun: true, filling: true},
		"answered with no lines": {asked: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, previous, _, out := tailOfTwoInstances(t, newLogServer())
			previous.asked, previous.begun = c.asked, c.begun
			if c.filling {
				previous.fill = &gapFill{rd: previous, ask: previous.st.ask(), cancel: func() {}}
			}

			require.NoError(t, f.retire(t.Context(), previous))

			first := <-out
			require.Equal(t, c.want, first.Notice != nil)
			if c.want {
				assert.Contains(t, first.Notice.Message, errStalled.Error())
				first = <-out
			}
			assert.Equal(t, "a1", first.Record.Message)
		})
	}
}

// A refusal that comes while the reader's container is out of the view is kept: the
// log is not asked for again at the same generation, and the notice waits for the view.
func TestARefusalOutOfTheViewIsKept(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f, tg, rd, out := tailOfAFill(t, s)
	f.wanted = nil

	require.NoError(t, f.filledGap(t.Context(), fillDone{
		fill: rd.fill, out: streamFill{err: &kubelet.StatusError{Code: http.StatusForbidden, Message: "forbidden"}}, release: func() {},
	}))
	assert.Empty(t, out)

	require.ErrorContains(t, f.bring(t.Context(), tg), "forbidden")
	require.Len(t, out, 1)
	assert.Contains(t, (<-out).Notice.Message, "forbidden")
	assert.Nil(t, rd.h)
	assert.Empty(t, s.RequestsOf(web1Log))
}

// A log that broke off past lines read, while its container was out of the view, is
// kept as a refusal is: the reader asks for no more of it.
func TestALogThatBrokeOffOutOfTheViewIsKept(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	svc, fake := serviceOver(t, newMirror(t, append(webObjects(), web1At(1))...), s)
	f, tg, _ := resolvedTail(t, t.Context(), svc, fake, web1Scope)
	require.NoError(t, f.admit(t.Context(), tg.streams))
	rd := f.wanted[0].readers[0]
	require.Equal(t, askPrevious, rd.st.ask())
	rd.fill = &gapFill{rd: rd, ask: rd.st.ask(), cancel: func() {}}
	t.Cleanup(rd.letGo)
	f.wanted = nil

	require.NoError(t, f.filledGap(t.Context(), fillDone{
		fill: rd.fill, out: streamFill{fromKey: true, err: &kubelet.StatusError{Code: http.StatusBadRequest, Message: "failed to read log file"}}, release: func() {},
	}))

	assert.Equal(t, readerRefused, rd.state)
	assert.ErrorContains(t, rd.failure, "failed to read log file")
}

// A read that dropped out of the view is not held against the reader: it reads on.
func TestADropOutOfTheViewIsForgotten(t *testing.T) {
	t.Parallel()
	f, _, rd, _ := tailOfAFill(t, newLogServer())
	f.wanted = nil

	require.NoError(t, f.filledGap(t.Context(), fillDone{fill: rd.fill, out: streamFill{err: kubelet.ErrRetired}, release: func() {}}))

	assert.Equal(t, readerAsking, rd.state)
	assert.NoError(t, rd.failure)
}

// tailOfAFill is a tail of web-1's running app container whose reader has a fill in
// flight and no tailer.
func tailOfAFill(t *testing.T, s *logstest.Server) (*cursorTail, target, *instanceReader, chan TailFrame) {
	t.Helper()
	svc, fake := serviceOver(t, webMirror(t), s)
	f, tg, _ := resolvedTail(t, t.Context(), svc, fake, web1Scope)
	require.NoError(t, f.admit(t.Context(), tg.streams))
	out := make(chan TailFrame, 8)
	f.out, f.maxMessage, f.names = out, 1024, []string{"kubelet"}
	rd := f.wanted[0].readers[0]
	rd.fill = &gapFill{rd: rd, ask: rd.st.ask(), cancel: func() {}}
	t.Cleanup(rd.letGo)
	return f, tg, rd, out
}

// catchingUp is a tail of web's pods from 10:00:00, opened at 10:00:20 over twoPods.
func catchingUp(t *testing.T, s *logstest.Server) (*Service, *cluster.Stream[TailFrame]) {
	t.Helper()
	svc, _ := serviceOver(t, webMirror(t), s)
	svc.now = func() time.Time { return at(20 * time.Second) }
	return svc, startTail(t, t.Context(), svc, TailRequest{Scope: webScope, Since: moment(0)})
}

// A tail from the past sends the lines stamped before it opened in time order, then
// each new one, those stamped at the very moment it opened among them. A line a slow
// clock stamps before that moment is sent as it arrives.
func TestATailSendsItsOldLinesInTimeOrder(t *testing.T) {
	t.Parallel()
	s := twoPods()
	s.Add("prod/web-2/app", logstest.Stamped(20*time.Second, "x"), logstest.Stamped(20*time.Second, "y"), logstest.Stamped(20*time.Second, "z"))
	_, stream := catchingUp(t, s)

	assert.Equal(t, []string{"a0", "b3", "a5", "b12"}, recvLines(t, stream, 4))
	assert.Equal(t, []string{"x", "y", "z"}, recvLines(t, stream, 3))

	s.Add(web1Log, logstest.Stamped(17*time.Second, "a17, late"))
	assert.Equal(t, []string{"a17, late"}, recvLines(t, stream, 1))
	s.Add(web1Log, logstest.Stamped(21*time.Second, "a21"))
	assert.Equal(t, []string{"a21"}, recvLines(t, stream, 1))
}

// Catching up ends though a container never stops writing: what it writes meanwhile is
// live, and no line goes out twice.
func TestCatchingUpEndsUnderABusyContainer(t *testing.T) {
	t.Parallel()
	s := twoPods()
	want := []string{"a0", "b3", "a5", "b12"}
	var mu sync.Mutex
	s.OnRequest = func(n int) {
		if n < 50 {
			mu.Lock()
			defer mu.Unlock()
			want = append(want, "live "+strconv.Itoa(n))
			s.Add("prod/web-2/app", logstest.Stamped(20*time.Second+time.Duration(len(want))*time.Millisecond, "live "+strconv.Itoa(n)))
		}
	}
	_, stream := catchingUp(t, s)

	got := recvLines(t, stream, 5)
	s.Add("prod/web-2/app", logstest.Stamped(time.Minute, "last"))
	for got[len(got)-1] != "last" {
		got = append(got, recvLines(t, stream, 1)...)
	}

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, append(want, "last"), got)
}

// A line written behind the pages already sent, while the tail catches up, is on the next
// page: none is lost or sent twice.
func TestALateLineWhileCatchingUpIsSentOnce(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	var want []string
	for i := range MaxPageSize + 500 {
		want = append(want, "b"+strconv.Itoa(i))
		s.Add("prod/web-2/app", logstest.Stamped(time.Duration(i)*time.Millisecond, want[i]))
	}
	s.Add(web1Log, logstest.Stamped(0, "a0"))
	_, stream := catchingUp(t, s)

	got := recvLines(t, stream, MaxPageSize-100)
	s.Add(web1Log, logstest.Stamped(500*time.Millisecond, "late"))
	got = append(got, recvLines(t, stream, 602)...)

	assert.ElementsMatch(t, append(want, "a0", "late"), got)
}

func TestATailCatchesUpFromAPage(t *testing.T) {
	t.Parallel()
	open := func(t *testing.T) (*logstest.Server, *Service) {
		s := twoPods()
		svc, _ := serviceOver(t, webMirror(t), s)
		svc.now = func() time.Time { return at(20 * time.Second) }
		return s, svc
	}
	t.Run("next", func(t *testing.T) {
		t.Parallel()
		s, svc := open(t)
		page := fetch(t, svc, FetchRequest{Scope: webScope, PageFrom: PageFromFirst, PageSize: 2})
		stream := startTail(t, t.Context(), svc, TailRequest{Cursor: page.Page.Next})
		assert.Equal(t, []string{"a5", "b12"}, recvLines(t, stream, 2))
		s.Add(web1Log, logstest.Stamped(21*time.Second, "a21"))
		assert.Equal(t, []string{"a21"}, recvLines(t, stream, 1))
	})
	t.Run("follow", func(t *testing.T) {
		t.Parallel()
		s, svc := open(t)
		page := fetch(t, svc, FetchRequest{Scope: webScope, PageFrom: PageFromLast, PageSize: 4})
		s.Add(web1Log, logstest.Stamped(30*time.Second, "a30"), logstest.Stamped(50*time.Second, "a50"))
		s.Add("prod/web-2/app", logstest.Stamped(40*time.Second, "b40"), logstest.Stamped(60*time.Second, "b60"))
		svc.now = func() time.Time { return at(2 * time.Minute) }
		stream := startTail(t, t.Context(), svc, TailRequest{Cursor: page.Page.Follow, Seen: seenAt("web-1", "app", 30*time.Second)})
		assert.Equal(t, []string{"b40", "a50", "b60"}, recvLines(t, stream, 3))
		s.Add(web1Log, logstest.Stamped(3*time.Minute, "a180"))
		assert.Equal(t, []string{"a180"}, recvLines(t, stream, 1))
	})
}

// A tail from a page whose padding reaches back before its range, which starts after the
// tail opens, catches up on the padding's rest in time order.
func TestATailCatchesUpOnAPagesPadding(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	var want []string
	for i := range 20 {
		key, name := web1Log, "a"
		if i%2 == 1 {
			key, name = "prod/web-2/app", "b"
		}
		msg := name + strconv.Itoa(i)
		s.Add(key, logstest.Stamped(time.Duration(i)*time.Second, msg))
		want = append(want, msg)
	}
	open := func() *Service {
		svc, _ := serviceOver(t, webMirror(t), s)
		svc.now = func() time.Time { return at(30 * time.Second) }
		return svc
	}
	page := fetch(t, open(), FetchRequest{Scope: webScope, Since: new(at(time.Minute)), Before: Padding{Lines: 20}, PageFrom: PageFromFirst, PageSize: 2})
	require.Equal(t, want[:2], messages(page.Records))

	// Over a file that holds none of the lines, each container's are read apart.
	stream := startTail(t, t.Context(), open(), TailRequest{Cursor: page.Page.Next})

	assert.Equal(t, want[2:], recvLines(t, stream, 18))
}

// An unbound Pod source whose pod a catch-up page first finds is bound to that pod: one
// recreated under its name before the next page is not read.
func TestCatchingUpBindsAPodItFirstFinds(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	for i := range 3 * MaxPageSize {
		s.Add("prod/web-2/app", logstest.Stamped(time.Duration(i)*time.Second, "w"+strconv.Itoa(i)))
		if i%10 == 0 {
			s.Add("prod/db-0/app", logstest.Stamped(time.Duration(i)*time.Second, "d"+strconv.Itoa(i)))
		}
	}
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	svc.now = func() time.Time { return at(3 * MaxPageSize * time.Second) }
	first := pod("db-0", "uid-db-0", "node-a", nil, container{name: "app"})
	var pages atomic.Int32
	svc.afterFill = func() {
		switch pages.Add(1) {
		case 1:
			f.store.Apply(t, first)
		case 2:
			f.store.Delete(t, first)
			f.store.Apply(t, pod("db-0", "uid-db-0-b", "node-a", nil, container{name: "app"}))
		}
	}

	stream := startTail(t, t.Context(), svc, TailRequest{
		Sources: []ScopeSource{
			{Namespace: "prod", Kind: SourcePod, Name: "web-2"},
			{Namespace: "prod", Kind: SourcePod, Name: "db-0"},
		},
		Since: moment(0),
	})

	last := "w" + strconv.Itoa(3*MaxPageSize-1)
	var read []string
	for rec := recvLine(t, stream, "a line caught up on"); rec.Message != last; rec = recvLine(t, stream, "a line caught up on") {
		if strings.HasPrefix(rec.Message, "d") {
			read = append(read, rec.ContainerID)
		}
	}
	require.NotEmpty(t, read, "the first pod's lines")
	assert.NotContains(t, read, containerID("uid-db-0-b", "app", 0))
}

// Catching up asks for no previous log that finished before the tail's start, as the
// live part does not.
func TestCatchingUpAsksForNoPreviousLogFinishedBefore(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add(web1Previous, logstest.Stamped(time.Second, "a1"))
	s.Add(web1Log, logstest.Stamped(20*time.Minute, "b20"))
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	f.store.Apply(t, restartedWeb1())

	stream, _ := tailWeb1(t, svc, TailRequest{Since: moment(10 * time.Minute)})

	assert.Equal(t, "b20", recvLine(t, stream, "the current instance's line caught up on").Message)
	assert.Empty(t, s.RequestsOf(web1Previous))
}

// A container that keeps failing while a tail catches up ends the tail, naming it, after
// the tries a page gives it.
func TestAFailureWhileCatchingUpEndsTheTail(t *testing.T) {
	t.Parallel()
	s := twoPods()
	s.SetRefusal(web1Log, &unavailable)
	_, stream := catchingUp(t, s)

	assert.Equal(t, readFailed(web1Key(), errors.New(unavailable.Message)), endedWith(t, stream))
	assert.Len(t, s.RequestsOf(web1Log), 3)
}

// A container the user may not read is named once, though both the catching up and the
// live part ask for it, and again once it is refused another answer.
func TestADeniedContainerIsNamedOnceAcrossATail(t *testing.T) {
	t.Parallel()
	s := twoPods()
	s.SetRefusal(web1Log, &logstest.Denial{Code: http.StatusForbidden, Message: "forbidden"})
	_, stream := catchingUp(t, s)

	assert.Equal(t, skippedNotice(web1Key(), errors.New("forbidden")), recvNotice(t, stream, "web-1's refusal"))
	assert.Equal(t, []string{"b3", "b12"}, recvLines(t, stream, 2))
	require.Eventually(t, func() bool { return len(s.RequestsOf(web1Log)) >= 2 }, testutil.Timeout, time.Millisecond, "the live part's read")
	s.Add("prod/web-2/app", logstest.Stamped(30*time.Second, "b30"))
	assert.Equal(t, []string{"b30"}, recvLines(t, stream, 1))
}

// The end of a run two restarts have put out of reach is a hole on the container's first
// line caught up on.
func TestCatchingUpMarksALostEnd(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add(web1Previous, logstest.Stamped(time.Minute, "b1"))
	s.Add(web1Log, logstest.Stamped(2*time.Minute, "c1"))
	svc, _ := serviceOver(t, newMirror(t, append(webObjects(), web1At(2))...), s)

	stream := startTail(t, t.Context(), svc, TailRequest{Scope: web1Scope, Since: moment(0), Seen: seenAt("web-1", "app", time.Second)})

	first := recvLine(t, stream, "the next run's line")
	assert.Equal(t, "b1", first.Message)
	gapped(t, first, at(time.Second))
	assert.Nil(t, recvLine(t, stream, "the current run's line").Gap)
}

// A finished run that a tail caught up on whole is not asked for again.
func TestAFinishedRunIsCaughtUpOnOnce(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add(web1Previous, logstest.Stamped(time.Second, "a1"))
	s.Add(web1Log, logstest.Stamped(time.Minute, "b1"))
	svc, _ := serviceOver(t, newMirror(t, append([]map[string]any{restartedWeb1()}, webNodes()...)...), s)

	stream := startTail(t, t.Context(), svc, TailRequest{Scope: web1Scope, Since: moment(0)})

	assert.Equal(t, []string{"a1", "b1"}, recvLines(t, stream, 2))
	s.Add(web1Log, logstest.Stamped(2*time.Hour, "b2"))
	assert.Equal(t, []string{"b2"}, recvLines(t, stream, 1))
	assert.Len(t, s.RequestsOf(web1Previous), 1)
}

// While a tail catches up, a mirror syncing again is asked again, and another server's
// cache, or the cluster disabled, ends the tail as revoked.
// A tail catches up on the pod it opened on: one recreated under its name between two
// pages is not read, and the tail ends once it sees the pod gone.
func TestCatchingUpReadsThePodTheTailOpenedOn(t *testing.T) {
	t.Parallel()
	f, s := webMirror(t), newLogServer()
	svc, _ := serviceOver(t, f, s)
	for i := range MaxPageSize + 1 {
		s.Add(web1Log, logstest.Stamped(time.Minute+time.Duration(i)*time.Millisecond, "a"))
	}
	stream := startTail(t, t.Context(), svc, TailRequest{Scope: web1Scope, Since: moment(0)})
	recvLines(t, stream, 1) // the first page is read, and the next is not while this one is sent

	f.betweenReadings(func() {
		f.store.Delete(t, web1())
		f.store.Apply(t, pod("web-1", "uid-other", "node-a", nil, container{name: "app"}))
	})
	recvLines(t, stream, MaxPageSize-1)

	assert.Equal(t, refusal.New(refusal.CodeFinished, "pod prod/web-1 was deleted"), endedWith(t, stream))
}

// A container the view resolves only after the tail's catch-up began reads on from the
// line the caller saw of it.
func TestCatchingUpReadsAJoiningContainerOnFromItsSeen(t *testing.T) {
	t.Parallel()
	f, s := webMirror(t), newLogServer()
	svc, _ := serviceOver(t, f, s)
	for i := range MaxPageSize + 1 {
		s.Add(web1Log, logstest.Stamped(time.Minute+time.Duration(i)*time.Millisecond, "a"))
	}
	s.Add("prod/web-3/app", logstest.Stamped(2*time.Minute, "seen"), logstest.Stamped(4*time.Minute, "new"))
	stream := startTail(t, t.Context(), svc, TailRequest{Scope: webScope, Since: moment(0), Seen: seenAt("web-3", "app", 2*time.Minute)})
	recvLines(t, stream, 1) // the first page is read, and the next is not while this one is sent

	f.betweenReadings(func() { f.store.Apply(t, web3()) })
	recvLines(t, stream, MaxPageSize)

	assert.Equal(t, "new", recvLine(t, stream, "web-3's line past its seen").Message)
}

func TestCatchingUpFollowsTheMirror(t *testing.T) {
	t.Parallel()
	open := func(t *testing.T, retry time.Duration) (*fakeService, *logstest.Server, *cluster.Stream[TailFrame]) {
		f, s := webMirror(t), twoPods()
		f.frames = make(chan cluster.ClusterCollectionWatchFrame)
		svc, _ := serviceOver(t, f, s)
		svc.retry = retry
		for i := range MaxPageSize {
			s.Add("prod/web-2/app", logstest.Stamped(time.Minute+time.Duration(i)*time.Millisecond, "b"))
		}
		stream := startTail(t, t.Context(), svc, TailRequest{Scope: webScope, Since: moment(0)})
		recvLines(t, stream, 1) // the first page is read, and the next is not while this one is sent
		return f, s, stream
	}
	// refuseNextResolve has the mirror refuse the next page's resolve as syncing, and waits for it.
	refuseNextResolve := func(t *testing.T, f *fakeService, stream *cluster.Stream[TailFrame]) {
		f.betweenReadings(func() { f.set(func() { f.queryErr = cluster.ErrSyncing }) })
		read := testutil.NewProbe[struct{}](1)
		f.set(func() { f.mirrorRead = read })
		recvLines(t, stream, MaxPageSize-1)
		read.Await(t, "a resolve the mirror refuses")
	}
	disable := func(f *fakeService) {
		disabled := enabledCluster()
		disabled.Spec.Enabled = false
		f.frames <- cluster.ClusterCollectionWatchFrame{Type: cluster.CollectionWatchFrameModified, Cluster: disabled}
	}
	t.Run("syncing", func(t *testing.T) {
		t.Parallel()
		f, _, stream := open(t, time.Millisecond)
		refuseNextResolve(t, f, stream)
		f.set(func() { f.queryErr = nil })
		recvLines(t, stream, 4)
	})
	t.Run("disabled while syncing", func(t *testing.T) {
		t.Parallel()
		f, _, stream := open(t, time.Hour)
		refuseNextResolve(t, f, stream)
		disable(f)
		assert.Equal(t, kubelet.ErrRevoked, endedWith(t, stream))
	})
	t.Run("another server", func(t *testing.T) {
		t.Parallel()
		f, _, stream := open(t, time.Millisecond)
		f.betweenReadings(func() { f.set(func() { f.active.Cluster, f.active.Cache.Spec.ServerUID = recordAt("uid-2"), "uid-2" }) })
		recvLines(t, stream, MaxPageSize-1)
		assert.Equal(t, kubelet.ErrRevoked, endedWith(t, stream))
	})
	t.Run("disabled", func(t *testing.T) {
		t.Parallel()
		f, s, stream := open(t, time.Millisecond)
		asked, release := holdFill(t, s, web1Log)
		defer close(release)
		recvLines(t, stream, MaxPageSize-1)
		asked.Wait(t, "the next page's read")
		disable(f)
		assert.Equal(t, kubelet.ErrRevoked, endedWith(t, stream))
	})
}

// failing is a tail of web's pods whose read of web-1 breaks after its line a1, and whose
// notice of it has been sent. set decides how the tries after it are answered.
func failing(t *testing.T, set func(svc *Service, s *logstest.Server)) (*logstest.Server, *Service, *cluster.Stream[TailFrame]) {
	t.Helper()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	stream, _ := openTail(t, svc, f)
	s.Add(web1Log, logstest.Stamped(time.Hour+time.Second, "a1"))
	require.Equal(t, "a1", recvLine(t, stream, "web-1's line").Message)
	set(svc, s)
	s.Drop(web1Log)
	notice := recvNotice(t, stream, "web-1's failure")
	assert.Equal(t, refusal.CodeStreamSkipped, notice.Code)
	assert.Equal(t, new(refusal.Stream(web1Key())), notice.Stream)
	return s, svc, stream
}

// While a container fails, the others' lines go on; once a try works, its own arrive with
// none missing.
func TestATailGoesOnThroughAnOutage(t *testing.T) {
	t.Parallel()
	s, _, stream := failing(t, func(_ *Service, s *logstest.Server) { s.SetRefusal(web1Log, &unavailable) })

	s.Add(web1Log, logstest.Stamped(time.Hour+2*time.Second, "a2"))
	s.Add("prod/web-2/app", logstest.Stamped(time.Hour+3*time.Second, "b3"))
	assert.Equal(t, []string{"b3"}, recvLines(t, stream, 1))

	s.SetRefusal(web1Log, nil)
	s.Add(web1Log, logstest.Stamped(time.Hour+4*time.Second, "a4"))
	assert.Equal(t, []string{"a2", "a4"}, recvLines(t, stream, 2))
}

// A container that still fails at the outage's limit ends the tail, naming it: refused,
// or answering and breaking with no line. A tail opened again from the
// same start with the lines seen repeats none and misses none.
func TestAnOutagePastItsLimitEndsTheTail(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		fail    func(s *logstest.Server)
		reopens bool
	}{
		"refused": {fail: func(s *logstest.Server) { s.SetRefusal(web1Log, &unavailable) }, reopens: true},
		"breaking": {fail: func(s *logstest.Server) {
			s.Fail(web1Log, slices.Repeat([]logstest.Fault{{}}, 10_000)...)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, svc, stream := failing(t, func(svc *Service, s *logstest.Server) {
				svc.outageLimit = 50 * time.Millisecond
				tc.fail(s)
			})

			ended := endedWith(t, stream)
			assert.Equal(t, refusal.CodeReadFailed, ended.Code)
			assert.Equal(t, new(refusal.Stream(web1Key())), ended.Stream)

			if !tc.reopens {
				return
			}
			s.SetRefusal(web1Log, nil)
			s.Add(web1Log, logstest.Stamped(time.Hour+2*time.Second, "a2"))
			again := startTail(t, t.Context(), svc, TailRequest{Scope: webScope, Since: moment(time.Hour), Seen: seenAt("web-1", "app", time.Hour+time.Second)})
			assert.Equal(t, []string{"a2"}, recvLines(t, again, 1))
		})
	}
}

// The limit does not wait for a try that never answers.
func TestAnOutagesLimitEndsAHungTry(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	var hang atomic.Bool
	s.OnRequest = func(int) {
		if hang.Load() {
			<-t.Context().Done()
		}
	}
	svc, f := serviceOver(t, webMirror(t), s)
	svc.outageLimit = 50 * time.Millisecond
	stream, _ := openTail(t, svc, f)
	require.Eventually(t, func() bool { return s.FollowsOpened(web1Log) == 1 }, testutil.Timeout, time.Millisecond, "web-1 open")
	hang.Store(true)
	s.Drop(web1Log)

	recvNotice(t, stream, "web-1's failure")
	assert.Equal(t, new(refusal.Stream(web1Key())), endedWith(t, stream).Stream)
}

// A follow the server never answers is an outage: the tail names its container, and
// ends at the outage's limit.
func TestAFollowThatNeverAnswersIsAnOutage(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.OnRequest = func(n int) {
		s.Mu.Lock()
		key, follow := s.Keys[n], s.Queries[n].Get("follow")
		s.Mu.Unlock()
		if key == web1Log && follow == "true" {
			<-t.Context().Done()
		}
	}
	svc, f := serviceOver(t, webMirror(t), s)
	svc.answerWait, svc.outageLimit = time.Millisecond, 50*time.Millisecond
	stream, _ := openTailOf(t, svc, f, web1Scope)

	assert.Equal(t, "prod/web-1/app: logs: the server did not answer in time", recvNotice(t, stream, "the outage's start").Message)
	want := refusal.Refusal{Code: refusal.CodeReadFailed, Reason: "Kubetail could not read prod/web-1/app: logs: the server did not answer in time", Stream: new(refusal.Stream(web1Key()))}
	assert.Equal(t, want, endedWith(t, stream))
}

// A container that connects again and stays quiet has recovered: the limit passes, and
// its next failure is said again.
func TestAQuietReconnectionEndsAnOutage(t *testing.T) {
	t.Parallel()
	s, _, stream := failing(t, func(svc *Service, s *logstest.Server) {
		svc.steady = time.Millisecond
		s.Fail(web1Log, logstest.Fault{Denial: &unavailable})
	})

	require.Eventually(t, func() bool {
		s.Drop(web1Log)
		select {
		case frame := <-stream.Frames:
			require.NotNil(t, frame.Notice, "%+v", frame)
			return true
		default:
			return false
		}
	}, testutil.Timeout, 20*time.Millisecond, "a second outage's notice")
}

// A stream closed with no error is opened again, and nothing is said of it.
func TestACleanCloseIsNoOutage(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	stream, _ := openTail(t, svc, f)
	s.End(web1Log)
	require.Eventually(t, func() bool { return s.FollowsOpened(web1Log) >= 4 }, testutil.Timeout, time.Millisecond, "web-1 opened again")

	s.Add("prod/web-2/app", logstest.Stamped(time.Hour+time.Second, "b1"))
	assert.Equal(t, []string{"b1"}, recvLines(t, stream, 1))
}

// An answer that explains nothing ends the tail at once, naming the container.
func TestAnUnexplainedAnswerEndsTheTail(t *testing.T) {
	t.Parallel()
	odd := &kubelet.StatusError{Code: http.StatusBadRequest, Message: "not available"}
	svc, _ := serviceOn(t, webPair(fakeRead{err: odd}, fakeRead{wait: never}))
	stream := startTail(t, t.Context(), svc, TailRequest{Scope: webScope})

	assert.Equal(t, readFailed(web1Key(), odd), endedWith(t, stream))
}

// A finished container's outage ends with its fill read whole, lines or none.
func TestAFinishedContainersOutageEndsWithItsFill(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/done/app", logstest.Stamped(time.Second, "d1"))
	s.Fail("prod/done/app", logstest.Fault{Denial: &unavailable})
	svc, f := serviceOver(t, webMirror(t), s)
	openEarly(svc)
	f.store.Apply(t, donePod())
	stream := startTail(t, t.Context(), svc, TailRequest{Scope: podView("done"), Since: moment(0)})

	recvNotice(t, stream, "the failure")
	assert.Equal(t, []string{"d1"}, recvLines(t, stream, 1))
	assert.Equal(t, errStopped, endedWith(t, stream))
}

// An outage's limit leaves a connected try its steady time: one that lasts it ends the
// outage, and one that breaks first ends the tail. A read Kubetail itself cut starts no
// outage. The test runs the tail's steps itself, so their order is fixed.
func TestAnOutagesLimitLetsAConnectedTryFinish(t *testing.T) {
	t.Parallel()
	busy := errors.New("busy")
	out := func(t *testing.T) (*cursorTail, *instanceReader) {
		svc, _ := serviceOver(t, webMirror(t), newLogServer())
		rd := &instanceReader{st: stream{key: web1Key()}}
		rd.c = &containerTail{readers: []*instanceReader{rd}}
		f := &cursorTail{s: svc, out: make(chan TailFrame, 1), dueHub: mpsc.New[*wait](0, mpsc.WithKeepOpen())}
		t.Cleanup(rd.recovered)
		require.NoError(t, f.tryFailed(t.Context(), rd, kubelet.ErrRetired))
		require.Nil(t, rd.outage)
		require.NoError(t, f.tryFailed(t.Context(), rd, busy))
		opened := make(chan struct{})
		close(opened)
		f.watchTry(t.Context(), rd, opened)
		require.NoError(t, f.outageDue(rd.outage.limit), "the try is connected")
		return f, rd
	}
	t.Run("it lasts", func(t *testing.T) {
		t.Parallel()
		f, rd := out(t)
		steady := rd.outage.steady
		require.NoError(t, f.outageDue(steady))
		assert.Nil(t, rd.outage)
		assert.NoError(t, f.outageDue(steady), "a wait let go of may still fire")
	})
	t.Run("the next one hangs", func(t *testing.T) {
		t.Parallel()
		f, rd := out(t)
		rd.endTry()
		f.watchTry(t.Context(), rd, make(chan struct{}))
		assert.Equal(t, readFailed(rd.st.lineKey(), busy), f.outageDue(rd.outage.limit))
	})
	t.Run("it breaks", func(t *testing.T) {
		t.Parallel()
		f, rd := out(t)
		rd.endTry()
		assert.Equal(t, readFailed(rd.st.lineKey(), busy), f.tryFailed(t.Context(), rd, nil))
	})
}

// Under a grep, a lost end rides on the container's first line that matches, on a later page
// or live, past the lines of the next run that do not.
func TestALostEndWaitsForALineThatMatches(t *testing.T) {
	t.Parallel()
	for name, live := range map[string]bool{"on a later page": false, "live": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			for i := range MaxPageSize {
				s.Add("prod/web-2/app", logstest.Stamped(time.Minute+time.Duration(i)*time.Second, "x"))
			}
			s.Add(web1Previous, logstest.Stamped(time.Minute, "b1"))
			match := 30 * time.Minute
			if live {
				match = 2 * time.Hour
			}
			s.Add(web1Log, logstest.Stamped(2*time.Minute, "c1"), logstest.Stamped(match, "x, web-1"))
			svc, _ := serviceOver(t, newMirror(t, append([]map[string]any{web1At(2), web2()}, append(webObjects()[:0:0], webNodes()...)...)...), s)
			view := Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourcePod, Name: "web-1"}, {Namespace: "prod", Kind: SourcePod, Name: "web-2"}}, Grep: "x"}
			stream := startTail(t, t.Context(), svc, TailRequest{Scope: view, Since: moment(0), Seen: seenAt("web-1", "app", time.Second)})

			for {
				if rec := recvLine(t, stream, "a match"); rec.Stream.PodName == "web-1" {
					gapped(t, rec, at(time.Second))
					return
				}
			}
		})
	}
}

// Lines saved before an outage and sent during it are no try that worked: only a line past
// them ends it.
func TestSavedLinesDoNotEndAnOutage(t *testing.T) {
	t.Parallel()
	svc, f := serviceOver(t, webMirror(t), newLogServer())
	tail, tg, _ := resolvedTail(t, t.Context(), svc, f, web1Scope)
	require.NoError(t, tail.admit(t.Context(), tg.streams))
	rd := tail.wanted[0].turn()
	t.Cleanup(rd.letGo)
	tail.out, tail.lines, tail.bytes = make(chan TailFrame, 8), tailBatch, tailBatchBytes
	saved, brought := logstore.Pos{TS: at(time.Hour + time.Second).UnixNano()}, logstore.Pos{TS: at(time.Hour + 2*time.Second).UnixNano()}
	rd.saved = &tailedStretch{start: rd.wm, committed: saved}
	require.NoError(t, tail.tryFailed(t.Context(), rd, errors.New("busy")))

	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: []logstore.Line{{TS: saved.TS, Message: "saved"}}, AtBeginning: true})
	_, err := tail.walk(t.Context(), rd)
	require.NoError(t, err)
	require.Equal(t, saved, rd.wm)
	assert.NotNil(t, rd.outage)

	rd.saved = &tailedStretch{start: saved, committed: brought}
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: []logstore.Line{{TS: saved.TS, Message: "saved"}, {TS: brought.TS, Message: "brought"}}, AtBeginning: true})
	_, err = tail.walk(t.Context(), rd)
	require.NoError(t, err)
	assert.Nil(t, rd.outage)
}

// The refusal of an instance that joins its container live is said, though catching up said
// the same of the one before it.
func TestALaterInstancesRefusalIsSaidAgain(t *testing.T) {
	t.Parallel()
	svc, f := serviceOver(t, webMirror(t), newLogServer())
	tail, tg, _ := resolvedTail(t, t.Context(), svc, f, web1Scope)
	key := refusal.Stream(web1Key())
	key.Previous = true
	tail.leftOut = map[refusal.Stream]string{key: "gone"}
	require.NoError(t, tail.admit(t.Context(), tg.streams))
	assert.Len(t, tail.leftOut, 1)

	f.store.Apply(t, web1At(1))
	_, tg, _ = resolvedTail(t, t.Context(), svc, f, web1Scope)
	require.NoError(t, tail.admit(t.Context(), tg.streams))

	assert.Empty(t, tail.leftOut)
}

// The instances a tail first admits are those it caught up on, so what catching up said
// of them is no news.
func TestTheInstancesFirstAdmittedKeepWhatCatchingUpSaid(t *testing.T) {
	t.Parallel()
	svc, f := serviceOver(t, webMirror(t), newLogServer())
	f.store.Apply(t, web1At(1))
	tail, tg, _ := resolvedTail(t, t.Context(), svc, f, web1Scope)
	current, previous := refusal.Stream(web1Key()), refusal.Stream(web1Key())
	previous.Previous = true
	tail.leftOut = map[refusal.Stream]string{current: "forbidden", previous: "gone"}

	require.NoError(t, tail.admit(t.Context(), tg.streams))

	assert.Len(t, tail.leftOut, 2)
}

// A container whose pod is deleted during its outage ends no tail: the limit goes with it.
func TestADeletedPodsOutageEndsWithIt(t *testing.T) {
	t.Parallel()
	const limit = 200 * time.Millisecond
	s, svc, stream := failing(t, func(svc *Service, s *logstest.Server) {
		svc.outageLimit = limit
		s.SetRefusal(web1Log, &unavailable)
	})
	f := svc.clusters.(*fakeService)
	f.store.Delete(t, web1())
	f.pods <- podFrame(cluster.CollectionWatchFrameDeleted, "web-1")

	// A negative assertion, so a bounded window: the tail must outlive the limit.
	testutil.NoRecv(t, stream.Frames, 2*limit, "an ending")
	s.Add("prod/web-2/app", logstest.Stamped(time.Hour+time.Second, "b1"))
	assert.Equal(t, []string{"b1"}, recvLines(t, stream, 1))
}
