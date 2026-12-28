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
	"math"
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
// a hole the instance's reader still owes. With atCut it is no line of the instance
// and carries no sum: a page's cut going older, as the merge orders the instance
// against it (cutPlace), or a Cut stop's edge that is no line, as the start of an empty
// window a backward read proved, whichever way the cursor reads. Either lies before or
// past every line of its timestamp (isCutPlace).
type position struct {
	logline.Cursor
	sum    uint32
	hasSum bool
	atCut  bool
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
	// A reader stands at the line it passed and reads on from past it, the way c goes.
	// At a cut it stands at no line.
	at := p.Pos()
	if p.atCut {
		return readerStart{at: at, hole: p.hole}
	}
	return readerStart{at: at, from: &logsync.PassedLine{Pos: at, Sum: p.sum, HasSum: p.hasSum}, hole: p.hole}
}

// far is every reader's far bound: the window's edge the pages go toward, nil when it
// is open.
func (c pageCursor) far() *logstore.Pos {
	// The far edge is a moment, which names no instance. Read from the far side, it
	// stands at the last place the window holds.
	edge := c.window.edgeBehind(c.dir.Back())
	if edge.At.IsZero() {
		return nil
	}
	return new(logline.StreamPos(edge, logline.Cursor{}, c.dir.Back()))
}

// nextCursors is the page's place after readerResults, how the readers went, records,
// the lines the page shows, and cut, where the page ends (pageQuery.cut), at now
// (G19). Prev is set when a line is known to lie older inside the window, or a stretch
// that way is not read yet; Next likewise going newer. A page cannot tell a line its
// pages showed from one the grep rejected, so it sets the cursor back the way it came
// once they passed any: where they showed none, that cursor leads to an empty page.
// Follow is set on a live window's newest page, never beside Next.
//
// viewMoved, or a reader stopped Replaced, sets the cursor the pages go toward even at
// the window's end: the next page resolves the instances again. Such a page may have
// moved no position, so the cursor counts it (pageCursor.moves) and is never the one
// the page was given.
//
// Each instance goes on from its own last line passed: a line the grep rejects is
// passed, a line past the page's cut is not. Going newer, that keeps a late line due
// (G12). Going older, every instance goes on from the cut as the merge orders it (G11).
// A reader meets its instance's lines in order, so where it read no line past the cut,
// its last line passed stands for the cut. One that read past it may have rejected
// lines between its last line passed and the cut, which the page does not keep: it goes
// on from the cut itself (position.atCut), or each page that other instances fill would
// read those lines again.
//
// A reader that stopped Cut goes on from its stop's edge, though it passed no line: a
// backward read can spend its budget on empty windows, and the next page must start
// past them, not read them again (G19, G30). No reader goes on from past cut: a
// reader that read beyond it, to its own stop or a line the size or a cap left out,
// goes on from cut, so the next page gives that line (G18). So does a reader stopped
// Failed, or at a denied End, that the page did not exclude: its read's edge lies
// past the line the page left out (G26).
//
// A position is never looser than the one it came with: a reader reads on from past
// it, so a line it passed lies farther. An instance that passed no line keeps the
// position it came with (G33). A result that gave a replaced timestamp again is the
// exception: the position it came with names a line that is gone, so its own lines
// stand, or the page would give them again (G19).
//
// A position's sum is its line's own (readerResult.passed), never one taken from a
// record the page capped. Where an instance's last line within the cut is one the
// grep rejected, in the middle of its result, the position is the kept line before it.
//
// The hole a position keeps is the reader's state at the cut: the hole of the
// instance's first line the cut left out, else the result's own where it lies before
// the cut. A hole past the cut is the next page's to find. A position of an instance
// the view no longer reads is dropped. So is the position of an instance c excludes: it
// is read no more, and has nothing more to give (G29). Both cursors carry handedOn, the
// exclusions of the instances still in the view (G31).
func (c pageCursor) nextCursors(readerResults []readerResult, records []logline.Record, cut *mergePlace, viewMoved bool, handedOn []Exclusion, now time.Time) Page {
	// A page with no position reads every instance from the window's edge: nothing lies
	// behind it. A position is a line the pages before passed, kept or not.
	fromEdge := len(c.positions) == 0
	// Read older, such a page is the window's newest, which polls a live window.
	if fromEdge && c.dir == logline.Older && c.live(now) {
		panic("not implemented: step 12") // coverage:ignore step 12 builds the follow
	}
	var back, ahead *string
	if !fromEdge {
		before := c.cursorBack(readerResults)
		before.excluded = handedOn
		back = new(before.encode())
	}
	if after, ok := c.cursorAhead(readerResults, records, cut, viewMoved, now); ok {
		after.excluded = handedOn
		ahead = new(after.encode())
	}
	if c.dir == logline.Older {
		return Page{Prev: ahead, Next: back}
	}
	return Page{Prev: back, Next: ahead}
}

