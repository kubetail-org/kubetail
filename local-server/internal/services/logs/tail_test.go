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
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amorey/gobus/conflate"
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

// claimsHeld counts the claims on f's cluster, and is how many are not given back:
// a tail's own and each follow's.
func claimsHeld(f *fakeService) func() int32 {
	var acquired atomic.Int32
	f.onAcquire = func() { acquired.Add(1) }
	return func() int32 { return acquired.Load() - f.lease.released.Load() }
}

// followCursor is a page's Follow over web-1's app: a live window from 10:00:00 to
// 11:00:00 with a span of padding each side, first read at 10:30:00, that passed
// web-1's line at 10:00:30.
func followCursor(t *testing.T) pageCursor {
	t.Helper()
	c := pageCursor{
		scope: web1Scope,
		window: resolvedWindow{
			Window:     Window{Since: timeAt(0), Until: timeAt(time.Hour), Before: Padding{Span: time.Second}, After: Padding{Span: time.Second}},
			resolvedAt: at(30 * time.Minute),
		},
		dir:       logline.Newer,
		positions: map[InstanceKey]position{keyOf(webStream): {Cursor: lineAt(webStream.key, 30*time.Second, 0)}},
		follow:    true,
	}
	c.start = c.window.start()
	_, err := decodeCursor(c.encode())
	require.NoError(t, err, "a cursor a page writes")
	return c
}

// A tail that cannot be served is refused with its code, before anything is read: Seen
// with no start, a Prev cursor and more than MaxStreams containers among them. (G34,
// G36)
func TestATailThatCannotBeServedIsRefused(t *testing.T) {
	t.Parallel()
	entry := logline.Encode(lineAt(webStream.key, 0, 0))
	prev := followCursor(t)
	prev.dir, prev.follow = logline.Older, false
	prev.start = prev.window.end()
	tooMany := func(t *testing.T) *fakeService {
		f := webMirror(t)
		addPods(t, f, MaxStreams-1) // with web-1 and web-2, one container over
		return f
	}
	noNodes := func(t *testing.T) *fakeService {
		return newMirror(t, webObjects()...)
	}
	for _, tc := range []struct {
		name string
		req  TailRequest
		code refusal.Code
		// mirror builds the cluster the tail reads, sharedMirror's when nil.
		mirror func(t *testing.T) *fakeService
	}{
		{name: "seen with no start", req: TailRequest{Scope: web1Scope, Seen: []string{entry}}, code: refusal.CodeConflictingParameters},
		{name: "a cursor and since", req: TailRequest{Cursor: new(followCursor(t).encode()), Since: timeAt(0)}, code: refusal.CodeConflictingParameters},
		{name: "a cursor with a scope", req: TailRequest{Scope: web1Scope, Cursor: new(followCursor(t).encode())}, code: refusal.CodeConflictingParameters},
		{name: "a prev cursor", req: TailRequest{Cursor: new(prev.encode())}, code: refusal.CodeCursorInvalid},
		{name: "a prev cursor with seen", req: TailRequest{Cursor: new(prev.encode()), Seen: []string{entry}}, code: refusal.CodeCursorInvalid},
		{name: "a cursor no page wrote", req: TailRequest{Cursor: new("token")}, code: refusal.CodeCursorInvalid},
		{name: "a seen entry no page wrote", req: TailRequest{Scope: web1Scope, Since: timeAt(0), Seen: []string{"token"}}, code: refusal.CodeCursorInvalid},
		{name: "an exclusion no page wrote", req: TailRequest{Scope: web1Scope, Excluded: []string{"token"}}, code: refusal.CodeCursorInvalid},
		{name: "a negative message cap", req: TailRequest{Scope: web1Scope, MaxMessageBytes: -1}, code: refusal.CodeBadPage},
		{name: "a grep that does not compile", req: TailRequest{Scope: Scope{Sources: web1Scope.Sources, Grep: "("}}, code: refusal.CodeBadGrep},
		{name: "a grep too long", req: TailRequest{Scope: Scope{Sources: web1Scope.Sources, Grep: strings.Repeat("a", logline.MaxGrep+1)}}, code: refusal.CodeBadGrep},
		{name: "a scope too large for a cursor", req: TailRequest{Scope: scopeOfSize(maxScopeBytes + 1)}, code: refusal.CodeBadScope},
		{name: "too many containers", req: TailRequest{Scope: webScope}, code: refusal.CodeTooMany, mirror: tooMany},
		{name: "a node label with no nodes", req: TailRequest{Scope: Scope{Sources: web1Scope.Sources, Filters: []ScopeFilter{{Field: FilterZone, Values: []string{"eu-1a"}}}}}, code: refusal.CodeNoNodes, mirror: noNodes},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mirror := sharedMirror(t)
			if tc.mirror != nil {
				mirror = tc.mirror(t)
			}
			server := newLogServer()
			svc, _ := serviceOver(t, mirror, server)

			resp, err := svc.TailFromCursor(t.Context(), "7", tc.req)
			r, ok := refusal.As(err)
			require.True(t, ok, "%v", err)
			assert.Equal(t, tc.code, r.Code)
			assert.Zero(t, resp)
			assert.Empty(t, server.Requests())
		})
	}
}

// A tail over a service whose log files are closed is the file's error, before
// anything is read.
func TestATailOverClosedLogFilesIsRefused(t *testing.T) {
	t.Parallel()
	server := newLogServer()
	svc, _ := serviceOver(t, sharedMirror(t), server)
	require.NoError(t, svc.Close())

	resp, err := svc.TailFromCursor(t.Context(), "7", TailRequest{Scope: web1Scope})

	assert.ErrorIs(t, err, logstore.ErrClosed)
	assert.Zero(t, resp)
	assert.Empty(t, server.Requests())
}

// A tail from a page's Follow takes the cursor's scope and positions, and drops its
// Until and its padding: an instance with no position starts at the window's Since. It
// runs as the request echoes it, its message cap filled, with the cursor's ResolvedAt.
// (G36, G39)
func TestATailFromAFollowTakesItsScopeAndPositions(t *testing.T) {
	t.Parallel()
	follow := followCursor(t)
	token := follow.encode()

	req, c, grep, err := tailStartCursor(TailRequest{Cursor: &token}, at(2*time.Hour))
	require.NoError(t, err)

	assert.Equal(t, TailRequest{Scope: web1Scope, Cursor: &token, MaxMessageBytes: MaxMessageBytesCap}, req)
	assert.Nil(t, grep)
	assert.Equal(t, web1Scope, c.scope)
	assert.Equal(t, logline.Newer, c.dir)
	assert.Equal(t, follow.positions, c.positions)
	assert.Equal(t, resolvedWindow{Since: timeAt(0), resolvedAt: at(30 * time.Minute)}, c.window)
	assert.Equal(t, logline.Bound{At: logline.MomentAt(at(0)), Inclusive: true}, c.start)
}

// A tail from now or from Since starts as a first page from that moment would, and
// its ResolvedAt is now. A tail from now echoes no Since: it has none. (G36)
func TestATailFromAMomentStartsAsAFirstPage(t *testing.T) {
	t.Parallel()
	now := at(20 * time.Second)
	for _, tc := range []struct {
		name  string
		since *time.Time
		start time.Time
	}{
		{name: "now", start: now},
		{name: "since", since: timeAt(0), start: at(0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sent := TailRequest{Sources: web1Scope.Sources, Grep: "even", Since: tc.since, MaxMessageBytes: 100}

			req, c, grep, err := tailStartCursor(sent, now)
			require.NoError(t, err)

			assert.Equal(t, sent, req)
			assert.Equal(t, "even", grep.String())
			assert.Equal(t, now, c.window.resolvedAt)
			assert.Equal(t, logline.Bound{At: logline.MomentAt(tc.start), Inclusive: true}, c.start)
			assert.Empty(t, c.positions)
		})
	}
}

// A tail from a Since no line can be stamped at starts at the nearest moment one can,
// and echoes that moment. (G1, G36)
func TestATailEchoesSinceAsItRuns(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		since time.Time
		want  time.Time
	}{
		{name: "before the first moment", since: minBound.Add(-time.Hour), want: minBound},
		{name: "after the last moment", since: maxBound.Add(time.Hour), want: maxBound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req, c, _, err := tailStartCursor(TailRequest{Scope: web1Scope, Since: &tc.since}, at(0))
			require.NoError(t, err)

			require.NotNil(t, req.Since)
			assert.Equal(t, tc.want, *req.Since)
			assert.Equal(t, logline.Bound{At: logline.MomentAt(tc.want), Inclusive: true}, c.start)
		})
	}
}

// A tail's message cap is the service's own when the request names none or one past
// it, as a page's.
func TestATailCapsItsMessages(t *testing.T) {
	t.Parallel()
	for _, sent := range []int{0, MaxMessageBytesCap + 1} {
		req, _, _, err := tailStartCursor(TailRequest{Scope: web1Scope, MaxMessageBytes: sent}, at(0))
		require.NoError(t, err)
		assert.Equal(t, MaxMessageBytesCap, req.MaxMessageBytes)
	}
}

// Seen merges into a tail's start, the newer line of an instance standing. An entry
// older than the start still applies, though a page's would not, and so does one
// beside a cursor whose After was counted, which a page refuses. (G33, G36, G43)
func TestATailTakesSeenBesideAnyStart(t *testing.T) {
	t.Parallel()
	follow := followCursor(t)
	countedAfter := follow
	countedAfter.window.After, countedAfter.passedAfter = Padding{Lines: 2}, 1
	_, err := decodeCursor(countedAfter.encode())
	require.NoError(t, err, "a cursor a page writes")

	for _, tc := range []struct {
		name string
		req  TailRequest
		seen []logline.Cursor
		want map[InstanceKey]logline.Cursor
	}{
		{
			name: "an older line than the start",
			req:  TailRequest{Scope: webScope, Since: timeAt(time.Minute)},
			seen: []logline.Cursor{lineAt(webStream.key, 10*time.Second, 0)},
			want: map[InstanceKey]logline.Cursor{keyOf(webStream): lineAt(webStream.key, 10*time.Second, 0)},
		},
		{
			name: "an older line than the cursor's position",
			req:  TailRequest{Cursor: new(follow.encode())},
			seen: []logline.Cursor{lineAt(webStream.key, 10*time.Second, 0), lineAt(web2Stream.key, 5*time.Second, 1)},
			want: map[InstanceKey]logline.Cursor{keyOf(webStream): lineAt(webStream.key, 30*time.Second, 0), keyOf(web2Stream): lineAt(web2Stream.key, 5*time.Second, 1)},
		},
		{
			name: "a newer line beside a counted after",
			req:  TailRequest{Cursor: new(countedAfter.encode())},
			seen: []logline.Cursor{lineAt(webStream.key, 30*time.Second, 1)},
			want: map[InstanceKey]logline.Cursor{keyOf(webStream): lineAt(webStream.key, 30*time.Second, 1)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, line := range tc.seen {
				tc.req.Seen = append(tc.req.Seen, logline.Encode(line))
			}

			_, c, _, err := tailStartCursor(tc.req, at(time.Hour))
			require.NoError(t, err)

			got := map[InstanceKey]logline.Cursor{}
			for key, p := range c.positions {
				got[key] = p.Cursor
			}
			assert.Equal(t, tc.want, got)
			assert.Zero(t, c.passedBefore)
			assert.Zero(t, c.passedAfter)
		})
	}
}

// A tail runs with the request's exclusions merged with its cursor's. (G29, G36)
func TestATailTakesTheRequestsExclusions(t *testing.T) {
	t.Parallel()
	web1, web2 := exclusionOf(webStream), exclusionOf(web2Stream)
	follow := followCursor(t)
	follow.excluded = []Exclusion{web1}
	token := follow.encode()

	_, c, _, err := tailStartCursor(TailRequest{Cursor: &token, Excluded: []string{web2.Encode()}}, at(time.Hour))
	require.NoError(t, err)

	assert.Equal(t, []Exclusion{web1, web2}, c.excluded)
}

// savesOf is how many lines the file holds of row: the commits of a follow a test
// fakes by writing one line to the file at a time.
func savesOf(t *testing.T, file *logstore.Store, row int64) func() uint64 {
	return func() (n uint64) {
		assert.NoError(t, file.Read(t.Context(), func(rd logstore.Reader) error {
			return rd.Lines(row, logstore.Oldest, logstore.Newest, func(logstore.Line) bool {
				n++
				return true
			})
		}))
		return n
	}
}

// openTail is a tail of req over svc at 11:00:00, opened as TailFromCursor opens one,
// with ctx, and open's error. What it holds is given back when the test ends.
func openTail(ctx context.Context, t *testing.T, svc *Service, req TailRequest) (*tail, error) {
	t.Helper()
	req, c, grep, err := tailStartCursor(req, at(time.Hour))
	require.NoError(t, err)
	resolved, err := resolveScope(t.Context(), svc.clusters, "7", "", c.scope, true)
	require.NoError(t, err)
	reg, err := svc.registry("7", resolved.cacheID, resolved.serverUID)
	require.NoError(t, err)
	claim, err := kubelet.Open(t.Context(), svc.clusters, "7", resolved.serverUID, svc.set.retry)
	require.NoError(t, err)
	tl := newTail(svc, "7", claim, reg, c, grep, req)
	t.Cleanup(tl.close)
	return tl, tl.open(ctx, resolved)
}

// catchingUp is a tail of scope over svc from since, opened, as open leaves one to
// catch up.
func catchingUp(t *testing.T, svc *Service, scope Scope, since time.Duration) *tail {
	t.Helper()
	tl, err := openTail(t.Context(), t, svc, TailRequest{Scope: scope, Since: timeAt(since)})
	require.NoError(t, err)
	return tl
}

// caughtUp is every frame tl's catching up sends, which must not fail.
func caughtUp(t *testing.T, tl *tail) []TailFrame {
	t.Helper()
	out := make(chan TailFrame, 10_000)
	require.NoError(t, tl.catchUp(t.Context(), out))
	close(out)
	var frames []TailFrame
	for f := range out {
		frames = append(frames, f)
	}
	return frames
}

// linesOf is the stamps of frames' lines, and the codes of their notices.
func linesOf(frames []TailFrame) (lines []string, notices []refusal.Code) {
	lines = []string{}
	for _, f := range frames {
		if f.Record != nil {
			lines = append(lines, f.Record.Timestamp.Sub(at(0)).String()+" "+f.Record.Message)
		} else {
			notices = append(notices, f.Notice.Code)
		}
	}
	return lines, notices
}

// tailReaderOf is tl's reader of pod's app container.
func tailReaderOf(t *testing.T, tl *tail, pod string) *tailReader {
	t.Helper()
	for tr := range tl.readers() {
		if tr.r.st.key.PodName == pod {
			return tr
		}
	}
	require.FailNow(t, "no reader of "+pod)
	return nil
}

// twoWebs is the log server of the step's example: web-1 writes at 10:00:00 and
// 10:00:05, web-2 at 10:00:03 and 10:00:12.
func twoWebs() *logstest.Server {
	s := newLogServer()
	s.Add("prod/web-1/app", logstest.Stamped(0, "a"), logstest.Stamped(5*time.Second, "b"))
	s.Add("prod/web-2/app", logstest.Stamped(3*time.Second, "c"), logstest.Stamped(12*time.Second, "d"))
	return s
}

// A probe that meets a fatal answer, or whose tail is cancelled, fails the open: it
// excludes no instance (G42).
func TestAProbeThatCannotGoOnFailsTheTail(t *testing.T) {
	t.Parallel()
	svc, _ := serviceOver(t, sharedMirror(t), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	for name, tc := range map[string]struct {
		ctx  context.Context
		want error
	}{
		"a fatal answer":   {t.Context(), refusal.New(refusal.CodeUnauthorized, "")},
		"a cancelled tail": {cancelled, context.Canceled},
	} {
		t.Run(name, func(t *testing.T) {
			tl, err := openTail(tc.ctx, t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})

			if r, ok := refusal.As(tc.want); ok {
				got, _ := refusal.As(err)
				assert.Equal(t, r.Code, got.Code)
			} else {
				assert.ErrorIs(t, err, tc.want)
			}
			assert.Empty(t, tl.excluded)
			for tr := range tl.readers() {
				assert.Equal(t, readerReading, tr.state)
			}
		})
	}
}

// A tail cancelled while its probe fails is cancelled: the failure excludes no
// instance (G42).
func TestATailCancelledWhileProbingExcludesNoInstance(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	svc, _ := serviceOver(t, sharedMirror(t), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		cancel()
		w.WriteHeader(http.StatusServiceUnavailable)
	}))

	tl, err := openTail(ctx, t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})

	require.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, tl.excluded)
}

// A cache cleared under a tail's probe fails the open with the clear, and excludes no
// instance: the probe's GET says nothing of its log.
func TestATailWhoseCacheIsClearedWhileProbingExcludesNoInstance(t *testing.T) {
	t.Parallel()
	var svc *Service
	var f *fakeService
	var clear sync.Once
	svc, f = serviceOver(t, sharedMirror(t), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		clear.Do(func() {
			assert.NoError(t, svc.retire(int64(f.active.Cache.ID), func(int64) error { return nil }))
		})
		w.WriteHeader(http.StatusServiceUnavailable)
	}))

	tl, err := openTail(t.Context(), t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})

	assert.Equal(t, errCacheCleared, err)
	assert.Empty(t, tl.excluded)
}

