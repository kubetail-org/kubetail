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
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// coverer is the reader's side of its instance's syncer: a *logsync.Handle, or a
// script in a test.
type coverer interface {
	Cover(ctx context.Context, d logsync.Demand) (logsync.Outcome, error)
	Walked()
	FollowSaved() *logstore.Pos
}

// lineReader is what a page reads one stream's lines through: a reader, or a script in
// a test.
type lineReader interface {
	next(ctx context.Context, n int) (readerResult, error)
}

// A reader hands out one stream's saved lines from a place, newer or older. It reads
// the file and never writes it. At a gap it sends its syncer a demand and walks again
// when the demand ends. A page and a tail walk the file the same way; a tail's reader
// goes on at the live end.
type reader struct {
	file   logsync.File
	syncer coverer
	// st is the instance read, which names each record, and row its row in the file.
	st  stream
	row int64
	// at is where the reader stands. Either way it reads, its next line is the first
	// past at, and never the one at at.
	at  logstore.Pos
	dir logline.Direction
	// far is the caller's far bound, nil for none: the last place the reader may read,
	// included. A logline.StreamPos is a place a read starts strictly past, so the two
	// agree only for an inclusive moment, whose bound sits at an ordinal no line holds.
	// Every bound a page gives is one (pageCursor.far).
	far *logstore.Pos
	// pad is the counted padding ahead, nil with none. Its last line ends the reader as
	// a far bound does.
	pad  *padCount
	keep func(ts int64, message string) bool
	// up is the first line the instance's read the other way found, going newer from
	// the place this one starts at, nil with none: a demand at that place links up to it
	// (logsync.Demand.Up).
	up *logstore.Pos
	// from is the line the reader goes on from, nil when it starts at no line.
	from *logsync.PassedLine
	// hole is a hole the reader owes a line it has not given yet: one it passed with
	// lines the test rejected, a replaced timestamp's, or that of a tail's edge that is
	// a moment with no line. Going older it is owed the oldest line kept at or past its
	// Before, and one with none such ahead, a lost gap below a line an earlier call gave,
	// is owed to the window's last page (holesLeft).
	hole *logline.Gap
	// proved is the ranges the last demand proved empty, which the next walk alone
	// crosses.
	proved []logsync.Proved
	// budget is the page's walk budget, that of a first page's counted padding behind
	// for its read, or that of a live reader's turn.
	budget *walkBudget
	// replaced is the chunks marked replaced the walk meets, as its file read holds
	// them (meetReplaced).
	replaced []logstore.Chunk
	// entered is the replaced timestamps a walk going newer entered from outside, whose
	// holes the reader owes once it reads a line at or past them (reachReplaced).
	entered []int64
	// lookBytes is what one look for a hole may read.
	lookBytes int64
	// lookFrom is where the reader's first call looks back from, going newer, for the
	// hole before its first line (lookBack), nil with no look to make.
	lookFrom *logstore.Pos
	// looked is where the reader made that look, for a tail's reader to make it again
	// (lookAgain), nil once it has handed out a line.
	looked *logstore.Pos
	// past is whether the instance has nothing for the reader's caller: a previous one
	// that finished before the stretch the reader reads (pageQuery.past). A read of it
	// that ends Ended or Failed is no news, so it stops the reader at End with no cause.
	past bool
	// unserved is the instance's previous log once a demand, or a tail's probe, found
	// the cluster no longer serves it, nil until then. The file's lines are then all there is of it.
	unserved *unservedLog
	// draining is a tail's reader sending what the file holds of its instance
	// (tail.drain): it demands no gap, and crosses each as a lost one (lostToDrain).
	draining bool
}

// unservedLog is a previous log the cluster no longer serves, as a reader met it: at
// is where the log breaks off for the reader, the edge its demand reached or with none
// the place the demand read from, and cause is why.
type unservedLog struct {
	at    logstore.Pos
	cause error
}

// unservedBy is the previous log o, an Ended demand's outcome from at, found the
// cluster no longer serves, nil where it ended for another reason.
func unservedBy(o logsync.Outcome, at logstore.Pos) *unservedLog {
	if rf, _ := refusal.As(o.Cause); rf.Code != refusal.CodeStreamSkipped {
		return nil
	}
	if o.Edge != nil {
		at = *o.Edge
	}
	return &unservedLog{at: at, cause: o.Cause}
}

