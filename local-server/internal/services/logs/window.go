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

//lint:file-ignore U1000 the engine's skeleton: a body not built yet is what calls this

import (
	"fmt"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// resolvedWindow is a window with the first page's clock, which a span of padding past
// an open Until is measured from, so every page of the window agrees.
type resolvedWindow struct {
	Window
	resolvedAt time.Time
}

// side is where a line stands against a window's range.
type side int

const (
	sideBefore side = iota // in the padding before Since
	sideRange              // in the range, both bounds included
	sideAfter              // in the padding after Until
)

// minBound and maxBound are the first and the last moment a line can be stamped at.
var minBound, maxBound = logline.MinTime, logline.MaxTime

// clampBound is the bound t brought inside minBound and maxBound, nil staying open.
// No line is stamped outside them, so the window holds the same lines.
func clampBound(t *time.Time) *time.Time {
	switch {
	case t == nil:
		return nil
	case t.Before(minBound):
		return new(minBound)
	case t.After(maxBound):
		return new(maxBound)
	}
	return t
}

// resolveWindow is w as a first page at now runs it, now being the page's clock. A
// bound or a clock no line can be stamped at is brought to the nearest moment one can:
// the clock would not decode again. With an open Until and After set, the range ends
// before the clock, so a Since past it moves to it: the range is empty, and Before
// counts back from the clock (G2).
func resolveWindow(w Window, now time.Time) resolvedWindow {
	w.Since, w.Until = clampBound(w.Since), clampBound(w.Until)
	resolvedAt := *clampBound(new(now.UTC().Round(0)))
	if sincePastClock(w, resolvedAt) {
		w.Since = new(resolvedAt)
	}
	return resolvedWindow{Window: w, resolvedAt: resolvedAt}
}

// sincePastClock is whether w, run at resolvedAt, has a Since that resolveWindow moves:
// one past the clock, with an open Until and After set (G2).
func sincePastClock(w Window, resolvedAt time.Time) bool {
	return w.Since != nil && w.Until == nil && w.After != (Padding{}) && w.Since.After(resolvedAt)
}

// checkWindow refuses a window that cannot be read: Since after Until is
// invalid-range; padding with both a count and a span is conflicting-parameters; a
// count over MaxPageSize lines or a span over MaxPaddingSpan is bad-padding.
func checkWindow(w Window) error {
	if w.Since != nil && w.Until != nil && w.Since.After(*w.Until) {
		return refusal.New(refusal.CodeInvalidRange, "since is after until")
	}
	for _, p := range []Padding{w.Before, w.After} {
		switch {
		case p.Lines != 0 && p.Span != 0:
			return refusal.New(refusal.CodeConflictingParameters, "padding is a number of lines or a span of time, not both")
		case p.Lines < 0 || p.Lines > MaxPageSize:
			return refusal.New(refusal.CodeBadPadding, fmt.Sprintf("padding is between 0 and %d lines", MaxPageSize))
		case p.Span < 0 || p.Span > MaxPaddingSpan:
			return refusal.New(refusal.CodeBadPadding, fmt.Sprintf("padding is a span between 0 and %s", MaxPaddingSpan))
		}
	}
	return nil
}

// start and end are the window's older and newer edges, each including its moment:
// the bound itself with no padding, and widened by a span of padding. An open Since
// has no padding before it (G4). With an open Until, a span of After is measured from
// resolvedAt (G2). A counted padding's edge is the farthest line a read finds, which
// the window does not hold, so that edge is open: a page reads toward it by the count
// (pageCursor.owedIn), and from it at the range's bound (edgeBehind).
func (w resolvedWindow) start() logline.Bound {
	if w.Since == nil || w.Before.Lines != 0 {
		return logline.Bound{}
	}
	return momentBound(w.Since.Add(-w.Before.Span))
}

func (w resolvedWindow) end() logline.Bound {
	switch {
	case w.After.Lines != 0:
		return logline.Bound{}
	case w.Until != nil:
		return momentBound(w.Until.Add(w.After.Span))
	case w.After.Span != 0:
		return momentBound(w.resolvedAt.Add(w.After.Span))
	}
	return logline.Bound{}
}

// edge is the window's edge a read going dir moves toward: its end going newer, its
// start going older.
func (w resolvedWindow) edge(dir logline.Direction) logline.Bound {
	if dir == logline.Older {
		return w.start()
	}
	return w.end()
}

// reaches is whether a line stamped t can lie in the window: at or past its start and
// at or before its end. Past a counted padding's bound it can, at any distance.
func (w resolvedWindow) reaches(t time.Time) bool {
	start, end := w.start(), w.end()
	return (start.At.IsZero() || !t.Before(start.At.Timestamp)) && (end.At.IsZero() || !t.After(end.At.Timestamp))
}

// momentBound is the bound that includes every line stamped at t, brought inside
// minBound and maxBound: a span can widen a bound past them.
func momentBound(t time.Time) logline.Bound {
	return logline.Bound{At: logline.MomentAt(*clampBound(&t)), Inclusive: true}
}

// edgeBehind is the edge a read going dir leaves behind it: the window's start going
// newer, its end going older. Behind a counted padding it is the range's bound, which a
// first page reads both ways from (G3).
func (w resolvedWindow) edgeBehind(dir logline.Direction) logline.Bound {
	if w.counted(dir.Back()) != 0 {
		return w.rangeEdge(dir.Back())
	}
	return w.edge(dir.Back())
}

// counted is the counted padding a read going dir moves into past the range: After
// going newer, Before going older, 0 for none. An open Since has no padding before it
// (G4).
func (w resolvedWindow) counted(dir logline.Direction) int {
	if dir == logline.Newer {
		return w.After.Lines
	}
	if w.Since == nil {
		return 0
	}
	return w.Before.Lines
}

// countedAfterEnd is the farthest moment a first page reads a counted After to: Until
// or resolvedAt, the later of the two. Past it a counted After fills by polls (G5).
func (w resolvedWindow) countedAfterEnd() time.Time {
	if w.Until != nil && w.Until.After(w.resolvedAt) {
		return *w.Until
	}
	return w.resolvedAt
}

// rangeEdge is the range's bound a read going dir moves toward, zero when open: Since
// going older, and going newer Until, each including its moment, or with an open Until
// and After set resolvedAt, excluded (G2). A counted padding lies past it.
func (w resolvedWindow) rangeEdge(dir logline.Direction) logline.Bound {
	switch {
	case dir == logline.Older && w.Since != nil:
		return momentBound(*w.Since)
	case dir == logline.Older:
		return logline.Bound{}
	case w.Until != nil:
		return momentBound(*w.Until)
	case w.After != (Padding{}):
		return logline.Bound{At: logline.MomentAt(w.resolvedAt)}
	}
	return logline.Bound{}
}

// sideOf is where a line stamped ts stands: before Since, past Until, or in the range,
// both bounds included (G1). With an open Until and After set, the range ends the
// nanosecond before resolvedAt: a line at or past it is padding (G2).
func (w resolvedWindow) sideOf(ts int64) side {
	switch {
	case w.Since != nil && ts < w.Since.UnixNano():
		return sideBefore
	case w.Until != nil && ts > w.Until.UnixNano():
		return sideAfter
	case w.Until == nil && w.After != (Padding{}) && ts >= w.resolvedAt.UnixNano():
		return sideAfter
	}
	return sideRange
}

// holds is whether a line stamped t lies in the window: in its range, or in a span of
// padding. A counted padding's edge is a line a first page finds, which the cursor
// holds (pageCursor.holdsSeen), so a line past the range on that side is not held,
// though the window can reach it (reaches).
func (w resolvedWindow) holds(t time.Time) bool {
	switch w.sideOf(t.UnixNano()) {
	case sideBefore:
		return w.Before.Lines == 0 && w.reaches(t)
	case sideAfter:
		return w.After.Lines == 0 && w.reaches(t)
	}
	return true
}

// sideIn is the side of the range a read going dir moves into.
func sideIn(dir logline.Direction) side {
	if dir == logline.Older {
		return sideBefore
	}
	return sideAfter
}

// paddingIn is how many of records lie in the counted padding a read going dir moves
// into, and in the counted padding behind it.
func (w resolvedWindow) paddingIn(dir logline.Direction, records []logline.Record) (ahead, behind int) {
	for _, rec := range records {
		switch s := w.sideOf(rec.Timestamp.UnixNano()); {
		case s == sideIn(dir) && w.counted(dir) != 0:
			ahead++
		case s == sideIn(dir.Back()) && w.counted(dir.Back()) != 0:
			behind++
		}
	}
	return ahead, behind
}
