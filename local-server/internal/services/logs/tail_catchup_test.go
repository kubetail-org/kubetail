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
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// A tail from 10:00:00 catches up each container's lines up to its edge in time order,
// and stands each reader at its edge (case 8, G37).
func TestATailCatchesUpEachInstanceToItsEdgeInTimeOrder(t *testing.T) {
	t.Parallel()
	svc, _ := serviceOver(t, sharedMirror(t), twoWebs())
	tl := catchingUp(t, svc, webScope, 0)

	lines, notices := linesOf(caughtUp(t, tl))

	assert.Equal(t, []string{"0s a", "3s c", "5s b", "12s d"}, lines)
	assert.Empty(t, notices)
	web1 := tailReaderOf(t, tl, web1A)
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
	web1 := tailReaderOf(t, tl, web1A)
	assert.Equal(t, logline.StreamPos(tl.start.start, web1.r.st.instanceCursor(), logline.Newer), web1.r.at)
	// A line outside the window is owed to no one.
	assert.Nil(t, web1.r.unsaved)
}

// A reader owes its edge's line as catching up starts when it starts short of the edge,
// or on another line at the edge's place, which the log replaced after the caller was
// given it. On the edge's own line, past it, on a Seen line, or at an edge that is a
// moment, it owes none (G21, G37).
func TestAReaderOwesItsEdgesLineWhereItsStartDoesNotHoldIt(t *testing.T) {
	t.Parallel()
	b := logstore.Line{Pos: posAt(5 * time.Second), Message: "b"}
	lineEdge := logsync.Edge{At: b.Pos, Message: b.Message}
	momentEdge := logsync.Edge{At: posAt(5 * time.Second).Prev(), Moment: true}
	on := func(l logstore.Line) readerStart {
		return readerStart{at: l.Pos, from: new(logsync.PassedLineOf(l))}
	}
	for name, tc := range map[string]struct {
		edge  logsync.Edge
		start readerStart
		want  bool
	}{
		"short of it":                  {edge: lineEdge, start: readerStart{at: beforeLine(2)}, want: true},
		"on a line short of it":        {edge: lineEdge, start: on(web1Line(2)), want: true},
		"on another line at its place": {edge: lineEdge, start: on(logstore.Line{Pos: b.Pos, Message: "a"}), want: true},
		"on its line":                  {edge: lineEdge, start: on(b)},
		"on a Seen line at its place":  {edge: lineEdge, start: readerStart{at: b.Pos, from: &logsync.PassedLine{Pos: b.Pos}}},
		"past it":                      {edge: lineEdge, start: readerStart{at: beforeLine(6)}},
		"at a moment":                  {edge: momentEdge, start: readerStart{at: beforeLine(2)}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tr := &tailReader{r: &reader{}, edge: &tc.edge}

			assert.Equal(t, tc.want, tr.owesEdge(tc.start))
		})
	}
}

// A read cut at a line the grep rejects, the edge's own, settles the edge: the next page
// reads nothing, and the reader owes nothing though it gave no line at the edge (G21,
// G37).
func TestAReadCutAtARejectedEdgeLineSettlesIt(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", logstest.Stamped(time.Second, "keep"), logstest.Stamped(5*time.Second, "drop"))
	svc, f := serviceOver(t, sharedMirror(t), s)
	keep := logstore.Line{Pos: posAt(time.Second), Message: "keep"}
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: []logstore.Line{keep}, AtBeginning: true})
	scope := web1Scope
	scope.Grep = "keep"
	tl := catchingUp(t, svc, scope, 0)
	web1 := tailReaderOf(t, tl, web1A)
	file := fileOf(t, svc, f)
	edge := web1.edge.At
	svc.covering = func(r int64, c coverer) coverer {
		if r != web1.r.row {
			return c
		}
		return coverFunc{h: c.(*logsync.Handle), cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
			_, err := file.Write(ctx, []logstore.Fill{{Stream: r, Prev: &keep.Pos, Lines: []logstore.Line{{Pos: edge, Message: "drop"}}}})
			return logsync.Outcome{Ending: logsync.Cut, Edge: &edge}, err
		}}
	}

	lines, notices := linesOf(caughtUp(t, tl))

	assert.Equal(t, []string{"1s keep"}, lines)
	assert.Empty(t, notices)
	assert.Nil(t, web1.r.unsaved)
	assert.NotNil(t, web1.edge)
}

