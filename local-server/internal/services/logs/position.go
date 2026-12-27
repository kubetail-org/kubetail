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
	"cmp"
	"slices"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
)

// instanceKey names one container instance: its container and the runtime's id of the
// instance. A cursor's position, a reader, a syncer and an exclusion each belong to one.
type instanceKey struct {
	logline.ContainerKey
	ContainerID string
}

// keyOf is the instance st reads.
func keyOf(st stream) instanceKey {
	return instanceKey{
		Namespace: st.key.Namespace, PodName: st.key.PodName, ContainerName: st.key.ContainerName,
		ContainerID: st.gen.instance,
	}
}

// position is where one instance stands in a cursor: the last line it passed; with
// hasSum that line's sum (logsync.PassedLine), which a Seen entry does not carry; and
// a hole the instance's reader still owes.
type position struct {
	logline.Cursor
	sum    uint32
	hasSum bool
	hole   *logline.Gap
}

// keyOfRecord is the instance rec is a line of.
func keyOfRecord(rec logline.Record) instanceKey {
	return instanceKey{ContainerKey: logline.CursorOf(rec).ContainerKey, ContainerID: rec.ContainerID}
}

// countByInstance is how many of records each instance gave. A page holds a prefix of
// each reader's records, so an instance's count is how many of its reader's the page
// shows.
func countByInstance(records []logline.Record) map[instanceKey]int {
	out := map[instanceKey]int{}
	for _, rec := range records {
		out[keyOfRecord(rec)]++
	}
	return out
}

// readerStart is where a reader starts: its place, the line it goes on from, nil with
// none, and the hole it owes its first kept line.
type readerStart struct {
	at   logstore.Pos
	from *logsync.PassedLine
	hole *logline.Gap
}

// startOf is where st's reader starts: strictly past its position going newer,
// strictly before it going older, and from the first page's start with none.
func (c pageCursor) startOf(st stream) readerStart {
	p, ok := c.positions[keyOf(st)]
	if !ok {
		return readerStart{at: logline.StreamPos(c.start, st.instanceCursor(), c.dir)}
	}
	if c.dir == logline.Older {
		panic("not implemented: step 7") // coverage:ignore step 7 builds pages from the end
	}
	// A reader stands at the line it passed and reads on from past it.
	at := p.Pos()
	return readerStart{at: at, from: &logsync.PassedLine{Pos: at, Sum: p.sum, HasSum: p.hasSum}, hole: p.hole}
}

// far is every reader's far bound: the window's edge the pages go toward, nil when it
// is open.
func (c pageCursor) far() *logstore.Pos {
	// The far edge is a moment, which names no instance. Read from the far side, it
	// stands at the last place the window holds.
	edge := c.window.end()
	if c.dir == logline.Older {
		edge = c.window.start()
	}
	if edge.At.IsZero() {
		return nil
	}
	return new(logline.StreamPos(edge, logline.Cursor{}, c.dir.Back()))
}

// nextCursors is the page's place after readerResults, how the readers went, records,
// the lines the page shows, and cut, where the page ends (pageQuery.cut), at now
// (G19). Prev is set when a line is known to lie older inside the window, or a stretch
// that way is not read yet; Next likewise going newer. A page read newer cannot tell a
// line its pages showed from one the grep rejected, so it sets Prev once they passed
// any: where they showed none, that Prev leads to an empty page. Follow is set on a live
// window's newest page, never beside Next.
//
// viewMoved, or a reader stopped Replaced, sets the cursor the pages go toward even at
// the window's end: the next page resolves the instances again. Such a page may have
// moved no position, so the cursor counts it (pageCursor.moves) and is never the one
// the page was given.
//
// Going newer, each instance goes on from its own last line passed: a line the grep
// rejects is passed, a line past the page's cut is not. Going older, every instance
// goes on from the page's cut, ordered as the merge orders (G11): at the cut's timestamp
// by namespace, pod, container, the instance (compareStreams), then the ordinal.
// logline.StreamPos ranks the ordinal before the instance, so it would skip or repeat a
// line where two instances of one container share a timestamp.
//
// A reader that stopped Cut or Failed goes on from its stop's edge, though it passed no
// line: a backward read can spend its budget on empty windows, and the next page must
// start past them, not read them again (G19, G30). No reader goes on from past cut: a
// reader that read beyond it, to its own stop or a line the size or a cap left out,
// goes on from cut, so the next page gives that line (G18).
//
// A position is never looser than the one it came with: going older, an instance whose
// Seen entry or last page stands before the cut keeps it (G33), whether or not it gave
// a line. A result that gave a replaced timestamp again is the exception: the position
// it came with names a line that is gone, so its own lines stand, or the page would
// give them again (G19). A page hands back the positions it came with only where its
// readers proved nothing.
//
// A position's sum is its line's own (readerResult.passed), never one taken from a
// record the page capped. Where an instance's last line within the cut is one the
// grep rejected, in the middle of its result, the position is the kept line before it.
//
// The hole a position keeps is the reader's state at the cut: the hole of the
// instance's first line the cut left out, else the result's own where it lies before
// the cut. A hole past the cut is the next page's to find. A position of an instance
// the view no longer reads, and an exclusion of one, is dropped.
func (c pageCursor) nextCursors(readerResults []readerResult, records []logline.Record, cut *logline.Cursor, viewMoved bool, now time.Time) Page {
	if c.dir == logline.Older {
		panic("not implemented: step 7") // coverage:ignore step 7 builds pages from the end
	}
	var page Page
	// A first page read newer starts at the window's start, so it has no Prev. A
	// position is a line the pages before passed, kept or not.
	if len(c.positions) > 0 {
		page.Prev = new(c.cursorBefore(readerResults).encode())
	}
	if after, ok := c.cursorAfter(readerResults, records, cut, viewMoved, now); ok {
		page.Next = new(after.encode())
	}
	return page
}

