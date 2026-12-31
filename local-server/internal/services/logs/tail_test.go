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
	"testing/synctest"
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

// savedTo is the newest line the file holds of row, nil with none: where a follow a
// test fakes by writing to the file has saved up to.
func savedTo(t *testing.T, file *logstore.Store, row int64) func() *logstore.Pos {
	return func() (at *logstore.Pos) {
		assert.NoError(t, file.Read(t.Context(), func(rd logstore.Reader) error {
			return rd.Lines(row, logstore.Newest, logstore.Oldest, func(l logstore.Line) bool {
				at = &l.Pos
				return false
			})
		}))
		return at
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

// A tail from 10:00:00 catches up each container's lines up to its edge in time order,
// and stands each reader at its edge (case 8, G37).
func TestATailCatchesUpEachInstanceToItsEdgeInTimeOrder(t *testing.T) {
	t.Parallel()
	svc, _ := serviceOver(t, sharedMirror(t), twoWebs())
	tl := catchingUp(t, svc, webScope, 0)

	lines, notices := linesOf(caughtUp(t, tl))

	assert.Equal(t, []string{"0s a", "3s c", "5s b", "12s d"}, lines)
	assert.Empty(t, notices)
	web1 := tailReaderOf(t, tl, "web-1")
	assert.Equal(t, logstore.Pos{TS: at(5 * time.Second).UnixNano()}, web1.r.at)
	assert.Equal(t, new(logsync.PassedLineOf(logstore.Line{Pos: web1.r.at, Message: "b"})), web1.r.from)
	assert.Equal(t, readerReading, web1.state)
}

// A tail from past an instance's edge sends none of its lines: catching up is done
// at once, and the reader stands at the window's start (G37).
func TestATailFromPastTheEdgeCatchesUpNothing(t *testing.T) {
	t.Parallel()
	svc, _ := serviceOver(t, sharedMirror(t), twoWebs())
	tl := catchingUp(t, svc, webScope, 6*time.Second)

	lines, _ := linesOf(caughtUp(t, tl))

	assert.Equal(t, []string{"12s d"}, lines)
	web1 := tailReaderOf(t, tl, "web-1")
	assert.Equal(t, logline.StreamPos(tl.start.start, web1.r.st.instanceCursor(), logline.Newer), web1.r.at)
}

// A reader whose edge is before the window stands at the window's start: a line
// written after the probe, stamped between the edge and Since, is not live (G37).
func TestALineStampedBeforeTheWindowAfterTheEdgeIsNotLive(t *testing.T) {
	t.Parallel()
	s := twoWebs()
	svc, _ := serviceOver(t, sharedMirror(t), s)
	tl := catchingUp(t, svc, web1Scope, 6*time.Second)
	caughtUp(t, tl)
	s.Add("prod/web-1/app", logstest.Stamped(5500*time.Millisecond, "late"))
	web1 := tailReaderOf(t, tl, "web-1")
	web1.r.keep = func(int64, string) bool { return true }
	web1.r.budget = &walkBudget{}
	web1.r.budget.left.Store(svc.set.walkBudget)

	res, err := web1.r.next(t.Context(), MaxPageSize)

	require.NoError(t, err)
	assert.Empty(t, res.records)
}

// Catching up reads page after page until every instance is at its edge: a page that
// ends at its size or its byte cap, or one whose grep matched little, proves nothing
// (cases 12, 13 and 16, G37).
func TestCatchingUpReadsOnUntilEveryInstanceIsAtItsEdge(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		lines int
		width int
		grep  string
		want  int
	}{
		{"pages that end at their size", 2*MaxPageSize + 1, 0, "", 2*MaxPageSize + 1},
		{"pages that end at their byte cap", 150, logline.MaxMessage, "", 150},
		{"a grep that matches one line", 2*MaxPageSize + 1, 0, "needle", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			for i := range tc.lines - 1 {
				s.Add("prod/web-1/app", logstest.Stamped(time.Duration(i)*time.Millisecond, "hay"+strings.Repeat("x", tc.width)))
			}
			s.Add("prod/web-1/app", logstest.Stamped(time.Second, "needle"))
			svc, _ := serviceOver(t, sharedMirror(t), s)
			scope := web1Scope
			scope.Grep = tc.grep
			tl := catchingUp(t, svc, scope, 0)

			frames := caughtUp(t, tl)

			require.Len(t, frames, tc.want)
			assert.Equal(t, "needle", frames[len(frames)-1].Record.Message)
			assert.True(t, slices.IsSortedFunc(frames, func(a, b TailFrame) int { return a.Record.Timestamp.Compare(b.Record.Timestamp) }))
		})
	}
}

// A reader that stops at the follow's live end is short of its edge: the follow has
// yet to save lines that sort before web-2's. Catching up sends no line until the
// follow saves them, so every line goes out once, in time order (G37).
func TestCatchingUpWaitsForTheFollowToSaveUpToTheEdge(t *testing.T) {
	t.Parallel()
	svc, f := serviceOver(t, sharedMirror(t), twoWebs())
	tl := catchingUp(t, svc, webScope, 0)
	row := tailReaderOf(t, tl, "web-1").r.row
	file := fileOf(t, svc, f)
	// web-1's first demand finds the follow at its live end, which then saves a line.
	var once sync.Once
	svc.covering = func(r int64, c coverer) coverer {
		if r != row {
			return c
		}
		h := c.(*logsync.Handle)
		return coverFunc{h: h, since: savedTo(t, file, row), cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
			live := false
			once.Do(func() {
				live = true
				_, err := file.Write(ctx, []logstore.Fill{{Stream: row, Lines: []logstore.Line{{TS: at(0).UnixNano(), Message: "a"}}, AtBeginning: true}}, false)
				assert.NoError(t, err)
			})
			if live {
				return logsync.Outcome{Ending: logsync.Live}, nil
			}
			return h.Cover(ctx, d)
		}}
	}

	lines, _ := linesOf(caughtUp(t, tl))

	assert.Equal(t, []string{"0s a", "3s c", "5s b", "12s d"}, lines)
}

// A tail that is cancelled stops catching up with the context's error, wherever it
// stands: before it names an excluded instance, between two lines, or while it reads a
// page (G42).
func TestACancelledTailStopsCatchingUp(t *testing.T) {
	t.Parallel()
	t.Run("before its first notice", func(t *testing.T) {
		t.Parallel()
		svc, _ := serviceOver(t, sharedMirror(t), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
		}))
		tl := catchingUp(t, svc, webScope, 0)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		assert.ErrorIs(t, tl.catchUp(ctx, make(chan TailFrame)), context.Canceled)
	})
	t.Run("between two lines", func(t *testing.T) {
		t.Parallel()
		svc, _ := serviceOver(t, sharedMirror(t), twoWebs())
		tl := catchingUp(t, svc, webScope, 0)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		out, done := make(chan TailFrame), make(chan error, 1)
		go func() { done <- tl.catchUp(ctx, out) }()

		<-out
		cancel()

		assert.ErrorIs(t, <-done, context.Canceled)
	})
	t.Run("while it reads", func(t *testing.T) {
		t.Parallel()
		svc, _ := serviceOver(t, sharedMirror(t), twoWebs())
		tl := catchingUp(t, svc, webScope, 0)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		assert.ErrorIs(t, tl.catchUp(ctx, make(chan TailFrame)), context.Canceled)
	})
}

// A tail whose log file is cleared under it fails: catching up reads no file that is
// gone.
func TestCatchingUpFailsOnceTheLogFileIsCleared(t *testing.T) {
	t.Parallel()
	svc, f := serviceOver(t, sharedMirror(t), twoWebs())
	tl := catchingUp(t, svc, webScope, 0)
	require.NoError(t, svc.Clear(int64(f.active.Cache.ID)))

	err := tl.catchUp(t.Context(), make(chan TailFrame))

	assert.ErrorIs(t, err, logstore.ErrClosed)
}

// An instance with an empty log has no edge: no catch-up read is made for it, and its
// reader stands at the window's start, so its first line is live (case 15, G37).
func TestAnEmptyLogIsNotCaughtUp(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-2/app", logstest.Stamped(3*time.Second, "c"))
	svc, _ := serviceOver(t, sharedMirror(t), s)
	tl := catchingUp(t, svc, webScope, 0)
	probes := len(s.RequestsOf("prod/web-1/app"))

	lines, _ := linesOf(caughtUp(t, tl))

	assert.Equal(t, []string{"3s c"}, lines)
	assert.Len(t, s.RequestsOf("prod/web-1/app"), probes)
	web1 := tailReaderOf(t, tl, "web-1")
	assert.Nil(t, web1.edge)
	assert.Equal(t, logline.StreamPos(tl.start.start, web1.r.st.instanceCursor(), logline.Newer), web1.r.at)
}

// A reader with no edge stands where catching up left it, not at the log's beginning:
// the file's lines of the instance before the window are not live (case 15, G37).
func TestAReaderWithNoEdgeReadsNoLineBeforeTheWindow(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	svc, f := serviceOver(t, sharedMirror(t), s)
	// The node rotated web-1's lines away, which the file holds.
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: []logstore.Line{{TS: at(0).UnixNano(), Message: "a"}, {TS: at(time.Second).UnixNano(), Message: "b"}}, AtBeginning: true})
	tl := catchingUp(t, svc, web1Scope, 5*time.Second)
	caughtUp(t, tl)
	web1 := tailReaderOf(t, tl, "web-1")
	require.Nil(t, web1.edge)
	web1.r.keep = func(int64, string) bool { return true }
	web1.r.budget = &walkBudget{}
	web1.r.budget.left.Store(svc.set.walkBudget)

	res, err := web1.r.next(t.Context(), MaxPageSize)

	require.NoError(t, err)
	assert.Empty(t, res.records)
}

// An instance whose reads fail while it catches up is excluded once its tries are
// spent: the tail sends the others' lines in time order, names it in a
// stream-excluded notice, and reads it no more (case 18, G40).
func TestAnInstanceThatFailsWhileCatchingUpIsExcluded(t *testing.T) {
	t.Parallel()
	s := twoWebs()
	var web1 atomic.Int32
	// web-1's probe works, and every read after it fails.
	failing := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/web-1/") && r.URL.Query().Has("sinceTime") && web1.Add(1) > 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		s.ServeHTTP(w, r)
	})
	svc, _ := serviceOver(t, sharedMirror(t), failing)
	tl := catchingUp(t, svc, webScope, 0)

	frames := caughtUp(t, tl)

	lines, notices := linesOf(frames)
	assert.Equal(t, []string{"3s c", "12s d"}, lines)
	assert.Equal(t, []refusal.Code{refusal.CodeStreamExcluded}, notices)
	assert.Equal(t, "web-1", frames[len(frames)-1].Notice.Stream.PodName)
	assert.Equal(t, readerExcluded, tailReaderOf(t, tl, "web-1").state)
	require.Len(t, tl.excluded, 1)
	assert.Equal(t, refusal.CodeReadFailed, tl.excluded[0].Reason)
	assert.Equal(t, tl.excluded[0], tailReaderOf(t, tl, "web-1").exclusion)
}

// A probe the cluster refuses excludes its instance before catching up, which names it
// first and reads only the others (G27, G40).
func TestAnInstanceWhoseProbeIsRefusedIsExcluded(t *testing.T) {
	t.Parallel()
	s := twoWebs()
	refusing := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/web-1/") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		s.ServeHTTP(w, r)
	})
	svc, _ := serviceOver(t, sharedMirror(t), refusing)
	tl := catchingUp(t, svc, webScope, 0)

	frames := caughtUp(t, tl)

	lines, notices := linesOf(frames)
	assert.Equal(t, []string{"3s c", "12s d"}, lines)
	assert.Equal(t, []refusal.Code{refusal.CodeStreamExcluded}, notices)
	assert.Equal(t, refusal.CodeDenied, frames[0].Notice.Exclusion.Reason)
	assert.Equal(t, readerExcluded, tailReaderOf(t, tl, "web-1").state)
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

// Catching up crosses a hole and reaches the edge with no line the grep keeps past
// it: the reader owes the hole to its first live line (G21).
func TestAHoleCatchingUpCrossedIsOwedToTheFirstLiveLine(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	// The node rotated 10:00:00 away, which the file holds.
	s.Add("prod/web-1/app", logstest.Stamped(10*time.Second, "drop"))
	svc, f := serviceOver(t, sharedMirror(t), s)
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: []logstore.Line{{TS: at(0).UnixNano(), Message: "keep"}}, AtBeginning: true})
	scope := web1Scope
	scope.Grep = "keep"
	tl := catchingUp(t, svc, scope, 0)

	lines, _ := linesOf(caughtUp(t, tl))

	assert.Equal(t, []string{"0s keep"}, lines)
	web1 := tailReaderOf(t, tl, "web-1")
	assert.Equal(t, logstore.Pos{TS: at(10 * time.Second).UnixNano()}, web1.r.at)
	assert.Equal(t, &logline.Gap{After: at(0), Before: at(10 * time.Second)}, web1.r.hole)
}

// A reader stands at its edge owing the hole catching up left it. At an edge that is
// a moment alone it stands before the moment, and owes its first live line the hole
// over the moment too. A start past the edge, the window's or a resumed tail's, is
// where it stands instead, still owing the moment's hole until it has passed the whole
// moment (G21, G37).
func TestAReaderStandsAtItsEdgeOwingItsHoles(t *testing.T) {
	t.Parallel()
	edgeAt := logstore.Pos{TS: at(3 * time.Second).UnixNano()}
	owed := &logline.Gap{After: at(time.Second), Before: at(2 * time.Second)}
	moment := &logline.Gap{After: at(3 * time.Second), Before: at(3 * time.Second)}
	since := logstore.Pos{TS: at(3 * time.Second).UnixNano(), Ord: -1}
	past := logstore.Pos{TS: at(4 * time.Second).UnixNano(), Ord: -1}
	lineEdge := logsync.Edge{At: edgeAt, Message: "c"}
	momentEdge := logsync.Edge{At: edgeAt.Prev(), Moment: true}
	for name, tc := range map[string]struct {
		edge  logsync.Edge
		start readerStart
		at    logstore.Pos
		from  *logsync.PassedLine
		hole  *logline.Gap
	}{
		"a line":                    {lineEdge, readerStart{}, edgeAt, new(logsync.PassedLineOf(logstore.Line{Pos: edgeAt, Message: "c"})), nil},
		"a line, a hole owed":       {lineEdge, readerStart{hole: owed}, edgeAt, new(logsync.PassedLineOf(logstore.Line{Pos: edgeAt, Message: "c"})), owed},
		"a moment":                  {momentEdge, readerStart{}, momentEdge.At, nil, moment},
		"a moment, a hole owed":     {momentEdge, readerStart{hole: owed}, momentEdge.At, nil, &logline.Gap{After: at(time.Second), Before: at(3 * time.Second)}},
		"a line before the start":   {lineEdge, readerStart{at: past, hole: owed}, past, nil, owed},
		"a moment at the start":     {momentEdge, readerStart{at: since}, since, nil, moment},
		"a moment before the start": {momentEdge, readerStart{at: past}, past, nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tr := &tailReader{r: &reader{}, edge: &tc.edge}

			tr.standAtEdge(tc.start)

			assert.Equal(t, tc.at, tr.r.at)
			assert.Equal(t, tc.from, tr.r.from)
			assert.Equal(t, tc.hole, tr.r.hole)
		})
	}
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

// takeFrame is the next frame of frames, which must not have closed.
func takeFrame(t *testing.T, frames <-chan TailFrame) TailFrame {
	t.Helper()
	select {
	case f, ok := <-frames:
		if !ok {
			t.Fatal("the tail ended with no frame")
		}
		return f
	case <-time.After(testutil.Timeout): // coverage:ignore the failsafe arm: reaching it waits out Timeout
		t.Fatal("no frame came")
		return TailFrame{}
	}
}

// takeRecords is the next n frames of frames, each a record.
func takeRecords(t *testing.T, frames <-chan TailFrame, n int) []logline.Record {
	t.Helper()
	var out []logline.Record
	for range n {
		f := takeFrame(t, frames)
		require.NotNil(t, f.Record, "a frame that is not a line: %+v", f)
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
	sent := takeRecords(t, first.Frames.Frames, 1)
	drop()
	again, _ := tailOf(t, svc, TailRequest{Cursor: &token, Seen: []string{sent[0].Cursor()}})

	assert.Equal(t, []int{31}, secondsOf(sent))
	assert.Equal(t, at(30*time.Minute), again.ResolvedAt)
	assert.Equal(t, []int{32, 33}, secondsOf(takeRecords(t, again.Frames.Frames, 2)))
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
	sent := takeRecords(t, first.Frames.Frames, 1)
	drop()
	again, _ := tailOf(t, svc, TailRequest{Scope: web1Scope, Since: timeAt(0), Seen: []string{sent[0].Cursor()}})
	records := takeRecords(t, again.Frames.Frames, 3)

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
	assert.Equal(t, []int{5, 12}, secondsOf(takeRecords(t, tl.Frames.Frames, 2)))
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

	assert.Equal(t, []int{0, 5}, secondsOf(takeRecords(t, tl.Frames.Frames, 2)))
	assert.Empty(t, s.RequestsOf("prod/web-2/app"))
}

// A tail from now stands a reader with no edge past the newest line the file holds of
// its instance: the node rotated web-1's log empty, so of the lines the file holds none
// is live, and a line written after the open is (G37, G43).
func TestATailFromNowSendsNoSavedLineOfAnEmptyLog(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	svc, f := serviceOver(t, sharedMirror(t), s)
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: []logstore.Line{{TS: at(0).UnixNano(), Message: "a"}, {TS: at(time.Second).UnixNano(), Message: "b"}}, AtBeginning: true})
	tl, err := openTail(t.Context(), t, svc, TailRequest{Scope: web1Scope})
	require.NoError(t, err)
	caughtUp(t, tl)
	web1 := tailReaderOf(t, tl, "web-1")
	require.Nil(t, web1.edge)
	s.Add("prod/web-1/app", logstest.Stamped(5*time.Second, "c"))
	web1.r.budget = &walkBudget{}
	web1.r.budget.left.Store(svc.set.walkBudget)

	res, err := web1.r.next(t.Context(), MaxPageSize)

	require.NoError(t, err)
	assert.Equal(t, []string{"c"}, messagesOf(res.records))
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

