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
	"maps"
	"math"
	"slices"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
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
// is open (farIn).
func (c pageCursor) far() *logstore.Pos {
	return c.farIn(c.dir, c.owedIn(c.dir))
}

// farIn is the far bound of a read going dir that owes left lines of the counted
// padding it moves into: the window's edge that way, nil when it is open. Toward a
// counted padding that owes lines, the lines end each reader in its place (reader.pad):
// going older the bound is open, and going newer it is the first page's clock, or Until
// past it. Past that a counted After fills by polls, so the bound is open once the
// pages have reached the window's live end (follow). Once the padding owes none it is
// the range's bound. Toward a padding whose edge a first page found, it is the moment
// of the edge's line, which the page cuts at the line itself (cutAtEdge), or the
// range's bound where the padding holds no line.
func (c pageCursor) farIn(dir logline.Direction, left int) *logstore.Pos {
	w := c.window
	// The far edge is a moment, which names no instance. Read from the far side, it
	// stands at the last place the window holds.
	edge := w.edgeBehind(dir.Back())
	found := c.edgeToward(dir)
	switch {
	case found != nil && found.line != nil:
		edge = momentBound(found.line.Timestamp)
	case found != nil, w.counted(dir) == 0 || left == 0:
		// The range's bound.
	case dir == logline.Older, c.follow:
		return nil
	default:
		edge = momentBound(w.countedAfterEnd())
	}
	if edge.At.IsZero() {
		return nil
	}
	return new(logline.StreamPos(edge, logline.Cursor{}, dir.Back()))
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
//
// first is the page being a first page, which no cursor named. Read older, it is the
// window's newest page, whatever Seen positions it holds (G5). c then holds what the
// page found of its counted padding behind (joinPadding).
func (c pageCursor) nextCursors(readerResults []readerResult, records []logline.Record, cut *mergePlace, first, viewMoved bool, handedOn []Exclusion, now time.Time) Page {
	// A page with no position reads every instance from the window's edge: nothing lies
	// behind it. A position is a line the pages before passed, kept or not, or one the
	// caller holds (Seen), which lies behind it all the same. One whose instance has
	// nothing left behind it, excluded or gone from the view, still hands on a cursor
	// back, which leads to a page with no lines (G19). A later page with no position
	// began at the range's bound, so a counted padding behind it is unread: it hands on
	// a cursor back too.
	fromEdge := len(c.positions) == 0
	var back, ahead *string
	polls := false
	// A counted After's edge the cursor holds a line of lies newer than any later page.
	e := c.edgeToward(c.dir.Back())
	newest := first || fromEdge && (e == nil || e.line == nil)
	switch {
	// Read older, a first page, or a later one from the window's edge, is the window's
	// newest, which polls a live window.
	case newest && c.dir == logline.Older && c.live(now):
		poll := c.pollBack(readerResults)
		poll.excluded = handedOn
		back, polls = new(poll.encode()), true
	case !fromEdge, !first && c.holdsPaddingBehind():
		before := c.cursorBack(readerResults)
		before.excluded = handedOn
		back = new(before.encode())
	}
	if after, ok, follow := c.cursorAhead(readerResults, records, cut, first, viewMoved, now); ok {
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
//
// An instance whose newest line lies in a counted Before reads on from Since: what it
// writes there now is late, beyond the count, or older than the count's lines (G3).
func (c pageCursor) pollBack(readerResults []readerResult) pageCursor {
	out := c.cursorBack(readerResults)
	for _, rr := range readerResults {
		key := keyOf(rr.st)
		if p, ok := out.positions[key]; ok && c.inPaddingBehind(logline.Newer, p) {
			delete(out.positions, key)
		}
		if p, ok := c.positions[key]; ok && !c.excludes(rr.st) {
			out.positions[key] = p
		}
	}
	out.follow = true
	return out
}

// cursorBack is the cursor a page hands on back the way it came: its Prev read newer,
// its Next read older. Each instance reads back from strictly before the first line its
// reader read. The reader went on from the instance's last line passed, so what lies
// back is what earlier pages passed, and what lies ahead is a line the grep rejects,
// one on the page or one past it. An instance whose reader reached its bound with no
// line has none ahead inside the window, so it reads from the window's edge. One cut
// with no line reads back from its stop's edge (position.atCut).
//
// The cursor stands where the page began, so it has passed of each counted padding
// what c has (G3). Its edge behind a counted padding is the range's bound (edgeBehind),
// short of the padding lines an instance passed: an instance with no line ahead reads
// back from its own position instead, every line of its timestamp included.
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
			p, ok := c.positions[keyOf(rr.st)]
			switch {
			case rr.stop.kind == stopCut:
				// A reader cut before its first line proved the stretch from its start to
				// its edge empty, and lines lie past the edge: it reads back from the edge.
				out.positions[keyOf(rr.st)] = position{Cursor: rr.st.instanceCursor().At(*rr.stop.edge), atCut: true}
			case ok && c.window.counted(c.dir) != 0:
				out.positions[keyOf(rr.st)] = position{Cursor: rr.st.instanceCursor().At(wholeMoment(p.Pos(), out.dir)), atCut: true}
			}
			continue
		}
		out.positions[keyOf(rr.st)] = position{Cursor: rr.st.instanceCursor().At(rr.first.Pos), sum: rr.first.Sum, hasSum: rr.first.HasSum}
	}
	return out
}