// cursorBefore is the cursor a page read newer hands on as its Prev: read older, each
// instance from strictly before the first line its reader read. The reader went on
// from the instance's last line passed, so what lies older is what earlier pages
// passed, and what lies newer is a line the grep rejects, one on the page or one past
// it. An instance whose reader read no line has none newer inside the window, so it
// reads from the window's end.
func (c pageCursor) cursorBefore(readerResults []readerResult) pageCursor {
	out := c
	out.dir, out.start, out.moves = logline.Older, c.window.end(), 0
	out.positions = map[instanceKey]position{}
	for _, rr := range readerResults {
		if rr.first == nil {
			continue
		}
		out.positions[keyOf(rr.st)] = position{Cursor: rr.st.instanceCursor().At(rr.first.Pos), sum: rr.first.Sum, hasSum: rr.first.HasSum}
	}
	return out
}

// cursorAfter is the cursor a page read newer hands on as its Next, and whether it
// hands one on (nextCursors).
func (c pageCursor) cursorAfter(readerResults []readerResult, records []logline.Record, cut *logline.Cursor, viewMoved bool, now time.Time) (pageCursor, bool) {
	readToEnd := !slices.ContainsFunc(readerResults, func(rr readerResult) bool {
		return rr.stop.kind != stopFar && rr.stop.kind != stopEnd
	})
	if readToEnd && cut == nil && !viewMoved && !c.live(now) {
		return pageCursor{}, false
	}
	if len(c.excluded) > 0 {
		panic("not implemented: step 8") // coverage:ignore step 8 drops the exclusion of an instance the view no longer reads
	}
	out := c
	positions, moved := c.positionsAfter(readerResults, records, cut)
	out.positions, out.moves = positions, 0
	if !moved {
		out.moves = (c.moves + 1) % maxMoves
	}
	return out, true
}

// positionsAfter is where each instance the page read goes on from, going newer
// (nextCursors), and whether any passed a line.
func (c pageCursor) positionsAfter(readerResults []readerResult, records []logline.Record, cut *logline.Cursor) (map[instanceKey]position, bool) {
	shown := countByInstance(records)
	// within is whether a line lies at or before the cut, as the merge orders lines: by
	// timestamp, then by instance in the readers' order, then by ordinal. Nil when
	// nothing cut the page. logline.CompareCursors ranks the ordinal before the
	// instance, so it would misplace two instances of one container at one timestamp.
	var within func(rank int, p logstore.Pos) bool
	if cut != nil {
		cutKey := instanceKey{ContainerKey: cut.ContainerKey, ContainerID: cut.ContainerID}
		cutRank := slices.IndexFunc(readerResults, func(rr readerResult) bool { return keyOf(rr.st) == cutKey })
		cutTS := cut.Timestamp.UnixNano()
		within = func(rank int, p logstore.Pos) bool {
			return cmp.Or(cmp.Compare(p.TS, cutTS), cmp.Compare(rank, cutRank), cmp.Compare(p.Ord, cut.Ordinal)) <= 0
		}
	}
	out := map[instanceKey]position{}
	moved := false
	for rank, rr := range readerResults {
		if rr.stop.edge != nil {
			panic("not implemented: step 6") // coverage:ignore step 6 builds going on from a stop's edge
		}
		if rr.hole != nil || rr.replaced {
			panic("not implemented: step 11") // coverage:ignore step 11 builds holes and replaced timestamps
		}
		key := keyOf(rr.st)
		var withinCut func(logstore.Pos) bool
		if within != nil {
			withinCut = func(p logstore.Pos) bool { return within(rank, p) }
		}
		passed := lastPassed(rr, shown[key], withinCut)
		if passed == nil {
			if p, ok := c.positions[key]; ok {
				out[key] = p
			}
			continue
		}
		out[key] = position{Cursor: rr.st.instanceCursor().At(passed.Pos), sum: passed.Sum, hasSum: passed.HasSum}
		moved = true
	}
	return out, moved
}

// lastPassed is the last line of rr a page read newer passed, nil with none: the page
// shows the first shown of rr's records, and withinCut is whether a line of rr lies at
// or before the page's cut, nil when nothing cut it.
func lastPassed(rr readerResult, shown int, withinCut func(logstore.Pos) bool) *logsync.PassedLine {
	var kept *logsync.PassedLine
	if shown > 0 {
		kept = &rr.passed[shown-1]
	}
	// A kept line off the page is past the cut, and so is every line read after it.
	if shown < len(rr.records) || rr.last == nil {
		return kept
	}
	// Every kept line is on the page: a line read past the last is one the test
	// rejected.
	if withinCut == nil || withinCut(rr.last.Pos) {
		return rr.last
	}
	return kept
}

// withSeen is c with seen merged into its positions: one line cursor per instance, the
// farther of two for one instance standing. An entry positions a stream and adds none.
// Seen goes with a first page without padding, or beside a Next or a Follow, the newer
// line standing; not beside a Prev, nor when the window's After is a count.
func (c pageCursor) withSeen(seen []string) (pageCursor, error) {
	panic("not implemented: step 10")
}