// A tail from now catches up nothing. Each reader stands at its edge, in its node's
// own time, though that is before now on the desktop's clock, and with no edge and no
// line in the file at its log's beginning (G37, G43).
func TestATailFromNowStandsEachReaderAtItsEdge(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-2/app", logstest.Stamped(3*time.Second, "c"))
	svc, _ := serviceOver(t, sharedMirror(t), s)
	tl, err := openTail(t.Context(), t, svc, TailRequest{Scope: webScope})
	require.NoError(t, err)

	lines, _ := linesOf(caughtUp(t, tl))

	assert.Empty(t, lines)
	assert.Equal(t, logstore.Pos{TS: at(3 * time.Second).UnixNano()}, tailReaderOf(t, tl, "web-2").r.at)
	assert.Equal(t, logstore.Oldest, tailReaderOf(t, tl, "web-1").r.at)
}

// liveOnce answers the first demand of row's page readers as a follow at its live end
// does, after before has run, and passes every other demand on. The follow has saved
// up to since.
func liveOnce(row int64, since func() *logstore.Pos, before func(ctx context.Context)) func(int64, coverer) coverer {
	var once sync.Once
	return func(r int64, c coverer) coverer {
		if r != row {
			return c
		}
		return coverFunc{h: c.(*logsync.Handle), since: since, cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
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

// A follow that goes quiet short of an instance's edge holds catching up for the edge
// wait and no longer: the other instances' lines go out, and the reader stands where
// the follow does, so the live part sends what the follow saves later. The wait runs
// from before the page's reads, so a slow read lengthens none (G37, G50).
func TestCatchingUpGivesUpAFollowThatStaysShortOfTheEdge(t *testing.T) {
	t.Parallel()
	svc, _ := serviceOver(t, sharedMirror(t), twoWebs())
	svc.set.edgeWait = time.Millisecond
	tl := catchingUp(t, svc, webScope, 0)
	web1 := tailReaderOf(t, tl, "web-1")
	start := tl.start.startOf(web1.r.st)
	// Every demand of web-1 finds the follow at its live end, and no commit follows.
	var demanded time.Time
	svc.covering = func(r int64, c coverer) coverer {
		if r != web1.r.row {
			return c
		}
		return coverFunc{h: c.(*logsync.Handle), cover: func(context.Context, logsync.Demand) (logsync.Outcome, error) {
			if demanded.IsZero() {
				demanded = time.Now()
			}
			return logsync.Outcome{Ending: logsync.Live}, nil
		}}
	}

	lines, notices := linesOf(caughtUp(t, tl))

	assert.Equal(t, []string{"3s c", "12s d"}, lines)
	assert.Empty(t, notices)
	assert.True(t, web1.short)
	assert.False(t, web1.waitUntil.After(demanded.Add(svc.set.edgeWait)))
	assert.Equal(t, readerReading, web1.state)
	assert.Equal(t, start.at, web1.r.at)
	assert.Equal(t, logstore.Pos{TS: at(12 * time.Second).UnixNano()}, tailReaderOf(t, tl, "web-2").r.at)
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
	live := liveOnce(web1, savedTo(t, file, web1), func(ctx context.Context) {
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

// A kept reader demands nothing, so it takes no share of a query's bytes: on the page
// read again, web-1 reads its backlog, under a 64 KiB query and over half of one, in
// one GET.
func TestAKeptReaderTakesNoShareOfAQuery(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	line := strings.Repeat("x", 1000)
	for i := range 60 {
		s.Add("prod/web-1/app", logstest.Stamped(time.Duration(i)*time.Second, line))
	}
	s.Add("prod/web-2/app", logstest.Stamped(3*time.Second, "c"))
	svc, f := serviceOver(t, sharedMirror(t), web2Failing(s))
	svc.set.quota = quotaOf(kubelet.Quota{Query: 64 << 10})
	tl := catchingUp(t, svc, webScope, 0)
	web1 := tailReaderOf(t, tl, "web-1").r.row
	file := fileOf(t, svc, f)
	// web-1's first demand finds the follow at its live end, which then saves a line.
	svc.covering = liveOnce(web1, savedTo(t, file, web1), func(ctx context.Context) {
		_, err := file.Write(ctx, []logstore.Fill{{Stream: web1, Lines: []logstore.Line{{TS: at(0).UnixNano(), Message: line}}, AtBeginning: true}}, false)
		assert.NoError(t, err)
	})
	probes := len(s.RequestsOf("prod/web-1/app"))

	lines, notices := linesOf(caughtUp(t, tl))

	assert.Len(t, lines, 60)
	assert.Equal(t, []refusal.Code{refusal.CodeStreamExcluded}, notices)
	assert.Len(t, s.RequestsOf("prod/web-1/app"), probes+1)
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

// An instance reaches its edge past a hole that only lines the grep rejects follow,
// on a page another instance's lines cut before them. No later page walks it, so its
// reader still owes the hole to its first live line, though the page passed no line of
// the instance within its cut and its cursor holds no position of it (G21).
func TestAHolePastAPagesCutIsOwedToTheFirstLiveLine(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		seeded string
		lines  int
	}{
		"past a line the page holds":  {seeded: "keep", lines: MaxPageSize + 2},
		"with no line within the cut": {seeded: "drop", lines: MaxPageSize + 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			// The node rotated 10:00:00 away, which the file holds.
			s.Add("prod/web-1/app", logstest.Stamped(10*time.Second, "drop"))
			for i := range MaxPageSize + 1 {
				s.Add("prod/web-2/app", logstest.Stamped(time.Second+time.Duration(i)*time.Millisecond, "keep"))
			}
			svc, f := serviceOver(t, sharedMirror(t), s)
			seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: []logstore.Line{{TS: at(0).UnixNano(), Message: c.seeded}}, AtBeginning: true})
			scope := webScope
			scope.Grep = "keep"
			tl := catchingUp(t, svc, scope, 0)

			frames := caughtUp(t, tl)

			assert.Len(t, frames, c.lines)
			web1 := tailReaderOf(t, tl, "web-1")
			assert.Equal(t, logstore.Pos{TS: at(10 * time.Second).UnixNano()}, web1.r.at)
			assert.Equal(t, &logline.Gap{After: at(0), Before: at(10 * time.Second)}, web1.r.hole)
		})
	}
}

// An instance whose reads fail past lines it gave is excluded on the page that holds
// them, which sends them before its notice: a caller drops the instance's lines from
// the notice on (G32, G40).
func TestAFailingInstancesLinesGoBeforeItsExclusion(t *testing.T) {
	t.Parallel()
	svc, f := serviceOver(t, sharedMirror(t), twoWebs())
	web1 := seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: []logstore.Line{{TS: at(0).UnixNano(), Message: "a"}}, AtBeginning: true})
	tl := catchingUp(t, svc, webScope, 0)
	// Every demand of web-1, past the line the file holds, has spent its tries.
	svc.covering = func(r int64, c coverer) coverer {
		if r != web1 {
			return c
		}
		return coverFunc{h: c.(*logsync.Handle), cover: func(context.Context, logsync.Demand) (logsync.Outcome, error) {
			return logsync.Outcome{Ending: logsync.Failed, Cause: errors.New("no answer")}, nil
		}}
	}

	frames := caughtUp(t, tl)

	lines, notices := linesOf(frames)
	assert.Equal(t, []string{"0s a", "3s c", "12s d"}, lines)
	assert.Equal(t, []refusal.Code{refusal.CodeStreamExcluded}, notices)
	line := slices.IndexFunc(frames, func(f TailFrame) bool { return f.Record != nil && f.Record.Stream.PodName == "web-1" })
	notice := slices.IndexFunc(frames, func(f TailFrame) bool { return f.Notice != nil })
	assert.Less(t, line, notice)
	assert.Equal(t, "web-1", frames[notice].Notice.Stream.PodName)
}

// A tail from 10:00:10 does not read web-1's previous instance, which finished at
// 10:00:05: it probes no edge of it, so a log the node removed excludes nothing
// (G22, G36).
func TestATailProbesNoPreviousInstanceFinishedBeforeItsStart(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", logstest.Stamped(20*time.Second, "a"))
	var previous atomic.Int32
	gone := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("previous") == "true" {
			previous.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		s.ServeHTTP(w, r)
	})
	f := webMirror(t)
	f.store.Apply(t, restartedWeb1())
	svc, _ := serviceOver(t, f, gone)
	tl := catchingUp(t, svc, web1Scope, 10*time.Second)

	lines, notices := linesOf(caughtUp(t, tl))

	assert.Equal(t, []string{"20s a"}, lines)
	assert.Empty(t, notices)
	assert.Empty(t, tl.excluded)
	assert.Zero(t, previous.Load())
	for tr := range tl.readers() {
		if tr.r.st.ask() == askPrevious {
			assert.Equal(t, readerSkipped, tr.state)
			assert.Nil(t, tr.syncer)
		}
	}
}

// A follow that saves nothing is given up after its own edge wait, though another
// instance's follow goes on saving, and that one is still waited for: one follow's
// commits hold up no other (G37).
func TestAFollowThatSavesNothingIsGivenUpWhileAnotherSaves(t *testing.T) {
	t.Parallel()
	svc, f := serviceOver(t, sharedMirror(t), twoWebs())
	svc.set.edgeWait = 10 * time.Millisecond
	tl := catchingUp(t, svc, webScope, 0)
	web1, web2 := tailReaderOf(t, tl, "web-1"), tailReaderOf(t, tl, "web-2")
	file := fileOf(t, svc, f)
	// web-1's follow saves nothing. web-2's saves its log's next line at each demand,
	// so each wait finds it has saved, until web-1 is given up.
	saved := 0
	save := savingFollow(t, file, web2.r.row)
	givenUp, web2Waited := false, false
	svc.covering = func(r int64, c coverer) coverer {
		return coverFunc{h: c.(*logsync.Handle), since: savedTo(t, file, r), cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
			switch {
			case r != web2.r.row:
			case web1.short && !givenUp:
				givenUp, web2Waited = true, !web2.short
			case !web1.short:
				save(ctx)
				saved++
			}
			return logsync.Outcome{Ending: logsync.Live}, nil
		}}
	}
	ctx, cancel := context.WithTimeout(t.Context(), testutil.Timeout)
	defer cancel()
	out := make(chan TailFrame, 10_000)

	require.NoError(t, tl.catchUp(ctx, out))

	assert.True(t, web1.short)
	// A page that fills stops web-2's demands, and its commits with them: web-1 was
	// given up while they still came.
	assert.Less(t, saved, MaxPageSize)
	assert.True(t, givenUp)
	assert.True(t, web2Waited)
	assert.Len(t, out, saved)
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
		return coverFunc{h: c.(*logsync.Handle), since: savedTo(t, file, r), cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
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
// for their follows, each of which has saved up to 10:00:00: web-1's wait has passed,
// and web-2's has an hour to go. saves has a reader's follow save a line, and write
// writes one to its row as a read that is not its follow's does.
func waitingWebs(t *testing.T) (tl *tail, web1, web2 *tailReader, rx *conflate.Receiver[int64, struct{}], saves, write func(*tailReader)) {
	t.Helper()
	svc, f := serviceOver(t, sharedMirror(t), twoWebs())
	tl = catchingUp(t, svc, webScope, 0)
	web1, web2 = tailReaderOf(t, tl, "web-1"), tailReaderOf(t, tl, "web-2")
	saved := map[int64]logstore.Pos{}
	for _, tr := range []*tailReader{web1, web2} {
		saved[tr.r.row] = logstore.Pos{TS: at(0).UnixNano()}
		tr.waitAt = new(saved[tr.r.row])
	}
	svc.covering = func(r int64, c coverer) coverer {
		return coverFunc{h: c.(*logsync.Handle), since: func() *logstore.Pos { return new(saved[r]) }}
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
		saved[tr.r.row] = logstore.Pos{TS: next.UnixNano()}
	}
	return tl, web1, web2, rx, saves, write
}

// A reader whose wait has passed is given up alone, though another read wrote to its
// row meanwhile: only its follow's saves are progress (G37).
func TestAWriteThatIsNotTheFollowsHoldsUpNoGivingUp(t *testing.T) {
	t.Parallel()
	tl, web1, web2, rx, _, write := waitingWebs(t)
	write(web1)

	require.NoError(t, tl.awaitCommit(t.Context(), rx, map[int64]*tailReader{web1.r.row: web1, web2.r.row: web2}))

	assert.True(t, web1.short)
	assert.False(t, web2.short)
}

// A reader whose follow saved a line before its wait's end was seen is not given up,
// whichever is seen first (G37).
func TestAReaderWhoseFollowSavedIsNotGivenUp(t *testing.T) {
	t.Parallel()
	tl, web1, web2, rx, saves, _ := waitingWebs(t)
	saves(web1)

	require.NoError(t, tl.awaitCommit(t.Context(), rx, map[int64]*tailReader{web1.r.row: web1, web2.r.row: web2}))

	assert.False(t, web1.short || web2.short)
}

// A write that is not a follow's does not end the wait, and a follow's save does
// (G37).
func TestAwaitCommitReturnsOnlyOnceAFollowSaves(t *testing.T) {
	t.Parallel()
	tl, web1, web2, rx, saves, write := waitingWebs(t)
	web1.waitUntil = time.Now().Add(time.Hour)
	waiting := map[int64]*tailReader{web1.r.row: web1, web2.r.row: web2}

	write(web1)
	// A bounded wait for a negative: the write's ping must not end the wait.
	quiet, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, tl.awaitCommit(quiet, rx, waiting), context.DeadlineExceeded)

	saves(web2)
	ctx, cancel := context.WithTimeout(t.Context(), testutil.Timeout)
	defer cancel()
	require.NoError(t, tl.awaitCommit(ctx, rx, waiting))
	assert.False(t, web1.short || web2.short)
}

// A follow that started again has saved no line, and one with a new last line has
// (G37).
func TestSavedSince(t *testing.T) {
	t.Parallel()
	a, b := &logstore.Pos{TS: 1}, &logstore.Pos{TS: 2}
	assert.False(t, savedSince(nil, nil))
	assert.False(t, savedSince(a, nil))
	assert.False(t, savedSince(a, new(*a)))
	assert.True(t, savedSince(nil, a))
	assert.True(t, savedSince(a, b))
}

// The log file closing ends the wait for a follow with no reader given up: the next
// read says why (G42).
func TestAwaitCommitEndsWhenTheLogFileCloses(t *testing.T) {
	t.Parallel()
	svc, f := serviceOver(t, sharedMirror(t), twoWebs())
	tl := catchingUp(t, svc, webScope, 0)
	web1 := tailReaderOf(t, tl, "web-1")
	rx, err := fileOf(t, svc, f).ListenForStreamChanges(web1.r.row)
	require.NoError(t, err)
	defer rx.Close()
	web1.waitUntil = time.Now().Add(time.Hour)
	require.NoError(t, svc.Clear(int64(f.active.Cache.ID)))
	ctx, cancel := context.WithTimeout(t.Context(), testutil.Timeout)
	defer cancel()

	require.NoError(t, tl.awaitCommit(ctx, rx, map[int64]*tailReader{web1.r.row: web1}))

	assert.False(t, web1.short)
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

func (liveCoverer) FollowSaved() *logstore.Pos { return nil }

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

// runLive runs tl's live part until the test ends, and answers its frames.
func runLive(t *testing.T, tl *tail) <-chan TailFrame {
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
	return out
}

// noFrame checks that frames stays silent. A negative assertion: it waits a short,
// bounded time for a frame that must not come.
func noFrame(t *testing.T, frames <-chan TailFrame) {
	t.Helper()
	select {
	case f, ok := <-frames:
		if !ok {
			t.Error("the tail ended")
			return
		}
		t.Errorf("an unexpected frame: %+v", f)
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

// A page writes web-1's lines below the place a live tail stands, then the follow saves
// the next line past it. The tail sends that line alone (step 13, case 22).
func TestALiveTailSendsNoLineAPageWritesBelowIt(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 10, 12)}, false)
	require.NoError(t, err)
	r := liveReader(file, row, web1Stream(), liveEnd, posAt(12*time.Second))
	r.from = new(logsync.PassedLineOf(web1Line(12)))
	frames := runLive(t, liveTailOf(r))
	noFrame(t, frames)

	_, err = file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 9)}, true)
	require.NoError(t, err)
	next := web1Fill(row, 13, 13)
	next.Prev = new(posAt(12 * time.Second))
	_, err = file.Write(t.Context(), []logstore.Fill{next}, false)
	require.NoError(t, err)

	assert.Equal(t, web1Records(13, 13), takeRecords(t, frames, 1))
	noFrame(t, frames)
}

// Over web-1's 10:00:00 to 10:00:05 and 10:00:20 to 10:00:25 saved apart, a live tail
// sends the first span's lines, demands the gap, and sends its lines before the second
// span's. Neither its walks nor its demand's write stamp a chunk (step 13, cases 23 and
// 25).
func TestALiveTailSendsAGapsLinesBeforeTheLinesPastIt(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	head := web1Fill(row, 0, 5)
	head.AtBeginning = true
	_, err := file.Write(t.Context(), []logstore.Fill{head, web1Fill(row, 20, 25)}, false)
	require.NoError(t, err)
	var gaps atomic.Int32
	c := liveCoverer{cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
		if d.At != posAt(5*time.Second) {
			return logsync.Outcome{Ending: logsync.Live}, nil
		}
		gaps.Add(1)
		gap := web1Fill(row, 6, 20)
		gap.Prev = &d.From.Pos
		_, err := file.Write(ctx, []logstore.Fill{gap}, false)
		return logsync.Outcome{Ending: logsync.Covered}, err
	}}
	frames := runLive(t, liveTailOf(liveReader(file, row, web1Stream(), c, logstore.Oldest)))

	assert.Equal(t, web1Records(0, 25), takeRecords(t, frames, 26))
	noFrame(t, frames)
	assert.Equal(t, int32(1), gaps.Load())
	require.NoError(t, file.Read(t.Context(), func(rd logstore.Reader) error {
		chunks, err := rd.Chunks(row)
		for _, c := range chunks {
			assert.Zero(t, c.ReadAt, "chunk %d is stamped", c.ID)
		}
		return err
	}))
}