// A tail from a cursor on a line the log replaced at its edge's place since reads no
// line there, and leaves its edge owing the probed line, so the drain or the next line
// reports the stretch (G21, G37).
func TestATailFromACursorOnAReplacedEdgeLineOwesIt(t *testing.T) {
	t.Parallel()
	svc, _ := serviceOver(t, sharedMirror(t), twoWebs())
	tl := catchingUp(t, svc, web1Scope, 0)
	web1 := tailReaderOf(t, tl, web1A)
	st := web1.r.st
	replaced := logstore.Line{Pos: web1.edge.At, Message: "rotated away"}
	tl.start.positions = map[InstanceKey]position{keyOf(st): {Cursor: st.instanceCursor().At(replaced.Pos), sum: logsync.PassedLineOf(replaced).Sum, hasSum: true}}

	lines, _ := linesOf(caughtUp(t, tl))

	assert.Empty(t, lines)
	assert.Nil(t, web1.edge)
	require.NotNil(t, web1.r.unsaved)
	assert.Equal(t, unsavedEdge{line: logsync.PassedLineOf(logstore.Line{Pos: replaced.Pos, Message: "b"}), after: replaced.Pos, onLine: true}, *web1.r.unsaved)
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
	web1 := tailReaderOf(t, tl, web1A)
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
	web1 := tailReaderOf(t, tl, web1A)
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
	web1 := tailReaderOf(t, tl, web1A)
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
	assert.Equal(t, readerExcluded, tailReaderOf(t, tl, web1A).state)
	require.Len(t, tl.excluded, 1)
	assert.Equal(t, refusal.CodeReadFailed, tl.excluded[0].Reason)
	assert.Equal(t, tl.excluded[0], tailReaderOf(t, tl, web1A).exclusion)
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
	assert.Equal(t, readerExcluded, tailReaderOf(t, tl, web1A).state)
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
	web1 := tailReaderOf(t, tl, web1A)
	assert.Equal(t, logstore.Pos{TS: at(10 * time.Second).UnixNano()}, web1.r.at)
	assert.Equal(t, &logline.Gap{After: at(0), Before: at(10 * time.Second)}, web1.r.hole)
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
	web1 := tailReaderOf(t, tl, web1A)
	require.Nil(t, web1.edge)
	s.Add("prod/web-1/app", logstest.Stamped(5*time.Second, "c"))
	web1.r.budget = &walkBudget{}
	web1.r.budget.left.Store(svc.set.walkBudget)

	res, err := web1.r.next(t.Context(), MaxPageSize)

	require.NoError(t, err)
	assert.Equal(t, []string{"c"}, messagesOf(res.records))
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
	assert.Equal(t, logstore.Pos{TS: at(3 * time.Second).UnixNano()}, tailReaderOf(t, tl, web2A).r.at)
	assert.Equal(t, logstore.Oldest, tailReaderOf(t, tl, web1A).r.at)
}