// padCount is a counted padding a reader moves into: beyond is whether a line stamped
// ts lies in it, and left the lines of it the reader may still read.
type padCount struct {
	beyond func(ts int64) bool
	left   int
}

// filled is whether p is a padding whose lines are all taken.
func (p *padCount) filled() bool { return p != nil && p.left == 0 }

// stop is why a reader's walk stopped. edge is where a Cut, a Failed or a Replaced
// walk stopped, nil when it proved nothing, which a Cut never is; cause says why it
// stopped Cut, End or Failed.
type stop struct {
	kind  stopKind
	edge  *logstore.Pos
	cause error
}

type stopKind int

const (
	// stopFull is the reader having the n lines asked for.
	stopFull stopKind = iota
	// stopFar is the reader reaching the caller's far bound.
	stopFar
	// stopEnd is the stream giving no more this way.
	stopEnd
	// stopCut is the syncer reading no further for this caller: a limit, a loud second,
	// or the walk's byte budget.
	stopCut
	// stopFailed is the syncer's tries spent.
	stopFailed
	// stopReplaced is the mirror no longer showing the instance where the read asked
	// for it. It cuts the page at its edge as stopCut does, so the next page resolves
	// again; it is not stopEnd.
	stopReplaced
	// stopLive is the reader at the live end: the follow has saved every line it
	// received. A page ends there; a tail waits for the next commit.
	stopLive
)

// readerResult is how one call of a reader went: its lines in its direction's order,
// and why it stopped.
type readerResult struct {
	st      stream
	records []logline.Record
	// passed holds each record's line as the file stores it: a sum taken from the
	// record would be of a message the page may cap or redact.
	passed []logsync.PassedLine
	stop   stop
	// unserved is the previous log the reader found the cluster no longer serves, nil
	// with none. Its lines are what the file holds, and the page names it (G22).
	unserved *unservedLog
	// past is whether the instance has nothing for the page (reader.past): the page
	// names no log of it and counts it toward no refusal.
	past bool
	// first and last are the first and the last line it read, kept or not, which the
	// cursor goes on from. Nil when it read none.
	first, last *logsync.PassedLine
	// hole is a hole it passed that no kept line carried, nil with none. The cursor
	// keeps it for the next page, and the window's last page names it in a notice.
	hole *logline.Gap
	// replaced is the call giving a replaced timestamp again. Its lines then stand in
	// place of the position the reader came with, which names a line that is gone.
	replaced bool
	// chunks are the chunks its records came from, oldest first, which a page stamps
	// up to its cut.
	chunks []logstore.Chunk
}

// next is up to n lines the caller's test keeps, and why the walk stopped. It walks the
// file, demands each gap it meets that is live or the follow's, and walks again, until
// it has n lines or another stop. After each walk it tells the syncer it has walked.
//
// A walk is one read transaction, so it sees one state of the file. It crosses from one
// span to the next only through a link, a lost gap or a range the last demand proved,
// and never passes a line it did not read. A walk that spends the page's byte budget,
// which its readers share, stops Cut at its last line, unless it has reached its far
// bound. It reads at least one line first, so a page whose budget another reader spent
// still moves.
//
// Each walk first looks for the line it goes on from. Where a chunk marked replaced
// begins at that line's timestamp, and the file holds no line at its position with its
// sum, a read that did not join has replaced that timestamp's lines. The walk then
// gives every line of the timestamp again, from its far side in the reader's direction
// (G47). The check is the reader's own, so it holds whoever caused the read: its own
// demand, another caller's, or the follow. With no sum, the position alone is checked.
//
// A hole belongs to the later in time of the two lines it lies between, whichever way
// the walk reads (passHole, G21). A replaced timestamp's is its oldest line's. Going
// older the reader meets that line last, and owes the hole until it gives it.
//
// Going newer, the reader owes a hole it crossed to the next line it keeps, and a
// call that keeps no line past the hole reports it (readerResult.hole). Going older,
// the hole goes to the last line the call kept.
func (r *reader) next(ctx context.Context, n int) (readerResult, error) {
	at, from, proved, hole, lookFrom, entered := r.at, r.from, r.proved, r.hole, r.lookFrom, slices.Clone(r.entered)
	res, err := r.walkAndLook(ctx, n)
	if err != nil {
		// A call that fails hands out no line, so the reader stays where it stood, with
		// the ranges, the holes and the look it was owed, and no range a demand of this
		// call proved.
		r.at, r.from, r.proved, r.hole, r.lookFrom, r.entered = at, from, proved, hole, lookFrom, entered
		return readerResult{}, err
	}
	return res, nil
}

