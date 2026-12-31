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
	"context"
	"maps"
	"slices"
	"time"

	"github.com/amorey/gobus/conflate"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
)

// catchUp sends each instance's lines up to its edge, in time order, as pages of the
// tail's start cursor, and then stands each reader at its edge for the live part
// (standAtEdge). It names first each instance the tail's probes excluded. It ends
// once every instance has reached its edge or its log's end, or is excluded: a short
// page proves nothing. An instance with no edge, an empty log, has nothing to catch
// up on, and neither has a tail from now: its readers stand at their edges, which
// are in their nodes' own time, so a node's clock behind the desktop's holds back no
// line, and with no edge past the newest line the file held of the instance. A page
// that fails leaves each reader at its place in the pages sent (stand), so a tail
// that a refusal ends sends what the file holds past them (G42). It stamps nothing.
//
// An instance whose follow, another tail's, goes quiet short of its edge is waited for
// no longer than the edge wait: its reader then stands where the follow does, and the
// live part sends what the follow saves later (tailReader.short).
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
	if len(behind) > 0 {
		rows := make([]int64, len(behind))
		for i, tr := range behind {
			rows[i] = tr.r.row
		}
		// One receiver for every page, opened before the first walk, so no commit's
		// ping is missed between two reads.
		rx, err := t.reg.File().ListenForStreamChanges(rows...)
		if err != nil {
			t.stand(c, streams, false)
			return err
		}
		defer rx.Close()
		kept := map[*tailReader]readerResult{}
		for len(behind) > 0 {
			next, still, err := t.catchUpPage(ctx, out, c, streams, behind, rx, kept)
			if err != nil {
				t.stand(c, streams, false)
				return err
			}
			c, behind = next, still
		}
	}
	t.stand(c, streams, true)
	return nil
}

// stand ends catching up at c, the cursor past the pages sent, over streams, the
// tail's instances. The tail keeps c's exclusions, and each reader stands where c
// leaves its instance: at its edge once caughtUp, for the live part (standAtEdge), or
// else at its place in c, short of its edge, for the drain of a tail that ends there
// (standAt). Either way it owes the hole a page left it with no position to carry
// (tailReader.owed), and so does a reader c excludes. An instance the tail is past
// stays skipped, though c excludes it.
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
			tr.standAt(start)
		}
	}
}