// A reader that stops at a follow's live end, short of its edge, is caught up on one
// read: it has no edge, and stands where the follow's saved lines end, so the live part
// sends what the follow saves later. It still owes a hole it crossed (G21, G37).
func TestAReaderAtAFollowsLiveEndIsCaughtUp(t *testing.T) {
	t.Parallel()
	line := func(n int, message string) logstore.Line {
		return logstore.Line{TS: at(time.Duration(n) * time.Second).UnixNano(), Message: message}
	}
	for name, tc := range map[string]struct {
		fills []logstore.Fill
		lines []string
		last  *logstore.Line
		hole  *logline.Gap
	}{
		"nothing saved": {lines: []string{"3s keep c", "12s keep d"}},
		"a line saved": {
			fills: []logstore.Fill{{Lines: []logstore.Line{line(0, "keep a")}, AtBeginning: true}},
			lines: []string{"0s keep a", "3s keep c", "12s keep d"},
			last:  new(line(0, "keep a")),
		},
		"a hole before a line the grep rejects": {
			fills: []logstore.Fill{{Lines: []logstore.Line{line(0, "keep a")}, AtBeginning: true}, {Lines: []logstore.Line{line(4, "drop")}, AtBeginning: true}},
			lines: []string{"0s keep a", "3s keep c", "12s keep d"},
			last:  new(line(4, "drop")),
			hole:  &logline.Gap{After: at(0), Before: at(4 * time.Second)},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add("prod/web-1/app", logstest.Stamped(5*time.Second, "keep b"))
			s.Add("prod/web-2/app", logstest.Stamped(3*time.Second, "keep c"), logstest.Stamped(12*time.Second, "keep d"))
			svc, f := serviceOver(t, sharedMirror(t), s)
			if tc.fills != nil {
				seed(t, svc, f, rowOf("web-1", "app"), tc.fills...)
			}
			scope := webScope
			scope.Grep = "keep"
			tl := catchingUp(t, svc, scope, 0)
			web1 := tailReaderOf(t, tl, web1A)
			require.NotNil(t, web1.edge)
			at, from := tl.start.startOf(web1.r.st).at, (*logsync.PassedLine)(nil)
			if tc.last != nil {
				at, from = tc.last.Pos, new(logsync.PassedLineOf(*tc.last))
			}
			demands := 0
			svc.covering = answersOf(web1.r.row, logsync.Live, &demands)

			lines, notices := linesOf(caughtUp(t, tl))

			assert.Equal(t, tc.lines, lines)
			assert.Empty(t, notices)
			assert.Equal(t, 1, demands)
			assert.Equal(t, readerReading, web1.state)
			assert.Nil(t, web1.edge)
			assert.Equal(t, at, web1.r.at)
			assert.Equal(t, from, web1.r.from)
			assert.Equal(t, tc.hole, web1.r.hole)
			assert.Equal(t, logstore.Pos{TS: line(12, "").TS}, tailReaderOf(t, tl, web2A).r.at)
		})
	}
}

// answersOf ends each demand of row's readers as ending, with nothing saved, and counts
// them in demands. Other rows' demands go on to their syncers.
func answersOf(row int64, ending logsync.Ending, demands *int) func(int64, coverer) coverer {
	return func(r int64, c coverer) coverer {
		if r != row {
			return c
		}
		return coverFunc{h: c.(*logsync.Handle), cover: func(context.Context, logsync.Demand) (logsync.Outcome, error) {
			*demands++
			return logsync.Outcome{Ending: ending}, nil
		}}
	}
}

// shortOfEdge is a tail of web-1 and web-2 that has caught up, with web-1's reader gone
// live short of its edge, at 5s: each of its demands ended as ending, and the file holds
// its first line alone, where saved.
func shortOfEdge(t *testing.T, f *fakeService, ending logsync.Ending, saved bool) *tail {
	t.Helper()
	svc, _ := serviceOver(t, f, twoWebs())
	want := []string{"3s c", "12s d"}
	if saved {
		seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: []logstore.Line{{Pos: posAt(0), Message: "a"}}, AtBeginning: true})
		want = append([]string{"0s a"}, want...)
	}
	tl := catchingUp(t, svc, web1Web2, 0)
	svc.covering = answersOf(tailReaderOf(t, tl, web1A).r.row, ending, new(int))
	lines, notices := linesOf(caughtUp(t, tl))
	require.Equal(t, want, lines)
	require.Empty(t, notices)
	return tl
}

// A reader goes live short of its edge, and its pod is deleted before the rest is
// saved. A notice names the stretch up to the edge (G21, G39).
func TestADeletedPodNamesTheLinesUpToAnEdgeItsFollowNeverSaved(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		ending logsync.Ending
		saved  bool
		left   bool
	}{
		"at a follow's live end":            {ending: logsync.Live, saved: true},
		"served by no request":              {ending: logsync.Replaced},
		"out of the view before it is gone": {ending: logsync.Live, saved: true, left: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := webMirror(t)
			tl := shortOfEdge(t, f, tc.ending, tc.saved)
			web1 := tailReaderOf(t, tl, web1A)
			if tc.left {
				tl.leave(web1)
			}
			f.store.Delete(t, webObjects()[2])

			frames := reconciled(t, tl)

			require.Len(t, frames, 1)
			hole := holeOver(at(0).UnixNano(), at(5*time.Second).UnixNano())
			assert.Equal(t, new(holeNotice(web1.r.st.lineKey(), *hole)), frames[0].Notice)
		})
	}
}