// walkAndLook is walkToStop with its looks for a hole below the oldest line the reader
// hands out (lookBack): from its start going newer, once, and from where each call
// that kept a line stopped going older. A look from the start that met a live gap
// looks again once the walk finds the cluster no longer serves the log: the gap is
// then lost.
func (r *reader) walkAndLook(ctx context.Context, n int) (readerResult, error) {
	start := r.lookFrom
	if err := r.lookFromStart(ctx); err != nil {
		return readerResult{}, err
	}
	res, err := r.walkToStop(ctx, n)
	if err != nil {
		return readerResult{}, err
	}
	if start != nil && r.unserved != nil {
		h, err := r.lookBack(ctx, *start)
		if err != nil {
			return readerResult{}, err
		}
		if len(res.records) > 0 {
			res.records[0].Gap = joinHoles(h, res.records[0].Gap)
		} else {
			r.hole = joinHoles(h, r.hole)
		}
	}
	if r.dir == logline.Older && len(res.records) > 0 {
		h, err := r.lookBack(ctx, r.at)
		if err != nil {
			return readerResult{}, err
		}
		r.passHole(&res, h)
		if err := r.settleOwed(ctx, &res); err != nil {
			return readerResult{}, err
		}
	}
	res.hole = r.hole
	return res, nil
}

// walkOn is one walk of a tail's reader past its place: up to n lines the caller's
// test keeps, and the demand to send at the gap it stopped at, nil with none. A walk
// that spends the reader's budget stops Cut, to walk on at the next call. The
// tail sends the demand, and the reader walks again once it is answered. Its first
// walk looks for the hole below its first line, as next does. A walk that fails ends
// the tail, so the reader restores nothing.
func (r *reader) walkOn(ctx context.Context, n int) (readerResult, *logsync.Demand, error) {
	if err := r.lookFromStart(ctx); err != nil {
		return readerResult{}, nil, err
	}
	res := readerResult{st: r.st}
	_, d, err := r.walkFile(ctx, n, &res)
	res.hole = r.hole
	if len(res.records) > 0 {
		// A hole below the start belongs before the first line, which is handed out.
		r.looked = nil
	}
	return res, d, err
}

// lookFromStart makes the look a reader going newer owes its first call, for the hole
// before its first line (lookBack), and owes it no more.
func (r *reader) lookFromStart(ctx context.Context) error {
	if r.lookFrom == nil {
		return nil
	}
	h, err := r.lookBack(ctx, *r.lookFrom)
	if err != nil {
		return err
	}
	r.hole, r.looked, r.lookFrom = joinHoles(h, r.hole), r.lookFrom, nil
	return nil
}

// lookAgain has the reader's next walk make its first look once more: a look that
// stopped at a live gap finds it lost once the cluster no longer serves the log. A
// reader that has yet to look still owes its first, and one that has handed out a
// line looks no more.
func (r *reader) lookAgain() {
	if r.looked != nil {
		r.lookFrom, r.looked = r.looked, nil
	}
}

// errNoProgress is a demand leaving the reader's place in its gap, sent once more
// where it ended Covered.
var errNoProgress = errors.New("logs: a covered demand left its reader in the gap")

// errCutWithNoEdge is a demand ending Cut with no edge: the page could not tell where
// to cut, nor where the instance goes on from.
var errCutWithNoEdge = errors.New("logs: a demand ended cut with no edge")