// A tail whose probe meets another server is refused its open with that, though its
// context ended in the same moment and the probe answered the cancel.
func TestATailWhoseProbeMeetsAnotherServerIsRefusedItsOpen(t *testing.T) {
	t.Parallel()
	svc, f := serviceOver(t, sharedMirror(t), twoWebs())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.lease.serverUID, f.lease.asked = "uid-2", cancel

	_, err := svc.TailFromCursor(ctx, "7", TailRequest{Scope: webScope, Since: timeAt(0)})

	assert.ErrorIs(t, err, cluster.ErrIdentityMismatch)
}

// tailOf opens a tail of req over svc, and drop, which cancels it and waits for its
// frames to end. The tail is dropped when the test ends.
func tailOf(t *testing.T, svc *Service, req TailRequest) (resp TailResponse, drop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	resp, err := svc.TailFromCursor(ctx, "7", req)
	require.NoError(t, err)
	drop = func() {
		cancel()
		for range resp.Frames.Frames {
		}
	}
	t.Cleanup(drop)
	return resp, drop
}

// takeFrame is the next frame of frames. A tail that ended with no frame fails the
// test with its error.
func takeFrame(t *testing.T, frames *cluster.Stream[TailFrame]) TailFrame {
	t.Helper()
	select {
	case f, ok := <-frames.Frames:
		if !ok {
			t.Fatalf("the tail ended with no frame: %v", frames.Err())
		}
		return f
	case <-time.After(testutil.Timeout): // coverage:ignore the failsafe arm: reaching it waits out Timeout
		t.Fatal("no frame came")
		return TailFrame{}
	}
}

// describeFrame is f with what its pointers point at, for a failure message: %+v
// prints a frame's notice as an address.
func describeFrame(f TailFrame) string {
	switch {
	case f.Record != nil:
		return fmt.Sprintf("record %+v", *f.Record)
	case f.Notice != nil:
		n := *f.Notice
		s := fmt.Sprintf("notice %s %q, reason %q", n.Code, n.Message, n.Reason)
		if n.Stream != nil {
			s += fmt.Sprintf(", stream %+v", *n.Stream)
		}
		if n.Exclusion != nil {
			s += fmt.Sprintf(", exclusion %+v", *n.Exclusion)
		}
		return s
	case f.Ended != nil:
		return fmt.Sprintf("ended %+v", *f.Ended)
	}
	return "an empty frame"
}

// takeRecords is the next n frames of frames, each a record.
func takeRecords(t *testing.T, frames *cluster.Stream[TailFrame], n int) []logline.Record {
	t.Helper()
	var out []logline.Record
	for range n {
		f := takeFrame(t, frames)
		require.NotNil(t, f.Record, "a frame that is not a line: %s", describeFrame(f))
		out = append(out, *f.Record)
	}
	return out
}

// A tail from a page's Follow whose window has a counted After sends lines and drops.
// A tail from the same cursor with the line it sent as Seen is not refused, and sends
// the next line (case 6, G36, G43).
func TestATailFromACountedFollowResumesPastItsSeenLine(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", stampedLines(31, 32, 33)...)
	svc, _ := serviceOver(t, sharedMirror(t), s)
	follow := followCursor(t)
	follow.window.After = Padding{Lines: 2}
	token := follow.encode()

	first, drop := tailOf(t, svc, TailRequest{Cursor: &token})
	sent := takeRecords(t, first.Frames, 1)
	drop()
	again, _ := tailOf(t, svc, TailRequest{Cursor: &token, Seen: []string{sent[0].Cursor()}})

	assert.Equal(t, []int{31}, secondsOf(sent))
	assert.Equal(t, at(30*time.Minute), again.ResolvedAt)
	assert.Equal(t, []int{32, 33}, secondsOf(takeRecords(t, again.Frames, 2)))
}

// web-1's app ran A, then B, whose node's clock was set back. A tail drops while it
// catches up, after a line of B and before any of A, whose lines are stamped later. A
// tail from the same start with B's line as Seen sends A's lines too (case 7, G14,
// G43).
func TestATailResumedPastOneInstanceSendsAnothersLines(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", stampedLines(6, 7)...)
	s.Restart("prod/web-1/app", stampedLines(3, 4)...)
	f := webMirror(t)
	f.store.Apply(t, web1At(1))
	svc, _ := serviceOver(t, f, s)
	a, b := containerID("uid-web-1", "app", 0), containerID("uid-web-1", "app", 1)

	first, drop := tailOf(t, svc, TailRequest{Scope: web1Scope, Since: timeAt(0)})
	sent := takeRecords(t, first.Frames, 1)
	drop()
	again, _ := tailOf(t, svc, TailRequest{Scope: web1Scope, Since: timeAt(0), Seen: []string{sent[0].Cursor()}})
	records := takeRecords(t, again.Frames, 3)

	assert.Equal(t, []string{b}, instancesOf(sent))
	assert.Equal(t, []int{4, 6, 7}, secondsOf(records))
	assert.Equal(t, []string{b, a, a}, instancesOf(records))
}

// A tail from a page's Next with two pages left sends those lines in time order: it
// drops the window's Until and catches up to each instance's edge (case 16, G37).
func TestATailFromANextSendsThePagesLeft(t *testing.T) {
	t.Parallel()
	svc, _ := serviceOver(t, sharedMirror(t), webServer())
	req := FetchRequest{Scope: webScope, PageFrom: PageFromFirst, Since: timeAt(0), Until: timeAt(time.Minute), PageSize: 1}
	first, err := svc.Fetch(t.Context(), "7", req)
	require.NoError(t, err)
	second, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: first.Page.Next, PageSize: 1})
	require.NoError(t, err)
	require.Equal(t, []int{3}, secondsOf(second.Records))

	tl, _ := tailOf(t, svc, TailRequest{Cursor: second.Page.Next})

	assert.Equal(t, webScope, tl.Request.Scope)
	assert.Equal(t, []int{5, 12}, secondsOf(takeRecords(t, tl.Frames, 2)))
}

// A tail watches the pods of its view's namespaces and each workload kind between its
// sources and their pods, and the nodes only when a filter names a node's label. A
// tail that ends gives back its watches and its claim.
func TestATailWatchesWhatCanMoveItsView(t *testing.T) {
	t.Parallel()
	zone := Scope{Sources: webScope.Sources, Filters: []ScopeFilter{{Field: FilterZone, Values: []string{"eu-1a"}}}}
	byName := Scope{Sources: webScope.Sources, Filters: []ScopeFilter{{Field: FilterNode, Values: []string{"node-a"}}}}
	for _, tc := range []struct {
		name  string
		scope Scope
		want  []string
	}{
		{"a pod", web1Scope, []string{"pods"}},
		{"a deployment", webScope, []string{"pods", "deployments", "replicasets"}},
		{"a node's name", byName, []string{"pods", "deployments", "replicasets"}},
		{"a node's label", zone, []string{"pods", "deployments", "replicasets", "nodes"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var mu sync.Mutex
			var opened []string
			f := sharedMirror(t)
			f.podsDone = make(chan struct{})
			f.opening = func(resource string) error {
				mu.Lock()
				defer mu.Unlock()
				opened = append(opened, resource)
				return nil
			}
			svc, f := serviceOver(t, f, twoWebs())
			held := claimsHeld(f)

			_, drop := tailOf(t, svc, TailRequest{Scope: tc.scope, Since: timeAt(0)})
			drop()

			mu.Lock()
			defer mu.Unlock()
			assert.Equal(t, tc.want, opened)
			testutil.Wait(t, f.podsDone, "the pods watch's end")
			require.Eventually(t, func() bool { return held() == 0 }, testutil.Timeout, time.Millisecond)
		})
	}
}

// A watch that does not open fails the tail's open, which gives back its claim.
func TestATailWhoseWatchDoesNotOpenIsRefused(t *testing.T) {
	t.Parallel()
	zone := Scope{Sources: webScope.Sources, Filters: []ScopeFilter{{Field: FilterZone, Values: []string{"eu-1a"}}}}
	boom := errors.New("boom")
	for _, resource := range []string{"pods", "replicasets", "nodes"} {
		t.Run(resource, func(t *testing.T) {
			t.Parallel()
			f := sharedMirror(t)
			f.opening = func(r string) error {
				if r == resource {
					return boom
				}
				return nil
			}
			svc, f := serviceOver(t, f, twoWebs())

			_, err := svc.TailFromCursor(t.Context(), "7", TailRequest{Scope: zone, Since: timeAt(0)})

			assert.ErrorIs(t, err, boom)
			assert.Equal(t, int32(1), f.lease.released.Load())
		})
	}
}

// A tail reads nothing of an instance its start excludes, not even its edge (G29).
func TestATailReadsNoExcludedInstance(t *testing.T) {
	t.Parallel()
	s := twoWebs()
	svc, _ := serviceOver(t, sharedMirror(t), s)

	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0), Excluded: []string{exclusionOf(web2Stream).Encode()}})

	assert.Equal(t, []int{0, 5}, secondsOf(takeRecords(t, tl.Frames, 2)))
	assert.Empty(t, s.RequestsOf("prod/web-2/app"))
}

// A tail from now that cannot read the file's lines of an instance fails to open.
func TestATailFromNowThatCannotReadTheFileFailsToOpen(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	svc, f := serviceIn(t, sharedMirror(t), twoWebs(), dir, testRetention)
	fileOf(t, svc, f)
	db, err := sql.Open("sqlite", filepath.Join(dir, fmt.Sprint(f.active.Cache.ID)+".db"))
	require.NoError(t, err)
	_, err = db.Exec(`DROP TABLE lines`)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	_, err = openTail(t.Context(), t, svc, TailRequest{Scope: webScope})

	assert.ErrorContains(t, err, "no such table")
}

// liveOnce answers the first demand of row's page readers as a follow at its live end
// does, after before has run, and passes every other demand on. The follow's commits
// are commits'.
func liveOnce(row int64, commits func() uint64, before func(ctx context.Context)) func(int64, coverer) coverer {
	var once sync.Once
	return func(r int64, c coverer) coverer {
		if r != row {
			return c
		}
		return coverFunc{h: c.(*logsync.Handle), commits: commits, cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
			live := false
			once.Do(func() {
				live = true
				before(ctx)
			})
			if live {
				return logsync.Outcome{Ending: logsync.Live}, nil
			}
			return c.Cover(ctx, d)
		}}
	}
}

// web2Failing is s with web-2's probe working and every read after it failing.
func web2Failing(s *logstest.Server) http.Handler {
	var reads atomic.Int32
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/web-2/") && r.URL.Query().Has("sinceTime") && reads.Add(1) > 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		s.ServeHTTP(w, r)
	})
}

// A page that waits for a follow keeps the result of a reader whose tries are spent:
// the page read again asks that instance nothing, and excludes it once (G27, G40).
func TestAFailureIsKeptWhileCatchingUpWaitsForAFollow(t *testing.T) {
	t.Parallel()
	svc, f := serviceOver(t, sharedMirror(t), web2Failing(twoWebs()))
	tl := catchingUp(t, svc, webScope, 0)
	web1, web2 := tailReaderOf(t, tl, "web-1").r.row, tailReaderOf(t, tl, "web-2").r.row
	file := fileOf(t, svc, f)
	// web-1's first demand finds the follow at its live end, which then saves a line.
	live := liveOnce(web1, savesOf(t, file, web1), func(ctx context.Context) {
		_, err := file.Write(ctx, []logstore.Fill{{Stream: web1, Lines: []logstore.Line{{TS: at(0).UnixNano(), Message: "a"}}, AtBeginning: true}}, false)
		assert.NoError(t, err)
	})
	var web2Demands atomic.Int32
	svc.covering = func(r int64, c coverer) coverer {
		if r != web2 {
			return live(r, c)
		}
		return coverFunc{h: c.(*logsync.Handle), cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
			web2Demands.Add(1)
			return c.Cover(ctx, d)
		}}
	}

	frames := caughtUp(t, tl)

	lines, notices := linesOf(frames)
	assert.Equal(t, []string{"0s a", "5s b"}, lines)
	assert.Equal(t, []refusal.Code{refusal.CodeStreamExcluded}, notices)
	assert.Equal(t, "web-2", frames[len(frames)-1].Notice.Stream.PodName)
	assert.Equal(t, int32(1), web2Demands.Load())
	assert.Equal(t, readerExcluded, tailReaderOf(t, tl, "web-2").state)
}

// A live demand reads under limits of its own, not those its instance's last catch-up
// page spent.
func TestALiveDemandReadsUnderLimitsOfItsOwn(t *testing.T) {
	t.Parallel()
	svc, _ := followService(t, twoWebs())
	tl := catchingUp(t, svc, webScope, 0)
	caughtUp(t, tl)
	web1 := tailReaderOf(t, tl, "web-1")
	page := web1.pageLimits.Load()
	require.Positive(t, page.Gets)
	require.NoError(t, tl.startFollows(t.Context()))
	runLive(t, tl)
	require.Eventually(t, func() bool { return tl.sharing.Load() == 2 }, time.Second, time.Millisecond)

	l := tl.demandLimits(web1)

	assert.NotSame(t, page, l)
	assert.Zero(t, l.Gets)
}

// savingFollow saves row's next line at each call, a millisecond past the last from
// 10:00:00, in one chunk from the log's beginning, as a follow of row would.
func savingFollow(t *testing.T, file *logstore.Store, row int64) func(context.Context) {
	var last *logstore.Pos
	n := 0
	return func(ctx context.Context) {
		line := logstore.Line{TS: at(time.Duration(n) * time.Millisecond).UnixNano(), Message: "e"}
		_, err := file.Write(ctx, []logstore.Fill{{Stream: row, Lines: []logstore.Line{line}, Prev: last, AtBeginning: last == nil}}, false)
		assert.NoError(t, err)
		last, n = &logstore.Pos{TS: line.TS}, n+1
	}
}

// A reader's wait, once begun, is not begun again by another reader's follow saving:
// each page read keeps it, and starts again only the wait of the reader whose follow
// saved (G37).
func TestAReadersWaitOutlastsAnothersProgress(t *testing.T) {
	t.Parallel()
	svc, f := serviceOver(t, sharedMirror(t), twoWebs())
	svc.set.edgeWait = time.Hour
	tl := catchingUp(t, svc, webScope, 0)
	web1, web2 := tailReaderOf(t, tl, "web-1"), tailReaderOf(t, tl, "web-2")
	file := fileOf(t, svc, f)
	// web-1's follow saves nothing, and web-2's saves a line at each demand.
	save := savingFollow(t, file, web2.r.row)
	svc.covering = func(r int64, c coverer) coverer {
		return coverFunc{h: c.(*logsync.Handle), commits: savesOf(t, file, r), cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
			if r == web2.r.row {
				save(ctx)
			}
			return logsync.Outcome{Ending: logsync.Live}, nil
		}}
	}
	rx, err := file.ListenForStreamChanges(web1.r.row, web2.r.row)
	require.NoError(t, err)
	defer rx.Close()
	ctx, cancel := context.WithTimeout(t.Context(), testutil.Timeout)
	defer cancel()
	page := func() {
		t.Helper()
		_, behind, err := tl.catchUpPage(ctx, make(chan TailFrame), tl.start, []stream{web1.r.st, web2.r.st}, []*tailReader{web1, web2}, rx, map[*tailReader]readerResult{})
		require.NoError(t, err)
		require.Len(t, behind, 2)
	}

	page()
	first1, first2 := web1.waitUntil, web2.waitUntil
	require.False(t, first1.IsZero())
	page()

	assert.Equal(t, first1, web1.waitUntil)
	assert.True(t, web2.waitUntil.After(first2))
}

// waitingWebs is a tail of the two webs opened to catch up, its two readers waiting
// for their follows, neither of which has saved a line: web-1's wait has passed, and
// web-2's has an hour to go. saves has a reader's follow save a line, and write writes
// one to its row as a read that is not its follow's does.
func waitingWebs(t *testing.T) (tl *tail, web1, web2 *tailReader, rx *conflate.Receiver[int64, struct{}], saves, write func(*tailReader)) {
	t.Helper()
	svc, f := serviceOver(t, sharedMirror(t), twoWebs())
	tl = catchingUp(t, svc, webScope, 0)
	web1, web2 = tailReaderOf(t, tl, "web-1"), tailReaderOf(t, tl, "web-2")
	commits := map[int64]uint64{}
	svc.covering = func(r int64, c coverer) coverer {
		return coverFunc{h: c.(*logsync.Handle), commits: func() uint64 { return commits[r] }}
	}
	file := fileOf(t, svc, f)
	rx, err := file.ListenForStreamChanges(web1.r.row, web2.r.row)
	require.NoError(t, err)
	t.Cleanup(rx.Close)
	web1.waitUntil, web2.waitUntil = time.Now(), time.Now().Add(time.Hour)
	next := at(0)
	write = func(tr *tailReader) {
		t.Helper()
		next = next.Add(time.Second)
		_, err := file.Write(t.Context(), []logstore.Fill{{Stream: tr.r.row, Lines: []logstore.Line{{TS: next.UnixNano(), Message: "a"}}}}, false)
		require.NoError(t, err)
	}
	saves = func(tr *tailReader) {
		t.Helper()
		write(tr)
		commits[tr.r.row]++
	}
	return tl, web1, web2, rx, saves, write
}

// liveCoverer answers each demand of a live tail's reader with cover, on the demand's
// own goroutine.
type liveCoverer struct {
	cover func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error)
}

