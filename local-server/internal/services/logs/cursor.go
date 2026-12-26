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
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
)

// pageCursor is everything a continuation needs and nothing of the file: the scope,
// the window and its clock, the way the pages go, one position per container
// instance, and the view's exclusions. On the wire it is deflated, versioned JSON in
// base64url, and never expires.
type pageCursor struct {
	scope  Scope
	window resolvedWindow
	dir    logline.Direction
	// start is where the first page started from: an instance with no position starts
	// there.
	start logline.Bound
	// positions is the last line each instance passed, which it goes on from.
	positions map[instanceKey]position
	// padLeft is the counted padding still owed as the pages move away from the
	// range's bound.
	padLeft int
	// moves counts the pages in a row that the view moved under before any position
	// did, so each hands on a cursor of its own.
	moves int
	// follow is a Follow cursor: a poll of a live window's end.
	follow   bool
	excluded []Exclusion
}

// firstCursor is the cursor of req's first page at now, the page's clock: the scope,
// the window, PageFrom's direction and the window's edge to start from. A bound no
// line can be stamped at is brought to the nearest moment one can.
func firstCursor(req FetchRequest, now time.Time) (pageCursor, error) {
	if err := checkWindow(req.Window); err != nil {
		return pageCursor{}, err
	}
	// Checked first: two bounds brought to one moment would hide a Since after its Until.
	w := req.Window
	w.Since, w.Until = clampBound(w.Since), clampBound(w.Until)
	c := pageCursor{
		scope:  req.Scope,
		window: resolvedWindow{Window: w, resolvedAt: now.UTC().Round(0)},
		dir:    logline.Newer,
	}
	c.start = c.window.start()
	if req.PageFrom == PageFromLast {
		c.dir, c.start = logline.Older, c.window.end()
	}
	return c, nil
}

// decodeCursor is the page cursor s encodes. A cursor of another version, or any
// string this version did not write, is cursor-invalid, and the viewer reloads.
func decodeCursor(s string) (pageCursor, error) {
	panic("not implemented: step 5")
}

// encode is c on the wire. One window named in two time zones encodes to one string.
func (c pageCursor) encode() string {
	panic("not implemented: step 5")
}

// live is whether lines may still arrive inside the window at now: its end is open or
// in the future, or its counted After is not yet filled (padLeft), which the window
// alone cannot tell.
func (c pageCursor) live(now time.Time) bool {
	w := c.window
	if w.Until != nil && !w.Until.After(now) && w.After.Lines == 0 {
		return false
	}
	panic("not implemented: step 12")
}