// While a demand for web-1's gap is held open, web-2's lines go on, those saved and
// those its follow saves after. Once the demand is answered, web-1's lines follow
// (step 13, case 24).
func TestALiveTailGoesOnPastAnotherStreamsHeldDemand(t *testing.T) {
	t.Parallel()
	file, web1, web2 := liveFile(t, t.TempDir())
	_, err := file.Write(t.Context(), []logstore.Fill{web2Fill(web2, 3, 4)}, false)
	require.NoError(t, err)
	asked, release := testutil.NewSignal(), make(chan struct{})
	held := liveCoverer{cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
		if d.At != logstore.Oldest {
			return logsync.Outcome{Ending: logsync.Live}, nil
		}
		asked.Fire()
		select {
		case <-release:
		case <-ctx.Done(): // coverage:ignore the failsafe arm: the test releases the demand
			return logsync.Outcome{}, ctx.Err()
		}
		f := web1Fill(web1, 0, 1)
		f.AtBeginning = true
		_, err := file.Write(ctx, []logstore.Fill{f}, false)
		return logsync.Outcome{Ending: logsync.Covered}, err
	}}
	r2 := liveReader(file, web2, web2Running(), liveEnd, posAt(3*time.Second).Prev())
	frames := runLive(t, liveTailOf(liveReader(file, web1, web1Stream(), held, logstore.Oldest), r2))

	// The readers start in any order, so web-2's saved lines may come before the
	// demand is sent.
	assert.Equal(t, []int{3, 4}, secondsOf(takeRecords(t, frames, 2)))
	asked.Wait(t, "web-1's demand")
	next := web2Fill(web2, 5, 5)
	next.Prev = new(posAt(4 * time.Second))
	_, err = file.Write(t.Context(), []logstore.Fill{next}, false)
	require.NoError(t, err)
	assert.Equal(t, []int{5}, secondsOf(takeRecords(t, frames, 1)))

	close(release)
	assert.Equal(t, web1Records(0, 1), takeRecords(t, frames, 2))
	noFrame(t, frames)
}

// A line saved while a reader's demand is in flight is sent, though the demand then
// ends Live: the reader walks again for the commit it was told of meanwhile.
func TestALiveTailSendsALineSavedWhileItsDemandRan(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	c := liveCoverer{cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
		if d.At != logstore.Oldest {
			return logsync.Outcome{Ending: logsync.Live}, nil
		}
		f := web1Fill(row, 0, 0)
		f.AtBeginning = true
		_, err := file.Write(ctx, []logstore.Fill{f}, false)
		// Latency injected to make the race determinate: the commit's ping reaches the
		// loop before the answer. The line is sent in either order.
		select {
		case <-time.After(50 * time.Millisecond):
		case <-ctx.Done(): // coverage:ignore the failsafe arm: the test ends after the answer
		}
		return logsync.Outcome{Ending: logsync.Live}, err
	}}
	frames := runLive(t, liveTailOf(liveReader(file, row, web1Stream(), c, logstore.Oldest)))

	assert.Equal(t, web1Records(0, 0), takeRecords(t, frames, 1))
}

// The live part reads no reader that catching up left done.
func TestALiveTailReadsNoDoneReader(t *testing.T) {
	t.Parallel()
	file, web1, web2 := liveFile(t, t.TempDir())
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(web1, 0, 5), web2Fill(web2, 3, 3)}, false)
	require.NoError(t, err)
	tl := liveTailOf(
		liveReader(file, web1, web1Stream(), liveEnd, fromStart),
		liveReader(file, web2, web2Running(), liveEnd, posAt(3*time.Second).Prev()))
	tl.containers[web1App].readers[0].state = readerEnded
	frames := runLive(t, tl)

	assert.Equal(t, []int{3}, secondsOf(takeRecords(t, frames, 1)))
	noFrame(t, frames)
}

// A live demand's share of a query's bytes is among the instances still read: web-1
// stands at its log's end, so its first turn ends it, and web-2 is left with a whole
// query.
func TestALiveTailSharesAQueryAmongTheInstancesStillRead(t *testing.T) {
	t.Parallel()
	file, web1, web2 := liveFile(t, t.TempDir())
	tl := liveTailOf(
		liveReader(file, web1, web1Stream(), liveEnd, logstore.Newest),
		liveReader(file, web2, web2Running(), liveEnd, fromStart))
	runLive(t, tl)

	require.Eventually(t, func() bool { return tl.sharing.Load() == 1 }, time.Second, time.Millisecond)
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

// web-1 restarted, and A's read past what the file holds is slow to answer. B's saved
// lines wait for it, however long. Once it answers with A's last line, that line is
// sent, then B's, with no notice and no hole (case 5, G16).
func TestALaterInstanceWaitsForAnEarlierOnesRead(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	asked, release := testutil.NewSignal(), make(chan struct{})
	slow := liveCoverer{cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
		if d.At != posAt(2*time.Second) {
			return logsync.Outcome{Ending: logsync.Live}, nil
		}
		asked.Fire()
		select {
		case <-release:
		case <-ctx.Done(): // coverage:ignore the failsafe arm: the test releases the demand
			return logsync.Outcome{}, ctx.Err()
		}
		f := web1Fill(a, 3, 3)
		f.Prev, f.AtEnd = &d.At, true
		_, err := file.Write(ctx, []logstore.Fill{f}, false)
		return logsync.Outcome{Ending: logsync.Covered}, err
	}}
	tl := restartedTail(file, a, b, slow)
	frames := runLive(t, tl)

	sent := takeRecords(t, frames, 3)
	assert.Equal(t, []int{0, 1, 2}, secondsOf(sent))
	assert.True(t, sent[0].Stream.Previous, "A's lines are its container's previous")
	asked.Wait(t, "A's demand")
	// A negative assertion: B's saved lines must stay unsent while A's read runs.
	noFrame(t, frames)

	close(release)
	records := takeRecords(t, frames, 3)
	assert.Equal(t, []int{3, 10, 11}, secondsOf(records))
	for _, rec := range records {
		assert.Nil(t, rec.Gap, "a hole on %s", rec.Timestamp)
	}
	noFrame(t, frames)
	assert.Equal(t, int64(1), tl.sharing.Load(), "A no longer shares a query")
}

// The file holds A's lines past a gap its read never filled. A drain sends them all,
// the first past the gap carrying its hole (G21).
func TestADrainSendsLinesPastAGap(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(a, 4, 5)}, false)
	require.NoError(t, err)
	tl := restartedTail(file, a, b, liveEnd)
	ra := tl.containers[web1App].readers[0]
	ra.r.at = posAt(2 * time.Second)
	out := make(chan TailFrame, 10)

	require.NoError(t, tl.drain(t.Context(), out, []*tailReader{ra}))
	close(out)

	var records []logline.Record
	for f := range out {
		require.NotNil(t, f.Record, "a frame that is not a record: %+v", f)
		records = append(records, *f.Record)
	}
	want := web1Records(4, 5)
	want[0].Gap = holeFrom(2, 4)
	for i := range want {
		want[i].Stream.Previous = true
	}
	assert.Equal(t, want, records)
}

// The file holds A's lines at 10:00:00 to 10:00:02 and, past a gap, at 10:00:10, and
// A's reader started at 10:00:07, inside the gap. A drain sends the line past the gap
// with a hole that starts at the reader's place, not at the line before the gap, and
// its look back reports nothing below its start (G21, G38).
func TestADrainsHoleStartsNoOlderThanTheReadersPlace(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(a, 10, 10)}, false)
	require.NoError(t, err)
	tl := restartedTail(file, a, b, liveEnd)
	ra := tl.containers[web1App].readers[0]
	start := posAt(7 * time.Second).Prev()
	ra.r.at, ra.r.lookFrom = start, &start
	out := make(chan TailFrame, 10)

	require.NoError(t, tl.drain(t.Context(), out, []*tailReader{ra}))
	close(out)

	var records []logline.Record
	for f := range out {
		require.NotNil(t, f.Record, "a frame that is not a record: %+v", f)
		records = append(records, *f.Record)
	}
	require.Equal(t, []int{10}, secondsOf(records))
	assert.Equal(t, holeOver(start.TS, at(10*time.Second).UnixNano()), records[0].Gap)
}

// A and B joined together, and B's follow was taken while A's is still asked for. The
// tail ends. It sends what the file holds of A, then of B: a joining reader's saved
// lines are not dropped (G16, G42).
func TestATailThatEndsSendsAJoiningInstancesSavedLines(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	tl := restartedTail(file, a, b, liveEnd)
	ra := tl.containers[web1App].readers[0]
	ra.state, ra.stopJoin = readerJoining, func() {}
	out := make(chan TailFrame, 10)

	assert.ErrorIs(t, tl.end(t.Context(), out, errIdentityMoved), errIdentityMoved)
	close(out)

	var records []logline.Record
	for f := range out {
		require.NotNil(t, f.Record, "a frame that is not a record: %+v", f)
		records = append(records, *f.Record)
	}
	assert.Equal(t, []int{0, 1, 2, 10, 11}, secondsOf(records))
}

// A's last read was sent as the running instance's as web-1 restarted, so it ended
// Replaced, and A's follow has ended: no commit wakes its reader. The resolve that
// shows A as the previous instance does, so B's lines are not held for good (G16).
func TestAReaderWhoseDemandWasReplacedWalksAgainAsThePreviousInstance(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	tl := restartedTail(file, a, b, liveEnd)
	ra := tl.containers[web1App].readers[0]
	previous := ra.r.st
	running := previous
	running.current, running.last = previous.gen.instance, ""
	ra.r.st = running
	d := logsync.Demand{At: posAt(2 * time.Second)}
	ra.demand, ra.asked = &d, running.ask()

	walk, err := tl.answered(t.Context(), demandAnswer{reader: ra, demand: &d, outcome: logsync.Outcome{Ending: logsync.Replaced}})
	require.NoError(t, err)
	assert.False(t, walk)
	assert.True(t, ra.idle)

	tl.stay(ra, previous)
	assert.Equal(t, []*tailReader{ra}, tl.ready)
	assert.False(t, ra.idle)

	tl.stay(ra, previous)
	assert.Equal(t, []*tailReader{ra}, tl.ready, "a later resolve wakes it no more")
}

// The mirror showed A nowhere as A's demand looked for it, and shows it as before at
// the next resolve. The demand ended Replaced, and the resolve wakes A's reader though
// the request that serves A is the same: its follow has ended, and B's lines wait
// for it (G16).
func TestAReaderWhoseDemandWasReplacedWalksAgainThoughServedAsBefore(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	tl := restartedTail(file, a, b, liveEnd)
	ra := tl.containers[web1App].readers[0]
	d := logsync.Demand{At: posAt(2 * time.Second)}
	ra.demand, ra.asked = &d, ra.r.st.ask()
	walk, err := tl.answered(t.Context(), demandAnswer{reader: ra, demand: &d, outcome: logsync.Outcome{Ending: logsync.Replaced}})
	require.NoError(t, err)
	require.False(t, walk)

	tl.stay(ra, ra.r.st)

	assert.Equal(t, []*tailReader{ra}, tl.ready)
}

// A's reader waits at its live end with A's last line still to read, and nothing
// wakes it: no commit comes, and no resolve. B's lines are held for it. The tail asks
// for A's lines again each heldWait, so A's last line is sent, then B's (G16, G41).
func TestATailAsksAgainForTheInstanceThatHoldsUpTheNext(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	asks := 0
	quiet := liveCoverer{cover: func(_ context.Context, d logsync.Demand) (logsync.Outcome, error) {
		if asks++; asks == 1 {
			return logsync.Outcome{Ending: logsync.Live}, nil
		}
		f := web1Fill(a, 3, 3)
		f.Prev, f.AtEnd = &d.At, true
		_, err := file.Write(t.Context(), []logstore.Fill{f}, false)
		return logsync.Outcome{Ending: logsync.Covered}, err
	}}
	tl := restartedTail(file, a, b, quiet)
	tl.heldWait = 10 * time.Millisecond
	sa, _ := web1Restarted()
	sa.finishedAt = at(3).UnixNano()
	tl.containers[web1App].readers[0].r.st = sa

	out := runLive(t, tl)

	assert.Equal(t, []int{0, 1, 2, 3, 10, 11}, secondsOf(takeRecords(t, out, 6)))
}

// The tail wakes only the reader others are held for: one that reads, with no demand
// out. A reader nothing waits for, and one still joining, are left as they are.
func TestOnlyAReaderThatHoldsOthersUpIsWoken(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	tl := restartedTail(file, a, b, liveEnd)
	ra, rb := tl.containers[web1App].readers[0], tl.containers[web1App].readers[1]
	ra.idle = true

	tl.wakeTurns()
	assert.Empty(t, tl.ready, "no reader is held")

	rb.held = true
	ra.state = readerJoining
	tl.wakeTurns()
	assert.Empty(t, tl.ready, "the earlier reader is joining")

	ra.state = readerReading
	tl.wakeTurns()
	assert.Equal(t, []*tailReader{ra}, tl.ready)
	assert.True(t, tl.holding())
}

// The resolve that shows A as the previous instance came before the answer to A's
// demand, sent as the running instance's. The demand ended Replaced, and A's reader
// asks again at once.
func TestAReaderWhoseDemandWasReplacedAfterTheResolveAsksAgain(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	tl := restartedTail(file, a, b, liveEnd)
	ra := tl.containers[web1App].readers[0]
	d := logsync.Demand{At: posAt(2 * time.Second)}
	ra.demand, ra.asked = &d, askPlain

	walk, err := tl.answered(t.Context(), demandAnswer{reader: ra, demand: &d, outcome: logsync.Outcome{Ending: logsync.Replaced}})

	require.NoError(t, err)
	assert.True(t, walk)
	assert.False(t, ra.idle)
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
	sent := takeRecords(t, first.Frames.Frames, 3)
	require.Equal(t, []int{0, 1, 10}, secondsOf(sent))
	drop()

	again, _ := tailOf(t, svc, TailRequest{Scope: web1Scope, Since: timeAt(0), Seen: []string{sent[2].Cursor()}})

	assert.Equal(t, []int{0, 1}, secondsOf(takeRecords(t, again.Frames.Frames, 2)))
	noFrame(t, again.Frames.Frames)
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
	require.Equal(t, []int{0, 1, 2}, secondsOf(takeRecords(t, tl.Frames.Frames, 3)))
	resolves.Drain()

	f.store.Apply(t, restartedWeb1())
	s.Restart(key, stampedLines(10, 11)...)
	tell(t, f.pods, bookmark)
	sendPod(t, f, "web-1")
	resolves.Await(t, "the resolve after the restart")

	records := takeRecords(t, tl.Frames.Frames, 2)
	assert.Equal(t, []int{10, 11}, secondsOf(records))
	assert.Equal(t, []string{containerID("uid-web-1", "app", 1), containerID("uid-web-1", "app", 1)}, instancesOf(records))
	assert.Nil(t, records[0].Gap)
	noFrame(t, tl.Frames.Frames)
}

// A later instance's reader waits, held, while an earlier one reads, and takes its
// turn once the earlier one is done (G16).
func TestALaterInstanceTakesItsTurnOnceTheEarlierIsDone(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	tl := restartedTail(file, a, b, liveEnd)
	in := tl.containers[web1App]
	ra, rb := in.readers[0], in.readers[1]
	out := make(chan TailFrame, 10)

	require.NoError(t, tl.takeTurn(t.Context(), out, rb))
	assert.True(t, rb.held)
	assert.Empty(t, out)

	tl.stop(ra, readerEnded)
	assert.False(t, rb.held)
	assert.Equal(t, []*tailReader{rb}, tl.ready)
}

// A reconcile finds A and B at once, and B's follow is taken first. B's lines wait
// for A, whose follow is still asked for: A keeps the turn, and takes it once its
// follow is taken (G16).
func TestALaterInstanceWaitsForAnEarlierOneThatIsJoining(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	tl := restartedTail(file, a, b, liveEnd)
	in := tl.containers[web1App]
	ra, rb := in.readers[0], in.readers[1]
	ra.state, ra.stopJoin = readerJoining, func() {}
	out := make(chan TailFrame, 10)

	require.NoError(t, tl.takeTurn(t.Context(), out, rb))
	assert.True(t, rb.held)
	assert.Empty(t, out)

	require.NoError(t, tl.followed(t.Context(), nil, followAnswer{reader: ra}))
	t.Cleanup(ra.unlisten)
	assert.True(t, rb.held)
	assert.Equal(t, []*tailReader{ra}, tl.ready)
	assert.Equal(t, int64(2), tl.sharing.Load())
}

// A joining instance that leaves the view passes its container's turn to the held
// reader after it (G16).
func TestAJoiningInstanceThatLeavesPassesTheTurnOn(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	tl := restartedTail(file, a, b, liveEnd)
	in := tl.containers[web1App]
	ra, rb := in.readers[0], in.readers[1]
	stopped := false
	ra.state, ra.stopJoin = readerJoining, func() { stopped = true }
	require.NoError(t, tl.takeTurn(t.Context(), make(chan TailFrame), rb))
	require.True(t, rb.held)

	tl.leave(ra)

	assert.True(t, stopped, "the ask for A's follow is cancelled")
	assert.Equal(t, readerLeft, ra.state)
	assert.Equal(t, []*tailReader{rb}, tl.ready)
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

// A reader with a backlog sends a batch a turn: web-2's one line waits for no more
// than web-1's first batch, and web-1's lines come in order.
func TestALiveTailSendsABacklogInTurns(t *testing.T) {
	t.Parallel()
	file, web1, web2 := liveFile(t, t.TempDir())
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(web1, 0, 5), web2Fill(web2, 3, 3)}, false)
	require.NoError(t, err)
	tl := liveTailOf(
		liveReader(file, web1, web1Stream(), liveEnd, fromStart),
		liveReader(file, web2, web2Running(), liveEnd, posAt(3*time.Second).Prev()))
	tl.batch = 2
	frames := runLive(t, tl)

	records := takeRecords(t, frames, 7)
	i := slices.IndexFunc(records, func(rec logline.Record) bool { return rec.Stream.PodName == "web-2" })
	assert.Contains(t, []int{0, 2}, i)
	assert.Equal(t, web1Records(0, 5), slices.Delete(records, i, i+1))
}