// walkToStop walks the file, demanding each gap a walk stops at, until a walk stops
// for another reason or a demand ends the instance's lines for this call.
//
// A demand that Ended stops the reader at End, with its cause. One that Failed
// stops it Failed, with its edge and cause. One that was Cut, at a limit or a loud
// second, stops it Cut, with its edge and cause: the page is cut there and the next
// page reads on. Each stops it once a last walk has read the lines the read saved up
// to its edge (G26). Where that walk fills the reader, takes the last line of its
// counted padding, or spends the page's budget, its own stop stands: the page has what
// it needs of the instance, and the next page meets the ending again. Where that walk
// meets a gap before the edge, the file lost lines the read saved: a Cut reader demands
// the gap again, and a Failed one stops at the last line it reached. A Cut reader whose
// read's lines are all dropped is cut at its last line, and fails the call with none.
//
// Every cut has an edge: a line, or going older the start of an empty window the read
// proved, or a loud second's end or start, which are no line. It lies no farther than
// the reader's far bound (cutEdge). A Cut demand with none fails the call.
//
// A previous log the cluster no longer serves ends its demand Ended as stream-skipped.
// The reader sends no other demand: it walks on over what the file holds of the
// instance, every gap lost (walk), and its result says where the log broke off (G22).
// A reader whose instance is past its caller does the same, so what it gives does not
// hang on how the file marks its spans, and stops at End with no cause wherever a
// demand ends Ended, Failed or Live.
//
// A demand that ended Live stops the reader Live, where it stands: past every line
// the follow has saved, with none received and unsaved. A Live ending has no edge.
//
// A demand that ended Replaced stops the reader Replaced, at its edge: the page is cut
// there, and the next page resolves the instances again (G20). With no edge, a restart
// before the read's first write, the reader stops at its last line, or with none,
// where the call began.
//
// A Covered demand whose gap the walk meets again is sent once more: a restart drops
// the unproven span another read filled, though the demand holds it. The second
// reads the previous log, or ends Replaced. One that leaves the reader in the gap
// too fails the call.
func (r *reader) walkToStop(ctx context.Context, n int) (readerResult, error) {
	res := readerResult{st: r.st, past: r.past}
	start := r.at
	// asked is where the last demand stood, covered whether it ended Covered, and
	// resent whether it was a Covered demand sent once more.
	var asked *logstore.Pos
	covered, resent := false, false
	for {
		chunks, d, err := r.walkFile(ctx, n, &res)
		if err != nil {
			return readerResult{}, err
		}
		if d == nil {
			res.unserved = r.unserved
			res.chunks = chunksHolding(chunks, res.passed)
			return res, nil
		}
		repeat := asked != nil && *asked == d.At
		if repeat && (!covered || resent) {
			return readerResult{}, errNoProgress
		}
		asked, resent = &d.At, repeat
		o, err := r.syncer.Cover(ctx, *d)
		if err != nil {
			return readerResult{}, err
		}
		covered = o.Ending == logsync.Covered
		if covered {
			r.proved = o.Proved
			continue
		}
		if o.Ending == logsync.Ended {
			if u := unservedBy(o, d.At); u != nil {
				r.unserved, r.proved = u, o.Proved
				continue
			}
		}
		ended, err := r.stopOf(o)
		if err != nil {
			return readerResult{}, err
		}
		// A walk that stops at a gap sets no stop, so the demand's ending stands.
		res.stop = ended
		if o.Edge != nil {
			walked, again, err := r.settleAtEdge(ctx, n, &res, o, ended, *asked)
			if err != nil {
				return readerResult{}, err
			}
			if again {
				continue
			}
			chunks = walked
		}
		if res.stop.kind == stopReplaced && res.stop.edge == nil {
			// The read wrote nothing, or the file dropped what it wrote.
			res.stop.edge = &start
			if res.last != nil {
				res.stop.edge = new(res.last.Pos)
			}
		}
		res.chunks = chunksHolding(chunks, res.passed)
		return res, nil
	}
}

// settleAtEdge walks the lines a demand that ended o, stopping the reader at ended,
// saved up to its edge, and settles the stop res carries. again is a Cut whose saved
// lines the file dropped before the edge: the reader demands the gap again.
func (r *reader) settleAtEdge(ctx context.Context, n int, res *readerResult, o logsync.Outcome, ended stop, asked logstore.Pos) (chunks []logstore.Chunk, again bool, err error) {
	chunks, d, err := r.walkToEdge(ctx, n, res, o)
	if err != nil {
		return nil, false, err
	}
	// A gap before the edge is lines the read saved that the file has since
	// dropped: a restart's trim of unproved lines, or a finished instance's.
	if d != nil && o.Ending == logsync.Cut {
		if d.At != asked || res.last == nil {
			// The next page reads on from a cut's edge, so it would skip them.
			res.stop = stop{}
			return nil, true, nil
		}
		// The file dropped every line the read saved. The reader keeps what it
		// handed out, cut at the last line it reached, and the next page asks again.
		res.stop = stop{kind: stopCut, edge: new(res.last.Pos)}
	}
	if d != nil && (ended.kind == stopFailed || ended.kind == stopReplaced) {
		// The ending stands, asked once (G27), at the last line the reader reached.
		ended.edge = nil
		if res.last != nil {
			ended.edge = new(res.last.Pos)
		}
	}
	if res.stop.kind != stopFull && res.stop.kind != stopCut && !r.pad.filled() {
		res.stop = ended
	}
	return chunks, false, nil
}