// cursorBack is the cursor a page hands on back the way it came: its Prev read newer,
// its Next read older. Each instance reads back from strictly before the first line its
// reader read. The reader went on from the instance's last line passed, so what lies
// back is what earlier pages passed, and what lies ahead is a line the grep rejects,
// one on the page or one past it. An instance whose reader reached its bound with no
// line has none ahead inside the window, so it reads from the window's edge. One cut
// with no line reads back from its stop's edge (position.atCut).
func (c pageCursor) cursorBack(readerResults []readerResult) pageCursor {
	out := c
	out.dir, out.moves = c.dir.Back(), 0
	out.start = c.window.edgeBehind(out.dir)
	out.positions = map[instanceKey]position{}
	for _, rr := range readerResults {
		if c.excludes(rr.st) {
			continue
		}
		if rr.first == nil {
			// A reader cut before its first line proved the stretch from its start to its
			// edge empty, and lines lie past the edge: it reads back from the edge.
			if rr.stop.kind == stopCut {
				out.positions[keyOf(rr.st)] = position{Cursor: rr.st.instanceCursor().At(*rr.stop.edge), atCut: true}
			}
			continue
		}
		out.positions[keyOf(rr.st)] = position{Cursor: rr.st.instanceCursor().At(rr.first.Pos), sum: rr.first.Sum, hasSum: rr.first.HasSum}
	}
	return out
}

// cursorAhead is the cursor a page hands on the way it reads, its Next read newer and
// its Prev read older, and whether it hands one on (nextCursors).
func (c pageCursor) cursorAhead(readerResults []readerResult, records []logline.Record, cut *mergePlace, viewMoved bool, now time.Time) (pageCursor, bool) {
	readToEnd := !slices.ContainsFunc(readerResults, func(rr readerResult) bool {
		return rr.stop.kind != stopFar && rr.stop.kind != stopEnd && !c.excludes(rr.st)
	})
	// Only a window's newer end is live.
	if readToEnd && cut == nil && !viewMoved && !(c.dir == logline.Newer && c.live(now)) {
		return pageCursor{}, false
	}
	out := c
	positions, moved := c.positionsAhead(readerResults, records, cut)
	out.positions, out.moves = positions, 0
	if !moved {
		out.moves = (c.moves + 1) % maxMoves
	}
	return out, true
}

// positionsAhead is where each instance the page read goes on from, the way it reads
// (nextCursors), and whether any passed a line.
func (c pageCursor) positionsAhead(readerResults []readerResult, records []logline.Record, cut *mergePlace) (map[instanceKey]position, bool) {
	shown := countByInstance(records)
	out := map[instanceKey]position{}
	moved := false
	for rank, rr := range readerResults {
		if c.excludes(rr.st) {
			continue
		}
		if rr.hole != nil || rr.replaced {
			panic("not implemented: step 11") // coverage:ignore step 11 builds holes and replaced timestamps
		}
		key := keyOf(rr.st)
		var withinCut func(logstore.Pos) bool
		if cut != nil {
			withinCut = func(p logstore.Pos) bool {
				return compareMergePlacesIn(c.dir, mergePlace{rank: rank, pos: p}, *cut) <= 0
			}
		}
		// reach is the farthest place the reader proved: its last line, or a Cut stop's
		// edge past it, where its demand proved the stretch between empty. A Cut stop's
		// edge is otherwise its last line, which the reader goes on from as from any
		// other. No reader goes on from a Failed stop's edge.
		var reach *logstore.Pos
		if rr.last != nil {
			reach = &rr.last.Pos
		}
		edgePast := rr.stop.kind == stopCut && (reach == nil || *rr.stop.edge != *reach)
		if edgePast {
			reach = rr.stop.edge
		}
		if c.dir == logline.Older && cut != nil && rank != cut.rank && reach != nil && !withinCut(*reach) {
			at := position{Cursor: rr.st.instanceCursor().At(cutPlace(rank, *cut)), atCut: true}
			if came, ok := c.positions[key]; ok && came.Pos().Compare(at.Pos()) <= 0 {
				out[key] = came
				continue
			}
			out[key] = at
			moved = true
			continue
		}
		// A reader cut past its last line, whose edge the page reaches, goes on from the
		// edge: the next page starts past the stretch it proved empty, not inside it
		// (G19, G30). A Cut stop cuts the page, and every line the reader kept lies
		// before its edge, so on the page.
		if edgePast && withinCut(*rr.stop.edge) {
			out[key] = position{Cursor: rr.st.instanceCursor().At(*rr.stop.edge), atCut: true}
			moved = true
			continue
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

// cutPlace is where the reader ranked rank stands at cut, another reader's, going
// older: reading on from strictly before it, it gives what the merge orders past the
// cut. At the cut's timestamp, a reader ranked after the cut's gives no line and one
// ranked before gives every line, as logline.StreamPos bounds a moment.
func cutPlace(rank int, cut mergePlace) logstore.Pos {
	if rank > cut.rank {
		return logstore.Pos{TS: cut.pos.TS, Ord: 0}
	}
	return logstore.Pos{TS: cut.pos.TS, Ord: math.MaxInt}
}

// lastPassed is the last line of rr a page passed, the way it reads, nil with none:
// the page shows the first shown of rr's records, and withinCut is whether a line of rr
// lies at or before the page's cut that way, nil when nothing cut it.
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