// A reader whose grep rejects a long backlog reads it a turn's bytes at a time: web-2's
// line waits for no more than a turn of web-1's, whose one match ends its backlog.
func TestALiveTailBoundsATurnByTheBytesItReads(t *testing.T) {
	t.Parallel()
	file, web1, web2 := liveFile(t, t.TempDir())
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(web1, 0, 5), web2Fill(web2, 3, 3)}, false)
	require.NoError(t, err)
	r := liveReader(file, web1, web1Stream(), liveEnd, fromStart)
	r.keep = func(ts int64, _ string) bool { return ts == posAt(5*time.Second).TS }
	tl := liveTailOf(r, liveReader(file, web2, web2Running(), liveEnd, posAt(3*time.Second).Prev()))
	// Every line spends a turn.
	tl.batchBytes = 1
	frames := runLive(t, tl)

	records := takeRecords(t, frames, 2)
	assert.Equal(t, "web-2", records[0].Stream.PodName)
	assert.Equal(t, web1Record(5), records[1])
}

// A live tail cuts each message to the request's cap, as a page does.
func TestALiveTailCutsEachMessage(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 0)}, false)
	require.NoError(t, err)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, fromStart))
	tl.req.MaxMessageBytes = 4
	frames := runLive(t, tl)

	rec := takeRecords(t, frames, 1)[0]
	assert.Equal(t, "line", rec.Message)
	assert.Equal(t, 2, rec.TruncatedBytes)
}

// A cancelled tail ends with no Ended frame and no error, whatever the cancel
// interrupts (step 13, case 26).
func TestACancelledTailEndsClean(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// started is the tail of row, and a wait for it to reach what the cancel
		// interrupts.
		started func(t *testing.T, file *logstore.Store, row int64) (*tail, func(frames <-chan TailFrame))
	}{
		{"a send its caller does not take", func(t *testing.T, file *logstore.Store, row int64) (*tail, func(<-chan TailFrame)) {
			// More lines than the caller takes and the stream holds for it.
			_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 5)}, false)
			require.NoError(t, err)
			tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, fromStart))
			return tl, func(frames <-chan TailFrame) { takeRecords(t, frames, 1) }
		}},
		{"a demand in flight", func(t *testing.T, file *logstore.Store, row int64) (*tail, func(<-chan TailFrame)) {
			asked := testutil.NewSignal()
			held := liveCoverer{cover: func(ctx context.Context, _ logsync.Demand) (logsync.Outcome, error) {
				asked.Fire()
				<-ctx.Done()
				return logsync.Outcome{}, ctx.Err()
			}}
			tl := liveTailOf(liveReader(file, row, web1Stream(), held, logstore.Oldest))
			return tl, func(<-chan TailFrame) { asked.Wait(t, "the demand") }
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			tl, wait := tc.started(t, file, row)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ended := make(chan struct{})
			frames := cluster.NewStream(ctx, func(ctx context.Context, out chan<- TailFrame) error {
				defer close(ended)
				return tl.live(ctx, out)
			})

			wait(frames.Frames)
			cancel()
			// The frames are taken once the tail has ended, so the cancel is all that
			// can end a send.
			testutil.Wait(t, ended, "the tail's end")
			for f := range frames.Frames {
				assert.Nil(t, f.Ended)
			}

			assert.NoError(t, frames.Err())
		})
	}
}

// The file evicted the lines past a live tail's place and the node rotated them away.
// The demand saves what the kubelet still holds below a lost gap, as a read that
// cannot join does, and the tail sends it, the first line with the hole (step 13,
// cases 28 and 30).
func TestALiveTailMarksTheHoleOnTheFirstLinePastALoss(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	c := liveCoverer{cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
		if d.At != posAt(5*time.Second) {
			return logsync.Outcome{Ending: logsync.Live}, nil
		}
		f := web1Fill(row, 9, 10)
		f.AtBeginning = true
		_, err := file.Write(ctx, []logstore.Fill{f}, false)
		return logsync.Outcome{Ending: logsync.Covered}, err
	}}
	r := liveReader(file, row, web1Stream(), c, posAt(5*time.Second))
	r.from = new(logsync.PassedLineOf(web1Line(5)))
	frames := runLive(t, liveTailOf(r))

	want := web1Records(9, 10)
	want[0].Gap = holeFrom(5, 9)
	assert.Equal(t, want, takeRecords(t, frames, 2))
}

// A reader that comes to the end of its instance's lines reads no more. A hole it
// owes, which no line will carry, is a stream-skipped notice (step 13, case 29).
func TestALiveTailNamesAHoleNoLineCarries(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		hole *logline.Gap
	}{
		{"a hole", holeFrom(3, 5)},
		{"no hole", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 5)}, false)
			require.NoError(t, err)
			// No request serves the instance, so its saved lines are all there is.
			st := web1Stream()
			st.gen.instance = "a gone instance"
			r := liveReader(file, row, st, liveCoverer{}, posAt(5*time.Second))
			r.hole = tc.hole
			frames := runLive(t, liveTailOf(r))

			if tc.hole != nil {
				f := takeFrame(t, frames)
				require.NotNil(t, f.Notice)
				assert.Equal(t, holeNotice(st.lineKey(), *tc.hole), *f.Notice)
			}
			noFrame(t, frames)
		})
	}
}

// A demand Cut at an edge leaves the reader to walk on to it, and demand again past it.
func TestALiveTailWalksOnPastACut(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	c := liveCoverer{cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
		var f logstore.Fill
		switch d.At {
		case logstore.Oldest:
			f = web1Fill(row, 0, 2)
			f.AtBeginning = true
		case posAt(2 * time.Second):
			f = web1Fill(row, 3, 4)
			f.Prev = &d.From.Pos
		default:
			return logsync.Outcome{Ending: logsync.Live}, nil
		}
		_, err := file.Write(ctx, []logstore.Fill{f}, false)
		last := f.Lines[len(f.Lines)-1].Pos
		return logsync.Outcome{Ending: logsync.Cut, Edge: &last}, err
	}}
	frames := runLive(t, liveTailOf(liveReader(file, row, web1Stream(), c, logstore.Oldest)))

	assert.Equal(t, web1Records(0, 4), takeRecords(t, frames, 5))
}

// A live tail ends with an error where it cannot go on: a demand that leaves its reader
// in the gap, a demand cut with no edge, failed by no cause or ended as none does, a
// demand failed by its follow's fatal failure, a demand's error, a file it cannot
// listen to or read.
func TestALiveTailEndsOnAnError(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	answer := func(o logsync.Outcome, err error) coverer {
		return liveCoverer{cover: func(context.Context, logsync.Demand) (logsync.Outcome, error) { return o, err }}
	}
	for _, tc := range []struct {
		name   string
		c      coverer
		breaks func(t *testing.T, dir string, file *logstore.Store, r *reader)
		want   string
	}{
		{"no progress", answer(logsync.Outcome{Ending: logsync.Covered}, nil), nil, errNoProgress.Error()},
		{"a cut with no edge", answer(logsync.Outcome{Ending: logsync.Cut}, nil), nil, errCutWithNoEdge.Error()},
		{"an ending no demand has", answer(logsync.Outcome{Ending: logsync.Failed}, nil), nil, errUnknownEnding.Error()},
		{"an ending logsync does not have", answer(logsync.Outcome{Ending: logsync.Ending(99)}, nil), nil, errUnknownEnding.Error()},
		{"a demand failed by a revoked follow", answer(logsync.Outcome{Ending: logsync.Failed, Cause: fmt.Errorf("read failed: %w", kubelet.ErrRevoked)}, nil), nil, kubelet.ErrRevoked.Error()},
		{"a demand's error", answer(logsync.Outcome{}, boom), nil, "boom"},
		{"a closed file", liveEnd, func(t *testing.T, _ string, file *logstore.Store, _ *reader) {
			require.NoError(t, file.Close())
		}, "subscribe"},
		{"a walk's read", liveEnd, func(t *testing.T, dir string, _ *logstore.Store, _ *reader) {
			dropTable(t, dir, "chunks")
		}, "no such table"},
		{"a look back's read", liveEnd, func(t *testing.T, dir string, _ *logstore.Store, r *reader) {
			r.lookFrom = &r.at
			dropTable(t, dir, "chunks")
		}, "no such table"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			file, row := readerFileIn(t, dir)
			r := liveReader(file, row, web1Stream(), tc.c, logstore.Oldest)
			if tc.breaks != nil {
				tc.breaks(t, dir, file, r)
			}

			assert.ErrorContains(t, awaitLive(t, liveTailOf(r)), tc.want)
		})
	}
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
			takeRecords(t, tl.Frames.Frames, 4)
			// A line past the edges: the tail is live.
			s.Add("prod/web-1/app", logstest.Stamped(20*time.Second, "live"))
			takeRecords(t, tl.Frames.Frames, 1)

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
	noFrame(t, tl.Frames.Frames)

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
	takeRecords(t, tl.Frames.Frames, 4)

	require.NoError(t, svc.Close())

	assert.Nil(t, endOf(t, tl.Frames.Frames))
	assert.ErrorIs(t, tl.Frames.Err(), logstore.ErrClosed)
}

// Once a tail's log file has closed, the tail ends with the close's cause, whichever
// error its loop met the close as. An ending the tail had reached stands: a refusal,
// one whose drain the close cut short, and a cluster that answers as another server.
// So do the tail's own cancel and any error under a file still open.
func TestATailEndsWithTheCauseOfItsLogFilesClose(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	closedFile := fmt.Errorf("reading: %w", logstore.ErrClosed)
	moved := fmt.Errorf("reading: %w", cluster.ErrIdentityMismatch)
	for _, tc := range []struct {
		name      string
		err       error
		refused   error
		cause     error
		cancelled bool
		want      error
	}{
		{"the file's error", closedFile, nil, errCacheCleared, false, errCacheCleared},
		{"the cancel the close forces", context.Canceled, nil, errCacheCleared, false, errCacheCleared},
		{"another failure", boom, nil, errCacheCleared, false, errCacheCleared},
		{"the service's close", closedFile, nil, errServiceClosed, false, errServiceClosed},
		{"a refusal", ErrTooMany, ErrTooMany, errCacheCleared, false, ErrTooMany},
		{"a refusal whose drain the close cut short", closedFile, errIdentityMoved, errCacheCleared, false, errIdentityMoved},
		{"another server", moved, nil, errCacheCleared, false, moved},
		{"the tail's own cancel", context.Canceled, nil, errCacheCleared, true, context.Canceled},
		{"an open file", boom, nil, nil, false, boom},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, _ := readerFile(t)
			tl := liveTailOf()
			tl.refused = tc.refused
			tl.reg = logsync.NewRegistry(file, nil, nil, logsync.Timing{})
			t.Cleanup(func() { _ = tl.reg.Close() })
			if tc.cause != nil {
				require.NoError(t, tl.reg.CloseWith(tc.cause))
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.cancelled {
				cancel()
			}

			assert.Equal(t, tc.want, tl.endingAtClose(ctx, tc.err))
		})
	}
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
	takeRecords(t, tl.Frames.Frames, 4)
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
			require.NotNil(t, fr.Record, "a frame that is not a line: %+v", fr)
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

// Two tails of web-1 open at once. The kubelet sees one follow, and each tail gets
// every line, those written before and after (step 13, case 21).
func TestTwoTailsOfOneContainerShareItsFollow(t *testing.T) {
	t.Parallel()
	const web1 = "prod/web-1/app"
	s := webServer()
	svc, f := followService(t, s)
	first := runLive(t, followedTail(t, svc, f, s))
	second := runLive(t, followedTail(t, svc, f, s))

	assert.Equal(t, []int{0, 5}, secondsOf(takeRecords(t, first, 2)))
	assert.Equal(t, []int{0, 5}, secondsOf(takeRecords(t, second, 2)))
	writeWeb(s, "web-1", 13)
	assert.Equal(t, []int{13}, secondsOf(takeRecords(t, first, 1)))
	assert.Equal(t, []int{13}, secondsOf(takeRecords(t, second, 1)))
	assert.Equal(t, 1, followsOf(s, web1))
}

// One tail's caller stops taking frames. A second tail of web-1 gets every line, and
// the follow keeps saving (step 13, case 27).
func TestATailWhoseCallerStopsHoldsUpNoOther(t *testing.T) {
	t.Parallel()
	s := webServer()
	svc, f := followService(t, s)
	stuck := followedTail(t, svc, f, s)
	runLive(t, stuck)
	tl := followedTail(t, svc, f, s)
	frames := runLive(t, tl)

	assert.Equal(t, []int{0, 5}, secondsOf(takeRecords(t, frames, 2)))
	for _, n := range []int{13, 14, 15} {
		writeWeb(s, "web-1", n)
	}
	assert.Equal(t, []int{13, 14, 15}, secondsOf(takeRecords(t, frames, 3)))
	tr := stuck.containers[web1App].readers[0]
	awaitFollow(t, svc, f, tr.following, tr.r.row, new(posAt(15*time.Second)), connected)
}

// A rotation puts another line in place of the one web-1's follow went on from, and no
// line comes after. The follow, which cannot join, leaves that moment to a demand and
// commits nothing. The tail, waiting at the live end, walks again and sends the line.
func TestALiveTailSendsTheLinesItsFollowLeavesToADemand(t *testing.T) {
	t.Parallel()
	const web1 = "prod/web-1/app"
	s := webServer()
	svc, f := followService(t, s)
	// The follow tries again at once, however often its GET ends first.
	svc.set.timing.Retry, svc.set.timing.RetryCap = time.Millisecond, time.Millisecond
	frames := runLive(t, followedTail(t, svc, f, s))
	assert.Equal(t, []int{0, 5}, secondsOf(takeRecords(t, frames, 2)))

	// Its GET ended, the follow reads again from the line at 10:00:05.
	s.End(web1)
	require.Eventually(t, func() bool { return s.FollowsClosed(web1) > 0 }, testutil.Timeout, time.Millisecond)
	s.Clear(web1)
	s.Add(web1, at(5*time.Second).Format(logline.KubeletTimeFormat)+" other")
	s.Resume(web1)

	assert.Equal(t, "other", takeRecords(t, frames, 1)[0].Message)
}

// web-1's log holds a line a second from 10:00:00 to 10:00:09, and the file its lines at
// 10:00:03 and 10:00:06, saved apart. Its follow reads from the log's edge, and a fill
// may send one GET. The tail fills each gap below the follow under limits of its own,
// and sends every line.
func TestALiveTailFillsEachGapUnderLimitsOfItsOwn(t *testing.T) {
	t.Parallel()
	s := secondsServer(map[string][]int{"prod/web-1/app": tenSeconds}, nil, 0)
	svc, f := followService(t, s)
	svc.set.quota = quotaOf(kubelet.Quota{Gets: 1})
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: secondLines(3)}, logstore.Fill{Lines: secondLines(6)})
	frames := runLive(t, followedTailFrom(t, svc, f, s, true))

	assert.Equal(t, tenSeconds, secondsOf(takeRecords(t, frames, 10)))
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

			records := takeRecords(t, tl.Frames.Frames, total)
			noFrame(t, tl.Frames.Frames)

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
	sent := takeRecords(t, first.Frames.Frames, 1)
	drop()
	s.Add(web1, stampedLines(55*60+2)...)
	again, _ := tailOf(t, svc, TailRequest{Scope: web1Scope, Since: &first.ResolvedAt, Seen: []string{sent[0].Cursor()}})

	assert.Equal(t, at(time.Hour), first.ResolvedAt)
	assert.Equal(t, []int{55*60 + 1}, secondsOf(sent))
	assert.Equal(t, []int{55*60 + 2}, secondsOf(takeRecords(t, again.Frames.Frames, 1)))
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
	caught := takeRecords(t, tl.Frames.Frames, 4)
	writeWeb(s, "web-2", 21)
	writeWeb(s, "web-1", 22)
	live := takeRecords(t, tl.Frames.Frames, 2)

	assert.Equal(t, []int{0, 3, 5, 12}, secondsOf(caught))
	assert.Equal(t, []int{22}, secondsOfPod(live, "web-1"))
	assert.Equal(t, []int{21}, secondsOfPod(live, "web-2"))
	noFrame(t, tl.Frames.Frames)
	rows := map[string]int64{"web-1": rowsOf(t, svc, f, "web-1")[0].ID, "web-2": rowsOf(t, svc, f, "web-2")[0].ID}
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
				rec := takeRecords(t, tl.Frames.Frames, 1)[0]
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
	caught := takeRecords(t, tl.Frames.Frames, 4)
	s.Add("prod/web-1/app", stampedLines(310)...)

	assert.Equal(t, []int{3, 12, 300, 305}, secondsOf(caught))
	assert.Equal(t, []int{310}, secondsOf(takeRecords(t, tl.Frames.Frames, 1)))
	noFrame(t, tl.Frames.Frames)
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

	assert.Equal(t, []int{0, 3, 5, 12, 7}, secondsOf(takeRecords(t, tl.Frames.Frames, 5)))
	noFrame(t, tl.Frames.Frames)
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
	sent := takeRecords(t, first.Frames.Frames, 1)
	drop()
	writeWeb(s, "web-2", 130)
	writeWeb(s, "web-1", 140)
	writeWeb(s, "web-2", 150)
	again, _ := tailOf(t, svc, TailRequest{Cursor: page.Page.Follow, Seen: []string{sent[0].Cursor()}})
	caught := takeRecords(t, again.Frames.Frames, 3)
	writeWeb(s, "web-2", 160)

	assert.Equal(t, []int{21}, secondsOf(sent))
	assert.Equal(t, []int{130, 140, 150}, secondsOf(caught))
	assert.Equal(t, []int{160}, secondsOf(takeRecords(t, again.Frames.Frames, 1)))
	noFrame(t, again.Frames.Frames)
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
	caught := takeRecords(t, tl.Frames.Frames, 1)
	s.Add(web1, logstest.Stamped(10*time.Second, "drop"), logstest.Stamped(12*time.Second, "keep"))

	assert.Equal(t, []int{8}, secondsOf(caught))
	assert.Equal(t, []int{12}, secondsOf(takeRecords(t, tl.Frames.Frames, 1)))
	noFrame(t, tl.Frames.Frames)
}