// A reader that went live short of its edge sends the lines up to it once they are
// saved. Its pod is then deleted, and no notice names a hole (G21).
func TestADeletedPodNamesNoHoleOnceTheLinesUpToItsEdgeAreSent(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	tl := shortOfEdge(t, f, logsync.Live, true)
	web1 := tailReaderOf(t, tl, web1A)
	next := logstore.Fill{Stream: web1.r.row, Lines: []logstore.Line{{Pos: posAt(5 * time.Second), Message: "b"}}, Prev: new(web1.r.at)}
	_, err := tl.reg.File().(*logstore.Store).Write(t.Context(), []logstore.Fill{next})
	require.NoError(t, err)
	out := make(chan TailFrame, 10)
	require.NoError(t, tl.takeTurn(t.Context(), out, web1))
	require.Len(t, out, 1)
	assert.Equal(t, "b", (<-out).Record.Message)
	f.store.Delete(t, webObjects()[2])

	assert.Empty(t, reconciled(t, tl))
}

// A reader that went live short of its edge is excluded. Its stream-excluded notice goes
// alone: it reports the lines up to the edge (G40).
func TestAnExclusionShortOfAnEdgeNamesNoHole(t *testing.T) {
	t.Parallel()
	tl := shortOfEdge(t, webMirror(t), logsync.Live, true)
	out := make(chan TailFrame, 10)
	e := exclusionOf(webStream)

	require.NoError(t, tl.exclude(t.Context(), out, tailReaderOf(t, tl, web1A), e))

	require.Len(t, out, 1)
	assert.Equal(t, new(excludedNotice(e)), (<-out).Notice)
}

// A page another instance's lines fill leaves out a line the follow has saved. Its
// reader, at the follow's live end, is not caught up yet: the next page sends the line,
// once and in time order (G37).
func TestALineAFollowSavedPastAPagesCutIsStillCaughtUp(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", logstest.Stamped(10*time.Second, "a"), logstest.Stamped(20*time.Second, "b"))
	for i := range MaxPageSize + 1 {
		s.Add("prod/web-2/app", logstest.Stamped(time.Second+time.Duration(i)*time.Millisecond, "c"))
	}
	svc, f := serviceOver(t, sharedMirror(t), s)
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: []logstore.Line{{TS: at(10 * time.Second).UnixNano(), Message: "a"}}, AtBeginning: true})
	tl := catchingUp(t, svc, webScope, 0)
	web1 := tailReaderOf(t, tl, web1A)
	demands := 0
	svc.covering = answersOf(web1.r.row, logsync.Live, &demands)

	lines, _ := linesOf(caughtUp(t, tl))

	require.Len(t, lines, MaxPageSize+2)
	assert.Equal(t, "10s a", lines[len(lines)-1])
	assert.NotContains(t, lines[:len(lines)-1], "10s a")
	assert.Equal(t, 2, demands)
	assert.Nil(t, web1.edge)
	assert.Equal(t, logstore.Pos{TS: at(10 * time.Second).UnixNano()}, web1.r.at)
}

