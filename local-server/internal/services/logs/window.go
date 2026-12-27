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
// the bound itself with no padding, widened by a span of padding, and with a counted
// padding the range's bound, since the farthest padding line is found by a read.
func (w resolvedWindow) start() logline.Bound {
	switch {
	case w.Before != Padding{}:
		panic("not implemented: step 10") // coverage:ignore step 10 builds padding
	case w.Since == nil:
		return logline.Bound{}
	}
	return logline.Bound{At: logline.MomentAt(*w.Since), Inclusive: true}
}

func (w resolvedWindow) end() logline.Bound {
	switch {
	case w.After != Padding{}:
		panic("not implemented: step 10") // coverage:ignore step 10 builds padding
	case w.Until == nil:
		return logline.Bound{}
	}
	return logline.Bound{At: logline.MomentAt(*w.Until), Inclusive: true}
}

// edgeBehind is the edge a read going dir leaves behind it: the window's start going
// newer, its end going older.
func (w resolvedWindow) edgeBehind(dir logline.Direction) logline.Bound {
	if dir == logline.Older {
		return w.end()
	}
	return w.start()
}

// side is where a line stamped ts stands. With an open Until and After set, the range
// ends the nanosecond before resolvedAt: a line at or past it is padding.
func (w resolvedWindow) side(ts int64) side {
	panic("not implemented: step 10")
}