func (c liveCoverer) Cover(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
	return c.cover(ctx, d)
}

func (liveCoverer) Walked() {}

func (liveCoverer) FollowCommits() uint64 { return 0 }

// liveEnd is a syncer whose follow has saved every line it received.
var liveEnd = liveCoverer{cover: func(context.Context, logsync.Demand) (logsync.Outcome, error) {
	return logsync.Outcome{Ending: logsync.Live}, nil
}}

// liveFile is an empty log file with web-1's and web-2's app filed in it, kept in dir as
// 1.db, and their rows' ids.
func liveFile(t *testing.T, dir string) (file *logstore.Store, web1, web2 int64) {
	t.Helper()
	file, web1 = readerFileIn(t, dir)
	ids, err := file.PutStreams(t.Context(), []logstore.Stream{rowOf("web-2", "app")})
	require.NoError(t, err)
	return file, web1, ids[0]
}

// web2Running is the instance rowOf("web-2", "app") files, running.
func web2Running() stream {
	id := containerID("uid-web-2", "app", 0)
	return stream{
		key:     logline.StreamKey{Namespace: "prod", PodName: "web-2", ContainerName: "app"},
		gen:     generation{uid: "uid-web-2", instance: id, state: stateRunning},
		current: id,
	}
}

// web2Fill is web-2's lines at each second from to upTo, both included, for row.
func web2Fill(row int64, from, upTo int) logstore.Fill {
	f := logstore.Fill{Stream: row}
	for n := from; n <= upTo; n++ {
		f.Lines = append(f.Lines, logstore.Line{Pos: posAt(time.Duration(n) * time.Second), Message: fmt.Sprintf("web-2 %d", n)})
	}
	return f
}

// liveReader is a reader going newer from at over st's row of file and c, keeping
// every line, as a tail that caught up leaves it.
func liveReader(file logsync.File, row int64, st stream, c coverer, at logstore.Pos) *reader {
	return &reader{
		file: file, syncer: c, st: st, row: row, at: at, dir: logline.Newer,
		keep: func(int64, string) bool { return true }, lookBytes: testRetention.LookBytes,
	}
}

// liveTailOf is a tail of one container per reader, as catching up leaves it, whose
// lines it sends whole. Its view has no watch, its claim is never revoked, and its
// registry is over the first reader's file, a *logstore.Store, nil with no reader.
func liveTailOf(readers ...*reader) *tail {
	tl := newTail(nil, "7", &kubelet.Claim{}, nil, pageCursor{}, nil, TailRequest{MaxMessageBytes: MaxMessageBytesCap})
	tl.view = &view{}
	// Each resolve shows the tail's readers' instances as they stand.
	tl.resolve = func(context.Context) (resolvedScope, error) {
		var streams []stream
		for tr := range tl.readers() {
			streams = append(streams, tr.r.st)
		}
		return resolvedScope{streams: streams}, nil
	}
	for _, r := range readers {
		key := podContainer{podUID: r.st.gen.uid, container: r.st.key.ContainerName}
		tl.containers[key] = &instances{readers: []*tailReader{{r: r}}}
	}
	return tl
}

// runLive runs tl's live part until the test ends, and answers its frames. They never
// close, so their Err is always nil.
func runLive(t *testing.T, tl *tail) *cluster.Stream[TailFrame] {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	out := make(chan TailFrame)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = tl.live(ctx, out)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return &cluster.Stream[TailFrame]{Frames: out}
}

// noFrame checks that frames stays silent. A negative assertion: it waits a short,
// bounded time for a frame that must not come.
func noFrame(t *testing.T, frames *cluster.Stream[TailFrame]) {
	t.Helper()
	select {
	case f, ok := <-frames.Frames:
		if !ok {
			t.Errorf("the tail ended: %v", frames.Err())
			return
		}
		t.Errorf("an unexpected frame: %s", describeFrame(f))
	case <-time.After(50 * time.Millisecond):
	}
}

// awaitLive runs tl's live part to its end and answers its error.
func awaitLive(t *testing.T, tl *tail) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- tl.live(t.Context(), make(chan TailFrame, 100)) }()
	select {
	case err := <-done:
		return err
	case <-time.After(testutil.Timeout): // coverage:ignore the failsafe arm: reaching it waits out Timeout
		t.Fatal("the tail never ended")
		return nil
	}
}

// web1Restarted is web-1's app as it restarted: its instance A, which finished at
// 10:00:05, and B, which started at 10:00:08. A request serves A as the previous log.
func web1Restarted() (a, b stream) {
	ida, idb := containerID("uid-web-1", "app", 0), containerID("uid-web-1", "app", 1)
	key := logline.StreamKey{Namespace: "prod", PodName: "web-1", ContainerName: "app"}
	a = stream{key: key, gen: generation{uid: "uid-web-1", instance: ida, state: stateTerminated}, finishedAt: at(5 * time.Second).UnixNano(), current: idb, last: ida}
	b = stream{key: key, gen: generation{uid: "uid-web-1", instance: idb, state: stateRunning}, startedAt: at(8 * time.Second).UnixNano(), current: idb, last: ida}
	return a, b
}

// restartedTail is a live tail of web-1's app after its restart (web1Restarted), as
// catching up leaves it: A's reader over row a and c, and B's over row b, which reaches
// the live end, both from the log's beginning.
func restartedTail(file *logstore.Store, a, b int64, c coverer) *tail {
	sa, sb := web1Restarted()
	tl := liveTailOf()
	tl.containers[web1App] = &instances{readers: []*tailReader{
		{r: liveReader(file, a, sa, c, logstore.Oldest)},
		{r: liveReader(file, b, sb, liveEnd, logstore.Oldest)},
	}}
	return tl
}

// restartedFile is a log file with web-1's app filed as A and as B, the rows' ids,
// A's lines at 10:00:00 to 10:00:02 and B's at 10:00:10 and 10:00:11 saved, each from
// its log's beginning.
func restartedFile(t *testing.T) (file *logstore.Store, a, b int64) {
	t.Helper()
	file, a = readerFile(t)
	row := rowOf("web-1", "app")
	row.ContainerID = containerID("uid-web-1", "app", 1)
	ids, err := file.PutStreams(t.Context(), []logstore.Stream{row})
	require.NoError(t, err)
	fa, fb := web1Fill(a, 0, 2), web1Fill(ids[0], 10, 11)
	fa.AtBeginning, fb.AtBeginning = true, true
	_, err = file.Write(t.Context(), []logstore.Fill{fa, fb}, false)
	require.NoError(t, err)
	return file, a, ids[0]
}

// A caller holds B's line at 10:00:10 and none of A's, which finished at 10:00:05: a
// tail it had open sent B's line while A's were still to come. The tail it opens next,
// with B's line as Seen, sends A's lines: a later instance's Seen line silences no
// earlier one (G16, G43).
func TestATailReadsAnEarlierInstanceThoughTheCallerHoldsALaterOnesLine(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	const key = "prod/web-1/app"
	s.Add(key, stampedLines(0, 1)...)
	s.Restart(key, stampedLines(10)...)
	f := webMirror(t)
	f.store.Apply(t, restartedWeb1())
	svc, _ := movingService(t, f, s)
	first, drop := tailOf(t, svc, TailRequest{Scope: web1Scope, Since: timeAt(0)})
	sent := takeRecords(t, first.Frames, 3)
	require.Equal(t, []int{0, 1, 10}, secondsOf(sent))
	drop()

	again, _ := tailOf(t, svc, TailRequest{Scope: web1Scope, Since: timeAt(0), Seen: []string{sent[2].Cursor()}})

	assert.Equal(t, []int{0, 1}, secondsOf(takeRecords(t, again.Frames, 2)))
	noFrame(t, again.Frames)
}

// A tail of web-1 sends A's lines live, and waits at A's live end. web-1 restarts,
// and A's follow ends with nothing new to save. The follow's end wakes A's reader,
// which finds A read to its end, and the turn passes to B at once, with no notice
// (G16).
func TestARestartWhoseOldFollowEndsWithNothingNewHandsTheTurnOn(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	const key = "prod/web-1/app"
	s.Add(key, stampedLines(0, 1, 2)...)
	f := webMirror(t)
	svc, resolves := movingService(t, f, s)
	tl, _ := tailOf(t, svc, TailRequest{Scope: web1Scope, Since: timeAt(0)})
	require.Equal(t, []int{0, 1, 2}, secondsOf(takeRecords(t, tl.Frames, 3)))
	resolves.Drain()

	f.store.Apply(t, restartedWeb1())
	s.Restart(key, stampedLines(10, 11)...)
	tell(t, f.pods, bookmark)
	sendPod(t, f, "web-1")
	resolves.Await(t, "the resolve after the restart")

	records := takeRecords(t, tl.Frames, 2)
	assert.Equal(t, []int{10, 11}, secondsOf(records))
	assert.Equal(t, []string{containerID("uid-web-1", "app", 1), containerID("uid-web-1", "app", 1)}, instancesOf(records))
	assert.Nil(t, records[0].Gap)
	noFrame(t, tl.Frames)
}

// web-1's clock was set back at its restart, so catching up sends B's line before
// A's last. A line the file gets of A later is still sent live, at A's turn: a later
// instance that has sent a line silences no earlier one (G16, G37).
func TestAnInstanceBehindOneCatchingUpSentStillSendsLive(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	const key = "prod/web-1/app"
	s.Add(key, stampedLines(0, 4)...)
	s.Restart(key, stampedLines(3)...)
	f := webMirror(t)
	f.store.Apply(t, restartedWeb1())
	svc, _ := movingService(t, f, s)
	tl := catchingUp(t, svc, web1Scope, 0)
	lines, notices := linesOf(caughtUp(t, tl))
	require.Equal(t, []string{"0s 0", "3s 3", "4s 4"}, lines)
	require.Empty(t, notices)
	in := tl.containers[web1App]
	ra := in.readers[0]
	file := tl.reg.File().(*logstore.Store)
	next := logstore.Fill{Stream: ra.r.row, Lines: []logstore.Line{{Pos: posAt(5 * time.Second), Message: "5"}}, Prev: new(ra.r.at)}
	_, err := file.Write(t.Context(), []logstore.Fill{next}, false)
	require.NoError(t, err)
	out := make(chan TailFrame, 10)

	require.Same(t, ra, in.turn())
	require.NoError(t, tl.takeTurn(t.Context(), out, ra))
	close(out)

	var frames []TailFrame
	for f := range out {
		frames = append(frames, f)
	}
	lines, _ = linesOf(frames)
	assert.Equal(t, []string{"5s 5"}, lines)
}

// A cache's clear or removal closes the log file under a live tail. The tail ends with
// an ending its caller reads, and opens again from where it stood (G42).
func TestATailEndsOnceItsLogFileIsCleared(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		retire func(svc *Service, cacheID int64) error
	}{
		{"cleared", (*Service).Clear},
		{"removed", (*Service).Remove},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := sharedMirror(t)
			s := twoWebs()
			svc, _ := movingService(t, f, s)
			tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})
			takeRecords(t, tl.Frames, 4)
			// A line past the edges: the tail is live.
			s.Add("prod/web-1/app", logstest.Stamped(20*time.Second, "live"))
			takeRecords(t, tl.Frames, 1)

			require.NoError(t, tc.retire(svc, int64(f.active.Cache.ID)))

			assert.Equal(t, &errCacheCleared, endOf(t, tl.Frames.Frames))
			assert.NoError(t, tl.Frames.Err())
		})
	}
}

// A tail of a Deployment with no pod has no reader to see its log file close. Its
// cache removed, the tail still ends, as replaced (G42).
func TestATailWithNoReaderEndsOnceItsLogFileIsRemoved(t *testing.T) {
	t.Parallel()
	// The Deployment and its ReplicaSet, and a pod of no workload.
	objects := webObjects()
	f := newMirror(t, append([]map[string]any{objects[0], objects[1], objects[4]}, webNodes()...)...)
	svc, _ := movingService(t, f, newLogServer())
	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})
	noFrame(t, tl.Frames)

	require.NoError(t, svc.Remove(int64(f.active.Cache.ID)))

	assert.Equal(t, &errCacheCleared, endOf(t, tl.Frames.Frames))
	assert.NoError(t, tl.Frames.Err())
}

// The service's close under a live tail clears no saved log: the tail ends with an
// error, not as replaced.
func TestATailEndsWithAnErrorOnceTheServiceCloses(t *testing.T) {
	t.Parallel()
	f := sharedMirror(t)
	s := twoWebs()
	svc, _ := movingService(t, f, s)
	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})
	takeRecords(t, tl.Frames, 4)

	require.NoError(t, svc.Close())

	assert.Nil(t, endOf(t, tl.Frames.Frames))
	assert.ErrorIs(t, tl.Frames.Err(), logstore.ErrClosed)
}

// heldDemands is a covering under which each demand of a reader that takes its syncer
// while held is set waits for its context to end, as a read the kubelet does not
// answer, and fires waiting first. A reader that took its syncer before demands as it
// would.
func heldDemands(held *atomic.Bool, waiting *testutil.Probe[struct{}]) func(int64, coverer) coverer {
	return func(_ int64, c coverer) coverer {
		if !held.Load() {
			return c
		}
		return coverFunc{h: c.(*logsync.Handle), cover: func(ctx context.Context, _ logsync.Demand) (logsync.Outcome, error) {
			waiting.Fire(struct{}{})
			<-ctx.Done()
			return logsync.Outcome{}, ctx.Err()
		}}
	}
}

// A cache cleared while a tail catches up, its read not yet answered, ends the tail as
// replaced (G42).
func TestATailCatchingUpEndsOnceItsLogFileIsCleared(t *testing.T) {
	t.Parallel()
	f := sharedMirror(t)
	svc, _ := movingService(t, f, twoWebs())
	var held atomic.Bool
	held.Store(true)
	waiting := testutil.NewProbe[struct{}](4)
	svc.covering = heldDemands(&held, waiting)
	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})
	waiting.Await(t, "a catch-up read")

	require.NoError(t, svc.Clear(int64(f.active.Cache.ID)))

	assert.Equal(t, &errCacheCleared, endOf(t, tl.Frames.Frames))
	assert.NoError(t, tl.Frames.Err())
}

// A cache cleared under a live tail whose demand is not yet answered, a joiner's,
// ends the tail as replaced (G42).
func TestATailWithADemandInFlightEndsOnceItsLogFileIsCleared(t *testing.T) {
	t.Parallel()
	s := web3Server()
	f := webMirror(t)
	svc, _ := movingService(t, f, s)
	var held atomic.Bool
	waiting := testutil.NewProbe[struct{}](4)
	svc.covering = heldDemands(&held, waiting)
	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})
	takeRecords(t, tl.Frames, 4)
	held.Store(true)
	joinWeb3(t, f)
	// The joiner's follow can save its lines before the joiner's first walk, which then
	// sends them before it demands. The tail's frame channel holds one frame, so the
	// test takes frames while it waits.
	timeout := time.After(testutil.Timeout)
	for demanded := false; !demanded; {
		select {
		case <-waiting.Chan():
			demanded = true
		case fr, ok := <-tl.Frames.Frames:
			require.True(t, ok, "the tail ended before the joiner's demand: %v", tl.Frames.Err())
			require.NotNil(t, fr.Record, "a frame that is not a line: %s", describeFrame(fr))
		case <-timeout: // coverage:ignore the failsafe arm: reaching it waits out Timeout
			t.Fatal("timed out waiting for the joiner's demand")
		}
	}

	require.NoError(t, svc.Clear(int64(f.active.Cache.ID)))

	assert.Equal(t, &errCacheCleared, endOf(t, tl.Frames.Frames))
	assert.NoError(t, tl.Frames.Err())
}

// A tail whose log file is cleared gives back its claim though its caller takes no
// frame, its ending among them.
func TestATailWhoseEndingIsNotTakenHoldsNoClaim(t *testing.T) {
	t.Parallel()
	f := sharedMirror(t)
	svc, _ := movingService(t, f, twoWebs())
	held := claimsHeld(f)
	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})
	// A record no one takes fills the stream, so the ending after it has no room.
	require.Eventually(t, func() bool { return len(tl.Frames.Frames) > 0 }, testutil.Timeout, time.Millisecond)

	require.NoError(t, svc.Clear(int64(f.active.Cache.ID)))

	require.Eventually(t, func() bool { return held() == 0 }, testutil.Timeout, time.Millisecond)
}

// followService is the service over the mirror's web pods and the kubelet s. A demand
// that finds its follow holding a line waits for the commit as long as a test waits:
// under load a commit can take longer than two flushes, and a live tail panics on the
// demand that fails.
func followService(t *testing.T, s *logstest.Server) (*Service, *fakeService) {
	t.Helper()
	svc, f := serviceOver(t, sharedMirror(t), s)
	svc.set.timing.Flush = testutil.Timeout
	return svc, f
}

// web1App is web-1's app container.
var web1App = podContainer{podUID: "uid-web-1", container: "app"}

// followedTail is a live tail of web-1 alone over svc's registry, as an open tail that
// caught up on an empty file stands: its reader goes newer from the log's beginning,
// over a handle that holds web-1's follow and demands of s. The test releases both
// when it ends.
func followedTail(t *testing.T, svc *Service, f *fakeService, s *logstest.Server) *tail {
	t.Helper()
	return followedTailFrom(t, svc, f, s, false)
}

