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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// A window that cannot be read is refused with the code that says why (G1, G3, G34).
func TestAWindowThatCannotBeReadIsRefused(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		w    Window
		code refusal.Code
	}{
		{"since after until", Window{Since: timeAt(5 * time.Second), Until: timeAt(3 * time.Second)}, refusal.CodeInvalidRange},
		{"lines and a span", Window{Before: Padding{Lines: 1, Span: time.Second}}, refusal.CodeConflictingParameters},
		{"a negative count", Window{After: Padding{Lines: -1}}, refusal.CodeBadPadding},
		{"too many lines", Window{After: Padding{Lines: MaxPageSize + 1}}, refusal.CodeBadPadding},
		{"a negative span", Window{Before: Padding{Span: -time.Second}}, refusal.CodeBadPadding},
		{"too long a span", Window{Before: Padding{Span: MaxPaddingSpan + time.Second}}, refusal.CodeBadPadding},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, ok := refusal.As(checkWindow(tc.w))
			require.True(t, ok)
			assert.Equal(t, tc.code, r.Code)
		})
	}
	assert.NoError(t, checkWindow(Window{Since: timeAt(time.Second), Until: timeAt(time.Second)}), "one moment is a range")
	assert.NoError(t, checkWindow(Window{Before: Padding{Lines: MaxPageSize}, After: Padding{Span: MaxPaddingSpan}}))
}

// A window with no padding starts and ends at its bounds, each including its moment,
// and is open where they are.
func TestAWindowWithNoPaddingIsItsBounds(t *testing.T) {
	t.Parallel()
	w := resolvedWindow{Since: timeAt(3 * time.Second), Until: timeAt(5 * time.Second)}
	assert.Equal(t, logline.Bound{At: logline.MomentAt(at(3 * time.Second)), Inclusive: true}, w.start())
	assert.Equal(t, logline.Bound{At: logline.MomentAt(at(5 * time.Second)), Inclusive: true}, w.end())

	open := resolvedWindow{}
	assert.Equal(t, logline.Bound{}, open.start())
	assert.Equal(t, logline.Bound{}, open.end())
}

// A read going newer leaves the window's start behind it, one going older its end.
func TestTheEdgeBehindAReadIsWhereItStarts(t *testing.T) {
	t.Parallel()
	w := resolvedWindow{Since: timeAt(3 * time.Second), Until: timeAt(5 * time.Second)}
	assert.Equal(t, w.start(), w.edgeBehind(logline.Newer))
	assert.Equal(t, w.end(), w.edgeBehind(logline.Older))
}