// Two tails of web-1 open at once. The kubelet sees one follow, and each tail gets
// every line (case 21, G38).
func TestTwoTailsShareOneFollowThroughTheService(t *testing.T) {
	t.Parallel()
	s := webServer()
	svc, _ := followService(t, s)

	first, _ := tailOf(t, svc, TailRequest{Scope: web1Scope, Since: timeAt(0)})
	second, _ := tailOf(t, svc, TailRequest{Scope: web1Scope, Since: timeAt(0)})
	assert.Equal(t, []int{0, 5}, secondsOf(takeRecords(t, first.Frames.Frames, 2)))
	assert.Equal(t, []int{0, 5}, secondsOf(takeRecords(t, second.Frames.Frames, 2)))
	writeWeb(s, "web-1", 13)

	assert.Equal(t, []int{13}, secondsOf(takeRecords(t, first.Frames.Frames, 1)))
	assert.Equal(t, []int{13}, secondsOf(takeRecords(t, second.Frames.Frames, 1)))
	assert.Equal(t, 1, followsOf(s, "prod/web-1/app"))
}

// A tail cancelled while it is live ends with no Ended frame and no error, and gives
// back what it holds, the claims of its follows too, under the production grace as
// with none (case 26, G42).
func TestACancelledTailEndsCleanThroughTheService(t *testing.T) {
	t.Parallel()
	for _, grace := range []time.Duration{0, logstore.DefaultRetention.TailGrace} {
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
			takeRecords(t, tl.Frames.Frames, 4)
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

// An instance's share of a query's bytes is among the instances still behind, and
// its demands of one page spend it together. web-1 writes a 1000-byte line a second
// under a 64 KiB query, and the GETs that catch it up count its shares.
func TestCatchingUpSharesAQueryAmongTheInstancesBehind(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		lines int
		web2  bool
		saved []int
		want  int
	}{
		{"alone, a whole query", 60, false, nil, 1},
		{"with web-2 behind, half of one", 60, true, nil, 2},
		{"a whole query once web-2 has caught up", 90, true, nil, 2},
		{"two gaps of one page share it", 80, false, []int{38, 39, 40, 41}, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			line := strings.Repeat("x", 1000)
			for i := range tc.lines {
				s.Add("prod/web-1/app", logstest.Stamped(time.Duration(i)*time.Second, line))
			}
			if tc.web2 {
				s.Add("prod/web-2/app", logstest.Stamped(0, "c"))
			}
			svc, f := serviceOver(t, sharedMirror(t), s)
			svc.set.quota = quotaOf(kubelet.Quota{Query: 64 << 10})
			if tc.saved != nil {
				lines := secondLines(tc.saved...)
				for i := range lines {
					lines[i].Message = line
				}
				seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: lines})
			}
			tl := catchingUp(t, svc, webScope, 0)
			probes := len(s.RequestsOf("prod/web-1/app"))

			frames := caughtUp(t, tl)

			want := tc.lines
			if tc.web2 {
				want++
			}
			require.Len(t, frames, want)
			assert.Len(t, s.RequestsOf("prod/web-1/app"), probes+tc.want)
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

// A tail that ends sends what the file held of each instance as it ended, and no line
// a follow saves while it sends: a busy stream would keep its drain going for good.
func TestATailThatEndsSendsNoLineSavedAfterItsEnding(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 5)}, false)
	require.NoError(t, err)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, fromStart))
	tl.batch = 2
	out := make(chan TailFrame)
	done := make(chan error, 1)
	go func() { done <- tl.end(t.Context(), out, ErrTooMany) }()

	records := takeRecords(t, out, 1)
	// As a follow saves: on from the last line saved, with no gap between.
	more := web1Fill(row, 6, 9)
	more.Prev = new(posAt(5 * time.Second))
	_, err = file.Write(t.Context(), []logstore.Fill{more}, false)
	require.NoError(t, err)
	records = append(records, takeRecords(t, out, 5)...)

	assert.Equal(t, ErrTooMany, testutil.Recv(t, done, "the ending"))
	assert.Equal(t, web1Records(0, 5), records)
}

// A tail that ends right after a live turn spent its reader's bytes still sends all
// the file holds: each walk of the drain reads under bytes of its own, and the drain
// goes on past a walk its bytes cut.
func TestATailThatEndsAfterASpentTurnSendsWhatItHolds(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 5)}, false)
	require.NoError(t, err)
	r := liveReader(file, row, web1Stream(), liveEnd, fromStart)
	spent := &walkBudget{}
	r.budget = spent
	tl := liveTailOf(r)
	// A line a walk: the drain goes on past each walk its bytes cut.
	tl.batchBytes = 1
	out := make(chan TailFrame, 100)

	require.Equal(t, ErrTooMany, tl.end(t.Context(), out, ErrTooMany))
	close(out)

	assert.NotSame(t, spent, r.budget)

	var records []logline.Record
	for f := range out {
		records = append(records, *f.Record)
	}
	assert.Equal(t, web1Records(0, 5), records)
}

// A deleted pod's reader whose lines cannot all be sent, its caller gone after the
// first or its file closed, fails with that error.
func TestADeletedPodsReaderThatCannotSendWhatTheFileHoldsFails(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// spoil breaks the ending of a tail over file, kept in dir, whose frames go to
		// out under a context cancel ends.
		spoil func(t *testing.T, out chan TailFrame, cancel context.CancelFunc, file *logstore.Store, dir string)
		want  string
	}{
		{"cancelled", func(_ *testing.T, out chan TailFrame, cancel context.CancelFunc, _ *logstore.Store, _ string) {
			go func() {
				<-out
				cancel()
			}()
		}, context.Canceled.Error()},
		{"closed", func(t *testing.T, _ chan TailFrame, _ context.CancelFunc, file *logstore.Store, _ string) {
			require.NoError(t, file.Close())
		}, logstore.ErrClosed.Error()},
		// The newest line is read, and the walk up to it fails.
		{"a walk's read", func(t *testing.T, _ chan TailFrame, _ context.CancelFunc, _ *logstore.Store, dir string) {
			dropTable(t, dir, "chunks")
		}, "no such table"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			file, row := readerFileIn(t, dir)
			_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 5)}, false)
			require.NoError(t, err)
			tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, fromStart))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			out := make(chan TailFrame)
			tc.spoil(t, out, cancel, file, dir)

			err = tl.drain(ctx, out, []*tailReader{tl.containers[web1App].readers[0]})

			require.ErrorContains(t, err, tc.want)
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
		tl := newTail(nil, "7", nil, nil, start, nil, TailRequest{})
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

// A tail that ends revoked, whose log file closes under the drain of what it holds,
// still ends revoked: its caller must not resume it on another server.
func TestARevokedTailWhoseDrainItsLogFilesCloseCutsShortEndsRevoked(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 5)}, false)
	require.NoError(t, err)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, fromStart))
	tl.start.scope, tl.outlooks = web1Scope, []outlook{outlookRestarts}
	tl.reg = logsync.NewRegistry(file, nil, nil, logsync.Timing{})
	require.NoError(t, tl.reg.CloseWith(errCacheCleared))

	err = tl.end(t.Context(), make(chan TailFrame), errIdentityMoved)

	require.ErrorIs(t, err, logstore.ErrClosed)
	assert.Equal(t, errIdentityMoved, tl.endingAtClose(t.Context(), err))
}

// A tail that ends past MaxStreams has taken a demand's 401 (tail.fatal), and its log
// file closes under the drain. It still ends unauthorized.
func TestATailThatTookAFatalFailureEndsWithItThoughItsDrainIsCutShort(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 5)}, false)
	require.NoError(t, err)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, fromStart))
	tl.start.scope, tl.outlooks = web1Scope, []outlook{outlookRestarts}
	tl.reg = logsync.NewRegistry(file, nil, nil, logsync.Timing{})
	require.NoError(t, tl.reg.CloseWith(errCacheCleared))
	tl.fatal = unauthorized()

	err = tl.end(t.Context(), make(chan TailFrame), refusal.New(refusal.CodeTooMany, "too many"))

	require.ErrorIs(t, err, logstore.ErrClosed)
	assert.True(t, isUnauthorized(tl.endingAtClose(t.Context(), err)))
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

// A tail ends with a demand's 401. The 401 is kept for the ending (tail.fatal), so a
// drain that fails after it, the log file still open, ends the tail unauthorized too.
func TestATailThatEndsUnauthorizedEndsSoThoughItsDrainFails(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, fromStart))
	tl.start.scope, tl.outlooks = web1Scope, []outlook{outlookRestarts}

	err := tl.end(t.Context(), make(chan TailFrame, 10), unauthorized())

	assert.True(t, isUnauthorized(err), "got %v", err)
	assert.True(t, isUnauthorized(tl.endingAtClose(t.Context(), errors.New("the drain failed"))))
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
			takeRecords(t, resp.Frames.Frames, 2)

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

// A live demand ends Replaced, as one of a deleted pod does once the mirror no longer
// shows it: no request serves the instance as the read asked. The reader waits for
// the view's next resolve, which the tail asks for, and the tail goes on, whether or
// not the read saved a line first. A ping the view has yet to take stands for this one
// too (step 14, case 7, G39, G42).
func TestAReplacedDemandWaitsForTheView(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		pending bool
		edge    *logstore.Pos
	}{
		{"no ping waits", false, nil},
		{"a ping waits", true, nil},
		{"the read saved a line", false, new(posAt(21 * time.Second))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, logstore.Oldest))
			tr := tl.containers[web1App].readers[0]
			d := logsync.Demand{At: logstore.Oldest}
			tr.demand, tr.covered = &d, &d.At
			if tc.pending {
				tl.moved <- struct{}{}
			}

			walk, err := tl.answered(t.Context(), demandAnswer{reader: tr, demand: &d, outcome: logsync.Outcome{Ending: logsync.Replaced, Edge: tc.edge}})

			require.NoError(t, err)
			assert.False(t, walk)
			assert.True(t, tr.idle)
			assert.Nil(t, tr.covered)
			assert.Len(t, tl.moved, 1)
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
	takeRecords(t, resp.Frames.Frames, 4)
	resolves.Drain()

	f.betweenReadings(func() { f.store.Delete(t, webObjects()[2]) })
	tell(t, f.pods, bookmark)
	tell(t, f.pods, uidFrame(cluster.CollectionWatchFrameDeleted, "web-1", "uid-web-1"))
	resolves.Await(t, "the resolve after web-1's deletion")
	noFrame(t, resp.Frames.Frames)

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
	takeRecords(t, resp.Frames.Frames, 2)

	deleteWeb1Unsent(t, svc, f, s)

	assert.Equal(t, []int{21}, secondsOf(takeRecords(t, resp.Frames.Frames, 1)))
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

	notice := takeFrame(t, resp.Frames.Frames).Notice
	assert.Equal(t, &Notice{Code: refusal.CodeSourceDeleted, Message: "deployments/web in prod was deleted"}, notice)
	assert.Len(t, takeRecords(t, resp.Frames.Frames, 4), 4)
}

// A tail of the Deployment whose pods all leave, as one scaled to zero, waits, and
// reads the pod it is scaled back to from the tail's start (step 14, case 8, G42).
func TestATailOfADeploymentScaledToZeroWaitsForItsPods(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	svc, resolves := movingService(t, f, web3Server())
	resp, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(time.Second)})
	takeRecords(t, resp.Frames.Frames, 3)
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
	noFrame(t, resp.Frames.Frames)

	f.store.Apply(t, webPod("web-3", "node-a", container{name: "app"}))
	tell(t, f.pods, podFrame(cluster.CollectionWatchFrameAdded, "web-3"))

	joined := takeRecords(t, resp.Frames.Frames, 2)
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
	takeRecords(t, resp.Frames.Frames, 4)
	resolves.Drain()
	objects := webObjects()
	deployments := f.workload("deployments")
	deleted := cluster.ClusterCachedDataObjectCollectionWatchFrame{Type: cluster.CollectionWatchFrameDeleted, Object: &cluster.ClusterCachedDataObject{UID: "dep-web", APIVersion: "apps/v1", Kind: "Deployment", Namespace: "prod", Name: "web"}}

	f.betweenReadings(func() { f.store.Delete(t, objects[0]) })
	tell(t, deployments, bookmark)
	tell(t, deployments, deleted)
	resolves.Await(t, "the resolve after the Deployment's deletion")
	notice := takeFrame(t, resp.Frames.Frames).Notice
	assert.Equal(t, &Notice{Code: refusal.CodeSourceDeleted, Message: "deployments/web in prod was deleted"}, notice)
	noFrame(t, resp.Frames.Frames)

	deleteWeb1Unsent(t, svc, f, s)

	web1 := takeRecords(t, resp.Frames.Frames, 1)
	assert.Equal(t, []string{"web-1"}, podsOfRecords(web1))
	assert.Equal(t, []int{21}, secondsOf(web1))
	resolves.Await(t, "the resolve after web-1's deletion")
	noFrame(t, resp.Frames.Frames)

	f.betweenReadings(func() { f.store.Delete(t, objects[3]) })
	tell(t, f.pods, uidFrame(cluster.CollectionWatchFrameDeleted, "web-2", "uid-web-2"))
	resolves.Await(t, "the resolve after web-2's deletion")
	noFrame(t, resp.Frames.Frames)
}

// A tail of the pod web-3 before the mirror shows it waits, reads it from the tail's
// start once it comes, and ends once it is deleted: the tail bound it to its UID
// (step 14, cases 7 and 10, G39, G42).
func TestATailOfAPodNotYetShownWaitsAndEndsWhenItIsGone(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	svc, _ := movingService(t, f, web3Server())
	resp, _ := tailOf(t, svc, TailRequest{Scope: podSource("web-3", false, "app"), Since: timeAt(time.Second)})
	noFrame(t, resp.Frames.Frames)

	web3 := webPod("web-3", "node-a", container{name: "app"})
	joinWeb3(t, f)
	assert.Equal(t, []int{2, 8}, secondsOf(takeRecords(t, resp.Frames.Frames, 2)))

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

// A refusal ends a tail with an Ended frame and no error. Any other error is the
// tail's.
func TestATailEndsOnARefusalWithAnEndedFrame(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	for _, tc := range []struct {
		name  string
		err   error
		ended *refusal.Refusal
		want  error
	}{
		{"a refusal", ErrTooMany, &ErrTooMany, nil},
		{"a wrapped refusal", fmt.Errorf("resolving: %w", errCut), &errCut, nil},
		{"a failure", boom, nil, boom},
		{"no error", nil, nil, nil},
		// As a catch-up page's read meets the other server before the mirror says so.
		{"another server", fmt.Errorf("reading: %w", cluster.ErrIdentityMismatch), &errIdentityMoved, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out := make(chan TailFrame, 1)

			err := sendEnded(t.Context(), out, tc.err)
			close(out)

			assert.Equal(t, tc.want, err)
			assert.Equal(t, tc.ended, endOf(t, out))
		})
	}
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
	takeRecords(t, tl.Frames.Frames, 4)

	addPods(t, f, MaxStreams-1)
	tell(t, f.pods, bookmark)
	sendPod(t, f, "many-0")

	assert.Equal(t, &ErrTooMany, endOf(t, tl.Frames.Frames))
	assert.NoError(t, tl.Frames.Err())
}

// Until a view that did not resolve resolves again, nothing is read: a reader with a
// walk to make, and one a commit wakes, take no turn while the retry waits (G39).
func TestATailReadsNothingUntilItsViewResolvesAgain(t *testing.T) {
	t.Parallel()
	file, web1, web2 := liveFile(t, t.TempDir())
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(web1, 0, 2), web2Fill(web2, 3, 3)}, false)
	require.NoError(t, err)
	tl := liveTailOf(
		liveReader(file, web1, web1Stream(), liveEnd, fromStart),
		liveReader(file, web2, web2Running(), liveEnd, posAt(3*time.Second).Prev()))
	tl.retry = make(chan time.Time)
	frames := runLive(t, tl)

	next := web1Fill(web1, 3, 3)
	next.Prev = new(posAt(2 * time.Second))
	_, err = file.Write(t.Context(), []logstore.Fill{next}, false)
	require.NoError(t, err)

	noFrame(t, frames)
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

// web-1 restarted: A finished at 10:00:05 and B runs. A tail from now, or from after
// A finished, asks for no log of A, and reads no line of it. One from before reads
// both (case 9, G41).
func TestATailAsksForNoPreviousLogThatFinishedBeforeItsStart(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	for _, tc := range []struct {
		name    string
		since   *time.Time
		seconds []int
	}{
		{"from now", nil, []int{}},
		{"from after A finished", timeAt(30 * time.Second), []int{}},
		{"from before A finished", timeAt(0), []int{3, 4, 8, 9}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add(key, stampedLines(3, 4)...)
			s.Restart(key, stampedLines(8, 9)...)
			f := webMirror(t)
			f.store.Apply(t, restartedWeb1())
			svc, _ := serviceOver(t, f, s)
			tl, err := openTail(t.Context(), t, svc, TailRequest{Scope: web1Scope, Since: tc.since})
			require.NoError(t, err)

			records := recordsOfFrames(caughtUp(t, tl))

			assert.Equal(t, tc.seconds, secondsOf(records))
			if len(tc.seconds) == 0 {
				assert.Empty(t, s.RequestsOf(key+"/previous"))
				assert.Equal(t, readerSkipped, web1ReaderOf(t, tl, 0).state)
				assert.Equal(t, readerReading, web1ReaderOf(t, tl, 1).state)
				return
			}
			assert.NotEmpty(t, s.RequestsOf(key+"/previous"))
			assert.True(t, records[0].Stream.Previous)
		})
	}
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

