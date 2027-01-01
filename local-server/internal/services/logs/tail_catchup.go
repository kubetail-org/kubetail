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
	"maps"
	"slices"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
)

// catchUp sends each instance's lines up to its edge, in time order, as pages of the
// tail's start cursor, and then stands each reader at its edge for the live part
// (standAtEdge). It names first each instance the tail's probes excluded. It ends
// once every instance has reached its edge, its log's end or the live end of a follow
// another tail shares, is excluded, or is served by no request: a short page proves
// nothing. An instance with no edge, an empty log, has nothing to catch
// up on, and neither has a tail from now: its readers stand at their edges, which
// are in their nodes' own time, so a node's clock behind the desktop's holds back no
// line, and with no edge past the newest line the file held of the instance. A page
// that fails leaves each reader at its place in the pages sent (stand), so a tail
// that a refusal ends sends what the file holds past them (G42).
//
// An instance another tail follows is caught up once its reader has sent what that
// follow has saved, though that is short of its edge. The reader then leaves its edge
// (leaveEdge), and the live part reads on from its place: a reader stood at its edge
// would pass the lines the follow has yet to save.
func (t *tail) catchUp(ctx context.Context, out chan<- TailFrame) error {
	for _, e := range t.excluded {
		if !send(ctx, out, TailFrame{Notice: new(excludedNotice(e))}) {
			return ctx.Err()
		}
	}
	c := t.start
	c.excluded = mergeExclusions(c.excluded, t.excluded)
	fromNow := t.fromNow()
	var streams []stream
	var behind []*tailReader
	for tr := range t.readers() {
		streams = append(streams, tr.r.st)
		if tr.edge != nil && tr.state == readerReading && !c.excludes(tr.r.st) && !fromNow {
			behind = append(behind, tr)
		}
	}
	// A page reads its streams in G11's order of instances.
	slices.SortFunc(behind, func(a, b *tailReader) int { return compareStreams(a.r.st, b.r.st) })
	for _, tr := range behind {
		if tr.owesEdge(c.startOf(tr.r.st)) {
			tr.r.unsaved = &unsavedEdge{line: tr.edgeLine()}
		}
	}
	for len(behind) > 0 {
		next, still, err := t.catchUpPage(ctx, out, c, streams, behind)
		if err != nil {
			t.stand(c, streams, false)
			return err
		}
		c, behind = next, still
	}
	t.stand(c, streams, true)
	return nil
}

// stand ends catching up at c, the cursor past the pages sent, over streams, the
// tail's instances. The tail keeps c's exclusions, and each reader stands where c
// leaves its instance: at its edge once caughtUp, for the live part (standAtEdge), or
// else at its place in c, short of its edge, for the drain of a tail that ends there
// (standAt). Either way it owes the hole a page left it with no position to carry
// (tailReader.owed), and so does a reader c excludes. A reader that left its edge, or
// that c leaves owing its line, or short of an edge that is a moment, owes the stretch
// from where it stands (reader.unsaved). An instance the tail is past stays skipped, though c
// excludes it.
func (t *tail) stand(c pageCursor, streams []stream, caughtUp bool) {
	t.excluded = exclusionsIn(c.excluded, streams)
	for tr := range t.readers() {
		start := c.startOf(tr.r.st)
		start.hole = joinHoles(start.hole, tr.owed)
		e, excluded := c.exclusionOf(tr.r.st)
		switch {
		case tr.state != readerReading && tr.state != readerExcluded:
		case excluded:
			tr.exclude(e, start.hole)
		case t.fromNow():
			tr.standAtEdge(tr.saved)
		case caughtUp:
			tr.standAtEdge(start)
		default:
			// An edge that is a moment has no line to settle while catching up.
			if tr.edge != nil && (tr.r.unsaved != nil || tr.edge.Moment && tr.shortOfMoment(start.at)) {
				// The tail ends here, and its drain may not reach the edge.
				tr.leaveEdge()
			}
			tr.standAt(start)
		}
		if u := tr.r.unsaved; u != nil {
			u.after, u.onLine = tr.r.at, tr.r.from != nil
		}
	}
}

