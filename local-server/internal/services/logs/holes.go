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
	"fmt"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// holeOf is the hole g, a lost gap, leaves between the lines at its edges, nil where
// it has no line on a side: none known precedes the lines it lost, or none follows
// them to carry the hole (G21).
func holeOf(g logstore.Gap) *logline.Gap {
	if g.After == nil || g.Before == nil {
		return nil
	}
	return &logline.Gap{After: time.Unix(0, g.After.TS).UTC(), Before: time.Unix(0, g.Before.TS).UTC()}
}

// joinHoles is the one hole from the older edge of a and b to the newer, either nil
// for none: a record carries every hole before it as one.
func joinHoles(a, b *logline.Gap) *logline.Gap {
	switch {
	case a == nil:
		return b
	case b == nil:
		return a
	}
	out := *a
	if b.After.Before(out.After) {
		out.After = b.After
	}
	if b.Before.After(out.Before) {
		out.Before = b.Before
	}
	return &out
}

// passHole gives h, a hole the walk into res crossed, nil for none, to the later of
// the two lines it lies between (G21). Going newer that line is still ahead, so the
// reader owes it h. Going older it is the last line res kept. With none, an earlier
// call or page handed the line out, with the hole a look back found, and a page
// turned back to it finds the hole again with its own look.
func (r *reader) passHole(res *readerResult, h *logline.Gap) {
	if r.dir == logline.Newer {
		r.hole = joinHoles(r.hole, h)
		return
	}
	if n := len(res.records); n > 0 {
		res.records[n-1].Gap = joinHoles(res.records[n-1].Gap, h)
	}
}

// lookBack is the hole just below from, the place under the oldest line a reader hands
// out: the start of one going newer, or where one going older stopped. It reads back
// through the lines the test rejects, since their hole rides on the line above them,
// and crosses each lost gap. It stops with what it found at a line the test keeps,
// which carries any older hole itself, at a gap that is not lost, and once the lines it
// read hold r.lookBytes.
func (r *reader) lookBack(ctx context.Context, from logstore.Pos) (*logline.Gap, error) {
	var hole *logline.Gap
	err := r.file.Read(ctx, func(rd logstore.Reader) error {
		chunks, err := rd.Chunks(r.row)
		if err != nil {
			return err
		}
		cov := logstore.CoverageOf(chunks, r.st.ask() != askNone, nil)
		left := r.lookBytes
		for at := from; at != logstore.Oldest; {
			span, ok := spanAt(cov, at.Prev())
			if !ok {
				g := r.gapAt(cov, at.Prev())
				if !g.Lost || g.After == nil {
					return nil
				}
				hole = joinHoles(hole, holeOf(g))
				at = g.After.Next()
				continue
			}
			done := false
			err := rd.Lines(r.row, at, span.From, func(l logstore.Line) bool {
				left -= int64(len(l.Message))
				done = left <= 0 || r.keep(l.TS, l.Message)
				return !done
			})
			if err != nil || done {
				return err
			}
			at = span.From
		}
		return nil
	})
	return hole, err
}

// holesLeft is the stream-skipped notice of each hole a reader passed that no line
// carried, on a page with no cursor ahead, place: it reaches the window's end, so no
// later line will carry the hole (G21). A page with a cursor ahead keeps the hole in
// it (positionsAhead). A hole wholly behind the window's start, which only a look back
// found, is the window's first line's to carry: the window lost nothing.
func (pq *pageQuery) holesLeft(place Page) []Notice {
	ahead := place.Next
	if pq.cursor.dir == logline.Older {
		ahead = place.Prev
	}
	if ahead != nil {
		return nil
	}
	start := pq.cursor.window.edgeBehind(logline.Newer).At
	var notices []Notice
	for _, rr := range pq.readerResults {
		if rr.hole != nil && (start.IsZero() || !rr.hole.Before.Before(start.Timestamp)) {
			notices = append(notices, holeNotice(rr.st, *rr.hole))
		}
	}
	return notices
}

// holeNotice is the stream-skipped notice of h, a hole of st's instance that no line
// carries.
func holeNotice(st stream, h logline.Gap) Notice {
	msg := fmt.Sprintf("lines of this container between %s and %s may be missing", h.After.Format(time.RFC3339Nano), h.Before.Format(time.RFC3339Nano))
	return Notice{Code: refusal.CodeStreamSkipped, Message: msg, Stream: new(st.lineKey())}
}
