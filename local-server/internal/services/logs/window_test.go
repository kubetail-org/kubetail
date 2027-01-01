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
		{"a count of lines", Window{After: Padding{Lines: 1}}, refusal.CodeBadPadding},
		{"a count and a span", Window{Before: Padding{Lines: 1, Span: time.Second}}, refusal.CodeBadPadding},
		{"a negative count", Window{After: Padding{Lines: -1}}, refusal.CodeBadPadding},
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
	assert.NoError(t, checkWindow(Window{Before: Padding{Span: MaxPaddingSpan}, After: Padding{Span: MaxPaddingSpan}}))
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

// A read going newer moves toward the window's end, one going older toward its start.
func TestAReadMovesTowardTheEdgeItsWay(t *testing.T) {
	t.Parallel()
	w := resolvedWindow{Since: timeAt(3 * time.Second), Until: timeAt(5 * time.Second)}
	assert.Equal(t, w.end(), w.edge(logline.Newer))
	assert.Equal(t, w.start(), w.edge(logline.Older))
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

// A window holds a line in its range or in a span of padding, each edge including its
// moment (G33).
func TestAWindowHoldsTheLinesInItsRangeAndItsSpans(t *testing.T) {
	t.Parallel()
	spans := Window{Since: timeAt(3 * time.Second), Until: timeAt(5 * time.Second), Before: Padding{Span: time.Second}, After: Padding{Span: time.Second}}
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
		{"at the end of a span past the clock", Window{After: Padding{Span: time.Second}}, 11 * time.Second, true},
		{"past a span past the clock", Window{After: Padding{Span: time.Second}}, 11*time.Second + time.Nanosecond, false},
		{"anywhere in an open window", Window{}, time.Hour, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := resolvedWindow{Window: tc.w, resolvedAt: at(10 * time.Second)}
			assert.Equal(t, tc.want, w.holds(at(tc.ts)))
		})
	}
}

// A line is in the range by its timestamp against the bounds: each bound includes its
// moment, and with an open Until and After set, the range ends the nanosecond before
// the first page's clock (G1, G2).
func TestALineIsInTheRangeOrThePadding(t *testing.T) {
	t.Parallel()
	padded := Window{Since: timeAt(3 * time.Second), Until: timeAt(5 * time.Second), Before: Padding{Span: time.Second}, After: Padding{Span: time.Second}}
	openAfter := Window{Since: timeAt(3 * time.Second), After: Padding{Span: time.Minute}}
	for _, tc := range []struct {
		name string
		w    Window
		ts   time.Duration
		want bool
	}{
		{"at Since", padded, 3 * time.Second, true},
		{"at Until", padded, 5 * time.Second, true},
		{"just before Since", padded, 3*time.Second - time.Nanosecond, false},
		{"just past Until", padded, 5*time.Second + time.Nanosecond, false},
		{"past the padding after", padded, time.Hour, false},
		{"at the clock past an open Until", openAfter, 10 * time.Second, false},
		{"just before the clock past an open Until", openAfter, 10*time.Second - time.Nanosecond, true},
		{"before Since with an open Until", openAfter, 0, false},
		{"late past an open Until with no After", Window{Since: timeAt(3 * time.Second)}, time.Hour, true},
		{"anywhere in an open window", Window{}, -time.Hour, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := resolvedWindow{Window: tc.w, resolvedAt: at(10 * time.Second)}
			assert.Equal(t, tc.want, w.inRange(at(tc.ts).UnixNano()))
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
		assert.False(t, w.inRange(now.UnixNano()-1), since)
		assert.False(t, w.inRange(now.UnixNano()), since)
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

// A window whose end has passed is not live (G5).
func TestAWindowWhoseEndHasPassedIsNotLive(t *testing.T) {
	t.Parallel()
	w := resolvedWindow{Until: timeAt(time.Second)}

	assert.False(t, w.live(at(time.Second)))
	assert.False(t, w.live(at(time.Minute)))

	// A span of After ends the window that much later, and past an open Until it is
	// measured from the first page's clock.
	spanned := resolvedWindow{Until: timeAt(time.Second), After: Padding{Span: 10 * time.Second}}
	assert.False(t, spanned.live(at(11*time.Second)))
	assert.False(t, spanned.live(at(time.Minute)))
	fromClock := resolvedWindow{After: Padding{Span: time.Second}, resolvedAt: at(10 * time.Second)}
	assert.False(t, fromClock.live(at(11*time.Second)))
}

// A window is live while its end, a span of After past Until or past the first page's
// clock, lies in the future, or while its end is open (G5).
func TestAWindowIsLiveUntilItsEnd(t *testing.T) {
	t.Parallel()
	after := Padding{Span: 10 * time.Second}
	for name, w := range map[string]resolvedWindow{
		"past until":     {Window: Window{Until: timeAt(time.Second), After: after}, resolvedAt: at(0)},
		"past the clock": {Window: Window{After: after}, resolvedAt: at(time.Second)},
	} {
		assert.True(t, w.live(at(2*time.Second)), name)
		assert.True(t, w.live(at(11*time.Second-1)), name)
		assert.False(t, w.live(at(11*time.Second)), name)
	}
	assert.True(t, resolvedWindow{}.live(at(time.Minute)), "an open end")
}