// cursorAhead is the cursor a page hands on the way it reads, its Next read newer and
// its Prev read older, ok for whether it hands one on, and polls for whether that
// cursor is a Follow (nextCursors). A page going newer that reaches a live window's
// end (reachesEnd) polls: each instance reads on from its own last line, so a late
// line is on the next poll (G5, G12).
//
// It has passed of the counted padding ahead the lines of it the page shows more, never
// more than its count, and of the one behind the lines of it the page shows less. A
// page that shows the last line the padding ahead owes, or reaches the edge the first
// page found of it, is at the window's end (G3).
//
// An instance leaves a counted padding behind whose edge the cursor holds once the page
// shows every line its reader found there (leftPadding). Its position inside the
// padding is then dropped, so it reads on from the range's bound: a line it writes in
// the padding now is late, beyond the count (G3, G12). A padding with no edge is an
// After still filling, which a late line is one of.
//
// first is the page being a first page. One that read its counted padding behind
// places each instance it leaves a padding line of, and shows none of, at the edge's
// line (edgePlace).
func (c pageCursor) cursorAhead(readerResults []readerResult, records []logline.Record, cut *mergePlace, first, viewMoved bool, now time.Time) (out pageCursor, ok, polls bool) {
	back := c.dir.Back()
	ahead, behind := c.paddingIn(records)
	out = c.withPassed(c.dir, min(c.passedIn(c.dir)+ahead, c.window.counted(c.dir)))
	out = out.withPassed(back, max(c.passedIn(back)-behind, 0))
	// Only a window's newer end is live.
	end := c.reachesEnd(readerResults, records, cut, viewMoved)
	if end && !(c.dir == logline.Newer && out.live(now)) {
		return pageCursor{}, false, false
	}
	positions, moved := c.positionsAhead(readerResults, records, cut)
	shown := countByInstance(records)
	e := c.edgeToward(back)
	for rank, rr := range readerResults {
		key := keyOf(rr.st)
		p, placed := positions[key]
		switch {
		case c.excludes(rr.st):
		case e != nil && c.leftPadding(rr, shown[key]):
			if placed && c.inPaddingBehind(c.dir, p) {
				delete(positions, key)
				moved = true
			}
		case !placed && first && e != nil && e.line != nil:
			positions[key] = position{Cursor: rr.st.instanceCursor().At(edgePlace(c.dir, rank, e.mergePlace(readerResults))), atCut: true}
		}
	}
	out.positions, out.moves = positions, 0
	switch {
	case end:
		// A Follow that passed no line may be the cursor the page was given (G19).
		out.follow = true
	case !moved:
		out.moves = (c.moves + 1) % maxMoves
	}
	return out, true, end
}

// leftPadding is whether rr's instance, the first shown of whose records a page shows,
// has no line left in the counted padding behind c: the page shows each one its reader
// found there, and the reader read past the padding, or to the end of its lines or its
// far bound.
func (c pageCursor) leftPadding(rr readerResult, shown int) bool {
	behind := sideIn(c.dir.Back())
	if shown < len(rr.records) {
		return c.window.side(rr.records[shown].Timestamp.UnixNano()) != behind
	}
	return rr.stop.kind == stopEnd || rr.stop.kind == stopFar
}