// A's log is gone from the node, a 400 its probe finds. The tail names A's log once,
// before any line, sends what the file holds of A, then B's lines, and excludes
// nothing. It asks for A's log no more, though the file holds it with a gap (case 10,
// G22, G41).
func TestATailNamesAPreviousLogItsProbeFindsUnserved(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		fills   []logstore.Fill
		seconds []int
	}{
		{"the file holds A whole", []logstore.Fill{{Lines: secondLines(3, 4), AtBeginning: true}}, []int{3, 4, 8, 9}},
		{"the file holds A with a gap", []logstore.Fill{{Lines: secondLines(3), AtBeginning: true}, {Lines: secondLines(5)}}, []int{3, 5, 8, 9}},
		{"the file holds none of A", nil, []int{8, 9}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const previous = "prod/web-1/app/previous"
			s := newLogServer()
			s.Add("prod/web-1/app", stampedLines(8, 9)...)
			tl := unservedWeb1(t, s, tc.fills...)
			probes := len(s.RequestsOf(previous))

			frames := probedAndCaughtUp(t, tl)

			require.NotNil(t, frames[0].Notice, "the first frame is not a notice")
			assert.Equal(t, refusal.CodeStreamSkipped, frames[0].Notice.Code)
			assert.Equal(t, &webPreviousStream, frames[0].Notice.Stream)
			_, notices := linesOf(frames)
			assert.Len(t, notices, 1)
			assert.Equal(t, tc.seconds, secondsOf(recordsOfFrames(frames)))
			assert.Len(t, s.RequestsOf(previous), probes)
			assert.Empty(t, tl.excluded)
			a := web1ReaderOf(t, tl, 0)
			assert.Equal(t, readerReading, a.state)
			assert.NotNil(t, a.r.unserved)
		})
	}
}

// A's log is gone from the node, and the file holds more of it than a page. The tail
// names A's log once, however many pages catch it up (G41).
func TestATailNamesAnUnservedLogOnceOverManyPages(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", stampedLines(8, 9)...)
	rest := make([]logstore.Line, MaxPageSize)
	for i := range rest {
		rest[i] = logstore.Line{TS: at(4*time.Second + time.Duration(i)*time.Millisecond).UnixNano(), Message: "a"}
	}
	tl := unservedWeb1(t, s, logstore.Fill{Lines: secondLines(3), AtBeginning: true}, logstore.Fill{Lines: rest})

	frames := probedAndCaughtUp(t, tl)

	require.Len(t, frames, MaxPageSize+4)
	_, notices := linesOf(frames)
	assert.Equal(t, []refusal.Code{refusal.CodeStreamSkipped}, notices)
	assert.NotNil(t, frames[0].Notice)
}

// A's probe finds its log, and the page's read of it then finds the node removed it.
// The page names A's log before its lines, and sends what the file holds of A (G22,
// G41).
func TestCatchingUpNamesAPreviousLogItsReadFindsUnserved(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	s := newLogServer()
	s.Add(key, stampedLines(3, 4)...)
	s.Restart(key, stampedLines(8, 9)...)
	f := webMirror(t)
	f.store.Apply(t, restartedWeb1())
	svc, _ := serviceOver(t, f, s)
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: secondLines(3), AtBeginning: true})
	tl := catchingUp(t, svc, web1Scope, 0)
	a := web1ReaderOf(t, tl, 0)
	require.Nil(t, a.r.unserved)
	asked := 0
	svc.covering = func(r int64, c coverer) coverer {
		if r != a.r.row {
			return c
		}
		return coverFunc{h: c.(*logsync.Handle), cover: func(context.Context, logsync.Demand) (logsync.Outcome, error) {
			asked++
			return logsync.Outcome{Ending: logsync.Ended, Cause: errSkipped}, nil
		}}
	}

	frames := probedAndCaughtUp(t, tl)

	require.NotNil(t, frames[0].Notice, "the first frame is not a notice")
	assert.Equal(t, unservedNotice(a.r.st, &unservedLog{cause: errSkipped}), *frames[0].Notice)
	assert.Equal(t, []int{3, 8, 9}, secondsOf(recordsOfFrames(frames[1:])))
	assert.Equal(t, 1, asked)
	assert.NotNil(t, a.r.unserved)
}

// A tail cancelled while it names a previous log ends with the cancel.
func TestATailCancelledAsItNamesAnUnservedLogEnds(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", stampedLines(8, 9)...)
	tl := unservedWeb1(t, s)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	assert.ErrorIs(t, tl.run(ctx, make(chan TailFrame)), context.Canceled)

	a := web1ReaderOf(t, tl, 0)
	a.named, a.demand = false, &logsync.Demand{}
	answer := demandAnswer{reader: a, demand: a.demand, outcome: logsync.Outcome{Ending: logsync.Live}}
	assert.ErrorIs(t, tl.takeAnswer(ctx, make(chan TailFrame), answer), context.Canceled)
}

// A reader whose previous log the cluster no longer serves follows nothing, and
// leaves and joins the view again with no follow (G22).
func TestAnUnservedReaderFollowsNothing(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", stampedLines(8, 9)...)
	tl := unservedWeb1(t, s, logstore.Fill{Lines: secondLines(3, 4), AtBeginning: true})
	probedAndCaughtUp(t, tl)
	require.NoError(t, tl.startFollows(t.Context()))
	a := web1ReaderOf(t, tl, 0)
	require.Nil(t, a.following)

	tl.leave(a)
	require.Equal(t, readerLeft, a.state)
	require.NoError(t, tl.readLive(t.Context(), a))
	a.unlisten()
	tl.running.Wait()

	assert.Equal(t, readerReading, a.state)
	assert.Nil(t, a.following)
	assert.Contains(t, tl.ready, a)
}

// A previous log whose probe fails for a moment is asked for again, and read with no
// notice (G41).
func TestAPreviousLogThatFailsForAMomentIsAskedForAgain(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	s := newLogServer()
	s.Add(key, stampedLines(3, 4)...)
	s.Restart(key, stampedLines(8, 9)...)
	var failed atomic.Bool
	failing := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("previous") == "true" && !failed.Swap(true) {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		s.ServeHTTP(w, r)
	})
	f := webMirror(t)
	f.store.Apply(t, restartedWeb1())
	svc, _ := serviceOver(t, f, failing)
	svc.set.pageTries.Waits = []time.Duration{time.Millisecond, time.Millisecond}
	tl := catchingUp(t, svc, web1Scope, 0)

	frames := caughtUp(t, tl)

	lines, notices := linesOf(frames)
	assert.Equal(t, []int{3, 4, 8, 9}, secondsOf(recordsOfFrames(frames)), lines)
	assert.Empty(t, notices)
	assert.True(t, failed.Load())
}

// web-1 restarted twice after the tail opened: no request serves A, whose catching up
// reads nothing. Its reader drops its edge and reads on live from its place, and
// catching up goes on with B, read now as the previous log (G20).
func TestCatchingUpAnInstanceNoRequestServesLeavesItToTheLivePart(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	s := newLogServer()
	s.Add(key, stampedLines(3, 4)...)
	s.Restart(key, stampedLines(8, 9)...)
	f := webMirror(t)
	f.store.Apply(t, restartedWeb1())
	svc, _ := serviceOver(t, f, s)
	tl := catchingUp(t, svc, web1Scope, 0)
	s.Restart(key, stampedLines(12)...)
	f.store.Apply(t, web1At(2))

	frames := caughtUp(t, tl)

	assert.Equal(t, []int{8, 9}, secondsOf(recordsOfFrames(frames)))
	a := web1ReaderOf(t, tl, 0)
	assert.Nil(t, a.edge)
	assert.Equal(t, readerReading, a.state)
}

// errSkipped is the cause of a demand that found the cluster no longer serves a previous
// log.
var errSkipped = fmt.Errorf("%w: %w", refusal.New(refusal.CodeStreamSkipped, "the cluster no longer serves this previous log"), errors.New("gone"))

// A live demand finds A's log gone from the node. The tail names A's log at once, sends
// what the file holds of A past the gap, with its hole, then B's lines (G21, G22, G41).
func TestALiveTailNamesAnUnservedLogWhenItsDemandFindsIt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		saved         []logstore.Fill
		before, after []int
	}{
		{"part of A saved", []logstore.Fill{web1Fill(0, 0, 2), web1Fill(0, 4, 5)}, []int{0, 1, 2}, []int{4, 5}},
		{"none of A saved", nil, []int{}, []int{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, rowA := readerFile(t)
			b := rowOf("web-1", "app")
			b.ContainerID = containerID("uid-web-1", "app", 1)
			ids, err := file.PutStreams(t.Context(), []logstore.Stream{b})
			require.NoError(t, err)
			for i := range tc.saved {
				tc.saved[i].Stream = rowA
			}
			if len(tc.saved) > 0 {
				tc.saved[0].AtBeginning = true
			}
			_, err = file.Write(t.Context(), tc.saved, false)
			require.NoError(t, err)
			// A is web-1's previous instance, finished at 10:00:07, and B its current.
			stA := web1Stream()
			stA.current, stA.last, stA.finishedAt = b.ContainerID, stA.gen.instance, at(7*time.Second).UnixNano()
			stB := stA
			stB.gen.instance = b.ContainerID
			asked := 0
			c := liveCoverer{cover: func(context.Context, logsync.Demand) (logsync.Outcome, error) {
				asked++
				return logsync.Outcome{Ending: logsync.Ended, Cause: errSkipped}, nil
			}}
			a := liveReader(file, rowA, stA, c, logstore.Oldest)
			tl := liveTailOf(a)
			tl.containers[web1App].readers = append(tl.containers[web1App].readers, &tailReader{r: liveReader(file, ids[0], stB, liveEnd, logstore.Oldest)})
			frames := runLive(t, tl)

			assert.Equal(t, tc.before, secondsOf(takeRecords(t, frames, len(tc.before))))
			f := takeFrame(t, frames)
			require.NotNil(t, f.Notice)
			assert.Equal(t, unservedNotice(stA, &unservedLog{cause: errSkipped}), *f.Notice)
			assert.True(t, f.Notice.Stream.Previous)
			after := takeRecords(t, frames, len(tc.after))
			assert.Equal(t, tc.after, secondsOf(after))
			if len(after) > 0 {
				assert.Equal(t, holeFrom(2, 4), after[0].Gap)
			}
			_, err = file.Write(t.Context(), []logstore.Fill{{Stream: ids[0], Lines: []logstore.Line{web1Line(9)}, AtBeginning: true}}, false)
			require.NoError(t, err)
			next := takeRecords(t, frames, 1)
			assert.Equal(t, []int{9}, secondsOf(next))
			assert.Nil(t, next[0].Gap)
			assert.Equal(t, 1, asked)
			noFrame(t, frames)
		})
	}
}

// A tail cancelled as a reader comes to the end of its lines ends with the cancel, and
// names no hole.
func TestATailCancelledAsAReaderEndsNamesNothing(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 5)}, false)
	require.NoError(t, err)
	// No request serves the instance, so its saved lines are all there is.
	st := web1Stream()
	st.gen.instance = "a gone instance"
	r := liveReader(readsPastCancel{file}, row, st, liveCoverer{}, posAt(5*time.Second))
	r.hole = holeFrom(3, 5)
	tl := liveTailOf(r)
	tr := tl.containers[web1App].readers[0]
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	assert.ErrorIs(t, tl.walkAndSend(ctx, make(chan TailFrame), tr), context.Canceled)
	assert.Equal(t, readerEnded, tr.state)
}

// readsPastCancel is a file whose reads run though their context has ended, so a
// cancel lands on what the walk sends.
type readsPastCancel struct {
	logsync.File
}

func (f readsPastCancel) Read(ctx context.Context, fn func(logstore.Reader) error) error {
	return f.File.Read(context.WithoutCancel(ctx), fn)
}

// A live demand finds the reader's previous log gone from the node. The reader gives
// back its follow, which would ask for the log again, and keeps its handle to walk the
// file (G22).
func TestAReaderFoundUnservedGivesBackItsFollow(t *testing.T) {
	t.Parallel()
	s := webServer()
	svc, f := followService(t, s)
	tl := followedTail(t, svc, f, s)
	tr := tl.containers[web1App].readers[0]
	require.NotNil(t, tr.following)
	require.Eventually(t, func() bool { return s.FollowsOpened("prod/web-1/app") == 1 }, testutil.Timeout, time.Millisecond)
	d := logsync.Demand{At: logstore.Oldest}
	tr.demand = &d

	walk, err := tl.answered(t.Context(), demandAnswer{reader: tr, demand: &d, outcome: logsync.Outcome{Ending: logsync.Ended, Cause: errSkipped}})
	tl.running.Wait()

	require.NoError(t, err)
	assert.True(t, walk)
	assert.Nil(t, tr.following)
	assert.NotNil(t, tr.syncer)
	require.Eventually(t, func() bool { return s.FollowsClosed("prod/web-1/app") == 1 }, testutil.Timeout, time.Millisecond)
}

// A demand that ends Replaced with lines saved also proved the stretch before them.
// The reader keeps the proof, so its next walk crosses that stretch to the lines.
func TestAReplacedDemandThatSavedLinesKeepsItsProof(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, logstore.Oldest))
	tr := tl.containers[web1App].readers[0]
	d := logsync.Demand{At: logstore.Oldest}
	tr.demand = &d
	o := logsync.Outcome{Ending: logsync.Replaced, Edge: new(posAt(2 * time.Second)), Proved: []logsync.Proved{{}}}

	walk, err := tl.answered(t.Context(), demandAnswer{reader: tr, demand: &d, outcome: o})

	require.NoError(t, err)
	assert.False(t, walk)
	assert.Equal(t, o.Proved, tr.r.proved)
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

// A live reader starts at 10:00:03, in lines its grep rejects, above a gap. Its demand
// finds the log gone from the node, so the gap below its start is lost, and its first
// line carries that hole with the one it crossed (G21).
func TestALiveReaderFoundUnservedLooksBelowItsStartAgain(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	head := web1Fill(row, 0, 1)
	head.AtBeginning = true
	_, err := file.Write(t.Context(), []logstore.Fill{head, web1Fill(row, 3, 4), web1Fill(row, 6, 7)}, false)
	require.NoError(t, err)
	st := web1Stream()
	st.current, st.last = "the next instance", st.gen.instance
	c := liveCoverer{cover: func(context.Context, logsync.Demand) (logsync.Outcome, error) {
		return logsync.Outcome{Ending: logsync.Ended, Cause: errSkipped}, nil
	}}
	r := liveReader(file, row, st, c, posAt(3*time.Second))
	r.lookFrom = new(posAt(3 * time.Second))
	r.keep = func(ts int64, _ string) bool { return ts >= at(6*time.Second).UnixNano() }
	frames := runLive(t, liveTailOf(r))

	require.NotNil(t, takeFrame(t, frames).Notice)
	sent := takeRecords(t, frames, 2)
	assert.Equal(t, []int{6, 7}, secondsOf(sent))
	assert.Equal(t, holeFrom(1, 6), sent[0].Gap)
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
	before := takeRecords(t, tl.Frames.Frames, 2)
	followed.Wait(t, "A's follow")
	resolves.Drain()

	s.Add(key, stampedLines(2, 3)...)
	f.store.Apply(t, restartedWeb1())
	s.Restart(key, stampedLines(10)...)
	tell(t, f.pods, bookmark)
	sendPod(t, f, "web-1")
	resolves.Await(t, "the resolve after the restart")
	unhold()

	after := takeRecords(t, tl.Frames.Frames, 3)

	a, b := containerID("uid-web-1", "app", 0), containerID("uid-web-1", "app", 1)
	assert.Equal(t, []int{0, 1}, secondsOf(before))
	assert.Equal(t, []bool{false, false}, previousOf(before))
	assert.Equal(t, []int{2, 3, 10}, secondsOf(after))
	assert.Equal(t, []bool{true, true, false}, previousOf(after))
	assert.Equal(t, []string{a, a, b}, instancesOf(after))
	noFrame(t, tl.Frames.Frames)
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

	n := takeFrame(t, tl.Frames.Frames)
	a := takeRecords(t, tl.Frames.Frames, 2)
	b := takeRecords(t, tl.Frames.Frames, 2)

	require.NotNil(t, n.Notice, "a frame that is not a notice: %+v", n)
	assert.Equal(t, refusal.CodeStreamSkipped, n.Notice.Code)
	assert.Equal(t, &webPreviousStream, n.Notice.Stream)
	assert.Equal(t, []int{3, 4}, secondsOf(a))
	assert.Equal(t, []bool{true, true}, previousOf(a))
	assert.Equal(t, []int{8, 9}, secondsOf(b))
	assert.Equal(t, []bool{false, false}, previousOf(b))
	assert.Nil(t, b[0].Gap)
	noFrame(t, tl.Frames.Frames)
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
				n := takeFrame(t, resp.Frames.Frames).Notice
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
		assert.Equal(t, refusal.CodeStreamExcluded, takeFrame(t, resp.Frames.Frames).Notice.Code)
	}
	resolves.Drain()
	tell(t, f.pods, bookmark)
	resolves.Await(t, "a resolve of the view")
	noFrame(t, resp.Frames.Frames)

	joinWeb3(t, f)

	joined := takeRecords(t, resp.Frames.Frames, 2)
	assert.Equal(t, []int{2, 8}, secondsOf(joined))
	assert.Equal(t, []string{"web-3", "web-3"}, podsOfRecords(joined))
}

// A live demand the cluster answers 401 ends the tail as unauthorized, once the tail
// has sent what the file holds of each instance it reads (step 16, case 18, G42).
func TestALiveTailThatMeetsA401SendsWhatItHoldsThenEnds(t *testing.T) {
	t.Parallel()
	file, web1, web2 := liveFile(t, t.TempDir())
	_, err := file.Write(t.Context(), []logstore.Fill{web2Fill(web2, 3, 3)}, false)
	require.NoError(t, err)
	unauthorized := refusal.New(refusal.CodeUnauthorized, "the cluster refused to show this log: Unauthorized")
	refused := liveCoverer{cover: func(context.Context, logsync.Demand) (logsync.Outcome, error) {
		return logsync.Outcome{}, unauthorized
	}}
	tl := liveTailOf(
		liveReader(file, web1, web1Stream(), refused, logstore.Oldest),
		liveReader(file, web2, web2Running(), liveEnd, posAt(3*time.Second).Prev()))
	// web-2's reader waits for a commit, so only the ending sends its line.
	tl.containers[podContainer{podUID: "uid-web-2", container: "app"}].readers[0].idle = true
	out := make(chan TailFrame, 10)

	err = tl.live(t.Context(), out)
	close(out)

	assert.Equal(t, unauthorized, err)
	var frames []TailFrame
	for f := range out {
		frames = append(frames, f)
	}
	assert.Equal(t, []logline.Record{line("web-2", "app", 3*time.Second, "web-2 3")}, recordsOfFrames(frames))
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

// A reader that a catch-up page left owing a hole, with no position to carry it, owes
// it still where a later page's failure ends catching up, so the tail's drain attaches
// or names it (G21, G42).
func TestAReaderKeepsTheHoleItOwesWhenCatchingUpFails(t *testing.T) {
	t.Parallel()
	owed := &logline.Gap{After: at(time.Second), Before: at(2 * time.Second)}
	for name, caughtUp := range map[string]bool{"caught up": true, "a page failed": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			st := web1Stream()
			tl := liveTailOf(&reader{st: st})
			tl.req.Since = timeAt(0)
			tr := tl.containers[web1App].readers[0]
			tr.owed = owed

			tl.stand(pageCursor{dir: logline.Newer}, []stream{st}, caughtUp)

			assert.Equal(t, owed, tr.r.hole)
		})
	}
}