// A bound no line can be stamped at is brought to the nearest moment one can, so its
// place in the file does not wrap. One a line can be stamped at, and an open one, stay.
func TestABoundOutsideALinesTimesIsBroughtInside(t *testing.T) {
	t.Parallel()
	early := time.Date(1500, 1, 1, 0, 0, 0, 0, time.UTC)
	late := time.Date(3000, 1, 1, 0, 0, 0, 0, time.UTC)
	assert.Equal(t, minBound, *clampBound(&early))
	assert.Equal(t, minBound, *clampBound(&time.Time{}), "the zero time is a bound, not an open one")
	assert.Equal(t, maxBound, *clampBound(&late))
	assert.Equal(t, at(0), *clampBound(timeAt(0)))
	assert.Nil(t, clampBound(nil))
	assert.NotSame(t, &minBound, clampBound(&early), "a caller's write to its bound is not a write to the package's")
	assert.NotSame(t, &maxBound, clampBound(&late))

	c, err := firstCursor(FetchRequest{PageFrom: PageFromFirst, Since: &early, Until: timeAt(0)}, at(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, minBound, *c.window.Since)
	assert.Less(t, c.startOf(webStream).at.TS, c.far().TS, "the page starts before its far bound")

	for _, since := range []time.Time{early, late} {
		until := since.Add(-time.Hour)
		_, err = firstCursor(FetchRequest{PageFrom: PageFromFirst, Since: &since, Until: &until}, at(time.Minute))
		r, ok := refusal.As(err)
		require.True(t, ok, "%v", err)
		assert.Equal(t, refusal.CodeInvalidRange, r.Code, "a range is checked as it was sent")
	}
}

// A span of padding widens its bound by that much time, each edge including its
// moment. An open Since has no padding before it, and with an open Until a span of
// After is measured from the first page's clock (G3, G4).
func TestASpanOfPaddingWidensItsBound(t *testing.T) {
	t.Parallel()
	moment := func(d time.Duration) logline.Bound {
		return logline.Bound{At: logline.MomentAt(at(d)), Inclusive: true}
	}
	for _, tc := range []struct {
		name       string
		w          Window
		start, end logline.Bound
	}{
		{"a minute before Since", Window{Since: timeAt(4 * time.Second), Before: Padding{Span: time.Minute}}, moment(4*time.Second - time.Minute), logline.Bound{}},
		{"seconds after Until", Window{Until: timeAt(5 * time.Second), After: Padding{Span: 7 * time.Second}}, logline.Bound{}, moment(12 * time.Second)},
		{"after an open Until, from the clock", Window{After: Padding{Span: time.Minute}}, logline.Bound{}, moment(10*time.Second + time.Minute)},
		{"no padding before an open Since", Window{Until: timeAt(5 * time.Second), Before: Padding{Span: time.Minute}}, logline.Bound{}, moment(5 * time.Second)},
		{"no count before an open Since", Window{Until: timeAt(5 * time.Second), Before: Padding{Lines: 3}}, logline.Bound{}, moment(5 * time.Second)},
		{"a span past the first moment a line can have", Window{Since: &minBound, Before: Padding{Span: time.Hour}}, logline.Bound{At: logline.MomentAt(minBound), Inclusive: true}, logline.Bound{}},
		{"a span past the last moment a line can have", Window{Until: &maxBound, After: Padding{Span: time.Hour}}, logline.Bound{}, logline.Bound{At: logline.MomentAt(maxBound), Inclusive: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := resolvedWindow{Window: tc.w, resolvedAt: at(10 * time.Second)}
			assert.Equal(t, tc.start, w.start())
			assert.Equal(t, tc.end, w.end())
		})
	}
}

// A counted padding's edge is the farthest line a read finds, which the window does not
// hold: the window is open on that side, and its other edge stays (G3).
func TestACountedPaddingLeavesItsEdgeOpen(t *testing.T) {
	t.Parallel()
	moment := func(d time.Duration) logline.Bound {
		return logline.Bound{At: logline.MomentAt(at(d)), Inclusive: true}
	}
	for _, tc := range []struct {
		name       string
		w          Window
		start, end logline.Bound
	}{
		{"a counted Before", Window{Since: timeAt(3 * time.Second), Until: timeAt(5 * time.Second), Before: Padding{Lines: 2}}, logline.Bound{}, moment(5 * time.Second)},
		{"a counted After", Window{Since: timeAt(3 * time.Second), Until: timeAt(5 * time.Second), After: Padding{Lines: 2}}, moment(3 * time.Second), logline.Bound{}},
		{"a counted After past an open Until", Window{Since: timeAt(3 * time.Second), After: Padding{Lines: 1}}, moment(3 * time.Second), logline.Bound{}},
		{"a count each side", Window{Since: timeAt(3 * time.Second), Until: timeAt(5 * time.Second), Before: Padding{Lines: 2}, After: Padding{Lines: 2}}, logline.Bound{}, logline.Bound{}},
		{"a count before and a span after", Window{Since: timeAt(3 * time.Second), Until: timeAt(5 * time.Second), Before: Padding{Lines: 2}, After: Padding{Span: time.Second}}, logline.Bound{}, moment(6 * time.Second)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := resolvedWindow{Window: tc.w, resolvedAt: at(10 * time.Second)}
			assert.Equal(t, tc.start, w.start())
			assert.Equal(t, tc.end, w.end())
			assert.Equal(t, tc.start, w.edge(logline.Older))
			assert.Equal(t, tc.end, w.edge(logline.Newer))
		})
	}
}