// inPaddingBehind is whether p lies in the counted padding behind a read going dir.
func (c pageCursor) inPaddingBehind(dir logline.Direction, p position) bool {
	back := dir.Back()
	return c.window.counted(back) != 0 && c.window.side(p.Timestamp.UnixNano()) == sideIn(back)
}

// holdsPaddingBehind is whether the counted padding behind c may hold a line: it has a
// count, and the first page did not find it empty.
func (c pageCursor) holdsPaddingBehind() bool {
	back := c.dir.Back()
	e := c.edgeToward(back)
	return c.window.counted(back) != 0 && (e == nil || e.line != nil)
}

// passedIn is how many lines of the counted padding a read going dir moves into lie
// between the range's bound and c's place.
func (c pageCursor) passedIn(dir logline.Direction) int {
	if dir == logline.Older {
		return c.passedBefore
	}
	return c.passedAfter
}

// withPassed is c having passed n lines of the counted padding a read going dir moves
// into.
func (c pageCursor) withPassed(dir logline.Direction, n int) pageCursor {
	if dir == logline.Older {
		c.passedBefore = n
	} else {
		c.passedAfter = n
	}
	return c
}

// owedIn is the lines the counted padding a read going dir moves into still owes past
// c's place: its count less those passed, and 0 for a padding the pages do not count
// (countedIn).
func (c pageCursor) owedIn(dir logline.Direction) int {
	return max(c.countedIn(dir)-c.passedIn(dir), 0)
}

// reachesEnd is whether a page, its readers' results, records and cut as cursorAhead
// takes them, reaches the window's end the way c reads: every reader read to its far
// bound or its instance's lines, or the page shows the last line the counted padding
// ahead owes, or reaches the edge a first page found of it, and nothing cut the page
// or moved the view (G3, G19). Going newer, a live window's end is where the pages
// poll (G5), and a reader the follow stopped Live has reached it.
func (c pageCursor) reachesEnd(readerResults []readerResult, records []logline.Record, cut *mergePlace, viewMoved bool) bool {
	readToEnd := !slices.ContainsFunc(readerResults, func(rr readerResult) bool {
		return rr.stop.kind != stopFar && rr.stop.kind != stopEnd && rr.stop.kind != stopLive && !c.excludes(rr.st)
	})
	// Toward a padding's edge, a page nothing cut has reached it: cut drops the lines
	// past the edge, and with them the place it would end at.
	atEnd := c.showsCountEnd(records) || c.edgeToward(c.dir) != nil
	return (readToEnd || atEnd) && cut == nil && !viewMoved
}

// showsCountEnd is whether records, a page's lines, hold the last line the counted
// padding ahead owes: the window's end (G3).
func (c pageCursor) showsCountEnd(records []logline.Record) bool {
	ahead, _ := c.paddingIn(records)
	owed := c.owedIn(c.dir)
	return owed > 0 && ahead == owed
}

// paddingEdge is where the counted padding a first page read behind it ends: the
// window's edge on that side, which every later page keeps to (G3).
type paddingEdge struct {
	// after is whether the padding is After's, not Before's.
	after bool
	// line is the padding's farthest line, nil where it holds none: the window then
	// ends at the range's bound.
	line *logline.Cursor
}

// mergePlace is e's line in the merge of readerResults, the first page's own, one of
// which read the line.
func (e paddingEdge) mergePlace(readerResults []readerResult) mergePlace {
	return mergePlace{rank: ranksOf(readerResults)[e.instance()], pos: e.line.Pos()}
}

// instance is the instance of e's line.
func (e paddingEdge) instance() instanceKey {
	return instanceKey{ContainerKey: e.line.ContainerKey, ContainerID: e.line.ContainerID}
}