// catchUpPage reads one page of behind, the instances not yet caught up, from c, and
// sends it. It answers the cursor the next page reads from, with the exclusions the
// page made, and those of behind still short of their edges. streams is every instance
// of the tail, and rx hears each commit on a row of catching up.
//
// An instance is caught up once its reader stopped at its edge or its log's end and the
// page holds every line it read. It then owes every hole its reader passed, one past
// the page's cut too, since no later page walks it. So does an instance the page
// excludes.
//
// A reader that stopped at the follow's live end is short of its edge, and the lines
// the follow has yet to save may sort before another instance's: the page sends
// nothing, and is read again once that reader's row has a commit. kept holds, for that
// read, the result of each reader whose stop excludes its instance, so a failure is
// asked once (G27). A reader whose follow saves nothing for the edge wait is caught up
// where the follow stands (tailReader.short). The wait runs from the last line the
// follow had saved before the page's walks (followSaved), so a slow read of another
// instance does not lengthen it.
//
// The page's lines go before the notice of an instance the page excludes (G32), and
// after that of a previous log the cluster no longer serves, which the page names
// before any wait; the reader keeps the finding, so no later read asks for the log
// again (G41).
func (t *tail) catchUpPage(ctx context.Context, out chan<- TailFrame, c pageCursor, streams []stream, behind []*tailReader, rx *conflate.Receiver[int64, struct{}], kept map[*tailReader]readerResult) (pageCursor, []*tailReader, error) {
	pq := t.catchUpQuery(c, streams, behind)
	// Read before the walks, so a line a follow saves after its walk shows as progress.
	began := time.Now()
	saved := make([]*logstore.Pos, len(behind))
	for i, tr := range behind {
		saved[i] = t.followSaved(tr)
	}
	readers := pq.readers()
	for i, tr := range behind {
		if rr, ok := kept[tr]; ok {
			readers[i] = keptReader{rr}
		}
	}
	// A kept reader demands nothing, so the page's bytes are shared among the rest.
	for _, tr := range behind {
		tr.pageLimits.Store(kubelet.FollowLimits(t.s.set.quota, len(behind)-len(kept)))
	}
	var err error
	if pq.readerResults, err = pq.readAll(ctx, readers); err != nil {
		return pageCursor{}, nil, err
	}
	// Named before any wait for another reader's follow.
	for i, rr := range pq.readerResults {
		if rr.unserved == nil {
			continue
		}
		behind[i].r.unserved = rr.unserved
		if err := t.nameUnserved(ctx, out, behind[i]); err != nil { // coverage:ignore only a cancel between a page's reads and its notice
			return pageCursor{}, nil, err
		}
	}
	waiting := map[int64]*tailReader{}
	for i, rr := range pq.readerResults {
		tr := behind[i]
		if rr.stop.kind != stopLive {
			tr.waitUntil = time.Time{}
			continue
		}
		if tr.short {
			continue
		}
		if tr.waitUntil.IsZero() || savedSince(tr.waitAt, saved[i]) {
			tr.waitAt, tr.waitUntil = saved[i], began.Add(t.s.set.edgeWait)
		}
		waiting[tr.r.row] = tr
	}
	if len(waiting) > 0 {
		if err := t.awaitCommit(ctx, rx, waiting); err != nil { // coverage:ignore only a cancel between the page's reads and the follow's next commit
			return pageCursor{}, nil, err
		}
		stillWaiting := func(tr *tailReader) bool { return !tr.short }
		if slices.ContainsFunc(slices.Collect(maps.Values(waiting)), stillWaiting) {
			for i, rr := range pq.readerResults {
				if _, ok := rr.exclusion(); ok {
					kept[behind[i]] = rr
				}
			}
			return c, behind, nil
		}
	}
	// A page that is sent moves the cursor, which a kept result was read from.
	clear(kept)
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
		switch {
		case rr.stop.kind == stopReplaced && rr.last == nil:
			// No request serves the instance as the page asked, and the read moved
			// nowhere: the live part reads on from its place, under the view as it
			// resolves then.
			tr.edge = nil
		case next.excludes(rr.st):
			// The page sent every line the reader read, and no later one walks it.
			owe(tr, key, rr.hole)
		case rr.stop.kind == stopLive && tr.short && sentAll:
		case (rr.stop.kind == stopFar || rr.stop.kind == stopEnd) && sentAll:
			tr.short = false
			owe(tr, key, rr.hole)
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

// keptReader gives again the result of a reader whose page catching up did not send,
// and reads nothing.
type keptReader struct {
	res readerResult
}

func (r keptReader) next(context.Context, int) (readerResult, error) {
	return r.res, nil
}

// awaitCommit waits until the follow of a reader of waiting, those a page's follows
// hold short of their edges, has saved a line, or the first of their waits has
// passed. rx wakes it at each commit on a row. It marks short each reader whose wait
// has passed with no line its follow saved since the wait began.
func (t *tail) awaitCommit(ctx context.Context, rx *conflate.Receiver[int64, struct{}], waiting map[int64]*tailReader) error {
	var first time.Time
	for _, tr := range waiting {
		if first.IsZero() || tr.waitUntil.Before(first) {
			first = tr.waitUntil
		}
	}
	wctx, cancel := context.WithDeadline(ctx, first)
	defer cancel()
	saved := func(tr *tailReader) bool { return savedSince(tr.waitAt, t.followSaved(tr)) }
	for {
		e, err := rx.RecvContext(wctx)
		if err != nil && wctx.Err() == nil {
			// The file closed, which ends the receiver, and the next read says so.
			return nil
		}
		if tr := waiting[e.Key]; err != nil || tr != nil && saved(tr) {
			break
		}
	}
	if err := ctx.Err(); err != nil { // coverage:ignore only a cancel between the page's reads and the follow's next commit
		return err
	}
	now := time.Now()
	for _, tr := range waiting {
		if !tr.waitUntil.After(now) && !saved(tr) {
			tr.short = true
		}
	}
	return nil
}

// followSaved is the last line tr's follow has saved, nil with none.
func (t *tail) followSaved(tr *tailReader) *logstore.Pos {
	var c coverer = tr.syncer
	if t.s.covering != nil {
		c = t.s.covering(tr.r.row, c)
	}
	return c.FollowSaved()
}

// savedSince is whether a follow whose last saved line was was, nil with none, has
// saved a line since: now is its last saved line. A follow that started again has
// saved none.
func savedSince(was, now *logstore.Pos) bool {
	return now != nil && (was == nil || *now != *was)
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
		pq.streams = append(pq.streams, pageStream{stream: tr.r.st, row: tr.r.row, syncer: tr.syncer, far: &tr.edge.At, unserved: tr.r.unserved, catchingUp: true})
	}
	return pq
}