// stopOf is the stop of a demand that ended o, which is neither Covered nor an
// unserved previous log. A reader past its caller stops at End wherever a demand
// does not cut it.
func (r *reader) stopOf(o logsync.Outcome) (stop, error) {
	var s stop
	switch o.Ending {
	case logsync.Ended:
		s = stop{kind: stopEnd, cause: o.Cause}
	case logsync.Failed:
		s = stop{kind: stopFailed, edge: o.Edge, cause: o.Cause}
	case logsync.Cut:
		if o.Edge == nil {
			return stop{}, errCutWithNoEdge
		}
		s = stop{kind: stopCut, edge: r.cutEdge(*o.Edge), cause: o.Cause}
	case logsync.Live:
		s = stop{kind: stopLive}
	case logsync.Replaced:
		s = stop{kind: stopReplaced, edge: o.Edge}
	default:
		return stop{}, fmt.Errorf("logs: a demand ended %d, which stops no reader", o.Ending) // coverage:ignore a walk handles Covered before it asks for a stop
	}
	if r.past && s.kind != stopCut {
		s = stop{kind: stopEnd}
	}
	return s, nil
}

// cutEdge is where a reader whose demand ended Cut at edge stops: edge, or the reader's
// far bound where edge lies past it. A loud second's edge is that second's end or
// start, which can lie past the window, and a cursor holds no place outside it
// (position.atCut). The read proved the stretch up to edge, so at the bound the reader
// stands past every line of the bound's timestamp (isCutPlace).
func (r *reader) cutEdge(edge logstore.Pos) *logstore.Pos {
	if r.far == nil || comparePosIn(r.dir, edge, *r.far) <= 0 {
		return &edge
	}
	if r.dir == logline.Older {
		return &logstore.Pos{TS: r.far.TS, Ord: 0}
	}
	return new(logstore.EndOf(r.far.TS))
}

// walkFile is one walk of the file into res (walk), the chunks it read, and the
// demand to send, nil with none. It tells the syncer it has walked.
func (r *reader) walkFile(ctx context.Context, n int, res *readerResult) ([]logstore.Chunk, *logsync.Demand, error) {
	var chunks []logstore.Chunk
	var d *logsync.Demand
	err := r.file.Read(ctx, func(rd logstore.Reader) error {
		var err error
		if chunks, err = rd.Chunks(r.row); err != nil {
			return err
		}
		if err := r.findFrom(rd, chunks, res); err != nil {
			return err
		}
		r.replaced = slices.DeleteFunc(slices.Clone(chunks), func(c logstore.Chunk) bool { return !c.Replaced })
		// No tail: the reader demands the stretch past the follow's commit as any gap,
		// and the syncer answers it from the follow.
		d, err = r.walk(rd, logstore.CoverageOf(chunks, r.st.ask() != askNone, nil), n, res)
		return err
	})
	r.syncer.Walked()
	return chunks, d, err
}

// findFrom looks for the line the reader goes on from in rd, chunks the instance's.
// Where a chunk marked replaced begins at the line's timestamp and the file holds no
// line at its position with its sum, a read that did not join has replaced the
// timestamp's lines: the reader stands at the timestamp's far side the way it reads,
// owes the timestamp's hole, and res gives the lines again (G47).
func (r *reader) findFrom(rd logstore.Reader, chunks []logstore.Chunk, res *readerResult) error {
	if r.from == nil {
		return nil
	}
	ts := r.from.Pos.TS
	i := slices.IndexFunc(chunks, func(c logstore.Chunk) bool { return c.Replaced && c.From.TS == ts })
	if i < 0 {
		return nil
	}
	found := false
	err := rd.Lines(r.row, r.from.Pos.Prev(), r.from.Pos, func(l logstore.Line) bool {
		found = !r.from.HasSum || logsync.PassedLineOf(l).Sum == r.from.Sum
		return false
	})
	if err != nil || found {
		return err
	}
	r.hole = joinHoles(r.hole, holeOver(ts, ts))
	r.at, r.from, res.replaced = logstore.StartOf(ts), nil, true
	if r.dir == logline.Older {
		// Past the timestamp's last line, which the replaced chunk holds, or inside
		// the chunk where it runs on past the timestamp.
		r.at = logstore.EndOf(ts)
		if c := chunks[i]; c.To.TS == ts {
			r.at = c.To.Next()
		}
	}
	return nil
}

