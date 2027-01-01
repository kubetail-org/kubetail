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
	"maps"
	"slices"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// InstanceKey names one container instance: its container and the runtime's id of the
// instance. A cursor's position, a reader, a syncer and an exclusion each belong to one.
type InstanceKey struct {
	logline.ContainerKey
	ContainerID string
}

// keyOf is the instance st reads.
func keyOf(st stream) InstanceKey {
	return InstanceKey{
		Namespace: st.key.Namespace, PodName: st.key.PodName, ContainerName: st.key.ContainerName,
		ContainerID: st.gen.instance,
	}
}

// position is where one instance stands in a cursor: the last line it passed; that
// line's sum (logsync.PassedLine), nil for a Seen entry, which does not carry it; and
// a hole the instance's reader still owes. With atCut it is no line of the instance
// and carries no sum: a page's cut going older, as the merge orders the instance
// against it (rankedCutPlace), or a Cut stop's edge that is no line, as the start of an empty
// window a backward read proved, whichever way the cursor reads. Either lies before or
// past every line of its timestamp (isCutPlace).
type position struct {
	logline.Cursor
	sum   *uint32
	atCut bool
	hole  *logline.Gap
}

// passedPosition is the position of st's instance at l, a line it passed, owing hole.
func passedPosition(st stream, l logsync.PassedLine, hole *logline.Gap) position {
	p := position{Cursor: st.instanceCursor().At(l.Pos), hole: hole}
	if l.HasSum {
		p.sum = new(l.Sum)
	}
	return p
}

// keyOfRecord is the instance rec is a line of.
func keyOfRecord(rec logline.Record) InstanceKey {
	return InstanceKey{ContainerKey: logline.CursorOf(rec).ContainerKey, ContainerID: rec.ContainerID}
}