// A reader whose catch-up read reaches its edge without the line the probe found there,
// rotated away since, owes the stretch up to the edge. Another line at the edge's place
// carries it, and the reader stands there. A read that proved the place empty leaves the
// edge, so the next line carries the stretch, or a notice names it. One that read the
// edge's line stands at it owing nothing (G21, G37).
func TestAReaderThatReachesItsEdgeWithoutItsLineOwesTheStretch(t *testing.T) {
	t.Parallel()
	edgeAt := logstore.Pos{TS: at(20 * time.Second).UnixNano()}
	for name, tc := range map[string]struct {
		saves  []logstore.Line
		proves bool
		leaves bool
		want   []logline.Record
	}{
		"its line":             {saves: []logstore.Line{{Pos: edgeAt, Message: "b"}}, want: []logline.Record{withHole(line("web-1", "app", 10*time.Second, "a"), nil), withHole(line("web-1", "app", 20*time.Second, "b"), nil)}},
		"another line there":   {saves: []logstore.Line{{Pos: edgeAt, Message: "x"}}, want: []logline.Record{withHole(line("web-1", "app", 10*time.Second, "a"), nil), withHole(line("web-1", "app", 20*time.Second, "x"), gapOf(10*time.Second, 20*time.Second))}},
		"a range proved empty": {proves: true, leaves: true, want: []logline.Record{withHole(line("web-1", "app", 10*time.Second, "a"), nil)}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add("prod/web-1/app", logstest.Stamped(10*time.Second, "a"), logstest.Stamped(20*time.Second, "b"))
			svc, f := serviceOver(t, sharedMirror(t), s)
			a := logstore.Line{Pos: posAt(10 * time.Second), Message: "a"}
			seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: []logstore.Line{a}, AtBeginning: true})
			tl := catchingUp(t, svc, webScope, 0)
			web1 := tailReaderOf(t, tl, web1A)
			file := fileOf(t, svc, f)
			svc.covering = func(r int64, c coverer) coverer {
				if r != web1.r.row {
					return c
				}
				return coverFunc{h: c.(*logsync.Handle), cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
					if tc.proves {
						return logsync.Outcome{Ending: logsync.Covered, Proved: []logsync.Proved{{From: d.At.Next(), To: *d.Far}}}, nil
					}
					_, err := file.Write(ctx, []logstore.Fill{{Stream: r, Prev: &a.Pos, Lines: tc.saves}})
					return logsync.Outcome{Ending: logsync.Covered}, err
				}}
			}

			frames := caughtUp(t, tl)

			var got []logline.Record
			for _, rec := range recordsOfFrames(frames) {
				if rec.Stream.PodName == "web-1" {
					rec.Place = logline.Place{}
					got = append(got, rec)
				}
			}
			assert.Equal(t, tc.want, got)
			if !tc.leaves {
				assert.NotNil(t, web1.edge)
				assert.Nil(t, web1.r.unsaved)
				return
			}
			assert.Nil(t, web1.edge)
			require.NotNil(t, web1.r.unsaved)
			assert.Equal(t, unsavedEdge{line: logsync.PassedLineOf(logstore.Line{Pos: edgeAt, Message: "b"}), after: a.Pos, onLine: true}, *web1.r.unsaved)
		})
	}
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
			web1 := tailReaderOf(t, tl, web1A)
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

// web-1 restarted: A finished at 10:00:05 and B runs. A tail from now, or from after
// A finished, asks for no log of A, and reads no line of it. One from before reads
// both (case 9, G36).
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
				assert.Equal(t, readerSkipped, tailReaderOf(t, tl, web1A).state)
				assert.Equal(t, readerReading, tailReaderOf(t, tl, web1B).state)
				return
			}
			assert.NotEmpty(t, s.RequestsOf(key+"/previous"))
			assert.True(t, records[0].Stream.Previous)
		})
	}
}

// A's log is gone from the node, a 400 its probe finds. The tail names A's log once,
// before any line, sends what the file holds of A, then B's lines, and excludes
// nothing. It asks for A's log no more, though the file holds it with a gap (case 10,
// G22).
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
			a := tailReaderOf(t, tl, web1A)
			assert.Equal(t, readerReading, a.state)
			assert.NotNil(t, a.r.unserved)
		})
	}
}

// A's log is gone from the node, and the file holds more of it than a page. The tail
// names A's log once, however many pages catch it up (G22).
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
// The page names A's log before its lines, and sends what the file holds of A
// (G22).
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
	a := tailReaderOf(t, tl, web1A)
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