// followedTailFrom is followedTail whose follow, with atEdge, reads from the log's edge
// and leaves the lines before it to the reader's demands.
func followedTailFrom(t *testing.T, svc *Service, f *fakeService, s *logstest.Server, atEdge bool) *tail {
	t.Helper()
	reg, err := svc.registry("7", f.active.Cache.ID, f.active.Cache.Spec.ServerUID)
	require.NoError(t, err)
	row := rowOf("web-1", "app")
	ids, err := reg.PutStreams(t.Context(), []logstore.Stream{row})
	require.NoError(t, err)
	inst := logsync.Instance{Namespace: row.Namespace, PodName: row.PodName, PodUID: row.PodUID, ContainerName: row.ContainerName, ContainerID: row.ContainerID}
	// The handle's demands read under the tail's limits, as open gives them.
	var tl *tail
	limits := func() *kubelet.Limits { return tl.demandLimits(tl.containers[web1App].readers[0]) }
	h, err := reg.Handle(ids[0], inst, logsync.Caller{Backend: kubelet.New(s.Get), DemandLimits: limits, Tries: logsync.PageTries})
	require.NoError(t, err)
	t.Cleanup(h.Release)
	var from *logsync.Edge
	if atEdge {
		e, ok, err := h.ProbeEdge(t.Context(), s.Get)
		require.NoError(t, err)
		require.True(t, ok)
		from = &e
	}
	hf, err := h.Follow(t.Context(), from)
	require.NoError(t, err)
	t.Cleanup(hf.Release)
	tl = liveTailOf(liveReader(reg.File(), ids[0], web1Stream(), h, logstore.Oldest))
	tr := tl.containers[web1App].readers[0]
	tl.s, tr.syncer, tr.following = svc, h, hf
	return tl
}

// followsOf is the follows the kubelet was sent of key's log.
func followsOf(s *logstest.Server, key string) int {
	return len(slices.DeleteFunc(s.RequestsOf(key), func(q url.Values) bool { return q.Get("follow") != "true" }))
}

// tailWorld is what generates a world a tail of step 13 reads: containers on nodes
// whose clocks disagree, which neither restart nor fail, and a view that does not
// change.
var tailWorld = features{several: true, live: true}

// A tail over a seeded world catches up in time order, then sends each line its
// containers write once it has opened, in each instance's log order. It sends no line
// twice, and every line it does not send is one its grep rejects, one stamped before
// its Since, or, from now, one written before it opened (G15, G37).
func TestTailKeepsItsGuarantees(t *testing.T) {
	t.Parallel()
	for seed := range seeds(50) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			g := newGen(uint64(seed), tailWorld)
			c := g.stableCase()
			p := newServicePager(t, c.w, c.now)
			p.svc.set.timing.Flush = testutil.Timeout
			grep, err := logline.CompileGrep(c.req.Grep)
			require.NoError(t, err)
			sends := func(l worldLine) bool {
				return logline.Matches(grep, l.message) && (c.req.Since == nil || !l.ts.Before(*c.req.Since))
			}

			tl, _ := tailOf(t, p.svc, TailRequest{Sources: p.sources, Grep: c.req.Grep, Since: c.req.Since})
			// caughtUp is each instance's lines up to its edge the tail sends, and live
			// each one's lines written once it opened.
			caughtUp, live := map[string][]worldLine{}, map[string][]worldLine{}
			total, ahead := 0, 0
			for _, in := range c.w.read(nil) {
				if c.req.Since != nil {
					for _, l := range in.lines {
						if sends(l) {
							caughtUp[in.id] = append(caughtUp[in.id], l)
							ahead++
						}
					}
				}
				ts := at(0)
				if n := len(in.lines); n > 0 {
					ts = in.lines[n-1].ts
				}
				written := g.lines(ts.Add(g.step()), 1+g.IntN(3))
				for _, l := range written {
					p.kubelet.Add(p.logs[in.id], l.ts.Format(logline.KubeletTimeFormat)+" "+l.message)
					if sends(l) {
						live[in.id] = append(live[in.id], l)
					}
				}
				total += len(live[in.id])
			}
			total += ahead

			records := takeRecords(t, tl.Frames, total)
			noFrame(t, tl.Frames)

			assert.True(t, slices.IsSortedFunc(records[:ahead], func(a, b logline.Record) int { return a.Timestamp.Compare(b.Timestamp) }),
				"catching up is in time order: %v", records[:ahead])
			for id, lines := range caughtUp {
				assert.Equal(t, linesOfWorld(lines), linesOfRecords(givenOf(records[:ahead], id)), "%s, caught up of %s:\n%s", c.name, id, c.w)
			}
			for id, lines := range live {
				assert.Equal(t, linesOfWorld(lines), linesOfRecords(givenOf(records[ahead:], id)), "%s, live of %s:\n%s", c.name, id, c.w)
			}
		})
	}
}

// linesOfWorld is each line's stamp and message.
func linesOfWorld(lines []worldLine) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = l.ts.Format(time.RFC3339Nano) + " " + l.message
	}
	return out
}

// linesOfRecords is each record's stamp and message.
func linesOfRecords(records []logline.Record) []string {
	out := make([]string, len(records))
	for i, rec := range records {
		out[i] = rec.Timestamp.Format(time.RFC3339Nano) + " " + rec.Message
	}
	return out
}

// secondsOfPod is the second past 10:00 of each of records of pod.
func secondsOfPod(records []logline.Record, pod string) []int {
	var out []int
	for _, rec := range records {
		if rec.Stream.PodName == pod {
			out = append(out, int(rec.Timestamp.Sub(at(0))/time.Second))
		}
	}
	return out
}

// web-1's node clock is five minutes behind the desktop's. A tail from now sends the
// line web-1 writes next and drops. A tail opened with the first's ResolvedAt as Since
// and that line as Seen sends web-1's line after it, though both are stamped before
// Since (case 5, G43).
func TestATailFromNowResumesOnANodeWhoseClockIsBehind(t *testing.T) {
	t.Parallel()
	const web1 = "prod/web-1/app"
	s := newLogServer()
	s.Add(web1, stampedLines(55*60)...)
	svc, _ := followService(t, s)
	svc.set.now = func() time.Time { return at(time.Hour) }

	first, drop := tailOf(t, svc, TailRequest{Scope: web1Scope})
	s.Add(web1, stampedLines(55*60+1)...)
	sent := takeRecords(t, first.Frames, 1)
	drop()
	s.Add(web1, stampedLines(55*60+2)...)
	again, _ := tailOf(t, svc, TailRequest{Scope: web1Scope, Since: &first.ResolvedAt, Seen: []string{sent[0].Cursor()}})

	assert.Equal(t, at(time.Hour), first.ResolvedAt)
	assert.Equal(t, []int{55*60 + 1}, secondsOf(sent))
	assert.Equal(t, []int{55*60 + 2}, secondsOf(takeRecords(t, again.Frames, 1)))
}

// A tail opened at 10:00:20 from 10:00:00 sends 10:00:00, 10:00:03, 10:00:05 and
// 10:00:12, then each new line as it is saved. Neither part stamps a chunk (cases 8 and
// 25, G37).
func TestATailCatchesUpThenSendsNewLines(t *testing.T) {
	t.Parallel()
	s := webServer()
	svc, f := followService(t, s)
	svc.set.now = func() time.Time { return at(20 * time.Second) }

	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})
	caught := takeRecords(t, tl.Frames, 4)
	writeWeb(s, "web-2", 21)
	writeWeb(s, "web-1", 22)
	live := takeRecords(t, tl.Frames, 2)

	assert.Equal(t, []int{0, 3, 5, 12}, secondsOf(caught))
	assert.Equal(t, []int{22}, secondsOfPod(live, "web-1"))
	assert.Equal(t, []int{21}, secondsOfPod(live, "web-2"))
	noFrame(t, tl.Frames)
	rows := map[string]int64{}
	for _, pod := range []string{"web-1", "web-2"} {
		rows[pod] = rowsOf(t, f, "prod", pod)[containerID("uid-"+pod, "app", 0)]
		require.NotZero(t, rows[pod])
	}
	require.NoError(t, fileOf(t, svc, f).Read(t.Context(), func(rd logstore.Reader) error {
		for pod, row := range rows {
			chunks, err := rd.Chunks(row)
			if err != nil {
				return err
			}
			for _, c := range chunks {
				assert.Zero(t, c.ReadAt, "a chunk of %s is stamped", pod)
			}
		}
		return nil
	}))
}

// web-2 writes without a pause while a tail catches up from an hour ago, on a node
// whose clock is right or an hour behind. Its edge is fixed when the tail opens, so the
// tail reaches its live part, and sends each line once, in order (cases 9 and 10, G37,
// G38).
func TestATailCatchesUpWithAContainerThatWritesWithoutAPause(t *testing.T) {
	t.Parallel()
	const web2 = "prod/web-2/app"
	for name, behind := range map[string]time.Duration{"a right clock": 0, "a clock an hour behind": time.Hour} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			stamp := func(n int) string {
				return fmt.Sprintf("%s %d", at(time.Duration(n)*time.Second-behind).Format(logline.KubeletTimeFormat), n)
			}
			// An hour of lines, then one more each time the tail reads web-2's log
			// before its follow.
			var next atomic.Int32
			for n := 0; n <= 3600; n += 10 {
				s.Add(web2, stamp(n))
				next.Store(int32(n + 1))
			}
			writing := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.Contains(r.URL.Path, "/web-2/") && r.URL.Query().Get("follow") != "true" {
					s.Add(web2, stamp(int(next.Add(1)-1)))
				}
				s.ServeHTTP(w, r)
			})
			svc, _ := serviceOver(t, sharedMirror(t), writing)
			svc.set.timing.Flush = testutil.Timeout
			svc.set.now = func() time.Time { return at(time.Hour) }

			tl, _ := tailOf(t, svc, TailRequest{Scope: podSource("web-2", false, "app"), Since: timeAt(0)})
			marker := int(next.Load()) + 10_000
			var want []int
			for n := 0; n <= 3600; n += 10 {
				if time.Duration(n)*time.Second >= behind {
					want = append(want, n)
				}
			}
			var got []int
			for {
				rec := takeRecords(t, tl.Frames, 1)[0]
				n, err := strconv.Atoi(rec.Message)
				require.NoError(t, err)
				got = append(got, n)
				if n == marker {
					break
				}
				if n == int(next.Load())-1 && len(got) > len(want) {
					// The tail is live: the line written last has come.
					s.Add(web2, stamp(marker))
				}
			}

			assert.True(t, slices.IsSorted(got), "%v", got)
			assert.Equal(t, len(got), len(slices.Compact(slices.Clone(got))), "a line sent twice: %v", got)
			assert.Equal(t, want, got[:len(want)])
		})
	}
}

// web-1's node clock is five minutes ahead. Its lines are caught up in time order with
// web-2's, up to its edge, and its next line is sent once, live (case 11, G13, G37).
func TestATailCatchesUpANodeWhoseClockIsAhead(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", stampedLines(300, 305)...)
	s.Add("prod/web-2/app", stampedLines(3, 12)...)
	svc, _ := followService(t, s)
	svc.set.now = func() time.Time { return at(20 * time.Second) }

	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})
	caught := takeRecords(t, tl.Frames, 4)
	s.Add("prod/web-1/app", stampedLines(310)...)

	assert.Equal(t, []int{3, 12, 300, 305}, secondsOf(caught))
	assert.Equal(t, []int{310}, secondsOf(takeRecords(t, tl.Frames, 1)))
	noFrame(t, tl.Frames)
}

// A line is written between the read of web-1's edge and the start of its follow. It
// is sent once, live (case 14, G37, G38).
func TestALineWrittenBetweenTheEdgeAndTheFollowIsSentOnce(t *testing.T) {
	t.Parallel()
	s := webServer()
	svc, _ := followService(t, s)
	// The first demand comes once every edge is read, and before any follow starts.
	var once sync.Once
	svc.covering = func(_ int64, c coverer) coverer {
		return liveCoverer{cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
			once.Do(func() { writeWeb(s, "web-1", 7) })
			return c.Cover(ctx, d)
		}}
	}

	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})

	assert.Equal(t, []int{0, 3, 5, 12, 7}, secondsOf(takeRecords(t, tl.Frames, 5)))
	noFrame(t, tl.Frames)
}

// A tail from a page's Follow with Seen, opened two minutes after the last one ended,
// sends the lines written in between in time order, repeats none, and goes live (case
// 17, G43).
func TestATailResumedFromAFollowSendsTheLinesWrittenInBetween(t *testing.T) {
	t.Parallel()
	s := webServer()
	svc, _ := followService(t, s)
	svc.set.now = func() time.Time { return at(20 * time.Second) }
	page, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: PageFromFirst, Since: timeAt(0)})
	require.NoError(t, err)
	require.Equal(t, []int{0, 3, 5, 12}, secondsOf(page.Records))
	require.NotNil(t, page.Page.Follow)

	first, drop := tailOf(t, svc, TailRequest{Cursor: page.Page.Follow})
	writeWeb(s, "web-1", 21)
	sent := takeRecords(t, first.Frames, 1)
	drop()
	writeWeb(s, "web-2", 130)
	writeWeb(s, "web-1", 140)
	writeWeb(s, "web-2", 150)
	again, _ := tailOf(t, svc, TailRequest{Cursor: page.Page.Follow, Seen: []string{sent[0].Cursor()}})
	caught := takeRecords(t, again.Frames, 3)
	writeWeb(s, "web-2", 160)

	assert.Equal(t, []int{21}, secondsOf(sent))
	assert.Equal(t, []int{130, 140, 150}, secondsOf(caught))
	assert.Equal(t, []int{160}, secondsOf(takeRecords(t, again.Frames, 1)))
	noFrame(t, again.Frames)
}

// A tail with a grep, from the cursor of a page that showed padding the grep rejects,
// sends only the lines that match, caught up and live (case 19, G38).
func TestATailWithAGrepSendsOnlyTheLinesThatMatch(t *testing.T) {
	t.Parallel()
	const web1 = "prod/web-1/app"
	s := newLogServer()
	for n := 0; n <= 8; n += 2 {
		s.Add(web1, logstest.Stamped(time.Duration(n)*time.Second, []string{"keep", "drop"}[n/2%2]))
	}
	svc, _ := followService(t, s)
	svc.set.now = func() time.Time { return at(20 * time.Second) }
	scope := web1Scope
	scope.Grep = "keep"
	page, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: scope, PageFrom: PageFromFirst, Since: timeAt(4 * time.Second), Before: Padding{Span: 3 * time.Second}, PageSize: 2})
	require.NoError(t, err)
	require.Equal(t, []int{2, 4}, secondsOf(page.Records), "the page's padding and its line")
	require.NotNil(t, page.Page.Next)

	tl, _ := tailOf(t, svc, TailRequest{Cursor: page.Page.Next})
	caught := takeRecords(t, tl.Frames, 1)
	s.Add(web1, logstest.Stamped(10*time.Second, "drop"), logstest.Stamped(12*time.Second, "keep"))

	assert.Equal(t, []int{8}, secondsOf(caught))
	assert.Equal(t, []int{12}, secondsOf(takeRecords(t, tl.Frames, 1)))
	noFrame(t, tl.Frames)
}

// Two tails of web-1 open at once. The kubelet sees one follow, and each tail gets
// every line (case 21, G38).
func TestTwoTailsShareOneFollowThroughTheService(t *testing.T) {
	t.Parallel()
	s := webServer()
	svc, _ := followService(t, s)

	first, _ := tailOf(t, svc, TailRequest{Scope: web1Scope, Since: timeAt(0)})
	second, _ := tailOf(t, svc, TailRequest{Scope: web1Scope, Since: timeAt(0)})
	assert.Equal(t, []int{0, 5}, secondsOf(takeRecords(t, first.Frames, 2)))
	assert.Equal(t, []int{0, 5}, secondsOf(takeRecords(t, second.Frames, 2)))
	writeWeb(s, "web-1", 13)

	assert.Equal(t, []int{13}, secondsOf(takeRecords(t, first.Frames, 1)))
	assert.Equal(t, []int{13}, secondsOf(takeRecords(t, second.Frames, 1)))
	assert.Equal(t, 1, followsOf(s, "prod/web-1/app"))
}

// A tail cancelled while it is live ends with no Ended frame and no error, and gives
// back what it holds. Its follows give back their claims at once with no grace, and
// once their grace has run out with one (case 26, G42).
func TestACancelledTailEndsCleanThroughTheService(t *testing.T) {
	t.Parallel()
	for _, grace := range []time.Duration{0, 100 * time.Millisecond} {
		t.Run(grace.String(), func(t *testing.T) {
			t.Parallel()
			ret := testRetention
			ret.TailGrace = grace
			svc, f := serviceIn(t, sharedMirror(t), webServer(), t.TempDir(), ret)
			// As followService: a held line's commit has a test's timeout.
			svc.set.timing.Flush = testutil.Timeout
			held := claimsHeld(f)
			f.podsDone = make(chan struct{})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			tl, err := svc.TailFromCursor(ctx, "7", TailRequest{Scope: webScope, Since: timeAt(0)})
			require.NoError(t, err)
			takeRecords(t, tl.Frames, 4)
			cancel()
			for f := range tl.Frames.Frames {
				assert.Nil(t, f.Ended)
			}

			assert.NoError(t, tl.Frames.Err())
			testutil.Wait(t, f.podsDone, "the pods watch's end")
			require.Eventually(t, func() bool { return held() == 0 }, testutil.Timeout, time.Millisecond)
		})
	}
}