// countByInstance is how many of records each instance gave. A page holds a prefix of
// each reader's records, so an instance's count is how many of its reader's the page
// shows.
func countByInstance(records []logline.Record) map[InstanceKey]int {
	out := map[InstanceKey]int{}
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

// lookFrom is where a reader going newer from s looks back from for the hole before
// its first line (lookBack), nil for no look. The look takes in the line s goes on
// from: a page gave one the test keeps with the hole before it, so the look stops
// there. A line with no sum is a Seen entry, which the caller
// holds with the hole before it whatever the test: the reader looks for none. A later
// page's position holds no mark of it, so its look passes a Seen line the test rejects
// and gives that hole again (G21).
func (s readerStart) lookFrom() *logstore.Pos {
	switch {
	case s.from == nil:
		return new(s.at)
	case !s.from.HasSum:
		return nil
	}
	return new(s.at.Next())
}

// startOf is where st's reader starts: strictly past its position going newer,
// strictly before it going older, and with none from the window's edge the pages go
// from.
func (c pageCursor) startOf(st stream) readerStart {
	p, ok := c.positions[keyOf(st)]
	if !ok {
		return readerStart{at: logline.StreamPos(c.window.edge(c.dir.Back()), st.instanceCursor(), c.dir)}
	}
	// A reader stands at the line it passed and reads on from past it, the way c goes.
	// At a cut it stands at no line.
	at := p.Pos()
	if p.atCut {
		return readerStart{at: at, hole: p.hole}
	}
	from := &logsync.PassedLine{Pos: at}
	if p.sum != nil {
		from.Sum, from.HasSum = *p.sum, true
	}
	return readerStart{at: at, from: from, hole: p.hole}
}

// far is every reader's far bound: the window's edge the pages go toward, nil when it
// is open.
func (c pageCursor) far() *logstore.Pos {
	// The far edge is a moment, which names no instance. Read from the far side, it
	// stands at the last place the window holds.
	edge := c.window.edge(c.dir)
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
// (G12). Going older, every instance goes on from the cut as the merge orders it (G11):
// one that read past the cut goes on from the cut itself (position.atCut), or each
// page that other instances fill would read the lines it rejected there again.
//
// A reader that stopped Cut goes on from its stop's edge, though it passed no line, so
// the next page starts past the empty windows it proved (G19, G30). No other reader
// goes on from past cut, so the next page gives the line it left out (G18), a Failed
// one or one at a denied End that the page did not exclude included (G26).
//
// A position is never looser than the one it came with, and an instance that passed
// no line keeps it (G33), but for a result that gave a replaced timestamp again: the
// position it came with names a line that is gone (G19).
//
// A position's sum is its line's own (readerResult.passed), never one taken from a
// record the page capped. Where an instance's last line within the cut is one the
// grep rejected, in the middle of its result, the position is the kept line before it.
//
// The hole a position keeps is the reader's state at the cut: the hole of the
// instance's first line the cut left out, else the result's own where it lies before
// the cut. A position of an instance the view no longer reads, or that c excludes, is
// dropped (G29). Both cursors carry handedOn, the exclusions of the instances still in
// the view (G31).
//
// first is the page being a first page, which no cursor named. Read older, it is the
// window's newest page, whatever Seen positions it holds (G5).
func (c pageCursor) nextCursors(readerResults []readerResult, records []logline.Record, cut *mergePlace, first, viewMoved bool, handedOn []Exclusion, now time.Time) Page {
	// A page with no position reads every instance from the window's edge: nothing lies
	// behind it. A position is a line the pages before passed, kept or not, or one the
	// caller holds (Seen), which lies behind it all the same. One whose instance has
	// nothing left behind it, excluded or gone from the view, still hands on a cursor
	// back, which leads to a page with no lines (G19).
	fromEdge := len(c.positions) == 0
	var back, ahead *string
	polls := false
	switch {
	// Read older, a first page, or a later one from the window's edge, is the window's
	// newest, which polls a live window.
	case (first || fromEdge) && c.dir == logline.Older && c.window.live(now):
		poll := c.pollBack(readerResults)
		poll.excluded = handedOn
		back, polls = new(poll.encode()), true
	case !fromEdge:
		before := c.cursorBack(readerResults)
		before.excluded = handedOn
		back = new(before.encode())
	}
	if after, ok, follow := c.cursorAhead(readerResults, records, cut, viewMoved, now); ok {
		after.excluded = handedOn
		ahead = new(after.encode())
		polls = polls || follow
	}
	return c.pageOf(back, ahead, polls)
}

// pageOf is the place of a page that reads c's way, back and ahead its cursors back
// the way it came and on the way it reads. With polls, the one going newer is a Follow,
// set in place of Next (G5).
func (c pageCursor) pageOf(back, ahead *string, polls bool) Page {
	older, newer := back, ahead
	if c.dir == logline.Older {
		older, newer = ahead, back
	}
	if polls {
		return Page{Prev: older, Follow: newer}
	}
	return Page{Prev: older, Next: newer}
}

// pollBack is the Follow of a live window's newest page read older (nextCursors): the
// cursor back, which reads each instance on past the newest line the page read of it.
// An instance the caller holds a line of (Seen) goes on past that line instead: the
// page read older from it, and cannot tell which newer lines the caller holds, so a
// poll gives them again rather than skip one (G33).
func (c pageCursor) pollBack(readerResults []readerResult) pageCursor {
	out := c.cursorBack(readerResults)
	for _, rr := range readerResults {
		key := keyOf(rr.st)
		if p, ok := c.positions[key]; ok && !c.excludes(rr.st) {
			out.positions[key] = p
		}
	}
	return out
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
	out.positions = map[InstanceKey]position{}
	for _, rr := range readerResults {
		if c.excludes(rr.st) {
			continue
		}
		if rr.first == nil {
			if rr.stop.kind == stopCut {
				// A reader cut before its first line proved the stretch from its start to
				// its edge empty, and lines lie past the edge: it reads back from the edge.
				out.positions[keyOf(rr.st)] = position{Cursor: rr.st.instanceCursor().At(*rr.stop.edge), atCut: true}
			}
			continue
		}
		out.positions[keyOf(rr.st)] = passedPosition(rr.st, *rr.first, nil)
	}
	return out
}

// cursorAhead is the cursor a page hands on the way it reads, its Next read newer and
// its Prev read older, ok for whether it hands one on, and polls for whether that
// cursor is a Follow (nextCursors). A page going newer that reaches a live window's
// end (reachesEnd) polls: each instance reads on from its own last line, so a late
// line is on the next poll (G5, G12).
func (c pageCursor) cursorAhead(readerResults []readerResult, records []logline.Record, cut *mergePlace, viewMoved bool, now time.Time) (out pageCursor, ok, polls bool) {
	// Only a window's newer end is live.
	end := c.reachesEnd(readerResults, cut, viewMoved)
	if end && !(c.dir == logline.Newer && c.window.live(now)) {
		return pageCursor{}, false, false
	}
	positions, moved := c.positionsAhead(readerResults, records, cut)
	out = c
	out.positions, out.moves = positions, 0
	// A Follow that passed no line may be the cursor the page was given (G19).
	if !end && !moved {
		out.moves = (c.moves + 1) % maxMoves
	}
	return out, true, end
}

// reachesEnd is whether a page, its readers' results and cut as cursorAhead takes them,
// reaches the window's end the way c reads: every reader read to its far bound or its
// instance's lines, and nothing cut the page or moved the view (G19). Going newer, a
// live window's end is where the pages poll (G5), and a reader the follow stopped Live
// has reached it.
func (c pageCursor) reachesEnd(readerResults []readerResult, cut *mergePlace, viewMoved bool) bool {
	readToEnd := !slices.ContainsFunc(readerResults, func(rr readerResult) bool {
		return !rr.stop.atEnd() && rr.stop.kind != stopLive && !c.excludes(rr.st)
	})
	return readToEnd && cut == nil && !viewMoved
}

// positionsAhead is where each instance the page read goes on from, the way it reads
// (nextCursors), and whether any passed a line.
func (c pageCursor) positionsAhead(readerResults []readerResult, records []logline.Record, cut *mergePlace) (map[InstanceKey]position, bool) {
	shown := countByInstance(records)
	out := map[InstanceKey]position{}
	moved := false
	for rank, rr := range readerResults {
		if c.excludes(rr.st) {
			continue
		}
		key := keyOf(rr.st)
		within := withinCut(c.dir, rank, cut)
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
		if c.dir == logline.Older && cut != nil && rank != cut.rank && reach != nil && !within(*reach) {
			at := position{Cursor: rr.st.instanceCursor().At(rankedCutPlace(rank, *cut)), atCut: true, hole: owedOlder(rr, shown[key])}
			if came, ok := c.positions[key]; ok && !rr.replaced && came.Pos().Compare(at.Pos()) <= 0 {
				out[key] = came
				continue
			}
			out[key] = at
			moved = true
			continue
		}
		// A reader cut past its last line, whose edge the page reaches, goes on from the
		// edge: the next page starts past the stretch it proved empty, not inside it
		// (G19, G30). A Cut stop cuts the page (cutAtStops), and every line the reader
		// kept lies before its edge, so on the page.
		if edgePast && within(*rr.stop.edge) {
			out[key] = position{Cursor: rr.st.instanceCursor().At(*rr.stop.edge), atCut: true, hole: rr.hole}
			moved = true
			continue
		}
		passed := lastPassed(rr, shown[key], within)
		if passed == nil {
			if p, ok := c.positions[key]; ok {
				out[key] = p
			}
			continue
		}
		out[key] = passedPosition(rr.st, *passed, holeAt(c.dir, rr, shown[key], *passed))
		moved = true
	}
	return out, moved
}

// rankedCutPlace is where the reader ranked rank stands at cut, another reader's, going
// older: reading on from strictly before it, it gives what the merge orders past the
// cut. At the cut's timestamp, a reader ranked after the cut's gives no line and one
// ranked before gives every line, as logline.StreamPos bounds a moment.
func rankedCutPlace(rank int, cut mergePlace) logstore.Pos {
	if rank > cut.rank {
		return logstore.Pos{TS: cut.pos.TS, Ord: 0}
	}
	return logstore.EndOf(cut.pos.TS)
}

// holeAt is the hole an instance owes its next line, going dir on from passed, the last
// line of rr a page passed, nil with none: that of rr's first record the page left out,
// else rr's own where rr read no line past passed. The next page crosses again a hole
// rr crossed past passed. Going older it is owedOlder's.
func holeAt(dir logline.Direction, rr readerResult, shown int, passed logsync.PassedLine) *logline.Gap {
	switch {
	case dir == logline.Older:
		return owedOlder(rr, shown)
	case shown < len(rr.records):
		return rr.records[shown].Gap
	case passed.Pos == rr.last.Pos:
		return rr.hole
	}
	return nil
}

// owedOlder is the hole an instance going older owes once a page shows the first shown
// of rr's records, nil with none: rr's own, else that of the first record the page left
// out that carries one. A hole the next page finds again is joined into it, so what
// matters is a hole found once: a replaced timestamp's, owed its oldest line, or a
// lost gap's below a line an earlier call gave, owed the window's last page (G21, G47).
// rr's own lies above every record the page left out.
func owedOlder(rr readerResult, shown int) *logline.Gap {
	if rr.hole != nil {
		return rr.hole
	}
	for _, rec := range rr.records[shown:] {
		if rec.Gap != nil {
			return rec.Gap
		}
	}
	return nil
}

// withinCut is whether a place of the reader ranked rank lies at or before cut, the
// page's cut, going dir. With no cut, every place does.
func withinCut(dir logline.Direction, rank int, cut *mergePlace) func(logstore.Pos) bool {
	return func(p logstore.Pos) bool {
		return cut == nil || compareMergePlacesIn(dir, mergePlace{rank: rank, pos: p}, *cut) <= 0
	}
}

// lastPassed is the last line of rr a page passed, the way it reads, nil with none:
// the page shows the first shown of rr's records, and within is whether a line of rr
// lies at or before the page's cut that way (withinCut).
func lastPassed(rr readerResult, shown int, within func(logstore.Pos) bool) *logsync.PassedLine {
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
	if within(rr.last.Pos) {
		return rr.last
	}
	return kept
}

// errSeenNotALine refuses a Seen entry that names no line.
var errSeenNotALine = refusal.New(refusal.CodeCursorInvalid, "a seen entry is the cursor of a line a page handed back")

// decodeSeen is each of seen decoded. An entry that is no line cursor is
// cursor-invalid.
func decodeSeen(seen []string) ([]logline.Cursor, error) {
	lines := make([]logline.Cursor, len(seen))
	for i, s := range seen {
		line, err := logline.Decode(s)
		if err != nil {
			return nil, err
		}
		if !line.IsLine() {
			return nil, errSeenNotALine
		}
		lines[i] = line
	}
	return lines, nil
}

// withSeen is c with seen merged into its positions: one line cursor per instance, the
// farther of two for one instance the way c reads standing, the newer beside a Next or
// a Follow. An entry positions a stream and adds none: one for an instance resolved,
// the view's streams, does not hold, or that c excludes, is dropped, so it puts no
// line behind the page (G19). So is one outside the window (resolvedWindow.holds), so
// its instance reads from the window's edge, or goes on from c's own position: a page
// cursor holds no position outside its window (decodeCursor).
func (c pageCursor) withSeen(seen []logline.Cursor, resolved []stream) pageCursor {
	c.positions, c.held = mergeSeen(c.positions, seen, c.dir, func(key InstanceKey, line logline.Cursor) bool {
		i := slices.IndexFunc(resolved, func(st stream) bool { return keyOf(st) == key })
		return i >= 0 && !c.excludes(resolved[i]) && c.window.holds(line.Timestamp)
	})
	return c
}

// mergeSeen is positions with seen merged in, the farther of two lines of one instance
// going dir standing, and held, each instance an entry names. An entry keep rejects is
// dropped; a nil keep drops none. An entry that takes a position's place keeps the hole
// it owes (G21).
func mergeSeen(positions map[InstanceKey]position, seen []logline.Cursor, dir logline.Direction, keep func(InstanceKey, logline.Cursor) bool) (merged map[InstanceKey]position, held map[InstanceKey]bool) {
	if len(seen) == 0 {
		return positions, nil
	}
	merged = make(map[InstanceKey]position, len(positions)+len(seen))
	maps.Copy(merged, positions)
	held = map[InstanceKey]bool{}
	for _, line := range seen {
		key := InstanceKey{ContainerKey: line.ContainerKey, ContainerID: line.ContainerID}
		if keep != nil && !keep(key, line) {
			continue
		}
		held[key] = true
		p, ok := merged[key]
		if ok && comparePosIn(dir, line.Pos(), p.Pos()) <= 0 {
			continue
		}
		merged[key] = position{Cursor: line, hole: p.hole}
	}
	return merged, held
}