// A reader whose previous log the cluster no longer serves follows nothing, and
// leaves and joins the view again with no follow (G22).
func TestAnUnservedReaderFollowsNothing(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", stampedLines(8, 9)...)
	tl := unservedWeb1(t, s, logstore.Fill{Lines: secondLines(3, 4), AtBeginning: true})
	probedAndCaughtUp(t, tl)
	require.NoError(t, tl.startFollows(t.Context()))
	a := tailReaderOf(t, tl, web1A)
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
// notice (G40).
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

// A's probe works, and the read that catches it up fails. The caller's Seen line of B is
// past A's finish, and proves nothing of A: the tail names A, from a moment, and from
// the Follow of a page that passed B's line while A's follow had lines to save (G15,
// G40).
func TestCatchingUpNamesAPreviousInstanceTheCallersSeenLineIsPast(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	for _, fromFollow := range []bool{false, true} {
		t.Run(fmt.Sprintf("from a follow %t", fromFollow), func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add(key, stampedLines(3, 4)...)
			s.Restart(key, stampedLines(7, 8)...)
			f := webMirror(t)
			f.store.Apply(t, restartedWeb1())
			svc, _ := serviceOver(t, f, s)
			req := TailRequest{Scope: web1Scope, Since: timeAt(0), Seen: []string{seenLineOfB(7)}}
			if fromFollow {
				rows, err := fileOf(t, svc, f).PutStreams(t.Context(), []logstore.Stream{rowOf("web-1", "app")})
				require.NoError(t, err)
				svc.covering = answersOf(rows[0], logsync.Live, new(int))
				page, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: web1Scope, PageFrom: PageFromFirst})
				require.NoError(t, err)
				require.Equal(t, []int{7, 8}, secondsOf(page.Records))
				svc.covering = nil
				s.Add(key, stampedLines(9)...)
				req = TailRequest{Cursor: page.Page.Follow, Seen: []string{seenLineOfB(8)}}
			}
			tl, err := openTail(t.Context(), t, svc, req)
			require.NoError(t, err)
			a := tailReaderOf(t, tl, web1A)
			require.NotNil(t, a.edge)
			svc.covering = func(r int64, c coverer) coverer {
				if r != a.r.row {
					return c
				}
				return coverFunc{h: c.(*logsync.Handle), cover: func(context.Context, logsync.Demand) (logsync.Outcome, error) {
					return logsync.Outcome{Ending: logsync.Failed, Cause: &kubelet.StatusError{Code: http.StatusServiceUnavailable, Message: "no"}}, nil
				}}
			}

			frames := caughtUp(t, tl)

			_, notices := linesOf(frames)
			assert.Equal(t, []refusal.Code{refusal.CodeStreamExcluded}, notices)
			assert.Equal(t, readerExcluded, a.state)
			b := []int{8}
			if fromFollow {
				b = []int{9}
			}
			assert.Equal(t, b, secondsOf(recordsOfFrames(frames)))
		})
	}
}

// Another tail's follow of A is short of A's edge, and the caller's Seen line of B is
// past A's finish. Catching up sends the line the follow saved of A before B's, and A
// reads on live from its place (G15, G37).
func TestCatchingUpSendsWhatAFollowSavedOfAnInstanceTheCallersSeenLineIsPast(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	s := newLogServer()
	s.Add(key, stampedLines(3, 4)...)
	s.Restart(key, stampedLines(7, 8)...)
	f := webMirror(t)
	f.store.Apply(t, restartedWeb1())
	svc, _ := serviceOver(t, f, s)
	tl, err := openTail(t.Context(), t, svc, TailRequest{Scope: web1Scope, Since: timeAt(0), Seen: []string{seenLineOfB(7)}})
	require.NoError(t, err)
	a := tailReaderOf(t, tl, web1A)
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: secondLines(3), AtBeginning: true})
	svc.covering = answersOf(a.r.row, logsync.Live, new(int))

	frames := caughtUp(t, tl)

	_, notices := linesOf(frames)
	assert.Empty(t, notices)
	assert.Equal(t, []int{3, 8}, secondsOf(recordsOfFrames(frames)))
	assert.Nil(t, a.edge)
	assert.Equal(t, readerReading, a.state)
	assert.Equal(t, posAt(3*time.Second), a.r.at)
}