// A line can lie in a window between its edges, each including its moment, and at any
// distance past a counted padding's bound.
func TestALineCanLieBetweenTheWindowsEdges(t *testing.T) {
	t.Parallel()
	spans := Window{Since: timeAt(3 * time.Second), Until: timeAt(5 * time.Second), Before: Padding{Span: time.Second}, After: Padding{Span: time.Second}}
	counts := Window{Since: timeAt(3 * time.Second), Until: timeAt(5 * time.Second), Before: Padding{Lines: 2}, After: Padding{Lines: 2}}
	for _, tc := range []struct {
		name string
		w    Window
		ts   time.Duration
		want bool
	}{
		{"in the range", Window{Since: timeAt(3 * time.Second), Until: timeAt(5 * time.Second)}, 4 * time.Second, true},
		{"at Since", Window{Since: timeAt(3 * time.Second)}, 3 * time.Second, true},
		{"before Since", Window{Since: timeAt(3 * time.Second)}, 3*time.Second - time.Nanosecond, false},
		{"past Until", Window{Until: timeAt(5 * time.Second)}, 5*time.Second + time.Nanosecond, false},
		{"at the start of a span", spans, 2 * time.Second, true},
		{"before a span", spans, 2*time.Second - time.Nanosecond, false},
		{"at the end of a span", spans, 6 * time.Second, true},
		{"past a span", spans, 6*time.Second + time.Nanosecond, false},
		{"far before a counted Before", counts, -time.Hour, true},
		{"far past a counted After", counts, time.Hour, true},
		{"at the end of a span past the clock", Window{After: Padding{Span: time.Second}}, 11 * time.Second, true},
		{"past a span past the clock", Window{After: Padding{Span: time.Second}}, 11*time.Second + time.Nanosecond, false},
		{"anywhere in an open window", Window{}, time.Hour, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := resolvedWindow{Window: tc.w, resolvedAt: at(10 * time.Second)}
			assert.Equal(t, tc.want, w.reaches(at(tc.ts)))
		})
	}
}

// A line's place in the window is its timestamp against the bounds: each bound
// includes its moment, and with an open Until and After set, the range ends the
// nanosecond before the first page's clock (G1, G2).
func TestALineStandsOnOneSideOfTheWindow(t *testing.T) {
	t.Parallel()
	padded := Window{Since: timeAt(3 * time.Second), Until: timeAt(5 * time.Second), Before: Padding{Span: time.Second}, After: Padding{Span: time.Second}}
	openAfter := Window{Since: timeAt(3 * time.Second), After: Padding{Span: time.Minute}}
	for _, tc := range []struct {
		name string
		w    Window
		ts   time.Duration
		want side
	}{
		{"at Since", padded, 3 * time.Second, sideRange},
		{"at Until", padded, 5 * time.Second, sideRange},
		{"just before Since", padded, 3*time.Second - time.Nanosecond, sideBefore},
		{"just past Until", padded, 5*time.Second + time.Nanosecond, sideAfter},
		{"past the padding after", padded, time.Hour, sideAfter},
		{"at the clock past an open Until", openAfter, 10 * time.Second, sideAfter},
		{"just before the clock past an open Until", openAfter, 10*time.Second - time.Nanosecond, sideRange},
		{"before Since with an open Until", openAfter, 0, sideBefore},
		{"late past an open Until with no After", Window{Since: timeAt(3 * time.Second)}, time.Hour, sideRange},
		{"anywhere in an open window", Window{}, -time.Hour, sideRange},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := resolvedWindow{Window: tc.w, resolvedAt: at(10 * time.Second)}
			assert.Equal(t, tc.want, w.sideOf(at(tc.ts).UnixNano()))
		})
	}
}