// markGone gives tl scope, its pod sources each gone or not, as a resolve leaves it.
func markGone(tl *tail, scope Scope, gone ...bool) {
	tl.start.scope, tl.outlooks, tl.deleted = scope, outlooksOf(scope, gone, nil), slices.Clone(gone)
}

// A tail whose every source is gone, or that a refusal ends, as a view grown past
// MaxStreams, sends what the file holds of each instance it reads, a batch a walk,
// then ends finished, naming each source, or with the refusal. A demand in flight is
// cancelled, and its reader sends what the file holds too (step 14, cases 9 and 14,
// case 14, G42).
func TestATailThatEndsSendsWhatItHoldsFirst(t *testing.T) {
	t.Parallel()
	wrapped := fmt.Errorf("resolving: %w", errCut)
	for _, tc := range []struct {
		name string
		gone bool
		// err is what the reconcile answered, and want what ends the tail.
		err, want error
	}{
		{"every source gone", true, nil, refusal.New(refusal.CodeFinished, "pods/web-1 in prod, pods/web-2 in prod were deleted")},
		{"too many", false, ErrTooMany, ErrTooMany},
		{"a wrapped refusal", false, wrapped, wrapped},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, web1, web2 := liveFile(t, t.TempDir())
			_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(web1, 0, 5), web2Fill(web2, 3, 3)}, false)
			require.NoError(t, err)
			tl := liveTailOf(
				liveReader(file, web1, web1Stream(), liveEnd, fromStart),
				liveReader(file, web2, web2Running(), liveEnd, posAt(3*time.Second).Prev()))
			waiting := tl.containers[podContainer{podUID: "uid-web-2", container: "app"}].readers[0]
			cancelled := false
			waiting.demand, waiting.stopDemand = &logsync.Demand{}, func() { cancelled = true }
			markGone(tl, web1Web2, tc.gone, tc.gone)
			tl.batch = 2
			out := make(chan TailFrame, 100)

			err = tl.end(t.Context(), out, tc.err)
			close(out)

			assert.Equal(t, tc.want, err)
			var records []logline.Record
			for f := range out {
				records = append(records, *f.Record)
			}
			assert.ElementsMatch(t, append(web1Records(0, 5), line("web-2", "app", 3*time.Second, "web-2 3")), records)
			assert.True(t, cancelled)
			assert.Nil(t, waiting.demand)
		})
	}
}

// A tail that cannot name the hole of a reader that left as it ends, its caller gone,
// fails with the cancel and sends no ending.
func TestATailThatCannotNameAHoleFailsToEnd(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, fromStart))
	left := tl.containers[web1App].readers[0]
	left.state, left.r.hole = readerLeft, holeOver(posAt(11*time.Second).TS, posAt(12*time.Second).TS)
	markGone(tl, web1Scope, true)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	err := tl.end(ctx, make(chan TailFrame), nil)

	require.ErrorIs(t, err, context.Canceled)
}

// A tail from a cursor that owes web-1 a hole, opened once web-1 is deleted, has no
// reader to carry it: the tail names the hole before it ends. A caller gone by then
// fails the ending with the cancel (G21, G42).
func TestATailEndingNamesAHoleItsCursorOwesAnInstanceItNeverRead(t *testing.T) {
	t.Parallel()
	key := InstanceKey{Namespace: "prod", PodName: "web-1", ContainerName: "app", ContainerID: "c-web-1"}
	hole := holeOver(posAt(9*time.Second).TS, posAt(40*time.Second).TS)
	start := pageCursor{scope: web1Scope, positions: map[InstanceKey]position{key: {hole: hole}}}
	gone := func() *tail {
		tl := newTail(nil, "7", &kubelet.Claim{}, nil, start, nil, TailRequest{})
		markGone(tl, web1Scope, true)
		return tl
	}

	out := make(chan TailFrame, 10)
	err := gone().end(t.Context(), out, nil)
	close(out)
	assert.Equal(t, refusal.New(refusal.CodeFinished, "pods/web-1 in prod was deleted"), err)
	assert.Equal(t, new(holeNotice(lineKeyOfGone(key), *hole)), (<-out).Notice)
	assert.Empty(t, out)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, gone().end(ctx, make(chan TailFrame), nil), context.Canceled)
}

// A tail that ends past MaxStreams finds a follow ended 401 the loop had yet to take,
// and its log file closes under the drain. It still ends unauthorized.
func TestATailThatFindsAFatalFollowAsItEndsEndsWithItThoughItsDrainIsCutShort(t *testing.T) {
	t.Parallel()
	s := twoWebs()
	svc, f := serviceOver(t, webMirror(t), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("follow") == "true" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		s.ServeHTTP(w, r)
	}))
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{
		Lines:       []logstore.Line{{Pos: posAt(0), Message: "a"}},
		AtBeginning: true, AtEnd: true,
	})
	tl := catchingUp(t, svc, web1Scope, 0)
	caughtUp(t, tl)
	require.NoError(t, tl.startFollows(t.Context()))
	tr := tailReaderOf(t, tl, "web-1")
	require.Eventually(t, func() bool { return tr.following.State().Ended }, testutil.Timeout, time.Millisecond)
	defer tl.running.Wait()
	require.NoError(t, tl.reg.CloseWith(errCacheCleared))

	err := tl.end(t.Context(), make(chan TailFrame), ErrTooMany)

	require.ErrorIs(t, err, logstore.ErrClosed)
	assert.True(t, isUnauthorized(tl.endingAtClose(t.Context(), err)))
}

// A tail with a source left goes on, and sends nothing; one whose reconcile failed
// otherwise ends with that error, and sends nothing either.
func TestATailWithASourceLeftDoesNotEnd(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 5)}, false)
	require.NoError(t, err)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, fromStart))
	markGone(tl, web1Web2, true, false)
	out := make(chan TailFrame, 100)
	boom := errors.New("boom")

	require.NoError(t, tl.end(t.Context(), out, nil))
	assert.Equal(t, boom, tl.end(t.Context(), out, boom))

	assert.Empty(t, out)
	assert.Equal(t, readerReading, tl.containers[web1App].readers[0].state)
}

// A tail of a pod bound to a UID the mirror keeps as deleted has nothing to wait for:
// it ends at once, finished, naming the pod, and gives back what it holds (G42).
func TestATailOfASourceAlreadyGoneEndsAtOnce(t *testing.T) {
	t.Parallel()
	mirror := webMirror(t)
	mirror.store.Delete(t, webObjects()[2])
	svc, f := serviceOver(t, mirror, twoWebs())
	held := claimsHeld(f)
	scope := podSource("web-1", false, "app")
	scope.Sources[0].UID = "uid-web-1"

	resp, err := svc.TailFromCursor(t.Context(), "7", TailRequest{Scope: scope, Since: timeAt(0)})
	require.NoError(t, err)
	var frames []TailFrame
	for f := range resp.Frames.Frames {
		frames = append(frames, f)
	}

	require.NoError(t, resp.Frames.Err())
	assert.Equal(t, []TailFrame{{Ended: new(refusal.New(refusal.CodeFinished, "pods/web-1 in prod was deleted"))}}, frames)
	require.Eventually(t, func() bool { return held() == 0 }, testutil.Timeout, time.Millisecond)
}

// endedFrame is the next frame of frames past any lines, which must end the tail. A
// notice in its place fails the test naming it, and so does a tail that ended with no
// frame, with its error.
func endedFrame(t *testing.T, frames *cluster.Stream[TailFrame]) *refusal.Refusal {
	t.Helper()
	for {
		select {
		case f, ok := <-frames.Frames:
			switch {
			case !ok:
				t.Fatalf("the tail ended with no frame: %v", frames.Err())
			case f.Notice != nil:
				t.Fatalf("a notice, not the tail's end: %+v", *f.Notice)
			case f.Ended != nil:
				return f.Ended
			}
		case <-time.After(testutil.Timeout): // coverage:ignore the failsafe arm: reaching it waits out Timeout
			t.Fatal("no frame came")
		}
	}
}

// A tail of the pod web-1 alone ends when web-1 is deleted, and when a pod of its name
// with another UID stands in its place, with no frame naming the deletion (step 14,
// case 7, G42).
func TestATailOfAPodEndsWhenThePodIsGone(t *testing.T) {
	t.Parallel()
	finished := refusal.New(refusal.CodeFinished, "pods/web-1 in prod was deleted")
	for _, tc := range []struct {
		name  string
		frame cluster.CollectionWatchFrameType
		after func(*fakeService)
	}{
		{"deleted", cluster.CollectionWatchFrameDeleted, func(*fakeService) {}},
		{"replaced", cluster.CollectionWatchFrameModified, func(f *fakeService) {
			f.store.Apply(t, pod("web-1", "uid-web-1b", "node-a", nil, container{name: "app"}))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := webMirror(t)
			svc, _ := movingService(t, f, twoWebs())
			resp, _ := tailOf(t, svc, TailRequest{Scope: web1Scope, Since: timeAt(0)})
			takeRecords(t, resp.Frames, 2)

			f.betweenReadings(func() {
				f.store.Delete(t, webObjects()[2])
				tc.after(f)
			})
			tell(t, f.pods, bookmark)
			tell(t, f.pods, uidFrame(tc.frame, "web-1", "uid-web-1"))

			assert.Equal(t, &finished, endedFrame(t, resp.Frames))
			for range resp.Frames.Frames {
			}
			assert.NoError(t, resp.Frames.Err())
		})
	}
}

// A view of web-1 and web-2 goes on with web-2 once web-1 is deleted, and ends once
// both are, naming both (step 14, cases 2 and 9, G39, G42).
func TestAViewOfTwoPodsEndsOnceBothAreDeleted(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	svc, resolves := movingService(t, f, twoWebs())
	resp, _ := tailOf(t, svc, TailRequest{Scope: web1Web2, Since: timeAt(0)})
	takeRecords(t, resp.Frames, 4)
	resolves.Drain()

	f.betweenReadings(func() { f.store.Delete(t, webObjects()[2]) })
	tell(t, f.pods, bookmark)
	tell(t, f.pods, uidFrame(cluster.CollectionWatchFrameDeleted, "web-1", "uid-web-1"))
	resolves.Await(t, "the resolve after web-1's deletion")
	noFrame(t, resp.Frames)

	f.betweenReadings(func() { f.store.Delete(t, webObjects()[3]) })
	tell(t, f.pods, uidFrame(cluster.CollectionWatchFrameDeleted, "web-2", "uid-web-2"))

	assert.Equal(t, new(refusal.New(refusal.CodeFinished, "pods/web-1 in prod, pods/web-2 in prod were deleted")), endedFrame(t, resp.Frames))
}

// tailing marks a tail's context, so a hold on the mirror's readings holds only the
// tail's resolve, not a syncer's look at the mirror.
type tailing struct{}

// deleteWeb1Unsent deletes web-1 from f's mirror while the file of svc holds a line of
// it, at 10:00:21, that the tail under a tailing context has not sent: the tail's next
// resolve waits before it reads the mirror while s writes the line, the file saves it
// and web-1 is deleted.
func deleteWeb1Unsent(t *testing.T, svc *Service, f *fakeService, s *logstest.Server) {
	t.Helper()
	held, release := make(chan struct{}), make(chan struct{})
	var hold atomic.Bool
	hold.Store(true)
	f.set(func() {
		f.beforeReading = func(ctx context.Context) {
			if ctx.Value(tailing{}) != nil && hold.CompareAndSwap(true, false) {
				close(held)
				select {
				case <-release:
				case <-ctx.Done(): // coverage:ignore the failsafe arm: the test releases the resolve
				}
			}
		}
	})
	tell(t, f.pods, bookmark)
	tell(t, f.pods, uidFrame(cluster.CollectionWatchFrameModified, "web-1", "uid-web-1"))
	testutil.Wait(t, held, "the held resolve")
	reg, err := svc.registry("7", f.active.Cache.ID, f.active.Cache.Spec.ServerUID)
	require.NoError(t, err)
	ids, err := reg.PutStreams(t.Context(), []logstore.Stream{rowOf("web-1", "app")})
	require.NoError(t, err)
	writeWeb(s, "web-1", 21)
	awaitSaved(t, &reader{file: reg.File(), row: ids[0]}, 21)
	f.store.Delete(t, webObjects()[2])
	close(release)
}

// A tail of the pod web-1 alone, whose file holds a line of web-1 it has not sent when
// web-1 is deleted, sends the line, then ends (step 14, case 7, G39, G42).
func TestATailOfADeletedPodSendsWhatTheFileHoldsBeforeItEnds(t *testing.T) {
	t.Parallel()
	s := twoWebs()
	f := webMirror(t)
	svc, _ := movingService(t, f, s)
	ctx, cancel := context.WithCancel(context.WithValue(t.Context(), tailing{}, true))
	resp, err := svc.TailFromCursor(ctx, "7", TailRequest{Scope: web1Scope, Since: timeAt(0)})
	require.NoError(t, err)
	t.Cleanup(func() {
		cancel()
		for range resp.Frames.Frames {
		}
	})
	takeRecords(t, resp.Frames, 2)

	deleteWeb1Unsent(t, svc, f, s)

	assert.Equal(t, []int{21}, secondsOf(takeRecords(t, resp.Frames, 1)))
	assert.Equal(t, new(refusal.New(refusal.CodeFinished, "pods/web-1 in prod was deleted")), endedFrame(t, resp.Frames))
}

// A tail of the Deployment web bound to its UID, opened once the Deployment is
// deleted, names it in a notice first, then reads the pods it leaves (G42).
func TestATailOfAWorkloadAlreadyDeletedNamesItAtOnce(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	f.store.Delete(t, webObjects()[0])
	svc, _ := movingService(t, f, twoWebs())
	scope := Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourceDeployment, Name: "web", UID: "dep-web", Containers: []string{"app"}}}}

	resp, _ := tailOf(t, svc, TailRequest{Scope: scope, Since: timeAt(0)})

	notice := takeFrame(t, resp.Frames).Notice
	assert.Equal(t, &Notice{Code: refusal.CodeSourceDeleted, Message: "deployments/web in prod was deleted"}, notice)
	assert.Len(t, takeRecords(t, resp.Frames, 4), 4)
}

// A tail of the Deployment whose pods all leave, as one scaled to zero, waits, and
// reads the pod it is scaled back to from the tail's start (step 14, case 8, G42).
func TestATailOfADeploymentScaledToZeroWaitsForItsPods(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	svc, resolves := movingService(t, f, web3Server())
	resp, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(time.Second)})
	takeRecords(t, resp.Frames, 3)
	resolves.Drain()

	objects := webObjects()
	f.betweenReadings(func() {
		f.store.Delete(t, objects[2])
		f.store.Delete(t, objects[3])
	})
	tell(t, f.pods, bookmark)
	tell(t, f.pods, uidFrame(cluster.CollectionWatchFrameDeleted, "web-1", "uid-web-1"))
	tell(t, f.pods, uidFrame(cluster.CollectionWatchFrameDeleted, "web-2", "uid-web-2"))
	resolves.Await(t, "the resolve after the scale to zero")
	noFrame(t, resp.Frames)

	f.store.Apply(t, webPod("web-3", "node-a", container{name: "app"}))
	tell(t, f.pods, podFrame(cluster.CollectionWatchFrameAdded, "web-3"))

	joined := takeRecords(t, resp.Frames, 2)
	assert.Equal(t, []int{2, 8}, secondsOf(joined))
	assert.Equal(t, []string{"web-3", "web-3"}, podsOfRecords(joined))
}

// A tail of the Deployment web bound to its UID, as the dashboard binds it, goes on
// once the Deployment is deleted: it names the Deployment in a notice and reads the
// pods it leaves. web-1, deleted while the file holds a line of it the tail has not
// sent, sends the line and leaves. Once web-2 is deleted too the tail waits: it does
// not end (step 14, G42).
func TestATailOfADeletedWorkloadNamesItAndReadsThePodsItLeaves(t *testing.T) {
	t.Parallel()
	s := twoWebs()
	f := webMirror(t)
	svc, resolves := movingService(t, f, s)
	scope := Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourceDeployment, Name: "web", UID: "dep-web", Containers: []string{"app"}}}}
	ctx, cancel := context.WithCancel(context.WithValue(t.Context(), tailing{}, true))
	resp, err := svc.TailFromCursor(ctx, "7", TailRequest{Scope: scope, Since: timeAt(0)})
	require.NoError(t, err)
	t.Cleanup(func() {
		cancel()
		for range resp.Frames.Frames {
		}
	})
	takeRecords(t, resp.Frames, 4)
	resolves.Drain()
	objects := webObjects()
	deployments := f.workload("deployments")
	deleted := cluster.ClusterCachedDataObjectCollectionWatchFrame{Type: cluster.CollectionWatchFrameDeleted, Object: &cluster.ClusterCachedDataObject{UID: "dep-web", APIVersion: "apps/v1", Kind: "Deployment", Namespace: "prod", Name: "web"}}

	f.betweenReadings(func() { f.store.Delete(t, objects[0]) })
	tell(t, deployments, bookmark)
	tell(t, deployments, deleted)
	resolves.Await(t, "the resolve after the Deployment's deletion")
	notice := takeFrame(t, resp.Frames).Notice
	assert.Equal(t, &Notice{Code: refusal.CodeSourceDeleted, Message: "deployments/web in prod was deleted"}, notice)
	noFrame(t, resp.Frames)

	deleteWeb1Unsent(t, svc, f, s)

	web1 := takeRecords(t, resp.Frames, 1)
	assert.Equal(t, []string{"web-1"}, podsOfRecords(web1))
	assert.Equal(t, []int{21}, secondsOf(web1))
	resolves.Await(t, "the resolve after web-1's deletion")
	noFrame(t, resp.Frames)

	f.betweenReadings(func() { f.store.Delete(t, objects[3]) })
	tell(t, f.pods, uidFrame(cluster.CollectionWatchFrameDeleted, "web-2", "uid-web-2"))
	resolves.Await(t, "the resolve after web-2's deletion")
	noFrame(t, resp.Frames)
}