// seenLineOfB is a Seen entry of B's line at second past 10:00.
func seenLineOfB(second int) string {
	return logline.Encode(logline.Cursor{Namespace: "prod", PodName: "web-1", ContainerName: "app", ContainerID: web1B.ContainerID, Timestamp: at(time.Duration(second) * time.Second)})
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
	a := tailReaderOf(t, tl, web1A)
	assert.Nil(t, a.edge)
	assert.Equal(t, readerReading, a.state)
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
			tr := tailReaderOf(t, tl, web1A)
			tr.owed = owed

			tl.stand(pageCursor{dir: logline.Newer}, []stream{st}, caughtUp)

			assert.Equal(t, owed, tr.r.hole)
		})
	}
}

// A reader that a failed page leaves owing its edge's line owes the stretch up to it
// from where it stands, as one at a follow's live end does, so the tail's drain attaches
// or names it. So does one short of an edge that is a moment, which catching up does not
// settle: any place before the moment's end. One caught up, at its edge, or whose pages
// settled its line though its cursor is short of the edge, owes none (G21, G37).
func TestAReaderCatchingUpLeavesShortOfItsEdgeOwesTheStretch(t *testing.T) {
	t.Parallel()
	edgeLine := web1Line(5)
	edge := logsync.Edge{At: edgeLine.Pos, Message: edgeLine.Message}
	st := web1Stream()
	atLine := func(l logstore.Line) map[InstanceKey]position {
		return map[InstanceKey]position{keyOf(st): {Cursor: st.instanceCursor().At(l.Pos), sum: logsync.PassedLineOf(l).Sum, hasSum: true}}
	}
	moment := logsync.Edge{At: logstore.Pos{TS: at(5 * time.Second).UnixNano()}.Prev(), Moment: true}
	momentStart := logline.Bound{At: logline.MomentAt(at(5 * time.Second)), Inclusive: true}
	for name, tc := range map[string]struct {
		edge      *logsync.Edge
		start     logline.Bound
		positions map[InstanceKey]position
		owes      bool
		caughtUp  bool
		want      *unsavedEdge
	}{
		"at a moment's start":           {edge: &moment, start: momentStart, want: &unsavedEdge{line: logsync.PassedLine{Pos: moment.At.Next()}, after: logstore.Pos{TS: at(5 * time.Second).UnixNano(), Ord: -1}}},
		"inside a moment":               {edge: &moment, positions: atLine(web1Line(5)), want: &unsavedEdge{line: logsync.PassedLine{Pos: moment.At.Next()}, after: web1Line(5).Pos, onLine: true}},
		"short of it, owing its line":   {positions: atLine(web1Line(2)), owes: true, want: &unsavedEdge{line: logsync.PassedLineOf(edgeLine), after: web1Line(2).Pos, onLine: true}},
		"short of it, its line settled": {positions: atLine(web1Line(2))},
		"at it":                         {positions: atLine(edgeLine)},
		"caught up":                     {positions: atLine(web1Line(2)), caughtUp: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tl := liveTailOf(&reader{st: st})
			tl.req.Since = timeAt(0)
			tr := tailReaderOf(t, tl, web1A)
			tr.edge = &edge
			if tc.edge != nil {
				tr.edge = tc.edge
			}
			if tc.owes {
				tr.r.unsaved = &unsavedEdge{line: tr.edgeLine()}
			}

			tl.stand(pageCursor{dir: logline.Newer, start: tc.start, positions: tc.positions}, []stream{st}, tc.caughtUp)

			assert.Equal(t, tc.want, tr.r.unsaved)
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
	tr := tailReaderOf(t, tl, web1A)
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
	web1 := tailReaderOf(t, tl, web1A)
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
	web1 := tailReaderOf(t, tl, web1A)
	assert.Equal(t, readerReading, web1.state)
	assert.Nil(t, web1.edge)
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
	web1 := tailReaderOf(t, tl, web1A)
	assert.Equal(t, readerReading, web1.state)
	assert.Nil(t, web1.edge)
}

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
	web1 := tailReaderOf(t, tl, web1A)
	assert.Equal(t, readerReading, web1.state)
	assert.Nil(t, web1.edge)
}