// A reader that catching up leaves excluded keeps the hole it owes, from the cursor
// and from a page that left it no position: none of its lines will carry it, so the
// tail names it as it ends (G21, G42).
func TestAnExcludedReaderKeepsTheHoleItOwes(t *testing.T) {
	t.Parallel()
	st := web1Stream()
	held := &logline.Gap{After: at(time.Second), Before: at(2 * time.Second)}
	owed := &logline.Gap{After: at(3 * time.Second), Before: at(4 * time.Second)}
	tl := liveTailOf(&reader{st: st})
	tl.req.Since = timeAt(0)
	tr := tl.containers[web1App].readers[0]
	tr.owed = owed
	c := pageCursor{dir: logline.Newer, positions: map[InstanceKey]position{keyOf(st): {hole: held}}, excluded: []Exclusion{exclusionOf(st)}}

	tl.stand(c, []stream{st}, true)

	require.Equal(t, readerExcluded, tr.state)
	assert.Equal(t, joinHoles(held, owed), tr.r.hole)
}

// A pod deleted between the tail's resolve and its probe is not excluded: the cluster
// says it is gone, and the mirror says when it is deleted. Its reader reads on with no
// edge, and the other pod's lines are caught up (G27, G42).
func TestAnInstanceWhosePodIsGoneAtItsProbeIsNotExcluded(t *testing.T) {
	t.Parallel()
	s := twoWebs()
	s.SetRefusal("prod/web-1/app", &logstest.Denial{Code: http.StatusNotFound, Message: `pods "web-1" not found`, PodGone: true})
	svc, _ := serviceOver(t, sharedMirror(t), s)
	tl := catchingUp(t, svc, webScope, 0)

	lines, notices := linesOf(caughtUp(t, tl))

	assert.Equal(t, []string{"3s c", "12s d"}, lines)
	assert.Empty(t, notices)
	assert.Empty(t, tl.excluded)
	web1 := tailReaderOf(t, tl, "web-1")
	assert.Equal(t, readerReading, web1.state)
	assert.Nil(t, web1.edge)
}

// A pod the mirror drops while its probe reads is not excluded either: the probe fails
// as moved, and the view's next resolve says what became of the pod (G27, G42).
func TestAnInstanceTheMirrorDropsAtItsProbeIsNotExcluded(t *testing.T) {
	t.Parallel()
	s := twoWebs()
	f := webMirror(t)
	var once sync.Once
	deleting := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/web-1/") {
			once.Do(func() { f.store.Delete(t, webObjects()[2]) })
		}
		s.ServeHTTP(w, r)
	})
	svc, _ := serviceOver(t, f, deleting)
	tl := catchingUp(t, svc, webScope, 0)

	lines, notices := linesOf(caughtUp(t, tl))

	assert.Equal(t, []string{"3s c", "12s d"}, lines)
	assert.Empty(t, notices)
	assert.Empty(t, tl.excluded)
	web1 := tailReaderOf(t, tl, "web-1")
	assert.Equal(t, readerReading, web1.state)
	assert.Nil(t, web1.edge)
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

	records := takeRecords(t, resp.Frames.Frames, 2)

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
	takeRecords(t, resp.Frames.Frames, 2)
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
	takeRecords(t, resp.Frames.Frames, 2)

	s.End(key)
	require.Eventually(t, func() bool { return s.FollowsOpened(key) >= 2 }, testutil.Timeout, time.Millisecond)
	s.Resume(key)
	writeWeb(s, "web-1", 21)

	assert.Equal(t, []int{21}, secondsOf(takeRecords(t, resp.Frames.Frames, 1)))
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
	takeRecords(t, resp.Frames.Frames, 4)

	writeWeb(s, "web-1", 21)
	writeWeb(s, "web-2", 22)
	web1Web2Succeeded(t, f)
	s.End("prod/web-1/app")
	s.End("prod/web-2/app")

	last := takeRecords(t, resp.Frames.Frames, 2)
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
	takeRecords(t, resp.Frames.Frames, 4)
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
	noFrame(t, resp.Frames.Frames)

	restartWeb1To(t, f, s, 1, stampedLines(30)...)

	restarted := takeRecords(t, resp.Frames.Frames, 1)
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
	assert.Equal(t, []int{1}, secondsOf(takeRecords(t, resp.Frames.Frames, 1)))
	resolves.Drain()

	batchDone(t, f, s, nil, "")
	resolves.Await(t, "the resolve after the pod finished")
	noFrame(t, resp.Frames.Frames)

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
	assert.Equal(t, []int{1}, secondsOf(takeRecords(t, resp.Frames.Frames, 1)))
	resolves.Drain()

	batchDone(t, f, s, owner, "Complete")
	resolves.Await(t, "the resolve after the Job completed")

	noFrame(t, resp.Frames.Frames)
}

// A live demand that finds its pod gone waits for the view's next resolve, across what
// its read proved: the resolve that no longer shows the pod lets it go (G27, G42).
func TestALiveDemandWhosePodIsGoneWaitsForTheView(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, logstore.Oldest))
	tr := tl.containers[web1App].readers[0]
	d := logsync.Demand{At: logstore.Oldest}
	tr.demand, tr.covered = &d, &d.At
	proved := []logsync.Proved{{From: posAt(0), To: posAt(time.Second)}}
	gone := logsync.Outcome{Ending: logsync.Ended, Proved: proved, Cause: &kubelet.StatusError{Code: http.StatusNotFound, PodGone: true}}

	walk, err := tl.answered(t.Context(), demandAnswer{reader: tr, demand: &d, outcome: gone})

	require.NoError(t, err)
	assert.False(t, walk)
	assert.True(t, tr.replaced)
	assert.True(t, tr.idle)
	assert.Nil(t, tr.covered)
	assert.Equal(t, proved, tr.r.proved)
	assert.Len(t, tl.moved, 1)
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

// A catch-up page excludes a reader after grep rejected the line past a hole.
// The tail names the hole before it ends (G21, G42).
func TestATailNamesAHoleCrossedByThePageThatExcludesItsReader(t *testing.T) {
	t.Parallel()
	svc, f := serviceOver(t, sharedMirror(t), twoWebs())
	seed(t, svc, f, rowOf("web-1", "app"),
		logstore.Fill{Lines: []logstore.Line{web1Line(0)}, AtBeginning: true},
		logstore.Fill{Lines: []logstore.Line{web1Line(2)}, AtBeginning: true})
	scope := web1Scope
	scope.Grep = "keep"
	tl := catchingUp(t, svc, scope, 0)
	svc.covering = func(_ int64, c coverer) coverer {
		return coverFunc{h: c.(*logsync.Handle), cover: func(context.Context, logsync.Demand) (logsync.Outcome, error) {
			return logsync.Outcome{Ending: logsync.Failed, Cause: refusal.New(refusal.CodeReadFailed, "failed")}, nil
		}}
	}
	out := make(chan TailFrame, 10)

	require.NoError(t, sendEnded(t.Context(), out, tl.run(t.Context(), out)))
	close(out)

	require.Len(t, out, 3)
	require.Equal(t, refusal.CodeStreamExcluded, (<-out).Notice.Code)
	hole := logline.Gap{After: at(0), Before: at(2 * time.Second)}
	assert.Equal(t, new(holeNotice(web1Stream().lineKey(), hole)), (<-out).Notice)
	assert.Equal(t, refusal.CodeReadFailed, (<-out).Ended.Code)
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

// A demand answers 401 after its reader stopped waiting on it. The answer still ends
// the tail as unauthorized.
func TestADemandsFatalAnswerEndsTheTailThoughItsReaderWaitsNoMore(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, logstore.Oldest))
	tr := tl.containers[web1App].readers[0]

	err := tl.takeAnswer(t.Context(), nil, demandAnswer{reader: tr, demand: &logsync.Demand{}, err: &kubelet.StatusError{Code: http.StatusUnauthorized}})

	got, ok := refusal.As(err)
	require.True(t, ok)
	assert.Equal(t, refusal.CodeUnauthorized, got.Code)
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
	tl := newTail(svc, "7", nil, reg, c, nil, TailRequest{Since: timeAt(0)})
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

// A joiner's follow meets a 401, and its reader leaves the view before the loop takes
// the follow. The answer that comes late gives the follow back, and its failure still
// ends the tail as unauthorized (step 16, case 18, G42).
func TestAJoinerThatLeavesBeforeItsFollowIsTakenLosesNoFatalFailure(t *testing.T) {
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
		w.WriteHeader(http.StatusUnauthorized)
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
	tl.containers[web1App] = &instances{readers: []*tailReader{tr}}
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
	require.Equal(t, kubelet.FailFatal, kubelet.FailureKind(observer.State().EndedBy))

	tl.leave(tr)
	a := recvFollow(t, tl)
	require.NotNil(t, a.following)
	err = tl.end(ctx, make(chan TailFrame, 10), tl.followed(ctx, nil, a))

	got, _ := refusal.As(err)
	assert.Equal(t, refusal.CodeUnauthorized, got.Code)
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

	assert.Equal(t, []int{21}, secondsOf(takeRecords(t, resp.Frames.Frames, 1)))
}

// A catch-up demand meets a status that does not answer for its instance, as of a
// container that began waiting to start after its probe. The page excludes nothing,
// and the live part reads the instance on (G39).
func TestACatchUpDemandThatIsStaleExcludesNothing(t *testing.T) {
	t.Parallel()
	svc, _ := serviceOver(t, sharedMirror(t), twoWebs())
	tl := catchingUp(t, svc, web1Scope, 0)
	svc.covering = func(_ int64, c coverer) coverer {
		return coverFunc{h: c.(*logsync.Handle), cover: func(context.Context, logsync.Demand) (logsync.Outcome, error) {
			cause := fmt.Errorf("%w: %w", refusal.New(refusal.CodeReadFailed, "reading this log failed"), &kubelet.StatusError{Code: http.StatusBadRequest})
			return logsync.Outcome{Ending: logsync.Failed, Cause: cause, Stale: true}, nil
		}}
	}

	_, notices := linesOf(caughtUp(t, tl))

	assert.Empty(t, notices)
	assert.Empty(t, tl.excluded)
	web1 := tailReaderOf(t, tl, "web-1")
	assert.Equal(t, readerReading, web1.state)
	assert.Nil(t, web1.edge)
}

// web1Waiting is web's objects with web-1's app waiting to start again: the mirror
// names its last instance alone, which a plain request serves.
func web1Waiting() []map[string]any {
	objects := webObjects()
	web1 := webPod("web-1", "node-a", container{name: "app", restarted: true}, container{name: "istio-proxy"})
	app := web1["status"].(map[string]any)["containerStatuses"].([]any)[0].(map[string]any)
	app["state"] = map[string]any{"waiting": map[string]any{"reason": "CrashLoopBackOff"}}
	objects[2] = web1
	return append(objects, webNodes()...)
}

// waitingToStart is the node's answer for a container that waits to start.
var waitingToStart = &logstest.Denial{Code: http.StatusBadRequest, Message: `container "app" in pod "web-1" is waiting to start: CrashLoopBackOff`}

// A container that waits to start again, whose probe the node answers it is waiting
// to start, excludes nothing: its reader has no edge, and the others catch up (G27,
// G39).
func TestAContainerWaitingToStartIsNotExcluded(t *testing.T) {
	t.Parallel()
	s := twoWebs()
	s.SetRefusal("prod/web-1/app", waitingToStart)
	svc, _ := serviceOver(t, newMirror(t, web1Waiting()...), s)
	tl := catchingUp(t, svc, webScope, 0)

	lines, notices := linesOf(caughtUp(t, tl))

	assert.Equal(t, []string{"3s c", "12s d"}, lines)
	assert.Empty(t, notices)
	assert.Empty(t, tl.excluded)
	web1 := tailReaderOf(t, tl, "web-1")
	assert.Equal(t, readerReading, web1.state)
	assert.Nil(t, web1.edge)
}

// A tail waits for a container that waits to start again, and says nothing. Once it
// starts, the tail reads the instance before it, then the new one from the tail's
// start (G39).
func TestATailWaitsForAContainerToStartAndReadsItFromItsStart(t *testing.T) {
	t.Parallel()
	f := newMirror(t, web1Waiting()...)
	s := webServer()
	s.SetRefusal("prod/web-1/app", waitingToStart)
	svc, resolves := movingService(t, f, s)
	tl, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})
	assert.Equal(t, []int{3, 12}, secondsOf(takeRecords(t, tl.Frames.Frames, 2)))
	noFrame(t, tl.Frames.Frames)
	resolves.Drain()

	s.SetRefusal("prod/web-1/app", nil)
	s.Restart("prod/web-1/app", logstest.Stamped(15*time.Second, "e"))
	f.store.Apply(t, webPod("web-1", "node-a", container{name: "app", restarted: true}, container{name: "istio-proxy"}))
	tell(t, f.pods, bookmark)
	tell(t, f.pods, podFrame(cluster.CollectionWatchFrameModified, "web-1"))
	resolves.Await(t, "the resolve after web-1 started")

	records := takeRecords(t, tl.Frames.Frames, 3)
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
	takeRecords(t, tl.Frames.Frames, 2)
	require.Eventually(t, func() bool { return demands.Load() > 0 }, testutil.Timeout, time.Millisecond)
	resolves.Await(t, "the resolve web-1's reader waits for")

	// A negative assertion: a reader that walked again would demand again.
	noFrame(t, tl.Frames.Frames)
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
	takeRecords(t, tl.Frames.Frames, 4)

	// The follow's connection closes, and its next try is refused.
	s.SetRefusal("prod/web-1/app", &logstest.Denial{Code: http.StatusForbidden, Message: "forbidden"})
	s.End("prod/web-1/app")

	f := takeFrame(t, tl.Frames.Frames)
	require.NotNil(t, f.Notice, "a frame that is not a notice: %+v", f)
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
	records := takeRecords(t, tl.Frames.Frames, 1)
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
	takeRecords(t, resp.Frames.Frames, 4)

	for _, key := range []string{"prod/web-1/app", "prod/web-2/app"} {
		s.SetRefusal(key, &logstest.Denial{Code: http.StatusBadRequest, Message: "no"})
		s.End(key)
	}

	var excluded []string
	for range 2 {
		n := takeFrame(t, resp.Frames.Frames).Notice
		require.NotNil(t, n)
		assert.Equal(t, refusal.CodeStreamExcluded, n.Code)
		excluded = append(excluded, n.Stream.PodName)
	}
	assert.ElementsMatch(t, []string{"web-1", "web-2"}, excluded)
	want := refusal.New(refusal.CodeReadFailed, "no container of this view could be read: prod/web-1/app, prod/web-2/app")
	assert.Equal(t, &want, endedFrame(t, resp.Frames))
	assert.NoError(t, resp.Frames.Err())
}

// What a live demand that ends with an answer from the cluster does to its instance: a
// 403 excludes it as denied, and any other answer under 500 as read-failed. A container
// waiting to start again, and a pod gone, exclude nothing: the reader waits for the
// view's next resolve, and asks for nothing until then (G27, G40).
func TestWhatALiveDemandsAnswerDoesToItsInstance(t *testing.T) {
	t.Parallel()
	failed := func(code refusal.Code, se *kubelet.StatusError) error {
		return fmt.Errorf("%w: %w", refusal.New(code, "the read ended"), se)
	}
	for _, tc := range []struct {
		name    string
		st      stream
		outcome logsync.Outcome
		reason  refusal.Code
	}{
		{"denied", web1Stream(), logsync.Outcome{Ending: logsync.Ended, Cause: failed(refusal.CodeDenied, &kubelet.StatusError{Code: http.StatusForbidden})}, refusal.CodeDenied},
		{"unexplained", web1Stream(), logsync.Outcome{Ending: logsync.Failed, Cause: failed(refusal.CodeReadFailed, &kubelet.StatusError{Code: http.StatusConflict})}, refusal.CodeReadFailed},
		{"not the instance's answer", web1Stream(), logsync.Outcome{Ending: logsync.Failed, Stale: true, Cause: failed(refusal.CodeReadFailed, &kubelet.StatusError{Code: http.StatusBadRequest})}, ""},
		{"pod gone", web1Stream(), logsync.Outcome{Ending: logsync.Ended, Cause: &kubelet.StatusError{Code: http.StatusNotFound, PodGone: true}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			var demands atomic.Int32
			c := liveCoverer{cover: func(context.Context, logsync.Demand) (logsync.Outcome, error) {
				demands.Add(1)
				return tc.outcome, nil
			}}
			tl := liveTailOf(liveReader(file, row, tc.st, c, logstore.Oldest))
			// The view's next resolve is never due.
			tl.s = &Service{set: settings{settle: time.Hour}}
			tr := tl.containers[web1App].readers[0]

			frames := runLive(t, tl)

			if tc.reason == "" {
				noFrame(t, frames)
				assert.Equal(t, int32(1), demands.Load())
				return
			}
			f := takeFrame(t, frames)
			require.NotNil(t, f.Notice)
			assert.Equal(t, refusal.CodeStreamExcluded, f.Notice.Code)
			assert.Equal(t, tc.reason, f.Notice.Exclusion.Reason)
			assert.Equal(t, readerExcluded, tr.state)
			assert.Equal(t, *f.Notice.Exclusion, tr.exclusion)
			noFrame(t, frames)
			assert.Equal(t, int32(1), demands.Load())
		})
	}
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

// A live demand of web-1's current instance is refused while its earlier instance
// still holds the turn. The tail sends nothing of the later one until the earlier
// one's read answers: then the earlier one's lines, the later one's saved lines, and
// its stream-excluded notice, in that order.
func TestALiveTailKeepsAHeldInstancesExclusionForItsTurn(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	asked, release := testutil.NewSignal(), make(chan struct{})
	slow := liveCoverer{cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
		if d.At != posAt(2*time.Second) {
			return logsync.Outcome{Ending: logsync.Live}, nil
		}
		asked.Fire()
		select {
		case <-release:
		case <-ctx.Done(): // coverage:ignore the failsafe arm: the test releases the demand
			return logsync.Outcome{}, ctx.Err()
		}
		f := web1Fill(a, 3, 3)
		f.Prev, f.AtEnd = &d.At, true
		_, err := file.Write(ctx, []logstore.Fill{f}, false)
		return logsync.Outcome{Ending: logsync.Covered}, err
	}}
	tl := restartedTail(file, a, b, slow)
	later := tl.containers[web1App].readers[1]
	// As a demand of the later instance's in flight, which the test answers.
	d := logsync.Demand{}
	later.demand = &d
	frames := runLive(t, tl)
	assert.Equal(t, []int{0, 1, 2}, secondsOf(takeRecords(t, frames, 3)))
	asked.Wait(t, "the earlier instance's demand")

	refused := fmt.Errorf("%w: %w", refusal.New(refusal.CodeDenied, "the read ended"), &kubelet.StatusError{Code: http.StatusForbidden})
	select {
	case tl.answers <- demandAnswer{reader: later, demand: &d, outcome: logsync.Outcome{Ending: logsync.Ended, Cause: refused}}:
	case <-time.After(testutil.Timeout): // coverage:ignore the failsafe arm: the loop takes the answer
		require.FailNow(t, "the loop did not take the later instance's answer")
	}
	// A negative assertion: the later instance's lines and notice wait for the turn.
	noFrame(t, frames)

	close(release)
	assert.Equal(t, []int{3, 10, 11}, secondsOf(takeRecords(t, frames, 3)))
	n := takeFrame(t, frames).Notice
	require.NotNil(t, n)
	assert.Equal(t, refusal.CodeStreamExcluded, n.Code)
	assert.Equal(t, later.r.st.gen.instance, n.Exclusion.Instance)
}