// meetReplaced owes the hole of each replaced timestamp the walk reads into from
// outside it, from next to to: a rotation inside the timestamp dropped lines the
// file held there, which the caller was not given (G21). Going newer the first line
// read at or past the timestamp owes it (reachReplaced), since a chunk can run across
// the timestamp, going older the timestamp's oldest line (giveOwed).
func (r *reader) meetReplaced(next, to logstore.Pos) {
	for _, c := range r.replaced {
		ts := c.From.TS
		outside := r.at.Compare(logstore.Pos{TS: ts}) < 0
		if r.dir == logline.Older {
			outside = r.at.Compare(logstore.EndOf(ts)) >= 0
		}
		if !outside || comparePosIn(r.dir, next, c.From) > 0 || comparePosIn(r.dir, c.From, to) > 0 {
			continue
		}
		switch {
		case r.dir == logline.Older:
			r.hole = joinHoles(r.hole, holeOver(ts, ts))
		case !slices.Contains(r.entered, ts):
			r.entered = append(r.entered, ts)
		}
	}
}

// reachReplaced moves the hole of each replaced timestamp the walk entered at or
// before ts, a line read going newer, into the hole the reader owes.
func (r *reader) reachReplaced(ts int64) {
	r.entered = slices.DeleteFunc(r.entered, func(e int64) bool {
		if e > ts {
			return false
		}
		r.hole = joinHoles(r.hole, holeOver(e, e))
		return true
	})
}

// walkToEdge is one walk of the file into res up to the edge of o, an Ended, a Failed,
// a Cut or a Replaced demand's, the chunks it read, and the gap it stopped at before
// the edge, nil with none. It crosses what o proved.
//
// Going older, a walk to a loud second's edge, its start, stops above the second. The
// file can hold lines of the second below the stretch the read left, from a read going
// newer. A page that filled among them would go on from below that stretch, and no
// page would name the second (G23). A reader that already took lines of the second
// stands inside it, so this walk reads no line, and the page keeps those lines.
func (r *reader) walkToEdge(ctx context.Context, n int, res *readerResult, o logsync.Outcome) ([]logstore.Chunk, *logsync.Demand, error) {
	far := r.far
	defer func() { r.far = far }()
	edge := *o.Edge
	if loud, ok := errors.AsType[kubelet.LoudSecond](o.Cause); ok && o.Ending == logsync.Cut && r.dir == logline.Older {
		edge = logstore.Pos{TS: loud.At.Add(time.Second).UnixNano()}
	}
	if far != nil {
		edge = nearerIn(r.dir, edge, *far)
	}
	r.far, r.proved = &edge, o.Proved
	return r.walkFile(ctx, n, res)
}