// compareStream orders st against the instance of e's line as G11 breaks a tie
// (compareStreams). resolved is the view's streams, the excluded among them. An
// instance the view holds no more is one no request serves: older than its container's
// others.
func (e paddingEdge) compareStream(st stream, resolved []stream) int {
	key := e.instance()
	if keyOf(st) == key {
		return 0
	}
	if i := slices.IndexFunc(resolved, func(o stream) bool { return keyOf(o) == key }); i >= 0 {
		return compareStreams(st, resolved[i])
	}
	return cmp.Or(
		logline.CompareNames(keyOf(st).ContainerKey, key.ContainerKey),
		cmp.Compare(st.age(), 0),
		cmp.Compare(st.gen.instance, key.ContainerID),
	)
}

// compareIn orders pos, a line of st, against e's line as a read going dir meets them,
// as the merge orders them (G11): above 0 is past the edge. resolved is the view's
// streams (compareStream).
func (e paddingEdge) compareIn(dir logline.Direction, pos logstore.Pos, st stream, resolved []stream) int {
	edge := e.line.Pos()
	order := cmp.Or(cmp.Compare(pos.TS, edge.TS), e.compareStream(st, resolved), cmp.Compare(pos.Ord, edge.Ord))
	if dir == logline.Older {
		return -order
	}
	return order
}

// readsBothWays is whether c, a first page's cursor, has a counted padding behind it,
// which the page reads both ways from the range's bound (readBothWays). No later page
// reads it again: the padding ends where the first page found (G3).
func (c pageCursor) readsBothWays() bool {
	return c.window.counted(c.dir.Back()) != 0
}

// edgeToward is the edge a first page found of the counted padding a read going dir
// moves into, nil with none.
func (c pageCursor) edgeToward(dir logline.Direction) *paddingEdge {
	if c.padEdge == nil || c.padEdge.after != (dir == logline.Newer) {
		return nil
	}
	return c.padEdge
}

// countedIn is the counted padding a read going dir moves into that the pages count
// their way through (owedIn): the window's (resolvedWindow.counted), and 0 once the
// first page found the padding's edge, which bounds it in place of a count.
func (c pageCursor) countedIn(dir logline.Direction) int {
	if c.edgeToward(dir) != nil {
		return 0
	}
	return c.window.counted(dir)
}

// paddingIn is how many of records lie in the counted padding ahead of c and in the one
// behind it, each 0 where the pages do not count it (countedIn).
func (c pageCursor) paddingIn(records []logline.Record) (ahead, behind int) {
	ahead, behind = c.window.paddingIn(c.dir, records)
	if c.countedIn(c.dir) == 0 {
		ahead = 0
	}
	if c.countedIn(c.dir.Back()) == 0 {
		behind = 0
	}
	return ahead, behind
}

// cutAtEdge is records, merged the way c reads, cut before the first line past the edge
// a first page found of the padding ahead, and whether it cut any: the window ends at
// the edge (G3). The edge's line is ordered among the readers' as the merge would order
// it, whether or not a reader reads its instance (compareStream).
func (c pageCursor) cutAtEdge(records []logline.Record, readerResults []readerResult, resolved []stream) ([]logline.Record, bool) {
	e := c.edgeToward(c.dir)
	if e == nil || e.line == nil {
		return records, false
	}
	streams := make(map[instanceKey]stream, len(readerResults))
	for _, rr := range readerResults {
		streams[keyOf(rr.st)] = rr.st
	}
	past := slices.IndexFunc(records, func(rec logline.Record) bool {
		return e.compareIn(c.dir, logline.CursorOf(rec).Pos(), streams[keyOfRecord(rec)], resolved) > 0
	})
	if past < 0 {
		return records, false
	}
	return records[:past], true
}

// edgePlace is where the reader ranked rank stands at edge, another reader's line
// where a first page's counted padding behind ends: reading on the way dir from
// strictly past it, it gives what the merge orders at or past edge (G11). At the
// edge's timestamp, a reader ranked after the edge's gives every line going newer and
// none going older, and one ranked before the reverse.
func edgePlace(dir logline.Direction, rank int, edge mergePlace) logstore.Pos {
	if dir == logline.Older {
		return cutPlace(rank, edge)
	}
	if rank > edge.rank {
		return beforeMoment(edge.pos.TS)
	}
	return logstore.Pos{TS: edge.pos.TS, Ord: math.MaxInt}
}

// wholeMoment is the cut place from which a read going dir gives every line of p's
// timestamp, and those past it.
func wholeMoment(p logstore.Pos, dir logline.Direction) logstore.Pos {
	if dir == logline.Older {
		return logstore.Pos{TS: p.TS, Ord: math.MaxInt}
	}
	return beforeMoment(p.TS)
}