// catchUpPage reads one page of behind, the instances not yet caught up, from c, and
// sends it. It answers the cursor the next page reads from, with the exclusions the
// page made, and those of behind still to catch up. streams is every instance of the
// tail.
//
// An instance is caught up once its reader stopped at its edge or its log's end and the
// page holds every line it read. A reader that owes its edge's line as catching up
// starts (owesEdge) owes it on each page (pageStream.edge) until the page reads a line
// at the edge's place or past it, which carries the stretch unless it is the edge's own
// (reader.meetUnsaved), and passes it within its cut, or gives every line it read. One
// caught up owing it still leaves its edge, as one at a follow's live end does. It then owes every hole its reader passed, one past
// the page's cut too, since no later page walks it. So does an instance the page
// excludes. A reader that stopped at a follow's live end is caught up too, with no edge:
// it reads on live from its place in the cursor, as a later page would, so it crosses
// again any hole past that place.
//
// The page's lines go before the notice of an instance the page excludes (G32), and
// after that of a previous log the cluster no longer serves; the reader keeps the
// finding, so no later read asks for the log again (G22).
func (t *tail) catchUpPage(ctx context.Context, out chan<- TailFrame, c pageCursor, streams []stream, behind []*tailReader) (pageCursor, []*tailReader, error) {
	pq := t.catchUpQuery(c, streams, behind)
	for _, tr := range behind {
		tr.pageLimits.Store(kubelet.FollowLimits(t.s.set.quota, len(behind)))
	}
	var err error
	if pq.readerResults, err = pq.readAll(ctx, pq.readers()); err != nil {
		return pageCursor{}, nil, err
	}
	for i, rr := range pq.readerResults {
		if rr.unserved == nil {
			continue
		}
		behind[i].r.unserved = rr.unserved
		if err := t.nameUnserved(ctx, out, behind[i]); err != nil { // coverage:ignore only a cancel between a page's reads and its notice
			return pageCursor{}, nil, err
		}
	}
	records, cutAt, notices, capped := pq.cutLines()
	notices = append(notices, capped...)
	shown := countByInstance(records)
	excluded, err := pq.excludeStopped(records, nil)
	if err != nil { // coverage:ignore with no view to check, excludeStopped does not fail
		return pageCursor{}, nil, err
	}
	next := pq.cursor
	// An instance the page did not read keeps its place.
	next.positions = map[InstanceKey]position{}
	maps.Copy(next.positions, c.positions)
	positions, _ := pq.cursor.positionsAhead(pq.readerResults, records, cutAt)
	maps.Copy(next.positions, positions)
	// owe leaves tr owing hole, the one its reader passed that no line of the page
	// carried. A page that passed no line of the instance within its cut makes it no
	// position to carry the hole.
	owe := func(tr *tailReader, key InstanceKey, hole *logline.Gap) {
		if p, ok := next.positions[key]; ok {
			p.hole = hole
			next.positions[key] = p
		} else {
			tr.owed = hole
		}
	}
	var still []*tailReader
	for i, rr := range pq.readerResults {
		tr, key := behind[i], keyOf(rr.st)
		sentAll := shown[key] == len(rr.records)
		if p, ok := positions[key]; ok && !rr.owesEdge && p.Pos().Compare(tr.edge.At) >= 0 {
			// The page's reader settled the edge (reader.meetUnsaved), with a line the
			// page passed: at the edge's place or past it, kept or not.
			tr.r.unsaved = nil
		}
		switch {
		case rr.stop.kind == stopReplaced && rr.last == nil:
			// No request serves the instance as the page asked, and the read moved
			// nowhere: the live part reads on from its place, under the view as it
			// resolves then.
			tr.leaveEdge()
		case rr.stop.kind == stopLive && sentAll:
			// The lines up to the edge come live, as the follow saves them.
			tr.leaveEdge()
		case next.excludes(rr.st):
			// The page sent every line the reader read, and no later one walks it.
			owe(tr, key, rr.hole)
		case (rr.stop.kind == stopFar || rr.stop.kind == stopEnd) && sentAll:
			owe(tr, key, rr.hole)
			switch {
			case !rr.owesEdge:
				// The page gave every line the reader read, or owes its hole.
				tr.r.unsaved = nil
			case tr.r.unsaved != nil:
				tr.leaveEdge()
			}
		default:
			still = append(still, tr)
		}
	}
	frames := make([]TailFrame, 0, len(notices)+len(records)+len(excluded))
	notify := func(notices ...Notice) {
		for _, n := range notices {
			frames = append(frames, TailFrame{Notice: &n})
		}
	}
	notify(notices...)
	for i := range records {
		frames = append(frames, TailFrame{Record: &records[i]})
	}
	// A caller drops an excluded instance's lines from its notice on (G32).
	notify(excluded...)
	for _, f := range frames {
		if !send(ctx, out, f) {
			return pageCursor{}, nil, ctx.Err()
		}
	}
	return next, still, nil
}

// catchUpQuery is a page of the tail from c that reads behind, in G11's order of
// instances, each up to its edge, at a page's caps of lines and bytes. Its keep is
// the grep alone, so in the padding too. Each instance reads over the tail's own
// handle, under a page's tries and the instance's limits for the page (demandLimits),
// which read every second whole, so a loud second is not skipped (G38). A reader
// starts with what the tail knows of its previous log (reader.unserved). The page holds
// no handle of its own: the tail gives back its handles when it closes.
func (t *tail) catchUpQuery(c pageCursor, streams []stream, behind []*tailReader) *pageQuery {
	budget := &walkBudget{}
	budget.left.Store(t.s.set.walkBudget)
	pq := &pageQuery{
		req:       FetchRequest{PageSize: MaxPageSize, MaxMessageBytes: t.req.MaxMessageBytes, MaxPageBytes: MaxPageBytesCap, ForModel: t.req.ForModel},
		cursor:    c,
		grep:      t.grep,
		resolved:  resolvedScope{streams: streams},
		reg:       t.reg,
		keep:      t.keep,
		budget:    budget,
		lookBytes: t.s.set.lookBytes,
		covering:  t.s.covering,
	}
	for _, tr := range behind {
		ps := pageStream{stream: tr.r.st, row: tr.r.row, syncer: tr.syncer, far: &tr.edge.At, unserved: tr.r.unserved, catchingUp: true}
		if tr.r.unsaved != nil {
			ps.edge = &tr.r.unsaved.line
		}
		pq.streams = append(pq.streams, ps)
	}
	return pq
}