// A tail of the pod web-3 before the mirror shows it waits, reads it from the tail's
// start once it comes, and ends once it is deleted: the tail bound it to its UID
// (step 14, cases 7 and 10, G39, G42).
func TestATailOfAPodNotYetShownWaitsAndEndsWhenItIsGone(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	svc, _ := movingService(t, f, web3Server())
	resp, _ := tailOf(t, svc, TailRequest{Scope: podSource("web-3", false, "app"), Since: timeAt(time.Second)})
	noFrame(t, resp.Frames)

	web3 := webPod("web-3", "node-a", container{name: "app"})
	joinWeb3(t, f)
	assert.Equal(t, []int{2, 8}, secondsOf(takeRecords(t, resp.Frames, 2)))

	f.betweenReadings(func() { f.store.Delete(t, web3) })
	tell(t, f.pods, podFrame(cluster.CollectionWatchFrameDeleted, "web-3"))
	assert.Equal(t, new(refusal.New(refusal.CodeFinished, "pods/web-3 in prod was deleted")), endedFrame(t, resp.Frames))
}

// A tail whose log file closes while it opens, between one instance's handle and the
// next's, fails to open with the file's error.
func TestATailWhoseHandleCannotBeTakenFailsToOpen(t *testing.T) {
	t.Parallel()
	svc, _ := serviceOver(t, sharedMirror(t), twoWebs())
	var once sync.Once
	svc.covering = func(_ int64, c coverer) coverer {
		once.Do(func() { require.NoError(t, svc.Close()) })
		return c
	}

	_, err := openTail(t.Context(), t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})

	assert.ErrorIs(t, err, logstore.ErrClosed)
}

// endOf drains frames until they close, and answers the refusal of the Ended frame
// among them, nil with none.
func endOf(t *testing.T, frames <-chan TailFrame) *refusal.Refusal {
	t.Helper()
	var ended *refusal.Refusal
	for {
		select {
		case f, ok := <-frames:
			if !ok {
				return ended
			}
			if f.Ended != nil {
				ended = f.Ended
			}
		case <-time.After(testutil.Timeout): // coverage:ignore the failsafe arm: reaching it waits out Timeout
			t.Fatal("the tail did not end")
			return nil
		}
	}
}

// A view that grows past MaxStreams containers ends the tail, saying so (step 14,
// case 14, G42).
func TestATailWhoseViewGrowsPastMaxStreamsEnds(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	svc, f := serviceOver(t, f, twoWebs())
	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})
	takeRecords(t, tl.Frames, 4)

	addPods(t, f, MaxStreams-1)
	tell(t, f.pods, bookmark)
	sendPod(t, f, "many-0")

	assert.Equal(t, &ErrTooMany, endOf(t, tl.Frames.Frames))
	assert.NoError(t, tl.Frames.Err())
}

// web1ReaderOf is tl's reader of web-1's app instance n, from 0.
func web1ReaderOf(t *testing.T, tl *tail, n int) *tailReader {
	t.Helper()
	id := containerID("uid-web-1", "app", n)
	for tr := range tl.readers() {
		if tr.r.st.gen.instance == id {
			return tr
		}
	}
	require.FailNow(t, "no reader of web-1's instance "+strconv.Itoa(n))
	return nil
}

// recordsOfFrames is the lines of frames.
func recordsOfFrames(frames []TailFrame) []logline.Record {
	var out []logline.Record
	for _, f := range frames {
		if f.Record != nil {
			out = append(out, *f.Record)
		}
	}
	return out
}

// unservedWeb1 is a tail of web-1 from 10:00:00 over s, opened, whose app container
// restarted: the node removed A's log, of which the file holds fills, and B runs.
func unservedWeb1(t *testing.T, s *logstest.Server, fills ...logstore.Fill) *tail {
	t.Helper()
	f := webMirror(t)
	f.store.Apply(t, restartedWeb1())
	svc, _ := serviceOver(t, f, s)
	seed(t, svc, f, rowOf("web-1", "app"), fills...)
	return catchingUp(t, svc, web1Scope, 0)
}

// probedAndCaughtUp is every frame tl sends up to its live part: the notices of what
// its probes found unserved, then its catching up.
func probedAndCaughtUp(t *testing.T, tl *tail) []TailFrame {
	t.Helper()
	out := make(chan TailFrame, 10)
	require.NoError(t, tl.nameProbed(t.Context(), out))
	close(out)
	var frames []TailFrame
	for f := range out {
		frames = append(frames, f)
	}
	return append(frames, caughtUp(t, tl)...)
}

// errSkipped is the cause of a demand that found the cluster no longer serves a previous
// log.
var errSkipped = fmt.Errorf("%w: %w", refusal.New(refusal.CodeStreamSkipped, "the cluster no longer serves this previous log"), errors.New("gone"))

// readsPastCancel is a file whose reads run though their context has ended, so a
// cancel lands on what the walk sends.
type readsPastCancel struct {
	logsync.File
}

func (f readsPastCancel) Read(ctx context.Context, fn func(logstore.Reader) error) error {
	return f.File.Read(context.WithoutCancel(ctx), fn)
}

// The notice of a previous log the cluster no longer serves names the previous log,
// though the resolve its stream is from still shows the instance as current: a restart
// can outrun the resolve.
func TestAnUnservedNoticeNamesThePreviousLog(t *testing.T) {
	t.Parallel()
	st := web1Stream()
	require.False(t, st.lineKey().Previous)

	n := unservedNotice(st, &unservedLog{cause: errSkipped})

	assert.Equal(t, &webPreviousStream, n.Stream)
}

// web-1 restarts under an open tail. A's lines sent before the restart are not marked
// previous. Those read once the view shows the restart are, and B's lines follow them
// (case 6, G16, G20).
//
// A's follow is held, so the lines A writes at 10:00:02 and 10:00:03 reach the file
// only once the tail has resolved the restart.
func TestARestartUnderAnOpenTailMarksTheOldInstancesLaterLinesPrevious(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	s := newLogServer()
	s.Add(key, stampedLines(0, 1)...)
	followed := testutil.NewSignal()
	release := make(chan struct{})
	var first atomic.Bool
	s.OnRequest = func(n int) {
		s.Mu.Lock()
		k, follows := s.Keys[n], s.Queries[n].Get("follow") == "true"
		s.Mu.Unlock()
		if k == key && follows && !first.Swap(true) {
			followed.Fire()
			<-release
		}
	}
	f := webMirror(t)
	svc, resolves := movingService(t, f, s)
	unhold := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unhold)
	tl, _ := tailOf(t, svc, TailRequest{Scope: web1Scope, Since: timeAt(0)})
	before := takeRecords(t, tl.Frames, 2)
	followed.Wait(t, "A's follow")
	resolves.Drain()

	s.Add(key, stampedLines(2, 3)...)
	f.store.Apply(t, restartedWeb1())
	s.Restart(key, stampedLines(10)...)
	tell(t, f.pods, bookmark)
	sendPod(t, f, "web-1")
	resolves.Await(t, "the resolve after the restart")
	unhold()

	after := takeRecords(t, tl.Frames, 3)

	a, b := containerID("uid-web-1", "app", 0), containerID("uid-web-1", "app", 1)
	assert.Equal(t, []int{0, 1}, secondsOf(before))
	assert.Equal(t, []bool{false, false}, previousOf(before))
	assert.Equal(t, []int{2, 3, 10}, secondsOf(after))
	assert.Equal(t, []bool{true, true, false}, previousOf(after))
	assert.Equal(t, []string{a, a, b}, instancesOf(after))
	noFrame(t, tl.Frames)
}

// web-1 restarted, and A's log is gone from the node: the file holds half of it. A
// tail from before the restart names A's log, sends that half, then B's lines (case
// 10, G22, G41).
func TestATailFromBeforeARestartNamesTheOldInstancesUnservedLog(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", stampedLines(8, 9)...)
	f := webMirror(t)
	f.store.Apply(t, restartedWeb1())
	svc, _ := serviceOver(t, f, s)
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: secondLines(3, 4), AtBeginning: true})
	tl, _ := tailOf(t, svc, TailRequest{Scope: web1Scope, Since: timeAt(0)})

	n := takeFrame(t, tl.Frames)
	a := takeRecords(t, tl.Frames, 2)
	b := takeRecords(t, tl.Frames, 2)

	require.NotNil(t, n.Notice, "a frame that is not a notice: %s", describeFrame(n))
	assert.Equal(t, refusal.CodeStreamSkipped, n.Notice.Code)
	assert.Equal(t, &webPreviousStream, n.Notice.Stream)
	assert.Equal(t, []int{3, 4}, secondsOf(a))
	assert.Equal(t, []bool{true, true}, previousOf(a))
	assert.Equal(t, []int{8, 9}, secondsOf(b))
	assert.Equal(t, []bool{false, false}, previousOf(b))
	assert.Nil(t, b[0].Gap)
	noFrame(t, tl.Frames)
}

// previousOf is whether each record is of its container's previous instance.
func previousOf(records []logline.Record) []bool {
	out := make([]bool, len(records))
	for i, rec := range records {
		out[i] = rec.Stream.Previous
	}
	return out
}

// refusingWebs is s answering every request of web-1's and web-2's app with code.
func refusingWebs(s *logstest.Server, code int) *logstest.Server {
	for _, key := range []string{"prod/web-1/app", "prod/web-2/app"} {
		s.SetRefusal(key, &logstest.Denial{Code: code, Message: "no"})
	}
	return s
}

// A tail of two pods named by themselves, both excluded, names each, then ends: with
// read-failed listing both, or unauthorized where the cluster denied both. A tail that
// ends on its own closes its mirror watches (step 16, cases 16 and 22, G42).
func TestATailOfPodsWhoseEveryInstanceIsExcludedEnds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		code int
		want refusal.Refusal
	}{
		{"read-failed", http.StatusBadRequest, refusal.New(refusal.CodeReadFailed, "no container of this view could be read: prod/web-1/app, prod/web-2/app")},
		{"denied", http.StatusForbidden, refusal.New(refusal.CodeUnauthorized, "the cluster refused to show any log of this view")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, f := serviceOver(t, sharedMirror(t), refusingWebs(twoWebs(), tc.code))
			f.podsDone = make(chan struct{})
			resp, _ := tailOf(t, svc, TailRequest{Scope: web1Web2, Since: timeAt(0)})

			var excluded []string
			for range 2 {
				n := takeFrame(t, resp.Frames).Notice
				require.NotNil(t, n)
				assert.Equal(t, refusal.CodeStreamExcluded, n.Code)
				excluded = append(excluded, n.Stream.PodName)
			}

			assert.ElementsMatch(t, []string{"web-1", "web-2"}, excluded)
			assert.Equal(t, &tc.want, endedFrame(t, resp.Frames))
			testutil.Wait(t, f.podsDone, "the pods watch's end")
			for range resp.Frames.Frames {
			}
			assert.NoError(t, resp.Frames.Err())
		})
	}
}

// A tail of a Deployment whose every pod is excluded does not end: it reads a pod the
// Deployment adds (step 16, case 17, G42).
func TestATailOfAWorkloadWhoseEveryInstanceIsExcludedWaitsForNewPods(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	svc, resolves := movingService(t, f, refusingWebs(web3Server(), http.StatusBadRequest))
	resp, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(time.Second)})
	for range 2 {
		assert.Equal(t, refusal.CodeStreamExcluded, takeFrame(t, resp.Frames).Notice.Code)
	}
	resolves.Drain()
	tell(t, f.pods, bookmark)
	resolves.Await(t, "a resolve of the view")
	noFrame(t, resp.Frames)

	joinWeb3(t, f)

	joined := takeRecords(t, resp.Frames, 2)
	assert.Equal(t, []int{2, 8}, secondsOf(joined))
	assert.Equal(t, []string{"web-3", "web-3"}, podsOfRecords(joined))
}

// A tail that meets a 401, a revoked claim, or a cluster that answers as another
// server, while it catches up sends what the file holds of each instance past the
// pages it sent, then ends as the refusal says (G42).
func TestATailRefusedWhileCatchingUpSendsWhatItHoldsThenEnds(t *testing.T) {
	t.Parallel()
	unauthorized := refusal.New(refusal.CodeUnauthorized, "the cluster refused to show this log: Unauthorized")
	for name, tc := range map[string]struct {
		refused error
		want    refusal.Refusal
	}{
		"a 401":           {unauthorized, unauthorized},
		"a revoked claim": {kubelet.ErrRevoked, kubelet.ErrRevoked},
		"another server":  {fmt.Errorf("reading: %w", cluster.ErrIdentityMismatch), errIdentityMoved},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, _ := serviceOver(t, sharedMirror(t), twoWebs())
			tl := catchingUp(t, svc, webScope, 0)
			web1 := tailReaderOf(t, tl, "web-1").r.row
			// web-1's demand saves its lines and then meets the refusal, once web-2's has
			// saved its own, so the page fails with both instances' lines in the file.
			web2Saved := make(chan struct{})
			var once sync.Once
			svc.covering = func(r int64, c coverer) coverer {
				h := c.(*logsync.Handle)
				return coverFunc{h: h, cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
					o, err := h.Cover(ctx, d)
					if r != web1 {
						once.Do(func() { close(web2Saved) })
						return o, err
					}
					select {
					case <-web2Saved:
					case <-ctx.Done(): // coverage:ignore the failsafe arm: web-2's demand always ends
						return logsync.Outcome{}, ctx.Err()
					}
					return logsync.Outcome{}, tc.refused
				}}
			}
			out := make(chan TailFrame, 100)

			err := tl.run(t.Context(), out)
			close(out)

			assert.Equal(t, tc.want, err)
			byPod := map[string][]string{}
			for f := range out {
				require.NotNil(t, f.Record, "a frame other than a line")
				byPod[f.Record.Stream.PodName] = append(byPod[f.Record.Stream.PodName], f.Record.Message)
			}
			assert.Equal(t, map[string][]string{"web-1": {"a", "b"}, "web-2": {"c", "d"}}, byPod)
		})
	}
}

// A follow's fatal failure ends the tail ahead of a view with nothing more to give: a
// reader's last turn can give its follow back before the loop hears of the failure,
// and the tail must not end as finished (step 16, case 18, G42).
func TestAFollowsFatalFailureEndsTheTailAheadOfASpentView(t *testing.T) {
	t.Parallel()
	unauthorized := refusal.New(refusal.CodeUnauthorized, "the cluster refused to show this log: Unauthorized")
	tl := endingTail(web1Scope, nil, []bool{true}, []endingReader{{sourced(web1Stream(), 0), readerEnded, ""}})
	require.Equal(t, refusal.New(refusal.CodeFinished, "pods/web-1 in prod finished"), tl.viewEnding())
	tl.fatal = unauthorized

	err := tl.end(t.Context(), make(chan TailFrame), nil)

	assert.Equal(t, unauthorized, err)
}

// A follow the cluster answers 401, once the tail is live, ends the tail as
// unauthorized, after the lines it holds: the follow reports the failure in its state
// alone, and no later read that works hides it (step 16, case 18, G42).
func TestATailWhoseFollowMeetsA401EndsAsUnauthorized(t *testing.T) {
	t.Parallel()
	s := twoWebs()
	unauthorized := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("follow") == "true" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		s.ServeHTTP(w, r)
	})
	svc, f := serviceOver(t, sharedMirror(t), unauthorized)
	held := claimsHeld(f)
	resp, _ := tailOf(t, svc, TailRequest{Scope: web1Scope, Since: timeAt(0)})

	records := takeRecords(t, resp.Frames, 2)

	assert.Equal(t, []int{0, 5}, secondsOf(records))
	assert.Equal(t, refusal.CodeUnauthorized, endedFrame(t, resp.Frames).Code)
	require.Eventually(t, func() bool { return held() == 0 }, testutil.Timeout, time.Millisecond)
}

// A tail whose cluster is disabled ends as revoked (G42).
func TestATailWhoseClusterIsDisabledEndsAsRevoked(t *testing.T) {
	t.Parallel()
	svc, f := serviceOver(t, sharedMirror(t), twoWebs())
	records := make(chan cluster.ClusterCollectionWatchFrame)
	f.set(func() { f.frames = records })
	resp, _ := tailOf(t, svc, TailRequest{Scope: web1Scope, Since: timeAt(0)})
	takeRecords(t, resp.Frames, 2)
	disabled := enabledCluster()
	disabled.Spec.Enabled = false

	select {
	case records <- cluster.ClusterCollectionWatchFrame{Type: cluster.CollectionWatchFrameModified, Cluster: disabled}:
	case <-time.After(testutil.Timeout): // coverage:ignore the failsafe arm: reaching it waits out Timeout
		t.Fatal("no watch took the record")
	}

	assert.Equal(t, &kubelet.ErrRevoked, endOf(t, resp.Frames.Frames))
	assert.NoError(t, resp.Frames.Err())
}