// beforeMoment is the cut place from which a read going newer gives every line stamped
// ts: past every line of the nanosecond before, or at the first moment a line can be
// stamped at, which has none before it, the place before its ordinal 0 (isCutPlace).
func beforeMoment(ts int64) logstore.Pos {
	if ts == math.MinInt64 {
		return logstore.Pos{TS: ts, Ord: -1}
	}
	return logstore.Pos{TS: ts - 1, Ord: math.MaxInt}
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
			at := position{Cursor: rr.st.instanceCursor().At(cutPlace(rank, *cut)), atCut: true, hole: owedOlder(rr, shown[key])}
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
		// (G19, G30). A Cut stop cuts the page, and every line the reader kept lies
		// before its edge, so on the page. A page that ends its window at its count has
		// no cut (pageQuery.cut): the edge lies past the window's end, and the reader
		// goes on from its last line on the page.
		if edgePast && withinCut != nil && withinCut(*rr.stop.edge) {
			out[key] = position{Cursor: rr.st.instanceCursor().At(*rr.stop.edge), atCut: true, hole: rr.hole}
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
		out[key] = position{Cursor: rr.st.instanceCursor().At(passed.Pos), sum: passed.Sum, hasSum: passed.HasSum, hole: holeAt(c.dir, rr, shown[key], *passed)}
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
// the view's streams, does not hold is dropped. So is one outside the window
// (holdsSeen), so its instance reads from the window's edge, or goes on from c's own
// position: a page cursor holds no position outside its window (decodeCursor).
func (c pageCursor) withSeen(seen []logline.Cursor, resolved []stream) pageCursor {
	c.positions = mergeSeen(c.positions, seen, c.dir, func(key instanceKey, line logline.Cursor) bool {
		i := slices.IndexFunc(resolved, func(st stream) bool { return keyOf(st) == key })
		return i >= 0 && c.holdsSeen(line, resolved[i], resolved)
	})
	return c
}

// mergeSeen is positions with seen merged in, the farther of two lines of one instance
// going dir standing. An entry keep rejects is dropped; a nil keep drops none. An entry
// that takes a position's place keeps the hole it owes (G21).
func mergeSeen(positions map[instanceKey]position, seen []logline.Cursor, dir logline.Direction, keep func(instanceKey, logline.Cursor) bool) map[instanceKey]position {
	if len(seen) == 0 {
		return positions
	}
	merged := make(map[instanceKey]position, len(positions)+len(seen))
	maps.Copy(merged, positions)
	for _, line := range seen {
		key := instanceKey{ContainerKey: line.ContainerKey, ContainerID: line.ContainerID}
		if keep != nil && !keep(key, line) {
			continue
		}
		p, ok := merged[key]
		if ok && comparePosIn(dir, line.Pos(), p.Pos()) <= 0 {
			continue
		}
		merged[key] = position{Cursor: line, hole: p.hole}
	}
	return merged
}

// holdsSeen is whether c's window holds line, a Seen entry of st: in its range, in a
// span of padding, or in a counted padding up to the edge a first page found of it, as
// the merge of resolved, the view's streams, orders the edge's moment (G11).
func (c pageCursor) holdsSeen(line logline.Cursor, st stream, resolved []stream) bool {
	if c.window.holds(line.Timestamp) {
		return true
	}
	dir := logline.Newer
	if c.window.side(line.Timestamp.UnixNano()) == sideBefore {
		dir = logline.Older
	}
	e := c.edgeToward(dir)
	return e != nil && e.line != nil && e.compareIn(dir, line.Pos(), st, resolved) <= 0
}

// cutAtCount is records, merged the way c reads, cut after the last line the counted
// padding ahead still owes: the window's end (G3).
func (c pageCursor) cutAtCount(records []logline.Record) []logline.Record {
	owed := c.owedIn(c.dir)
	if owed == 0 {
		return records
	}
	n := 0
	for i, rec := range records {
		if c.window.side(rec.Timestamp.UnixNano()) != sideIn(c.dir) {
			continue
		}
		if n++; n == owed {
			return records[:i+1]
		}
	}
	return records
}
