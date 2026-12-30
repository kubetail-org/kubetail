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
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amorey/gobus/conflate"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// A tail that reaches code not built yet is an error that names the step, and the
// process goes on. It gives back its claim.
func TestATailThatReachesUnbuiltCodeIsAnError(t *testing.T) {
	t.Parallel()
	svc, f := serviceOver(t, sharedMirror(t), newLogServer())

	resp, err := svc.TailFromCursor(t.Context(), "7", TailRequest{Scope: webScope})
	require.NoError(t, err)
	for range resp.Frames.Frames {
	}

	assert.EqualError(t, resp.Frames.Err(), "logs: not implemented: step 13")
	assert.Equal(t, int32(1), f.lease.released.Load())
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
		positions: map[instanceKey]position{keyOf(webStream): {Cursor: lineAt(webStream.key, 30*time.Second, 0)}},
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
		want map[instanceKey]logline.Cursor
	}{
		{
			name: "an older line than the start",
			req:  TailRequest{Scope: webScope, Since: timeAt(time.Minute)},
			seen: []logline.Cursor{lineAt(webStream.key, 10*time.Second, 0)},
			want: map[instanceKey]logline.Cursor{keyOf(webStream): lineAt(webStream.key, 10*time.Second, 0)},
		},
		{
			name: "an older line than the cursor's position",
			req:  TailRequest{Cursor: new(follow.encode())},
			seen: []logline.Cursor{lineAt(webStream.key, 10*time.Second, 0), lineAt(web2Stream.key, 5*time.Second, 1)},
			want: map[instanceKey]logline.Cursor{keyOf(webStream): lineAt(webStream.key, 30*time.Second, 0), keyOf(web2Stream): lineAt(web2Stream.key, 5*time.Second, 1)},
		},
		{
			name: "a newer line beside a counted after",
			req:  TailRequest{Cursor: new(countedAfter.encode())},
			seen: []logline.Cursor{lineAt(webStream.key, 30*time.Second, 1)},
			want: map[instanceKey]logline.Cursor{keyOf(webStream): lineAt(webStream.key, 30*time.Second, 1)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, line := range tc.seen {
				tc.req.Seen = append(tc.req.Seen, logline.Encode(line))
			}

			_, c, _, err := tailStartCursor(tc.req, at(time.Hour))
			require.NoError(t, err)

			got := map[instanceKey]logline.Cursor{}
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
	assert.Equal(t, readerDone, tailReaderOf(t, tl, "web-1").state)
	require.Len(t, tl.excluded, 1)
	assert.Equal(t, refusal.CodeReadFailed, tl.excluded[0].Reason)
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
	assert.Equal(t, readerDone, tailReaderOf(t, tl, "web-1").state)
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

// takeFrame is the next frame of frames.
func takeFrame(t *testing.T, frames <-chan TailFrame) TailFrame {
	t.Helper()
	select {
	case f := <-frames:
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

			_, drop := tailOf(t, svc, TailRequest{Scope: tc.scope, Since: timeAt(0)})
			drop()

			mu.Lock()
			defer mu.Unlock()
			assert.Equal(t, tc.want, opened)
			testutil.Wait(t, f.podsDone, "the pods watch's end")
			assert.Equal(t, int32(1), f.lease.released.Load())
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

// A page that waits for a follow keeps the result of a reader whose tries are spent:
// the page read again asks that instance nothing, and excludes it once (G27, G40).
func TestAFailureIsKeptWhileCatchingUpWaitsForAFollow(t *testing.T) {
	t.Parallel()
	s := twoWebs()
	var web2Reads atomic.Int32
	// web-2's probe works, and every read after it fails.
	failing := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/web-2/") && r.URL.Query().Has("sinceTime") && web2Reads.Add(1) > 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		s.ServeHTTP(w, r)
	})
	svc, f := serviceOver(t, sharedMirror(t), failing)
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
	assert.Equal(t, readerDone, tailReaderOf(t, tl, "web-2").state)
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
			assert.Equal(t, readerDone, tr.state)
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