// A window holds a line in its range or in a span of padding, each edge including its
// moment. A line past the range on a counted padding's side is not held: that edge is a
// line no page has found (G33).
func TestAWindowHoldsTheLinesInItsRangeAndItsSpans(t *testing.T) {
	t.Parallel()
	spans := Window{Since: timeAt(3 * time.Second), Until: timeAt(5 * time.Second), Before: Padding{Span: time.Second}, After: Padding{Span: time.Second}}
	counts := Window{Since: timeAt(3 * time.Second), Until: timeAt(5 * time.Second), Before: Padding{Lines: 2}, After: Padding{Lines: 2}}
	openAfter := Window{After: Padding{Span: time.Second}}
	for _, tc := range []struct {
		name string
		w    Window
		ts   time.Duration
		want bool
	}{
		{"in the range", counts, 4 * time.Second, true},
		{"at the start of a span", spans, 2 * time.Second, true},
		{"before a span", spans, 2*time.Second - time.Nanosecond, false},
		{"at the end of a span", spans, 6 * time.Second, true},
		{"past a span", spans, 6*time.Second + time.Nanosecond, false},
		{"before a counted Before", counts, 3*time.Second - time.Nanosecond, false},
		{"past a counted After", counts, 5*time.Second + time.Nanosecond, false},
		{"at the end of a span past the clock", openAfter, 11 * time.Second, true},
		{"past a span past the clock", openAfter, 11*time.Second + time.Nanosecond, false},
		{"anywhere in an open window", Window{}, time.Hour, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := resolvedWindow{Window: tc.w, resolvedAt: at(10 * time.Second)}
			assert.Equal(t, tc.want, w.holds(at(tc.ts)))
		})
	}
}

// With an open Until and After set, a Since at or past the first page's clock moves to
// the clock: the range is empty, every line from the clock on is padding, and Before
// counts back from it (G2).
func TestASincePastTheClockMovesToIt(t *testing.T) {
	t.Parallel()
	now := at(10 * time.Second)
	for _, since := range []time.Duration{10 * time.Second, 12 * time.Second} {
		w := resolveWindow(Window{Since: timeAt(since), Before: Padding{Span: time.Second}, After: Padding{Span: time.Minute}}, now)
		assert.Equal(t, now, *w.Since, since)
		assert.False(t, sincePastClock(w.Window, now), "a cursor of the window decodes (G2)")
		assert.Equal(t, logline.Bound{At: logline.MomentAt(at(9 * time.Second)), Inclusive: true}, w.start(), since)
		assert.Equal(t, sideBefore, w.sideOf(now.UnixNano()-1), since)
		assert.Equal(t, sideAfter, w.sideOf(now.UnixNano()), since)
	}

	for _, w := range []Window{
		{Since: timeAt(9 * time.Second), After: Padding{Span: time.Minute}},
		{Since: timeAt(12 * time.Second)},
		{Since: timeAt(12 * time.Second), Until: timeAt(time.Minute), After: Padding{Span: time.Minute}},
	} {
		assert.Equal(t, *w.Since, *resolveWindow(w, now).Since, "a Since before the clock, or with no After past an open Until, stays")
		assert.False(t, sincePastClock(w, now))
	}
}

