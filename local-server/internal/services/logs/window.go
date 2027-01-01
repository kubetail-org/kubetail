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
// invalid-range; padding with a count of lines, or with a span that is negative or over
// MaxPaddingSpan, is bad-padding.
func checkWindow(w Window) error {
	if w.Since != nil && w.Until != nil && w.Since.After(*w.Until) {
		return refusal.New(refusal.CodeInvalidRange, "since is after until")
	}
	for _, p := range []Padding{w.Before, w.After} {
		switch {
		case p.Lines != 0:
			return refusal.New(refusal.CodeBadPadding, "padding is a span of time")
		case p.Span < 0 || p.Span > MaxPaddingSpan:
			return refusal.New(refusal.CodeBadPadding, fmt.Sprintf("padding is a span between 0 and %s", MaxPaddingSpan))
		}
	}
	return nil
}

// start and end are the window's older and newer edges, each including its moment:
// the bound itself with no padding, and widened by a span of padding. An open Since
// has no padding before it (G4). With an open Until, a span of After is measured from
// resolvedAt (G2).
func (w resolvedWindow) start() logline.Bound {
	if w.Since == nil {
		return logline.Bound{}
	}
	return momentBound(w.Since.Add(-w.Before.Span))
}

func (w resolvedWindow) end() logline.Bound {
	switch {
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

// momentBound is the bound that includes every line stamped at t, brought inside
// minBound and maxBound: a span can widen a bound past them.
func momentBound(t time.Time) logline.Bound {
	return logline.Bound{At: logline.MomentAt(*clampBound(&t)), Inclusive: true}
}

// inRange is whether a line stamped ts lies in the range, both bounds included (G1),
// not in the padding. With an open Until and After set, the range ends the nanosecond
// before resolvedAt: a line at or past it is padding (G2).
func (w resolvedWindow) inRange(ts int64) bool {
	switch {
	case w.Since != nil && ts < w.Since.UnixNano():
		return false
	case w.Until != nil:
		return ts <= w.Until.UnixNano()
	case w.After != (Padding{}):
		return ts < w.resolvedAt.UnixNano()
	}
	return true
}

// holds is whether a line stamped t lies in the window: at or past its start and at or
// before its end.
func (w resolvedWindow) holds(t time.Time) bool {
	start, end := w.start(), w.end()
	return (start.At.IsZero() || !t.Before(start.At.Timestamp)) && (end.At.IsZero() || !t.After(end.At.Timestamp))
}

// live is whether lines may still arrive inside the window at now: its end is open or in
// the future (G5).
func (w resolvedWindow) live(now time.Time) bool {
	end := w.end()
	return end.At.IsZero() || end.At.Timestamp.After(now)
}