// walk reads one snapshot of the file, cov its coverage, from r.at into res, the way
// r reads. It stops when res holds n records or the reader reaches its far bound, which
// set res.stop, or at a gap it cannot cross, which it answers as the demand to send.
// The ranges the last demand proved are crossed by this walk alone. Once a line spends
// the budget it reads no more lines: it stops Cut at that line where a saved line or a
// gap lies before the far bound, and crosses what the last demand proved to reach it.
// Once the cluster no longer serves the instance's log (r.unserved), or while a tail
// drains the reader (lostToDrain), it crosses every gap a fill could have read as a
// lost one.
func (r *reader) walk(rd logstore.Reader, cov logstore.Coverage, n int, res *readerResult) (*logsync.Demand, error) {
	proved := r.proved
	r.proved = nil
	spent := false
	for {
		// No line lies past the end, and a step from it leads nowhere: Newest's Next
		// wraps to the oldest moment, and Oldest's Prev is Oldest.
		if r.at == endIn(r.dir) {
			res.stop = stop{kind: stopEnd}
			return nil, nil
		}
		next := stepIn(r.dir, r.at)
		// The walk stops once its next place passes the bound, not once it stands at
		// it: a bound that reads every line of its moment going older sits before
		// ordinal 0, where no line is, so a walk at the moment's first line never
		// stands at it. The last line of a counted padding ends the walk the same way.
		if r.pad.filled() || r.far != nil && comparePosIn(r.dir, next, *r.far) > 0 {
			res.stop = stop{kind: stopFar}
			return nil, nil
		}
		if span, ok := spanAt(cov, next); ok {
			spanEnd := farEndIn(r.dir, span)
			to := spanEnd
			if r.far != nil {
				to = nearerIn(r.dir, to, *r.far)
			}
			if spent {
				// The page has more where a saved line lies before the far bound: the
				// span's last line, unless the bound cuts the span.
				more := to == spanEnd
				if !more {
					var err error
					if more, err = rd.HasLine(r.row, r.at, to); err != nil {
						return nil, err
					}
				}
				if more {
					res.stop = stop{kind: stopCut, edge: new(res.last.Pos)}
					return nil, nil
				}
				r.at = to
				continue
			}
			r.meetReplaced(next, to)
			var err error
			if spent, err = r.readTo(rd, to, n, res); err != nil {
				return nil, err
			}
			if len(res.records) >= n {
				res.stop = stop{kind: stopFull}
				return nil, nil
			}
			continue
		}
		// No span holds next, so a gap does.
		g := r.gapAt(cov, next)
		if r.draining && g.Live() {
			g = r.lostToDrain(g)
		}
		if p, ok := provedAt(proved, next); ok {
			switch {
			case p.Lost && r.dir == logline.Newer:
				r.passHole(res, holeOver(r.at.TS, p.To.TS))
			case p.Lost:
				// Going older the range lies above the line below it, as a lost gap does.
				r.passHole(res, holeOver(p.From.Prev().TS, p.To.TS))
			}
			// Another read may have saved lines inside the range since it was proved:
			// the crossing stops before them.
			r.at = r.crossProved(p, g)
			continue
		}
		if g.Lost {
			to, ok := r.crossLost(g)
			if !ok {
				res.stop = stop{kind: stopEnd}
				return nil, nil
			}
			r.passLostGap(res, g)
			r.at = to
			continue
		}
		// A gap no demand proved may hold lines, which a walk that spent its budget
		// leaves to the next page.
		if spent {
			res.stop = stop{kind: stopCut, edge: new(res.last.Pos)}
			return nil, nil
		}
		d := logsync.Demand{At: r.at, Dir: r.dir, From: r.from, Far: r.far, Want: n - len(res.records), Keep: r.keep}
		if r.from == nil {
			d.Up = r.up
		}
		if r.pad != nil {
			d.Pad = &logsync.PadCount{Beyond: r.pad.beyond, Left: r.pad.left}
		}
		return &d, nil
	}
}

// gapAt is the gap of cov that holds p, as the reader crosses it. Once the cluster no
// longer serves the instance's log (r.unserved), no read can fill a live gap, so it is
// lost. The one older than every span then bounds no hole, as the one before a log's
// beginning.
func (r *reader) gapAt(cov logstore.Coverage, p logstore.Pos) logstore.Gap {
	g, _ := cov.GapAt(p)
	if r.unserved != nil && g.Live() {
		g.Lost, g.BeforeBeginning = true, g.After == nil
	}
	return g
}

// lostToDrain is g, a live gap a draining walk stands in, as the lost one it crosses:
// a drain waits for no read. Its hole starts no older than the reader's place, which a
// tail's start can set inside the gap (G38). A look back makes no such gap: what lies
// below the reader's start is not the drain's to report.
func (r *reader) lostToDrain(g logstore.Gap) logstore.Gap {
	g.Lost, g.BeforeBeginning = true, g.After == nil
	if g.After != nil && r.at.Compare(*g.After) > 0 {
		g.After = new(r.at)
	}
	return g
}

// crossLost is the place past g, a lost gap at a walk's next place, which the walk
// crosses to. It is false where g ends the reader, spent or not: no span lies past it
// the way the reader goes, so the instance gives no more lines.
func (r *reader) crossLost(g logstore.Gap) (logstore.Pos, bool) {
	if r.dir == logline.Older {
		if g.After == nil {
			return logstore.Pos{}, false
		}
		return g.After.Next(), true
	}
	if g.Before == nil {
		return logstore.Pos{}, false
	}
	return g.Before.Prev(), true
}

// crossProved is where a walk stands once it has crossed p, a range the last demand
// proved empty, inside g: p's far end, or the place before the span past g where a
// read saved lines there since.
func (r *reader) crossProved(p logsync.Proved, g logstore.Gap) logstore.Pos {
	if r.dir == logline.Older {
		if g.After != nil {
			return logstore.MaxPos(p.From, g.After.Next())
		}
		return p.From
	}
	if g.Before != nil {
		return logstore.MinPos(p.To, g.Before.Prev())
	}
	return p.To
}

