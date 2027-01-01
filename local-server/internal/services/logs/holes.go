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
	"maps"
	"math"
	"slices"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// holeOf is the hole g, a lost gap, leaves between the lines at its edges, nil where
// it has no line on a side: none known precedes the lines it lost, or none follows
// them to carry the hole (G21).
func holeOf(g logstore.Gap) *logline.Gap {
	if g.After == nil || g.Before == nil {
		return nil
	}
	return holeOver(g.After.TS, g.Before.TS)
}

// holeOver is the hole from a line stamped after to one stamped before.
func holeOver(after, before int64) *logline.Gap {
	return &logline.Gap{After: time.Unix(0, after).UTC(), Before: time.Unix(0, before).UTC()}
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
// call or page handed the line out, and the reader owes h: a kept line at or past its
// Before takes it (giveOwed), else the window's last page, or the page that reads the
// instance no more, names it (holesLeft). The line may have carried it already.
func (r *reader) passHole(res *readerResult, h *logline.Gap) {
	if n := len(res.records); r.dir == logline.Older && n > 0 {
		res.records[n-1].Gap = joinHoles(res.records[n-1].Gap, h)
		return
	}
	r.hole = joinHoles(r.hole, h)
}

// passLostGap gives the hole of g, a lost gap the walk into res crossed, to the later
// of the two lines it lies between (passHole). Going newer from a line, that line is
// the older, though the file holds it no longer.
func (r *reader) passLostGap(res *readerResult, g logstore.Gap) {
	h := holeOf(g)
	if h == nil && r.dir == logline.Newer && g.Before != nil && (r.from != nil || res.last != nil) {
		// The file no longer holds the line the reader stands at, which the caller was
		// given: the gap lies past it, not before the log's beginning.
		h = holeOver(r.at.TS, g.Before.TS)
	}
	r.passHole(res, h)
}

// unsavedEdge is the edge of a tail's reader that went live short of it (leaveEdge):
// the log held a line there, which the caller has not been given. Only reading that
// line pays it with no hole. Where the reader stands proves nothing, since a walk can
// cross the edge without a line to show the stretch came.
type unsavedEdge struct {
	// line is the line at the edge. At an edge that is a moment it has no sum, and its
	// place is the moment's start.
	line logsync.PassedLine
	// after is where the stretch owed starts: the reader's place when it went live, then
	// the last line it read short of the edge.
	after logstore.Pos
	// onLine is whether after is a line the caller was given, past which the walk
	// reports every hole it crosses.
	onLine bool
}

// stretchTo is the hole over the stretch u owes, up to a line stamped before. From the
// log's beginning, which has no time, it starts at the edge's own time.
func (u *unsavedEdge) stretchTo(before int64) *logline.Gap {
	after := u.after.TS
	if u.after == logstore.Oldest {
		after = u.line.Pos.TS
	}
	return holeOver(after, before)
}

// meetUnsaved settles the edge r went live short of (reader.unsaved) at l, a line read
// going newer. A line short of the edge moves the stretch owed up to it. The edge's own
// line pays it. Any other line at or past the edge carries the stretch as a hole: the
// log lost the edge's line, or the walk crossed it with nothing to show the stretch
// came. Past an edge that is a moment, a reader on a line owes the moment's hole alone,
// since nothing shows the lines before and after the moment met (G37).
func (r *reader) meetUnsaved(l logstore.Line) {
	u := r.unsaved
	if u == nil {
		return
	}
	switch c := l.Pos.Compare(u.line.Pos); {
	case c < 0:
		u.after, u.onLine = l.Pos, true
		return
	case c == 0 && u.line.HasSum && logsync.PassedLineOf(l).Sum == u.line.Sum:
	case !u.line.HasSum && u.onLine:
		r.hole = joinHoles(r.hole, holeOver(u.line.Pos.TS, u.line.Pos.TS))
	default:
		r.hole = joinHoles(r.hole, u.stretchTo(l.TS))
	}
	r.unsaved = nil
}

// giveOwed gives the hole a reader going older owes, before it keeps a line stamped
// ts, to the last line res kept where that is the oldest kept at or past the hole's
// Before: a replaced timestamp's hole goes to its oldest line (G47).
func (r *reader) giveOwed(res *readerResult, ts int64) {
	n := len(res.records)
	if r.hole == nil || n == 0 || ts >= r.hole.Before.UnixNano() || res.records[n-1].Timestamp.Before(r.hole.Before) {
		return
	}
	res.records[n-1].Gap, r.hole = joinHoles(res.records[n-1].Gap, r.hole), nil
}

// settleOwed gives the hole a reader going older owes to the last line res kept, once
// the walk has passed the last line it could go to: the file holds no line the test
// keeps between where the walk stopped and the hole's Before.
func (r *reader) settleOwed(ctx context.Context, res *readerResult) error {
	n := len(res.records)
	if r.hole == nil || n == 0 || res.records[n-1].Timestamp.Before(r.hole.Before) {
		return nil
	}
	edge := logstore.Pos{TS: r.hole.Before.UnixNano()}
	kept := false
	if r.at.Compare(edge) > 0 {
		err := r.file.Read(ctx, func(rd logstore.Reader) error {
			return rd.Lines(r.row, r.at, edge, func(l logstore.Line) bool {
				kept = r.keep(l.TS, l.Message)
				return !kept
			})
		})
		if err != nil {
			return err
		}
	}
	if !kept {
		r.giveOwed(res, math.MinInt64)
	}
	return nil
}

// lookBack is the hole just below from, the place under the oldest line a reader hands
// out: the start of one going newer, or where one going older stopped. It reads back
// through the lines the test rejects, since their hole rides on the line above them,
// a replaced timestamp's among them (G47), and crosses each lost gap. It stops with what
// it found at a line the test keeps, which carries any older hole itself, at a gap that
// is not lost, and once the lines it read hold r.lookBytes.
func (r *reader) lookBack(ctx context.Context, from logstore.Pos) (*logline.Gap, error) {
	var hole *logline.Gap
	err := r.file.Read(ctx, func(rd logstore.Reader) error {
		chunks, err := rd.Chunks(r.row)
		if err != nil {
			return err
		}
		cov := logstore.CoverageOf(chunks, r.st.ask() != askNone, nil)
		var replaced []int64
		for _, c := range chunks {
			if c.Replaced {
				replaced = append(replaced, c.From.TS)
			}
		}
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
				left -= lineCost + int64(len(l.Message))
				kept := r.keep(l.TS, l.Message)
				if !kept && slices.Contains(replaced, l.TS) {
					hole = joinHoles(hole, holeOver(l.TS, l.TS))
				}
				done = left <= 0 || kept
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

// holesLeft is the stream-skipped notice of each hole no line carried that no cursor
// the page hands on owes: one a reader passed, on a page with no cursor ahead, place,
// which reaches the window's end, or whose instance the page excludes; and one the
// page's cursor owed an instance with no reader on the page, which left the view or is
// excluded (G21). A page with a cursor ahead keeps a reader's hole in it
// (positionsAhead). A hole wholly behind the window's start, which only a look back
// found, is the window's first line's to carry: the window lost nothing.
func (pq *pageQuery) holesLeft(place Page) []Notice {
	ahead := place.Next
	if pq.cursor.dir == logline.Older {
		ahead = place.Prev
	}
	start := pq.cursor.window.edgeBehind(logline.Newer).At
	left := func(h *logline.Gap) bool {
		return h != nil && (start.IsZero() || !h.Before.Before(start.Timestamp))
	}
	var notices []Notice
	read := map[InstanceKey]bool{}
	for _, rr := range pq.readerResults {
		read[keyOf(rr.st)] = true
		if left(rr.hole) && (ahead == nil || pq.cursor.excludes(rr.st)) {
			notices = append(notices, holeNotice(rr.st.lineKey(), *rr.hole))
		}
	}
	for _, key := range slices.SortedFunc(maps.Keys(pq.cursor.positions), compareInstances) {
		if h := pq.cursor.positions[key].hole; !read[key] && left(h) {
			notices = append(notices, holeNotice(pq.lineKeyOf(key), *h))
		}
	}
	return notices
}

// lineKeyOf is the key a line of the instance key carries as the page resolved it, with
// previous where the view no longer holds it: a plain request serves another instance.
func (pq *pageQuery) lineKeyOf(key InstanceKey) logline.StreamKey {
	for _, st := range pq.resolved.streams {
		if keyOf(st) == key {
			return st.lineKey()
		}
	}
	return lineKeyOfGone(key)
}

// lineKeyOfGone is the key a line of the instance key carries once the view no longer
// holds it.
func lineKeyOfGone(key InstanceKey) logline.StreamKey {
	return logline.StreamKey{Namespace: key.Namespace, PodName: key.PodName, ContainerName: key.ContainerName, Previous: true}
}

// holeNotice is the stream-skipped notice of h, a hole that no line carries of the
// instance whose lines carry key.
func holeNotice(key logline.StreamKey, h logline.Gap) Notice {
	msg := fmt.Sprintf("lines of this container between %s and %s may be missing", h.After.Format(time.RFC3339Nano), h.Before.Format(time.RFC3339Nano))
	return Notice{Code: refusal.CodeStreamSkipped, Message: msg, Stream: new(key)}
}