// A quiet connection the cluster closes with no error is opened again: the tail goes
// on, with no notice (step 16, case 19, G42).
func TestATailGoesOnPastAQuietConnectionClosedWithNoError(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	s := twoWebs()
	svc, _ := followService(t, s)
	resp, _ := tailOf(t, svc, TailRequest{Scope: web1Scope, Since: timeAt(0)})
	takeRecords(t, resp.Frames, 2)

	s.End(key)
	require.Eventually(t, func() bool { return s.FollowsOpened(key) >= 2 }, testutil.Timeout, time.Millisecond)
	s.Resume(key)
	writeWeb(s, "web-1", 21)

	assert.Equal(t, []int{21}, secondsOf(takeRecords(t, resp.Frames, 1)))
}

// web1Web2Succeeded has web-1 and web-2 in f's mirror reach Succeeded, and tells the
// tail.
func web1Web2Succeeded(t *testing.T, f *fakeService) {
	t.Helper()
	f.betweenReadings(func() {
		for _, name := range []string{"web-1", "web-2"} {
			f.store.Apply(t, inPhase(webPod(name, "node-a", container{name: "app"}, container{name: "istio-proxy"}), "Succeeded"))
		}
	})
	tell(t, f.pods, bookmark)
	sendPod(t, f, "web-1")
	sendPod(t, f, "web-2")
}

// A tail of two pods named by themselves, both of which reach Succeeded, sends each
// one's last lines, then ends finished, naming both, and closes its mirror watches
// (step 16, cases 20 and 22, G42).
func TestATailOfPodsThatFinishSendsTheirLastLinesThenEnds(t *testing.T) {
	t.Parallel()
	s := twoWebs()
	f := webMirror(t)
	f.podsDone = make(chan struct{})
	svc, _ := movingService(t, f, s)
	resp, _ := tailOf(t, svc, TailRequest{Scope: web1Web2, Since: timeAt(0)})
	takeRecords(t, resp.Frames, 4)

	writeWeb(s, "web-1", 21)
	writeWeb(s, "web-2", 22)
	web1Web2Succeeded(t, f)
	s.End("prod/web-1/app")
	s.End("prod/web-2/app")

	last := takeRecords(t, resp.Frames, 2)
	assert.ElementsMatch(t, []int{21, 22}, secondsOf(last))
	assert.Equal(t, new(refusal.New(refusal.CodeFinished, "pods/web-1 in prod, pods/web-2 in prod finished")), endedFrame(t, resp.Frames))
	testutil.Wait(t, f.podsDone, "the pods watch's end")
	for range resp.Frames.Frames {
	}
	assert.NoError(t, resp.Frames.Err())
}

// A tail of a Deployment whose every container stops does not end: it reads the
// instance that restarts (step 16, case 23, G42).
func TestATailOfAWorkloadWhoseContainersStopReadsTheirRestarts(t *testing.T) {
	t.Parallel()
	s := webServer()
	f := webMirror(t)
	svc, resolves := movingService(t, f, s)
	resp, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})
	takeRecords(t, resp.Frames, 4)
	resolves.Drain()

	f.betweenReadings(func() {
		for _, name := range []string{"web-1", "web-2"} {
			f.store.Apply(t, finished(webPod(name, "node-a", container{name: "app"}, container{name: "istio-proxy"})))
		}
	})
	s.End("prod/web-1/app")
	s.End("prod/web-2/app")
	tell(t, f.pods, bookmark)
	sendPod(t, f, "web-1")
	sendPod(t, f, "web-2")
	resolves.Await(t, "the resolve after the stop")
	noFrame(t, resp.Frames)

	restartWeb1To(t, f, s, 1, stampedLines(30)...)

	restarted := takeRecords(t, resp.Frames, 1)
	assert.Equal(t, []int{30}, secondsOf(restarted))
	assert.Equal(t, []string{containerID("uid-web-1", "app", 1)}, instancesOf(restarted))
}

// batchMirror is web's nodes, the Job batch with no condition yet, controlled by
// owner when it is not nil, and its pod batch-1, running app, which wrote at 10:00:01.
func batchMirror(t *testing.T, owner map[string]any, more ...map[string]any) (*fakeService, *logstest.Server) {
	t.Helper()
	s := newLogServer()
	s.Add("prod/batch-1/app", stampedLines(1)...)
	objects := append(webNodes(), batchJob("batch", "job-batch", owner, ""), batchPod("batch-1", "batch", "job-batch"))
	return newMirror(t, append(objects, more...)...), s
}

// batchDone has the Job batch in f's mirror reach cond with its pod Succeeded, ends
// the pod's log in s, and tells the tail.
func batchDone(t *testing.T, f *fakeService, s *logstest.Server, owner map[string]any, cond string) {
	t.Helper()
	f.betweenReadings(func() {
		f.store.Apply(t, inPhase(batchPod("batch-1", "batch", "job-batch"), "Succeeded"))
		f.store.Apply(t, batchJob("batch", "job-batch", owner, cond))
	})
	s.End("prod/batch-1/app")
	tell(t, f.pods, bookmark)
	sendPod(t, f, "batch-1")
	tell(t, f.workload("jobs"), bookmark)
}

// A tail of a Job ends finished once the Job is Complete and its pods are finished,
// not while the Job runs on (step 16, case 24, G42).
func TestATailOfAJobEndsOnceItIsCompleteAndItsPodsFinished(t *testing.T) {
	t.Parallel()
	f, s := batchMirror(t, nil)
	svc, resolves := movingService(t, f, s)
	jobScope := Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourceJob, Name: "batch"}}}
	resp, _ := tailOf(t, svc, TailRequest{Scope: jobScope, Since: timeAt(0)})
	assert.Equal(t, []int{1}, secondsOf(takeRecords(t, resp.Frames, 1)))
	resolves.Drain()

	batchDone(t, f, s, nil, "")
	resolves.Await(t, "the resolve after the pod finished")
	noFrame(t, resp.Frames)

	f.betweenReadings(func() { f.store.Apply(t, batchJob("batch", "job-batch", nil, "Complete")) })
	tell(t, f.workload("jobs"), bookmark)

	assert.Equal(t, new(refusal.New(refusal.CodeFinished, "jobs/batch in prod finished")), endedFrame(t, resp.Frames))
}

// A tail of a CronJob does not end when one of its Jobs completes: it can start
// another (step 16, case 24, G42).
func TestATailOfACronJobDoesNotEndWhenOneOfItsJobsCompletes(t *testing.T) {
	t.Parallel()
	owner := controller("batch/v1", "CronJob", "nightly", "cron-nightly")
	f, s := batchMirror(t, owner, workload("batch/v1", "CronJob", "nightly", "cron-nightly", nil))
	svc, resolves := movingService(t, f, s)
	cronScope := Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourceCronJob, Name: "nightly"}}}
	resp, _ := tailOf(t, svc, TailRequest{Scope: cronScope, Since: timeAt(0)})
	assert.Equal(t, []int{1}, secondsOf(takeRecords(t, resp.Frames, 1)))
	resolves.Drain()

	batchDone(t, f, s, owner, "Complete")
	resolves.Await(t, "the resolve after the Job completed")

	noFrame(t, resp.Frames)
}

// A tail whose follow meets a revoked claim, once it has caught up, sends what the file
// holds past each reader's edge, then ends as revoked (G42).
func TestATailWhoseFollowIsRevokedSendsWhatItHoldsThenEnds(t *testing.T) {
	t.Parallel()
	svc, f := serviceOver(t, sharedMirror(t), twoWebs())
	tl := catchingUp(t, svc, web1Scope, 0)
	tr := tailReaderOf(t, tl, "web-1")
	var once sync.Once
	svc.covering = func(_ int64, c coverer) coverer {
		h := c.(*logsync.Handle)
		return coverFunc{h: h, cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
			o, err := h.Cover(ctx, d)
			// Past the edge, a line another tail's follow saved, and then the cluster is
			// disabled, so the follow's claim is refused.
			once.Do(func() {
				late := logstore.Fill{Stream: tr.r.row, Lines: []logstore.Line{{Pos: posAt(7 * time.Second), Message: "late"}}}
				_, werr := tr.r.file.(*logstore.Store).Write(ctx, []logstore.Fill{late}, false)
				require.NoError(t, werr)
				f.set(func() { f.acquireErr = cluster.ErrNotConnectable })
			})
			return o, err
		}}
	}
	out := make(chan TailFrame, 100)

	err := tl.run(t.Context(), out)
	close(out)

	assert.ErrorIs(t, err, kubelet.ErrRevoked)
	var messages []string
	for f := range out {
		require.NotNil(t, f.Record, "a frame other than a line")
		messages = append(messages, f.Record.Message)
	}
	assert.Equal(t, []string{"a", "b", "late"}, messages)
}

// A reader's last turn gives back its follow before the loop takes its change.
// A follow meets a 401 as its reader walks its instance's last lines. The walk looks
// at the follow before it ends the reader, and ends the tail as unauthorized.
func TestAReadersLastWalkTakesItsFollowsFatalFailure(t *testing.T) {
	t.Parallel()
	s := twoWebs()
	f := webMirror(t)
	f.store.Apply(t, inPhase(webPod("web-1", "node-a", container{name: "app"}), "Succeeded"))
	svc, _ := serviceOver(t, f, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("follow") == "true" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		s.ServeHTTP(w, r)
	}))
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{
		Lines:       []logstore.Line{{Pos: posAt(0), Message: "a"}, {Pos: posAt(5 * time.Second), Message: "b"}},
		AtBeginning: true, AtEnd: true,
	})
	tl := catchingUp(t, svc, web1Scope, 0)
	caughtUp(t, tl)
	require.NoError(t, tl.startFollows(t.Context()))
	tr := tailReaderOf(t, tl, "web-1")
	require.Eventually(t, func() bool { return tr.following.State().Ended }, testutil.Timeout, time.Millisecond)
	require.Equal(t, kubelet.FailFatal, kubelet.FailureKind(tr.following.State().EndedBy))
	out := make(chan TailFrame, 10)

	defer tl.running.Wait()
	err := tl.walkAndSend(t.Context(), out, tr)

	got, ok := refusal.As(err)
	require.True(t, ok)
	assert.Equal(t, refusal.CodeUnauthorized, got.Code)
	assert.Equal(t, readerReading, tr.state)
}

// A 401 that ended the follow still ends the tail as unauthorized (G42).
func TestAFatalFollowSurvivesTheReadersLastTurn(t *testing.T) {
	t.Parallel()
	s := twoWebs()
	f := webMirror(t)
	f.store.Apply(t, inPhase(webPod("web-1", "node-a", container{name: "app"}), "Succeeded"))
	svc, _ := serviceOver(t, f, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("follow") == "true" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		s.ServeHTTP(w, r)
	}))
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{
		Lines:       []logstore.Line{{Pos: posAt(0), Message: "a"}, {Pos: posAt(5 * time.Second), Message: "b"}},
		AtBeginning: true, AtEnd: true,
	})
	tl := catchingUp(t, svc, web1Scope, 0)
	caughtUp(t, tl)
	require.NoError(t, tl.startFollows(t.Context()))
	tr := tailReaderOf(t, tl, "web-1")
	require.Eventually(t, func() bool { return tr.following.State().Ended }, testutil.Timeout, time.Millisecond)
	require.Equal(t, kubelet.FailFatal, kubelet.FailureKind(tr.following.State().EndedBy))
	out := make(chan TailFrame, 10)

	// The end of a turn whose look at the follow came before the follow failed.
	defer tl.running.Wait()
	tl.stop(tr, readerEnded)
	err := tl.end(t.Context(), out, nil)

	got, ok := refusal.As(err)
	require.True(t, ok)
	assert.Equal(t, refusal.CodeUnauthorized, got.Code)
}

// A previous instance the tail is past keeps the cursor's hole, which the tail
// names once before it ends (G21).
func TestASkippedReaderKeepsItsCursorsHole(t *testing.T) {
	t.Parallel()
	svc, f := serviceOver(t, sharedMirror(t), twoWebs())
	reg, err := svc.registry("7", f.active.Cache.ID, f.active.Cache.Spec.ServerUID)
	require.NoError(t, err)
	st := sourced(web1Stream(), 0)
	st.gen.instance, st.last = "containerd://old", "containerd://old"
	st.finishedAt = at(time.Second).UnixNano()
	hole := logline.Gap{After: at(0), Before: at(time.Second)}
	p := position{Cursor: st.instanceCursor().At(posAt(3 * time.Second)), hole: &hole}
	c := pageCursor{scope: web1Scope, dir: logline.Newer, positions: map[InstanceKey]position{keyOf(st): p}}
	tl := newTail(svc, "7", &kubelet.Claim{}, reg, c, nil, TailRequest{Since: timeAt(0)})
	tl.outlooks[0] = outlookFinished
	tr := tl.newReader(st, 1)
	out := make(chan TailFrame, 10)

	tl.add(tr, []stream{st})
	tl.stand(c, []stream{st}, true)
	require.Equal(t, readerSkipped, tr.state)
	require.Empty(t, tl.unread)
	require.Error(t, tl.end(t.Context(), out, nil))
	close(out)

	require.Len(t, out, 1)
	assert.Equal(t, new(holeNotice(st.lineKey(), hole)), (<-out).Notice)
}

// The mirror loses web-1's container status as a tail from now probes it, and shows
// it again a moment later. The probe is tried again and finds the edge, so the tail
// sends no line written before it opened (G36).
func TestATailFromNowSendsNoOldLineOfAnInstanceTheMirrorLosesForAMoment(t *testing.T) {
	t.Parallel()
	s := webServer()
	svc, f := serviceOver(t, webMirror(t), s)
	// As followService: a held line's commit has a test's timeout.
	svc.set.timing.Flush = testutil.Timeout
	var calls atomic.Int32
	f.set(func() {
		f.beforeReading = func(context.Context) {
			switch calls.Add(1) {
			case 2:
				body := webObjects()[2]
				delete(body["status"].(map[string]any), "containerStatuses")
				f.store.Apply(t, body)
			case 3:
				f.store.Apply(t, webObjects()[2])
			}
		}
	})
	resp, _ := tailOf(t, svc, TailRequest{Scope: web1Scope})

	writeWeb(s, "web-1", 21)

	assert.Equal(t, []int{21}, secondsOf(takeRecords(t, resp.Frames, 1)))
}

// web1Waiting is web's objects with web-1's app waiting to start again: the mirror
// names its last instance alone, which a plain request serves, finished at 10:00:05.
func web1Waiting() []map[string]any {
	objects := webObjects()
	web1 := restartedWeb1()
	app := web1["status"].(map[string]any)["containerStatuses"].([]any)[0].(map[string]any)
	app["state"] = map[string]any{"waiting": map[string]any{"reason": "CrashLoopBackOff"}}
	objects[2] = web1
	return append(objects, webNodes()...)
}

// waitingToStart is the node's answer for a container that waits to start.
var waitingToStart = &logstest.Denial{Code: http.StatusBadRequest, Message: `container "app" in pod "web-1" is waiting to start: CrashLoopBackOff`}

// A tail waits for a container that waits to start again, and says nothing. Once it
// starts, the tail reads the instance before it, then the new one from the tail's
// start (G39). The node starts it before the mirror shows it, as a cluster does: a
// plain read of the waiting instance in between gets the new one's line, which the
// trim drops past the waiting instance's finish.
func TestATailWaitsForAContainerToStartAndReadsItFromItsStart(t *testing.T) {
	t.Parallel()
	f := newMirror(t, web1Waiting()...)
	s := webServer()
	s.SetRefusal("prod/web-1/app", waitingToStart)
	svc, resolves := movingService(t, f, s)
	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})
	assert.Equal(t, []int{3, 12}, secondsOf(takeRecords(t, tl.Frames, 2)))
	noFrame(t, tl.Frames)
	resolves.Drain()

	s.SetRefusal("prod/web-1/app", nil)
	s.Restart("prod/web-1/app", logstest.Stamped(15*time.Second, "e"))
	f.store.Apply(t, restartedWeb1())
	tell(t, f.pods, bookmark)
	tell(t, f.pods, podFrame(cluster.CollectionWatchFrameModified, "web-1"))
	resolves.Await(t, "the resolve after web-1 started")

	records := takeRecords(t, tl.Frames, 3)
	assert.Equal(t, []int{0, 5, 15}, secondsOf(records))
	assert.Equal(t, []bool{true, true, false}, []bool{records[0].Stream.Previous, records[1].Stream.Previous, records[2].Stream.Previous})
}

// A live demand that meets web-1's container waiting to start has its reader wait for
// the view's next resolve. A resolve that still shows the container waiting leaves the
// reader waiting, so it asks the node nothing more (G39). Its follow, which the node
// answers the same, tries again and wakes no reader.
func TestAReaderWhoseContainerStillWaitsDemandsNoMore(t *testing.T) {
	t.Parallel()
	f := newMirror(t, web1Waiting()...)
	s := webServer()
	s.SetRefusal("prod/web-1/app", waitingToStart)
	svc, resolves := movingService(t, f, s)
	var demands atomic.Int32
	svc.covering = func(_ int64, c coverer) coverer {
		h := c.(*logsync.Handle)
		return coverFunc{h: h, cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
			// Only web-1's reader, which probed no edge, demands from no line.
			if d.From != nil || d.Far != nil {
				return h.Cover(ctx, d)
			}
			demands.Add(1)
			cause := fmt.Errorf("%w: %w", refusal.New(refusal.CodeReadFailed, "the read ended"), &kubelet.StatusError{Code: http.StatusBadRequest})
			return logsync.Outcome{Ending: logsync.Failed, Cause: cause, Stale: true}, nil
		}}
	}
	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})
	takeRecords(t, tl.Frames, 2)
	require.Eventually(t, func() bool { return demands.Load() > 0 }, testutil.Timeout, time.Millisecond)
	resolves.Await(t, "the resolve web-1's reader waits for")

	// A negative assertion: a reader that walked again would demand again.
	noFrame(t, tl.Frames)
	assert.Equal(t, int32(1), demands.Load())
}