// web-1's outage runs out with its demand in flight, and the view's next resolve
// excludes it. The demand's cancelled read is slow to return, and web-2 saves a line
// meanwhile. web-2's line goes out before web-1's stream-excluded notice: the loop goes
// on while web-1's reads settle.
func TestALiveTailGoesOnWhileAnExcludedReaderSettles(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		file, web1, web2 := liveFile(t, t.TempDir())
		_, err := file.Write(t.Context(), []logstore.Fill{web2Fill(web2, 3, 3)}, false)
		require.NoError(t, err)
		cancelled, release := make(chan struct{}), make(chan struct{})
		held := liveCoverer{cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
			<-ctx.Done()
			close(cancelled)
			// Latency injected into the fake to make the race determinate: the cancelled
			// read returns once web-2's line is sent, or after a bound.
			select {
			case <-release:
			case <-time.After(testutil.Timeout): // coverage:ignore the failsafe arm: the test releases the read
			}
			return logsync.Outcome{}, ctx.Err()
		}}
		tl := liveTailOf(
			liveReader(file, web1, web1Stream(), held, logstore.Oldest),
			liveReader(file, web2, web2Running(), liveEnd, posAt(3*time.Second).Prev()))
		tl.s = &Service{set: settings{settle: time.Second}}
		tl.reg = logsync.NewRegistry(file, nil, nil, logsync.DefaultTiming)
		t.Cleanup(func() { _ = tl.reg.Close() })
		// web-1's demands hold an outage's clock, which runs out with the next in flight:
		// time in the bubble moves only once the loop waits.
		tl.containers[web1App].readers[0].outage.demandFailed(errBroken, testOutageLimit, time.Now())
		frames := framesOf(t, tl)
		assert.Equal(t, []int{3}, secondsFrom(frames(), "web-2"))
		select {
		case <-cancelled:
		case <-time.After(testOutageLimit + testutil.Timeout): // coverage:ignore the failsafe arm: the outage runs out first
			require.FailNow(t, "web-1's demand was not cancelled by its exclusion")
		}
		synctest.Wait()

		next := web2Fill(web2, 4, 4)
		next.Prev = new(posAt(3 * time.Second))
		_, err = file.Write(t.Context(), []logstore.Fill{next}, false)
		require.NoError(t, err)
		sent := frames()
		assert.Equal(t, []int{4}, secondsFrom(sent, "web-2"))
		assert.Empty(t, noticesIn(sent))

		close(release)
		notices := noticesIn(frames())
		require.Len(t, notices, 1)
		assert.Equal(t, refusal.CodeStreamExcluded, notices[0].Code)
		assert.Equal(t, web1Stream().gen.instance, notices[0].Exclusion.Instance)
	})
}

// A follow given back with a fatal failure left it with the tail (release), and an
// excluded reader's settle is the loop's next step. That step ends the tail
// unauthorized.
func TestALiveTailEndsAtASettleWithTheFatalFailureItHolds(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, logstore.Oldest))
	tr := tl.containers[web1App].readers[0]
	demandDone := make(chan struct{})
	close(demandDone)
	tr.demandDone = demandDone
	tl.exclude(t.Context(), tr, exclusionOf(tr.r.st))
	tl.fatal = unauthorized()

	err := awaitLive(t, tl)

	assert.True(t, isUnauthorized(err), "got %v", err)
}

// An excluded instance that owes a hole to a line it never sends names the hole in a
// notice before its stream-excluded one (G21).
func TestAnExcludedInstanceNamesTheHoleItOwes(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	tl := restartedTail(file, a, b, liveEnd)
	tr := tl.containers[web1App].readers[0]
	// Past the file's last line of the instance.
	tr.r.at = posAt(2 * time.Second)
	h := logline.Gap{After: at(-3 * time.Second), Before: at(-time.Second)}
	tr.r.hole = new(h)
	e := exclusionOf(tr.r.st)
	out := make(chan TailFrame, 4)

	tl.exclude(t.Context(), tr, e)
	require.NoError(t, tl.takeTurn(t.Context(), out, tr))

	close(out)
	var notices []Notice
	for _, f := range framesIn(out) {
		require.NotNil(t, f.Notice, "a frame that is not a notice: %+v", f)
		notices = append(notices, *f.Notice)
	}
	assert.Equal(t, []Notice{holeNotice(tr.r.st.lineKey(), h), excludedNotice(e)}, notices)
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

// The answer to a previous log's follow that the cluster no longer serves it comes
// while the reader's demand is in flight. The reader walks again once the demand is
// answered, though it answers Live: the file's lines are all there is of the log.
func TestAReaderFoundUnservedByItsFollowWalksOnceItsDemandAnswers(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, logstore.Oldest))
	tr := tl.containers[web1App].readers[0]
	d := logsync.Demand{}
	tr.demand = &d
	out := make(chan TailFrame, 1)

	require.NoError(t, tl.followUnserved(t.Context(), out, tr, logsync.FollowState{Ended: true, EndedBy: errSkipped}))

	assert.NotNil(t, tr.r.unserved)
	assert.Equal(t, refusal.CodeStreamSkipped, (<-out).Notice.Code)
	assert.Empty(t, tl.ready)
	walk, err := tl.answered(t.Context(), demandAnswer{reader: tr, demand: &d, outcome: logsync.Outcome{Ending: logsync.Live}})
	require.NoError(t, err)
	assert.True(t, walk)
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
	assert.Equal(t, []int{3, 4, 8, 9}, secondsOf(takeRecords(t, tl.Frames.Frames, 4)))

	n := takeFrame(t, tl.Frames.Frames)
	require.NotNil(t, n.Notice, "a frame that is not a notice: %+v", n)
	assert.Equal(t, refusal.CodeStreamSkipped, n.Notice.Code)
	assert.Equal(t, &refusal.Stream{Namespace: "prod", PodName: "web-1", ContainerName: "app", Previous: true}, n.Notice.Stream)
	s.Add(key, stampedLines(12)...)
	assert.Equal(t, []int{12}, secondsOf(takeRecords(t, tl.Frames.Frames, 1)))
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

// A demand is answered 401 or by a revoked claim, whether or not its reader still
// waits on it. The answer ends the tail. A cancel is no failure.
func TestADemandsFatalAnswerEndsTheTail(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		a    demandAnswer
		want func(error) bool
	}{
		"a read's 401":    {demandAnswer{err: unauthorized()}, isUnauthorized},
		"a failure's 401": {demandAnswer{outcome: logsync.Outcome{Ending: logsync.Failed, Cause: fmt.Errorf("read failed: %w", &kubelet.StatusError{Code: http.StatusUnauthorized})}}, isUnauthorized},
		"a revoked claim": {demandAnswer{err: kubelet.ErrRevoked}, func(err error) bool { return errors.Is(err, kubelet.ErrRevoked) }},
		"a cancel":        {demandAnswer{err: context.Canceled}, func(err error) bool { return err == nil }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tl := liveTailOf()
			tc.a.reader, tc.a.demand = &tailReader{r: &reader{st: web1Stream()}}, &logsync.Demand{}

			err := tl.takeAnswer(t.Context(), nil, tc.a)

			assert.True(t, tc.want(err), "got %v", err)
		})
	}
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

// The tail ends as finished while an excluded reader's demand is answered 401. The
// tail still sends the reader's notice, and ends unauthorized.
func TestATailThatEndsAsAnExcludedReadersDemandIsRefusedEndsUnauthorized(t *testing.T) {
	t.Parallel()
	tl, tr := excludedSettling(t, demandAnswer{reader: &tailReader{}, demand: &logsync.Demand{}, err: unauthorized()})
	out := make(chan TailFrame, 10)

	err := tl.end(t.Context(), out, refusal.New(refusal.CodeFinished, "finished"))

	assert.True(t, isUnauthorized(err), "got %v", err)
	close(out)
	var notices []refusal.Code
	for f := range out {
		if f.Notice != nil {
			notices = append(notices, f.Notice.Code)
		}
	}
	assert.Contains(t, notices, refusal.CodeStreamExcluded)
	assert.Equal(t, readerLeaving, tr.state)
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

// A reader's 403 answer is still out as a fatal failure ends the tail. The tail takes
// the answer first: the instance's lines, then its stream-excluded notice, so the
// caller holds the exclusion.
func TestATailThatEndsFatallyTakesARefusalStillOut(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, logstore.Oldest))
	tr := tl.containers[web1App].readers[0]
	d := logsync.Demand{}
	tr.demand = &d
	denied := fmt.Errorf("read failed: %w", &kubelet.StatusError{Code: http.StatusForbidden})
	tl.demands = 1
	go func() {
		tl.answers <- demandAnswer{reader: tr, demand: &d, outcome: logsync.Outcome{Ending: logsync.Failed, Cause: denied}}
	}()
	tl.fatal = unauthorized()
	out := make(chan TailFrame, 10)

	err := tl.end(t.Context(), out, nil)

	assert.True(t, isUnauthorized(err), "got %v", err)
	close(out)
	frames := framesIn(out)
	require.NotEmpty(t, frames)
	last := frames[len(frames)-1].Notice
	require.NotNil(t, last)
	assert.Equal(t, refusal.CodeStreamExcluded, last.Code)
	assert.Equal(t, refusal.CodeDenied, tr.exclusion.Reason)
	assert.Zero(t, tl.demands)
}

// web-1 is excluded live with three lines saved, and its follow, which reads on, saves
// two more before the reader's turn. The turn sends the three and the notice: a line
// saved after the reads settled is past the exclusion.
func TestAnExcludedReaderSendsNothingSavedAfterItsReadsSettled(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	commit(t, file, row, 0, 2)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveCoverer{}, logstore.Oldest))
	tr := tl.containers[web1App].readers[0]
	tr.state = readerLeaving
	tr.exclusion = Exclusion{Stream: tr.r.st.lineKey(), Reason: refusal.CodeReadFailed}
	demandDone := make(chan struct{})
	close(demandDone)
	tr.settled = tl.settle(t.Context(), tr, nil, demandDone)
	<-tr.settled
	commit(t, file, row, 3, 4)
	out := make(chan TailFrame, 10)

	require.NoError(t, tl.sendLeaving(t.Context(), out, tr, true))

	close(out)
	var records []logline.Record
	var last TailFrame
	for f := range out {
		if f.Record != nil {
			records = append(records, *f.Record)
		}
		last = f
	}
	assert.Equal(t, []int{0, 1, 2}, secondsOf(records))
	require.NotNil(t, last.Notice)
	assert.Equal(t, refusal.CodeStreamExcluded, last.Notice.Code)
}

// A joiner's follow is answered 401 as the view ends past MaxStreams, before the loop
// takes the answer. The tail takes it as it ends, and ends unauthorized.
func TestATailThatEndsTakesAJoinersFatalAnswer(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, logstore.Oldest))
	tr := tl.containers[web1App].readers[0]
	tr.state = readerJoining
	tl.joins = 1
	go func() { tl.follows <- followAnswer{reader: tr, syncer: tr.syncer, err: unauthorized()} }()

	err := tl.end(t.Context(), make(chan TailFrame, 10), refusal.New(refusal.CodeTooMany, "too many"))

	assert.True(t, isUnauthorized(err), "got %v", err)
	assert.Zero(t, tl.joins)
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

// web-1 is excluded and settled, and web-2's demand is answered 403 as the tail ends,
// before the loop takes the answer. The tail takes it as it ends: web-2 is excluded as
// denied, and its notice goes out.
func TestATailThatEndsTakesADemandsRefusalThatComes(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	tl := liveTailOf(liveReader(file, row, web2Running(), liveEnd, logstore.Oldest))
	tr := slices.Collect(tl.readers())[0]
	d := logsync.Demand{}
	tr.demand, tr.state = &d, readerReading
	tl.demands = 1
	denied := fmt.Errorf("read failed: %w", &kubelet.StatusError{Code: http.StatusForbidden})
	go func() {
		tl.answers <- demandAnswer{reader: tr, demand: &d, outcome: logsync.Outcome{Ending: logsync.Failed, Cause: denied}}
	}()
	out := make(chan TailFrame, 10)

	err := tl.end(t.Context(), out, refusal.New(refusal.CodeTooMany, "too many"))

	rf, ok := refusal.As(err)
	require.True(t, ok, "got %v", err)
	assert.Equal(t, refusal.CodeTooMany, rf.Code)
	assert.Equal(t, refusal.CodeDenied, tr.exclusion.Reason)
	close(out)
	var codes []refusal.Code
	for _, f := range framesIn(out) {
		if f.Notice != nil {
			codes = append(codes, f.Notice.Code)
		}
	}
	assert.Contains(t, codes, refusal.CodeStreamExcluded)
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

// A joiner finds the cluster no longer serves its previous log, and the tail ends
// past MaxStreams before the loop takes the answer. The tail takes it as it ends, and
// names the log in a stream-skipped notice.
func TestATailThatEndsNamesAJoinersUnservedLog(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, posAt(3*time.Second)))
	tl.reg = logsync.NewRegistry(file, nil, nil, logsync.DefaultTiming)
	t.Cleanup(func() { _ = tl.reg.Close() })
	tr := tl.containers[web1App].readers[0]
	t.Cleanup(tr.unlisten)
	tr.state = readerJoining
	tl.joins = 1
	go func() { tl.follows <- followAnswer{reader: tr, syncer: tr.syncer, unserved: errSkipped} }()
	out := make(chan TailFrame, 10)

	err := tl.end(t.Context(), out, refusal.New(refusal.CodeTooMany, "too many"))

	rf, ok := refusal.As(err)
	require.True(t, ok, "got %v", err)
	assert.Equal(t, refusal.CodeTooMany, rf.Code)
	close(out)
	var codes []refusal.Code
	for _, f := range framesIn(out) {
		if f.Notice != nil {
			codes = append(codes, f.Notice.Code)
		}
	}
	assert.Contains(t, codes, refusal.CodeStreamSkipped)
}

// A joiner's follow is answered 403, and the reader leaves the view and comes back
// before the loop takes the answer. The old answer excludes nothing, since the reader
// joins again, but its new follow meets the same 403 and excludes the instance.
func TestAJoinerRefusedThatComesBackBeforeItsAnswerIsTakenIsExcluded(t *testing.T) {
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
	tl.containers[web1App] = &instances{readers: []*tailReader{tr}}
	ctx, cancel := context.WithCancel(t.Context())
	defer func() { cancel(); tl.running.Wait(); tl.close() }()
	require.NoError(t, tl.readLive(ctx, tr))
	testutil.Wait(t, opened, "the joiner's GET")
	close(reply)

	tl.leave(tr)
	require.NoError(t, tl.readLive(ctx, tr))
	out := make(chan TailFrame, 10)
	for range 2 {
		require.NoError(t, tl.takeFollow(ctx, out, recvFollow(t, tl)))
	}
	require.Eventually(t, func() bool { return tr.following.State().Ended }, testutil.Timeout, time.Millisecond)
	excluded, err := tl.followEnded(ctx, out, tr)

	require.NoError(t, err)
	assert.True(t, excluded)
	assert.Equal(t, refusal.CodeDenied, tr.exclusion.Reason)
}

// A demand's 401 comes back to the loop, which takes the answer, and the tail ends
// unauthorized.
func TestALiveTailEndsWithAFatalAnswer(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, logstore.Oldest))
	tr := tl.containers[web1App].readers[0]
	d := logsync.Demand{}
	tr.demand = &d
	tl.demands = 1
	go func() { tl.answers <- demandAnswer{reader: tr, demand: &d, err: unauthorized()} }()

	err := tl.live(t.Context(), make(chan TailFrame, 10))

	assert.True(t, isUnauthorized(err), "got %v", err)
}

// An excluded reader's settle cannot read the newest line the file holds of it. Its
// turn fails with that error.
func TestAnExcludedReaderWhoseSettleCannotReadTheFileFailsItsTurn(t *testing.T) {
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

	err := tl.sendLeaving(t.Context(), make(chan TailFrame, 10), tr, true)

	assert.ErrorIs(t, err, context.Canceled)
}