// readTo reads the lines past r.at up to to, the way r reads, which one span holds,
// until res holds n records or a line spends the walk's budget, which it answers. It
// adds each line the caller's test keeps to res, and moves the reader past the lines it
// read: to to itself where it stopped at neither. It stops at the line that takes the
// last of the counted padding ahead, and stays there.
func (r *reader) readTo(rd logstore.Reader, to logstore.Pos, n int, res *readerResult) (bool, error) {
	// Only the last line read needs a sum, so it is taken once the read ends.
	var last logstore.Line
	read, spent := false, false
	err := rd.Lines(r.row, r.at, to, func(l logstore.Line) bool {
		last, read = l, true
		r.reachReplaced(l.TS)
		if res.first == nil {
			res.first = new(logsync.PassedLineOf(l))
		}
		if r.keep(l.TS, l.Message) {
			rec := r.st.record(l)
			if r.dir == logline.Newer {
				rec.Gap, r.hole = r.hole, nil
			} else {
				r.giveOwed(res, l.TS)
			}
			res.records = append(res.records, rec)
			res.passed = append(res.passed, logsync.PassedLineOf(l))
		}
		if r.pad != nil && r.pad.beyond(l.TS) {
			r.pad.left--
		}
		spent = !r.budget.take(lineCost + int64(len(l.Message)))
		return len(res.records) < n && !spent && !r.pad.filled()
	})
	if err != nil {
		return false, err
	}
	if read {
		r.at, r.from = last.Pos, new(logsync.PassedLineOf(last))
		res.last = r.from
	}
	if len(res.records) < n && !spent && !r.pad.filled() {
		r.at = to
	}
	return spent, nil
}

// chunksHolding is the chunks that hold one of lines, in their order.
func chunksHolding(chunks []logstore.Chunk, lines []logsync.PassedLine) []logstore.Chunk {
	var out []logstore.Chunk
	for _, c := range chunks {
		if slices.ContainsFunc(lines, func(l logsync.PassedLine) bool {
			return c.From.Compare(l.Pos) <= 0 && l.Pos.Compare(c.To) <= 0
		}) {
			out = append(out, c)
		}
	}
	return out
}

// provedAt is the range of proved that holds p, false with none.
func provedAt(proved []logsync.Proved, p logstore.Pos) (logsync.Proved, bool) {
	i := slices.IndexFunc(proved, func(r logsync.Proved) bool {
		return r.From.Compare(p) <= 0 && p.Compare(r.To) <= 0
	})
	if i < 0 {
		return logsync.Proved{}, false
	}
	return proved[i], true
}

// comparePosIn orders two places as a read going dir meets them.
func comparePosIn(dir logline.Direction, a, b logstore.Pos) int {
	if dir == logline.Older {
		return b.Compare(a)
	}
	return a.Compare(b)
}

// nearerIn is the one of a and b a read going dir meets first.
func nearerIn(dir logline.Direction, a, b logstore.Pos) logstore.Pos {
	if comparePosIn(dir, a, b) <= 0 {
		return a
	}
	return b
}

// stepIn is the first place past p for a read going dir.
func stepIn(dir logline.Direction, p logstore.Pos) logstore.Pos {
	if dir == logline.Older {
		return p.Prev()
	}
	return p.Next()
}

// endIn is the place past every line for a read going dir.
func endIn(dir logline.Direction) logstore.Pos {
	if dir == logline.Older {
		return logstore.Oldest
	}
	return logstore.Newest
}

// farEndIn is the end of s a read going dir meets last.
func farEndIn(dir logline.Direction, s logstore.Span) logstore.Pos {
	if dir == logline.Older {
		return s.From
	}
	return s.To
}

// spanAt is the span of cov that holds p, false with none.
func spanAt(cov logstore.Coverage, p logstore.Pos) (logstore.Span, bool) {
	i := slices.IndexFunc(cov.Spans, func(s logstore.Span) bool {
		return s.From.Compare(p) <= 0 && p.Compare(s.To) <= 0
	})
	if i < 0 {
		return logstore.Span{}, false
	}
	return cov.Spans[i], true
}

// walkBudget is the bytes a page's walks may still read from the file, shared by its
// readers. A nil budget is never spent.
type walkBudget struct{ left atomic.Int64 }

// lineCost is what a walk or a look spends on each line it reads besides its message,
// so lines with short or empty messages spend its budget too.
const lineCost = 64

// take spends n bytes of b, and is whether any are left.
func (b *walkBudget) take(n int64) bool {
	return b == nil || b.left.Add(-n) > 0
}