// web-1 answers 403 once its follow is open: the tail excludes it as denied at once,
// in a stream-excluded notice, lets go of its follow, and goes on with web-2. web-1 is
// read no more once it works again (case 15, G27, G29, G40).
func TestALiveTailExcludesAnInstanceTheClusterRefuses(t *testing.T) {
	t.Parallel()
	s := twoWebs()
	svc, _ := followService(t, s)
	svc.set.timing.Retry = time.Millisecond
	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})
	takeRecords(t, tl.Frames, 4)

	// The follow's connection closes, and its next try is refused.
	s.SetRefusal("prod/web-1/app", &logstest.Denial{Code: http.StatusForbidden, Message: "forbidden"})
	s.End("prod/web-1/app")

	f := takeFrame(t, tl.Frames)
	require.NotNil(t, f.Notice, "a frame that is not a notice: %s", describeFrame(f))
	assert.Equal(t, refusal.CodeStreamExcluded, f.Notice.Code)
	require.NotNil(t, f.Notice.Exclusion)
	assert.Equal(t, refusal.CodeDenied, f.Notice.Exclusion.Reason)
	assert.Equal(t, containerID("uid-web-1", "app", 0), f.Notice.Exclusion.Instance)
	require.Eventually(t, func() bool {
		return s.FollowsOpened("prod/web-1/app") == s.FollowsClosed("prod/web-1/app")
	}, testutil.Timeout, time.Millisecond, "web-1's follow let go of")

	s.SetRefusal("prod/web-1/app", nil)
	s.Resume("prod/web-1/app")
	writeWeb(s, "web-1", 20)
	writeWeb(s, "web-2", 21)
	records := takeRecords(t, tl.Frames, 1)
	assert.Equal(t, []string{"web-2"}, podsOfRecords(records))
	assert.Equal(t, []int{21}, secondsOf(records))
}

// web-1 and web-2 are pods named by themselves, and the cluster refuses each one's
// follow with a status that explains nothing once the tail is live. The tail excludes
// each, then ends read-failed listing both (case 16, G42).
func TestALiveTailWhoseEveryInstanceIsExcludedEnds(t *testing.T) {
	t.Parallel()
	s := twoWebs()
	svc, _ := followService(t, s)
	svc.set.timing.Retry = time.Millisecond
	resp, _ := tailOf(t, svc, TailRequest{Scope: web1Web2, Since: timeAt(0)})
	takeRecords(t, resp.Frames, 4)

	for _, key := range []string{"prod/web-1/app", "prod/web-2/app"} {
		s.SetRefusal(key, &logstest.Denial{Code: http.StatusBadRequest, Message: "no"})
		s.End(key)
	}

	var excluded []string
	for range 2 {
		n := takeFrame(t, resp.Frames).Notice
		require.NotNil(t, n)
		assert.Equal(t, refusal.CodeStreamExcluded, n.Code)
		excluded = append(excluded, n.Stream.PodName)
	}
	assert.ElementsMatch(t, []string{"web-1", "web-2"}, excluded)
	want := refusal.New(refusal.CodeReadFailed, "no container of this view could be read: prod/web-1/app, prod/web-2/app")
	assert.Equal(t, &want, endedFrame(t, resp.Frames))
	assert.NoError(t, resp.Frames.Err())
}

// An excluded instance gives up its demand and queues for its container's turn. With
// the turn its own, it sends the lines the file holds of it, then its notice, and is
// done. The demand's late answer is dropped.
func TestAnExcludedInstanceSendsItsSavedLinesThenItsNotice(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	tl := restartedTail(file, a, b, liveEnd)
	readers := tl.containers[web1App].readers
	tr := readers[0]
	cancelled := false
	d := logsync.Demand{}
	tr.demand, tr.stopDemand = &d, func() { cancelled = true }
	e := exclusionOf(tr.r.st)
	out := make(chan TailFrame, 4)

	tl.exclude(t.Context(), tr, e)
	assert.True(t, cancelled)
	assert.Nil(t, tr.demand)
	require.NoError(t, tl.takeAnswer(t.Context(), out, demandAnswer{reader: tr, demand: &d}))
	require.Equal(t, []*tailReader{tr}, tl.ready)
	require.NoError(t, tl.takeTurn(t.Context(), out, tr))

	close(out)
	frames := framesIn(out)
	assert.Equal(t, []int{0, 1, 2}, secondsOf(recordsOfFrames(frames)))
	assert.Equal(t, new(excludedNotice(e)), frames[len(frames)-1].Notice)
	assert.Equal(t, readerExcluded, tr.state)
	assert.Equal(t, e, tr.exclusion)
	assert.Same(t, readers[1], tl.containers[web1App].turn())
}

// An instance excluded behind an earlier one of its container sends nothing yet: its
// lines would come before the earlier one's. It asks the cluster nothing more, and
// keeps its saved lines and its notice for its turn. Once the earlier instance stops,
// it sends both, and is done.
func TestAnInstanceExcludedBehindAnEarlierOneSendsAtItsTurn(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	tl := restartedTail(file, a, b, liveEnd)
	readers := tl.containers[web1App].readers
	earlier, tr := readers[0], readers[1]
	e := exclusionOf(tr.r.st)
	out := make(chan TailFrame, 4)

	tl.exclude(t.Context(), tr, e)
	require.NoError(t, tl.takeTurn(t.Context(), out, tr))

	assert.Empty(t, out)
	assert.Equal(t, readerLeaving, tr.state)
	assert.True(t, tr.held)
	assert.Same(t, earlier, tl.containers[web1App].turn())

	tl.stop(earlier, readerEnded)
	require.Contains(t, tl.ready, tr)
	require.NoError(t, tl.takeTurn(t.Context(), out, tr))

	close(out)
	frames := framesIn(out)
	assert.Equal(t, []int{10, 11}, secondsOf(recordsOfFrames(frames)))
	assert.Equal(t, new(excludedNotice(e)), frames[len(frames)-1].Notice)
	assert.Equal(t, readerExcluded, tr.state)
	assert.Equal(t, e, tr.exclusion)
	assert.Nil(t, tl.containers[web1App].turn())
}

// A reader crosses the gap a rotation left, the grep rejects the line past it, and the
// cluster refuses the instance. No line will carry the hole: the instance names it in a
// notice before its stream-excluded one (G21).
func TestAnExcludedInstanceNamesTheHoleItOwes(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	tl := restartedTail(file, a, b, liveEnd)
	past := web1Fill(a, 4, 4)
	past.AtBeginning = true
	_, err := file.Write(t.Context(), []logstore.Fill{past}, false)
	require.NoError(t, err)
	tr := tl.containers[web1App].readers[0]
	tr.r.at = posAt(2 * time.Second)
	tr.r.keep = rejecting(4)
	_, _, err = tl.walkBatch(t.Context(), tr)
	require.NoError(t, err)
	hole := holeFrom(2, 4)
	require.Equal(t, hole, tr.r.hole)
	e := readExclusion(tr.r.st, &kubelet.StatusError{Code: http.StatusForbidden})
	out := make(chan TailFrame, 4)

	tl.exclude(t.Context(), tr, e)
	require.NoError(t, tl.takeTurn(t.Context(), out, tr))

	close(out)
	var notices []Notice
	for _, f := range framesIn(out) {
		require.NotNil(t, f.Notice, "a frame that is not a notice: %s", describeFrame(f))
		notices = append(notices, *f.Notice)
	}
	assert.Equal(t, []Notice{holeNotice(tr.r.st.lineKey(), *hole), excludedNotice(e)}, notices)
	assert.Nil(t, tr.r.hole)
}

// framesIn is the frames out holds, which is closed.
func framesIn(out <-chan TailFrame) []TailFrame {
	var frames []TailFrame
	for f := range out {
		frames = append(frames, f)
	}
	return frames
}

// A cancel while an excluded instance sends ends it.
func TestAnExclusionEndsWithItsTail(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	tl := restartedTail(file, a, b, liveEnd)
	tr := tl.containers[web1App].readers[0]
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	tl.exclude(t.Context(), tr, exclusionOf(tr.r.st))

	err := tl.takeTurn(ctx, make(chan TailFrame), tr)

	assert.ErrorIs(t, err, context.Canceled)
}

// A tail that ends while an excluded instance waits behind an earlier one sends the
// earlier one's lines, the excluded one's, and its stream-excluded notice before it
// ends, so its caller holds the exclusion.
func TestATailThatEndsSendsAWaitingExclusion(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	tl := restartedTail(file, a, b, liveEnd)
	tr := tl.containers[web1App].readers[1]
	e := exclusionOf(tr.r.st)
	tl.exclude(t.Context(), tr, e)
	out := make(chan TailFrame, 8)

	err := tl.end(t.Context(), out, kubelet.ErrRevoked)

	require.ErrorIs(t, err, kubelet.ErrRevoked)
	close(out)
	frames := framesIn(out)
	assert.Equal(t, []int{0, 1, 2, 10, 11}, secondsOf(recordsOfFrames(frames)))
	assert.Equal(t, new(excludedNotice(e)), frames[len(frames)-1].Notice)
}

// A cancel as an ending tail sends a waiting exclusion's notice ends it with the cancel.
func TestATailCancelledAsItSendsAWaitingExclusionEnds(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	tl := restartedTail(file, a, b, liveEnd)
	tr := tl.containers[web1App].readers[1]
	tl.exclude(t.Context(), tr, exclusionOf(tr.r.st))
	ctx, cancel := context.WithCancel(t.Context())
	out := make(chan TailFrame)
	go func() {
		// The file's five lines, then no more.
		for range 5 {
			<-out
		}
		cancel()
	}()

	err := tl.end(ctx, out, kubelet.ErrRevoked)

	assert.ErrorIs(t, err, context.Canceled)
}

// web-1 restarted, and the node removes its previous log once the tail has probed it:
// the previous log's follow is answered 400. The tail names the log, sends what the
// file holds of it, and goes on to the current instance: the previous one holds up
// nothing, whatever its follow would have gone on asking (G22, G41).
func TestALiveTailWhoseFollowFindsItsPreviousLogUnservedReadsOn(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	s := newLogServer()
	s.Add(key, stampedLines(3, 4)...)
	s.Restart(key, stampedLines(8, 9)...)
	removed := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if q := r.URL.Query(); q.Get("previous") == "true" && q.Get("follow") == "true" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		s.ServeHTTP(w, r)
	})
	f := webMirror(t)
	f.store.Apply(t, restartedWeb1())
	svc, _ := serviceOver(t, f, removed)
	svc.set.timing.Flush = testutil.Timeout
	tl, _ := tailOf(t, svc, TailRequest{Scope: web1Scope, Since: timeAt(0)})
	assert.Equal(t, []int{3, 4, 8, 9}, secondsOf(takeRecords(t, tl.Frames, 4)))

	n := takeFrame(t, tl.Frames)
	require.NotNil(t, n.Notice, "a frame that is not a notice: %s", describeFrame(n))
	assert.Equal(t, refusal.CodeStreamSkipped, n.Notice.Code)
	assert.Equal(t, &refusal.Stream{Namespace: "prod", PodName: "web-1", ContainerName: "app", Previous: true}, n.Notice.Stream)
	s.Add(key, stampedLines(12)...)
	assert.Equal(t, []int{12}, secondsOf(takeRecords(t, tl.Frames, 1)))
}

// What a probe that fails does to its instance: one tried until its tries are spent, or
// answered with a status that explains nothing, excludes it as read-failed (G27).
func TestWhatAFailedProbeDoesToItsInstance(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		code int
	}{
		{"tries spent", http.StatusServiceUnavailable},
		{"unexplained", http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := twoWebs()
			s.SetRefusal("prod/web-1/app", &logstest.Denial{Code: tc.code})
			svc, _ := serviceOver(t, sharedMirror(t), s)
			tl := catchingUp(t, svc, webScope, 0)

			require.Len(t, tl.excluded, 1)
			assert.Equal(t, refusal.CodeReadFailed, tl.excluded[0].Reason)
			assert.Equal(t, readerExcluded, tailReaderOf(t, tl, "web-1").state)
		})
	}
}

// unauthorized is the answer a demand's read hands back for a 401: the refusal
// kubelet.FatalError makes, which no status underlies.
func unauthorized() error {
	return kubelet.FatalError(&kubelet.StatusError{Code: http.StatusUnauthorized})
}

// isUnauthorized is whether err is the unauthorized refusal.
func isUnauthorized(err error) bool {
	rf, ok := refusal.As(err)
	return ok && rf.Code == refusal.CodeUnauthorized
}

// excludedSettling is a tail of web-1, excluded live with its reads still saving: the
// returned settle closes once answers, handed to the loop first as a demand does,
// have all been taken.
func excludedSettling(t *testing.T, answers ...demandAnswer) (*tail, *tailReader) {
	t.Helper()
	file, row := readerFile(t)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveCoverer{}, logstore.Oldest))
	tr := tl.containers[web1App].readers[0]
	settled := make(chan struct{})
	tr.state, tr.settled = readerLeaving, settled
	tr.exclusion = Exclusion{Stream: tr.r.st.lineKey(), Reason: refusal.CodeReadFailed}
	tl.demands = len(answers)
	go func() {
		for _, a := range answers {
			tl.answers <- a
		}
		close(settled)
	}()
	return tl, tr
}

// A demand is answered 401, and its pod is deleted before the loop takes the answer:
// the reader drains and leaves. The tail that ends then still takes the answer, and
// ends unauthorized, not finished.
func TestATailThatEndsTakesTheFatalAnswerOfADemandItsReaderLeft(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	refused := liveCoverer{cover: func(context.Context, logsync.Demand) (logsync.Outcome, error) {
		return logsync.Outcome{}, unauthorized()
	}}
	tl := liveTailOf(liveReader(file, row, web1Stream(), refused, logstore.Oldest))
	tr := tl.containers[web1App].readers[0]
	out := make(chan TailFrame, 10)
	defer tl.running.Wait()
	require.NoError(t, tl.demand(t.Context(), tr, logsync.Demand{}))
	// As a reconcile that finds the pod deleted.
	require.NoError(t, tl.drain(t.Context(), out, []*tailReader{tr}))
	tl.leave(tr)

	err := tl.end(t.Context(), out, refusal.New(refusal.CodeFinished, "finished"))

	assert.True(t, isUnauthorized(err), "got %v", err)
	assert.Zero(t, tl.demands)
}

// A follow meets a 401 as a reconcile finds the view past MaxStreams. The tail ends
// unauthorized: the follow's fatal failure stands ahead of the refusal that began the
// ending (G42).
func TestAFollowsFatalFailureEndsTheTailAheadOfAnotherRefusal(t *testing.T) {
	t.Parallel()
	s := twoWebs()
	svc, f := serviceOver(t, webMirror(t), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("follow") == "true" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		s.ServeHTTP(w, r)
	}))
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{
		Lines:       []logstore.Line{{Pos: posAt(0), Message: "a"}},
		AtBeginning: true, AtEnd: true,
	})
	tl := catchingUp(t, svc, web1Scope, 0)
	caughtUp(t, tl)
	require.NoError(t, tl.startFollows(t.Context()))
	tr := tailReaderOf(t, tl, "web-1")
	require.Eventually(t, func() bool { return tr.following.State().Ended }, testutil.Timeout, time.Millisecond)
	require.Equal(t, kubelet.FailFatal, kubelet.FailureKind(tr.following.State().EndedBy))

	defer tl.running.Wait()
	err := tl.end(t.Context(), make(chan TailFrame, 10), ErrTooMany)

	assert.True(t, isUnauthorized(err), "got %v", err)
}

// A joiner's probe is answered 401, and the reader leaves the view before the loop
// takes the answer. The answer still ends the tail.
func TestAJoinerThatLeavesKeepsItsProbesFatalAnswer(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, logstore.Oldest))
	tr := tl.containers[web1App].readers[0]
	tr.state = readerLeft
	tl.releaseHandle = func(*logsync.Handle) {}

	err := tl.followed(t.Context(), make(chan TailFrame, 10), followAnswer{reader: tr, syncer: &logsync.Handle{}, err: unauthorized()})

	assert.True(t, isUnauthorized(err), "got %v", err)
}

// An excluded reader's settle cannot read the newest line the file holds of it. Its
// drain fails with that error, rather than send lines past the exclusion.
func TestAnExcludedReaderWhoseSettleCannotReadTheFileFailsItsDrain(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveCoverer{}, logstore.Oldest))
	tr := tl.containers[web1App].readers[0]
	tr.state = readerLeaving
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	demandDone := make(chan struct{})
	close(demandDone)
	tr.settled = tl.settle(ctx, tr, nil, demandDone)

	err := tl.drain(t.Context(), make(chan TailFrame, 10), []*tailReader{tr})

	assert.ErrorIs(t, err, context.Canceled)
}