// A counted padding lies past the range's bound, which a first page reads both ways
// from: the edge behind a page with a count behind it is the bound. An open Since has
// no padding before it, and with an open Until the range ends before the first page's
// clock (G2, G3, G4).
func TestACountedPaddingLiesPastTheRangesBound(t *testing.T) {
	t.Parallel()
	moment := func(d time.Duration) logline.Bound {
		return logline.Bound{At: logline.MomentAt(at(d)), Inclusive: true}
	}
	clock := logline.Bound{At: logline.MomentAt(at(10 * time.Second))}
	for _, tc := range []struct {
		name          string
		w             Window
		before, after int
		newer, older  logline.Bound
	}{
		{"both counted", Window{Since: timeAt(3 * time.Second), Until: timeAt(5 * time.Second), Before: Padding{Lines: 2}, After: Padding{Lines: 4}}, 2, 4, moment(3 * time.Second), moment(5 * time.Second)},
		{"no count before an open Since", Window{Until: timeAt(5 * time.Second), Before: Padding{Lines: 2}}, 0, 0, logline.Bound{}, moment(5 * time.Second)},
		{"a count after an open Until", Window{Since: timeAt(3 * time.Second), After: Padding{Lines: 1}}, 0, 1, moment(3 * time.Second), clock},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := resolvedWindow{Window: tc.w, resolvedAt: at(10 * time.Second)}
			assert.Equal(t, tc.before, w.counted(logline.Older))
			assert.Equal(t, tc.after, w.counted(logline.Newer))
			if tc.before != 0 {
				assert.Equal(t, tc.newer, w.edgeBehind(logline.Newer))
			}
			if tc.after != 0 {
				assert.Equal(t, tc.older, w.edgeBehind(logline.Older))
			}
			assert.Equal(t, tc.newer, w.rangeEdge(logline.Older))
			assert.Equal(t, tc.older, w.rangeEdge(logline.Newer))
		})
	}
	assert.Equal(t, logline.Bound{}, resolvedWindow{}.rangeEdge(logline.Newer), "an open window has no bound")
}

// A page toward a counted padding that owes lines reads with no far bound going older,
// and going newer up to the first page's clock, or Until past it: past it a counted
// After fills by polls. Once the padding owes none, the far bound is the range's
// (G3, G5).
func TestAPageTowardACountedPaddingIsBoundByItsCount(t *testing.T) {
	t.Parallel()
	w := resolvedWindow{Since: timeAt(3 * time.Second), Until: timeAt(5 * time.Second), Before: Padding{Lines: 2}, After: Padding{Lines: 2}, resolvedAt: at(10 * time.Second)}
	far := func(d time.Duration, dir logline.Direction) *logstore.Pos {
		return new(logline.StreamPos(logline.Bound{At: logline.MomentAt(at(d)), Inclusive: true}, logline.Cursor{}, dir.Back()))
	}

	newer := pageCursor{window: w, dir: logline.Newer}
	assert.Equal(t, far(10*time.Second, logline.Newer), newer.far())
	newer.passedAfter = 2
	assert.Equal(t, far(5*time.Second, logline.Newer), newer.far())
	late := newer
	late.window.Until, late.passedAfter = timeAt(time.Minute), 1
	assert.Equal(t, far(time.Minute, logline.Newer), late.far(), "an Until past the clock")

	older := pageCursor{window: w, dir: logline.Older, passedBefore: 1}
	assert.Nil(t, older.far())
	older.passedBefore = 2
	assert.Equal(t, far(3*time.Second, logline.Older), older.far())
}

// A page ends after the last line its counted padding ahead owes, which ends the window
// (G3).
func TestAPageEndsAtTheLastLineItsCountOwes(t *testing.T) {
	t.Parallel()
	c := pageCursor{window: resolvedWindow{Window: Window{Until: timeAt(time.Second), After: Padding{Lines: 2}}}, dir: logline.Newer}
	assert.Equal(t, []int{0, 1, 2, 3}, secondsOf(c.cutAtCount(webLines(0, 1, 2, 3, 4))))
	assert.Equal(t, []int{0, 1, 2}, secondsOf(c.cutAtCount(webLines(0, 1, 2))), "short of the count")
	c.passedAfter = 2
	assert.Equal(t, []int{0, 1}, secondsOf(c.cutAtCount(webLines(0, 1))), "a count owing none was cut at the range's bound")

	ahead, behind := c.window.paddingIn(logline.Older, webLines(0, 1, 2, 3))
	assert.Equal(t, []int{0, 2}, []int{ahead, behind}, "going older the After is behind")
}
