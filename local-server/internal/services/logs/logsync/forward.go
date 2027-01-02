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

package logsync

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
)

// forward reads the gap d stands in newer from d.At for h's caller: one GET from d.At's
// second, oldest line first, written a batch at a time as it arrives. It stops at
// d.Far, at the chunk past the gap where d's range reaches it, or once it has written
// d.Want lines d.Keep keeps. e is the saved lines at the gap's edges, and limits the
// demand's.
//
//   - A chunk claims coverage only from the first line the read returned: sinceTime is
//     whole seconds.
//   - The read joins the line it went on from by position and message
//     (edges.joinsFrom), and links down to it. A GET that began at or before that
//     line's timestamp and did not join it met a rotation inside the timestamp: the
//     read writes the timestamp whole in place of what the file holds (replace, G47).
//     One that began past it proves the line rotated away: the range below the read's
//     first line is a lost gap.
//   - The last batch links up only when the read returned the chunk past the gap's
//     first line, with the message the file holds.
//   - Proved holds every range the read served no line in, a range a link records
//     included: the janitor may evict the chunk at either edge before the caller walks.
//     A lost gap is left out where the file records it, below a chunk marked
//     at-beginning, and is in it as lost where the file cannot: up to a chunk whose
//     first line is now another.
//   - limits cut the read at its last line written, never before a line past the one
//     it joined, so a demand whose limits are spent still saves one. A loud second cuts
//     it past every line of that second, which Proved holds though the read left lines
//     there.
//   - A read the connection's retirement cuts past a line it wrote ends Cut at that
//     line, as kubelet.ErrRetired: the page ends where the read stopped. One retired
//     before its first line fails.
//   - A read that fails answers a failedTry, which tried judges.
func (s *syncer) forward(ctx context.Context, h *Handle, d Demand, e edges, limits *kubelet.Limits) (Outcome, error) {
	f := &forwardRead{s: s, h: h, d: d, e: e}
	switch err := f.open(ctx, limits); {
	case errors.Is(err, ErrMoved):
		return replacedAt(nil), nil
	case err != nil:
		return Outcome{}, err
	}
	defer drain(f.r)
	// A write, and the locate before it, outlives the demand by WriteGrace: what the
	// read received is written though the demand ends meanwhile.
	wctx, stop := outlive(ctx, s.reg.timing.WriteGrace)
	defer stop()
	if out, answered, err := f.pump(ctx, wctx); answered {
		return out, err
	}
	return f.finish(ctx, wctx)
}

// forwardRead is one forward read's GET as the syncer writes it.
type forwardRead struct {
	s   *syncer
	h   *Handle
	d   Demand
	e   edges
	log kubelet.Log
	r   *kubelet.Read
	b   *batcher
	// began is the timestamp of the GET's first line, in range or not, 0 before it
	// comes: the oldest the log holds from the second the GET asked from.
	began atomic.Int64
	join  joinState
	end   forwardEnd
	// kept counts the lines written that d.Keep keeps.
	kept int
}

// joinState is how a forward read stands to the line it went on from.
type joinState int

const (
	// joinPending is a read yet to meet the line it went on from.
	joinPending joinState = iota
	// joinJoined is a read whose first line is the line it went on from, or that went
	// on from none.
	joinJoined
	// joinRotated is the line it went on from gone from the log: the range before the
	// read's first line is a lost gap.
	joinRotated
	// joinGone is the log holding no line from that line's second up to the demand's
	// far bound.
	joinGone
)

// lostBelow is whether the range before the read's first line is a lost gap.
func (j joinState) lostBelow() bool { return j == joinRotated || j == joinGone }

// forwardEnd is how a forward read's lines stopped.
type forwardEnd int

const (
	// endBody is the GET's body ending.
	endBody forwardEnd = iota
	// endReached is the read returning the chunk past the gap's first line, with the
	// message the file holds.
	endReached
	// endPastMoved is another line at the chunk past the gap's first position.
	endPastMoved
	// endFilled is the read having written the lines its demand asks for.
	endFilled
	// endFailed is the read failing short of them: tried judges the failure.
	endFailed
	// endCut is a limit cutting the read.
	endCut
	// endLoud is a loud second cutting the read.
	endLoud
	// endRetired is the connection's retirement cutting the read once it has written
	// a line: the read is cut there, not failed.
	endRetired
)

// endOf is how a read whose lines stopped at loop ended, r once drained: a failure, a
// limit, a loud second or a retirement stands in for a body that ended short of what
// the demand asks. wrote is whether the read wrote a line.
func endOf(loop forwardEnd, r *kubelet.Read, wrote bool) forwardEnd {
	loud := kubelet.FailureKind(r.Err) == kubelet.FailLimit
	retired := wrote && errors.Is(r.Err, kubelet.ErrRetired)
	switch {
	case loop == endFilled:
		return endFilled
	case r.Err != nil && !loud && !retired:
		return endFailed
	case loop != endReached && r.Short && loud:
		return endLoud
	case loop != endReached && r.Short && retired:
		return endRetired
	case loop != endReached && r.Short:
		return endCut
	}
	return loop
}

// open locates the instance, starts the GET and readies the batcher. It answers
// ErrMoved where no request serves the instance.
func (f *forwardRead) open(ctx context.Context, limits *kubelet.Limits) error {
	log, err := f.s.locateServed(ctx, f.h)
	if err != nil {
		return err
	}
	f.log = log
	d, e := f.d, f.e
	o := kubelet.Options{
		Limits: limits, AnswerWait: f.h.caller.Tries.AnswerWait, StallWait: f.h.caller.Tries.StallWait,
		OnOldest: func(t time.Time) { f.began.Store(t.UnixNano()) },
	}
	switch {
	case e.from != nil:
		o.Since = logline.Bound{At: cursorAt(log, e.from.Pos), Inclusive: true}
	case d.At != logstore.Oldest:
		o.Since = logline.Bound{At: cursorAt(log, d.At)}
	}
	switch {
	case e.past != nil:
		o.Until = logline.Bound{At: cursorAt(log, e.past.Pos), Inclusive: true}
	case d.Far != nil:
		o.Until = logline.Bound{At: cursorAt(log, *d.Far), Inclusive: true}
	}
	f.r = f.h.caller.Backend.Forward(ctx, log, o)

	f.b = &batcher{
		s: f.s, h: f.h, log: log, ret: f.s.reg.file.Retention(), d: d,
		// A read with no lower bound starts at the log's first line.
		fill: logstore.Fill{Stream: f.s.row, AtBeginning: d.At == logstore.Oldest},
	}
	if e.held != nil {
		// The read went on from from's second, so it returned that moment whole.
		f.b.fill.Prev, f.b.fill.Merge = &e.from.Pos, true
	}
	// The lower bound makes from the read's first line.
	if e.from == nil {
		f.join = joinJoined
	}
	return nil
}

// pump writes the read's lines as they arrive, and stops at the chunk past the gap or
// once the demand has its lines. answered is a read that ends its demand here:
// replaced at its first line, or whose write failed.
func (f *forwardRead) pump(ctx, wctx context.Context) (out Outcome, answered bool, err error) {
	d, e := f.d, f.e
	first := true
	for it := range f.r.Lines.Chan() {
		line := lineOf(it)
		if first {
			first = false
			switch restarted, err := f.restarted(ctx, &line); {
			case err != nil:
				return Outcome{}, true, err
			case restarted:
				// The reader asks again once its resolve shows the restart.
				return replacedAt(nil), true, nil
			}
		}
		if f.join == joinPending {
			// The read's first line.
			switch {
			case line.Pos == e.from.Pos && e.joinsFrom(line):
				f.join = joinJoined
				continue
			case f.began.Load() > e.from.Pos.TS:
				f.join = joinRotated
				f.b.fill = logstore.Fill{Stream: f.s.row, AtBeginning: true}
			default:
				drain(f.r)
				out, err := f.s.replace(ctx, wctx, f.h, f.log, e.from.Pos.TS, nil)
				return out, true, err
			}
		}
		// The upper bound makes past the read's last line.
		if e.past != nil && line.Pos == e.past.Pos {
			f.end = endPastMoved
			if e.joinsPast(line) {
				f.end = endReached
			}
			break
		}
		if err := f.b.add(wctx, line); err != nil {
			out, err := f.writeFailed(err)
			return out, true, err
		}
		if d.Keep(line.TS, line.Message) {
			f.kept++
		}
		if f.kept >= d.Want {
			f.end = endFilled
			break
		}
		// The read's own stop races its next line.
		if ctx.Err() != nil {
			break
		}
	}
	return Outcome{}, false, nil
}

// restarted is whether the node restarted the container past the read's instance, so
// the read is a later instance's: first is the read's first line, nil for a read that
// returned none. A read that joined the line it went on from is the instance's own
// (restartedPast). A read of a previous log that returned no line is a later
// instance's where the log holds a line past the instance's finish (previousMoved): a
// node that restarted the container twice serves the instance between's. A look that
// could not tell is an error, and the read writes nothing: a fatal failure, the
// demand's own end, or a failedTry, which tried judges.
func (f *forwardRead) restarted(ctx context.Context, first *logstore.Line) (bool, error) {
	e := f.e
	if first != nil && e.from != nil && first.Pos == e.from.Pos && e.joinsFrom(*first) {
		return false, nil
	}
	tries := f.h.caller.Tries
	o := kubelet.Options{AnswerWait: tries.AnswerWait, StallWait: tries.StallWait}
	var restarted bool
	var err error
	if first == nil && f.log.Previous {
		restarted, err = previousMoved(ctx, f.h.caller.Backend, f.log, o)
	} else {
		var from *logstore.Pos
		if e.from != nil {
			from = &e.from.Pos
		}
		restarted, err = restartedPast(ctx, f.h.caller.Backend, f.log, o, from, e.joinsFrom)
	}
	switch fatal := kubelet.FatalError(err); {
	case err == nil:
		return restarted, nil
	case fatal != nil:
		return false, fatal
	case ctx.Err() != nil:
		return false, err
	}
	return false, &failedTry{error: err, log: f.log}
}

// finish writes the last batch once the read's lines close, and answers the demand
// with what the read proved.
func (f *forwardRead) finish(ctx, wctx context.Context) (Outcome, error) {
	d, e, b, r := f.d, f.e, f.b, f.r
	// The read's ending is set once its lines close.
	drain(r)
	if ctx.Err() != nil {
		// The rest of the gap stays a live gap: the next demand reads it from the
		// file's new edge.
		if err := b.flush(wctx, false); err != nil && !logMoved(err) {
			return Outcome{}, err
		}
		// A fatal failure the read met before the cancel is still the demand's answer.
		if err := kubelet.FatalError(r.Err); err != nil {
			return Outcome{}, err
		}
		return Outcome{}, ctx.Err()
	}
	if err := kubelet.FatalError(r.Err); err != nil {
		return Outcome{}, err
	}
	f.end = endOf(f.end, r, b.first != nil || len(b.fill.Lines) > 0)
	if f.unjoinedAtEnd() {
		// An empty body says the line is gone only of the instance's own log: a node
		// that restarted the container before the mirror showed it serves a later
		// instance's, which may hold no line yet.
		switch restarted, err := f.restarted(ctx, nil); {
		case err != nil:
			return Outcome{}, err
		case restarted:
			return replacedAt(nil), nil
		}
		switch began := f.began.Load(); {
		case began != 0 && began <= e.from.Pos.TS:
			// Every line the GET returned from the line's second lies before it: the
			// timestamp holds fewer lines than it did.
			return f.s.replace(ctx, wctx, f.h, f.log, e.from.Pos.TS, nil)
		case e.past != nil:
			// The log holds no line from the line's second up to the chunk past the gap,
			// that chunk's first line included: the stretch up to the chunk is lost.
			if err := f.s.write(wctx, f.h, f.log, logstore.Fill{Stream: f.s.row, Next: &e.past.Pos, AtBeginning: true}); err != nil {
				return f.writeFailed(err)
			}
			return Outcome{Ending: Covered}, ctx.Err()
		default:
			// The log holds no line from the line's second up to the demand's far bound:
			// the read links nothing to the line, which is gone.
			f.join, b.fill = joinGone, logstore.Fill{Stream: f.s.row}
		}
	}
	if f.end == endReached {
		b.fill.Next = &e.past.Pos
	}
	if err := b.flush(wctx, f.atEnd()); err != nil {
		return f.writeFailed(err)
	}
	// A demand that ended during the write ends with its context's error, though the
	// write went through.
	if err := ctx.Err(); err != nil {
		return Outcome{}, err
	}
	// Proved holds every range the read served no line in, though a link records it
	// too: the janitor may evict a link's chunk before the caller walks, and the walk
	// would then stop at the gap it left.
	out := Outcome{Ending: Covered}
	f.proveBelow(&out)
	if f.end == endFailed {
		return Outcome{}, &failedTry{error: r.Err, edge: b.last, from: passedAt(b.last), kept: f.kept, proved: out.Proved, log: f.log}
	}
	// past is the first place past the last line the read served.
	past := d.At.Next()
	if b.last != nil {
		past = b.last.Next()
	}
	// lost is whether the whole gap is lost: the line the read went on from rotated
	// away, and the read served no line before the chunk past the gap.
	lost := b.last == nil && f.join.lostBelow()
	switch {
	case f.end == endFilled:
	case f.end == endLoud:
		// The page is cut past the loud second, so the next reads on from the second
		// after it. The walk to the edge passes over what the read left of the second.
		edge := logstore.EndOf(r.Stop.Timestamp.UnixNano())
		out.prove(past, edge)
		proved := out.Proved
		out = cutAt(edge, r.Err)
		out.Proved = proved
	case f.end == endCut, f.end == endRetired:
		// The read is never cut before its first line past the one it joined, so it
		// wrote a line.
		cause := errSpent
		if f.end == endRetired {
			cause = r.Err
		}
		proved := out.Proved
		out = cutAt(*b.last, cause)
		out.Proved = proved
	case f.end == endPastMoved:
		// The read served every line before the chunk past the gap's timestamp.
		before := logstore.Pos{TS: e.past.TS}.Prev()
		if lost {
			out.proveLost(past, before)
		} else {
			out.prove(past, before)
		}
		return f.s.replace(ctx, wctx, f.h, f.log, e.past.TS, out.Proved)
	case e.past != nil && lost:
		// The write marked the chunk past the gap at-beginning, so the file holds the
		// lost gap and the walk crosses it there.
	case e.past != nil:
		// The read served every line up to the chunk past the gap, which it linked to
		// where it reached its first line.
		out.prove(past, e.past.Pos.Prev())
	case d.Far != nil && f.join == joinGone:
		out.proveLost(past, *d.Far)
	case d.Far != nil:
		out.prove(past, *d.Far)
	default:
		// A finished instance gives no line past its last. A running one gave none past
		// it when the GET ended: the read reached the live end, and the walk crosses to
		// the end this once. The next demand reads on from the read's last line.
		out.prove(past, logstore.Newest)
	}
	return out, nil
}

// unjoinedAtEnd is whether the GET's body ended with no line, from the second of a
// line the read went on from.
func (f *forwardRead) unjoinedAtEnd() bool {
	return f.join == joinPending && f.end == endBody
}

// atEnd is whether the read's last line is a finished instance's last.
func (f *forwardRead) atEnd() bool {
	return f.end != endFilled && f.r.AtEnd
}

// proveBelow adds to out the range before the read's first line, unless the line the
// read went on from rotated away.
func (f *forwardRead) proveBelow(out *Outcome) {
	if f.b.first != nil && !f.join.lostBelow() {
		out.prove(f.d.At.Next(), f.b.first.Prev())
	}
}

// writeFailed is the outcome of a read whose write failed with err: Replaced at the
// last line written where the instance's log moved, else err.
func (f *forwardRead) writeFailed(err error) (Outcome, error) {
	if !logMoved(err) {
		return Outcome{}, err
	}
	out := replacedAt(f.b.last)
	f.proveBelow(&out)
	return out, nil
}

// replace reads the timestamp ts of the instance whole, with a GET of its own, and
// writes its lines in place of every line the file holds there
// (logstore.Fill.Replace): the demand's read could not join at it. It ends Covered
// with proved, what the demand's read proved before it.
//
// The read spends none of the caller's limits, since a cut would replace the
// timestamp with part of it. One that fails answers a failedTry, and the next try
// reads the gap again. One that finds no line there, the log rotated since the
// demand's GET, writes nothing: the next demand finds the line gone.
func (s *syncer) replace(ctx, wctx context.Context, h *Handle, log kubelet.Log, ts int64, proved []Proved) (Outcome, error) {
	moment := logline.Bound{At: logline.MomentAt(time.Unix(0, ts).UTC()), Inclusive: true}
	r := h.caller.Backend.Forward(ctx, log, kubelet.Options{Since: moment, Until: moment, AnswerWait: h.caller.Tries.AnswerWait, StallWait: h.caller.Tries.StallWait})
	var lines []logstore.Line
	for it := range r.Lines.Chan() {
		lines = append(lines, lineOf(it))
	}
	// The read's ending is set once its lines close.
	drain(r)
	// Ahead of a cancel: a fatal failure the read met first is still the answer.
	if err := kubelet.FatalError(r.Err); err != nil {
		return Outcome{}, err
	}
	if err := ctx.Err(); err != nil {
		return Outcome{}, err
	}
	if r.Err != nil {
		return Outcome{}, &failedTry{error: r.Err, proved: proved, log: log}
	}
	switch err := s.write(wctx, h, log, logstore.Fill{Stream: s.row, Lines: lines, Replace: true}); {
	case logMoved(err):
		out := replacedAt(nil)
		out.Proved = proved
		return out, nil
	case err != nil:
		return Outcome{}, err
	}
	return Outcome{Ending: Covered, Proved: proved}, ctx.Err()
}

// lineOf is the kubelet's line it as the file stores it.
func lineOf(it kubelet.Item) logstore.Line {
	return logstore.Line{TS: it.Timestamp.UnixNano(), Ord: it.Ordinal, Message: it.Message}
}

// edges is the saved lines at the two edges of a gap that a read of it for a demand
// joins.
type edges struct {
	// from is the line the demand goes on from, nil when it stands at no line. held
	// is that line as the file holds it, nil when the file holds it no longer.
	from *PassedLine
	held *logstore.Line
	// up is the demand's Up as the file holds it, nil when it holds it no longer or it is
	// no longer the gap's newer edge.
	up *logstore.Line
	// past is the line of the chunk past the gap that the read meets first, in the
	// demand's direction: newer, that chunk's first line; older, its last. Nil when
	// the demand's range ends before it or no chunk is there.
	past *logstore.Line
}

// edgesOf is the edges of gap, which d stands in, as rd holds row.
func edgesOf(rd logstore.Reader, row int64, d Demand, gap logstore.Gap) (edges, error) {
	var e edges
	var err error
	if d.From != nil && d.From.Pos == d.At {
		e.from = d.From
		e.held, err = lineAt(rd, row, d.At)
	}
	if err == nil && d.Up != nil && gap.Before != nil && *gap.Before == *d.Up {
		e.up, err = lineAt(rd, row, *d.Up)
	}
	// past is the place of the chunk's line past the gap, nil with none in d's range.
	var past *logstore.Pos
	older := d.Dir == logline.Older
	switch {
	case older && gap.After != nil && (d.Far == nil || d.Far.Compare(*gap.After) <= 0):
		past = gap.After
	case !older && !gap.Newest() && (d.Far == nil || gap.Before.Compare(*d.Far) <= 0):
		past = gap.Before
	}
	if err == nil && past != nil {
		e.past, err = lineAt(rd, row, *past)
	}
	return e, err
}

// lineAt is row's line at p in rd, nil with none.
func lineAt(rd logstore.Reader, row int64, p logstore.Pos) (*logstore.Line, error) {
	var found *logstore.Line
	err := rd.Lines(row, p.Prev(), p, func(l logstore.Line) bool {
		found = &l
		return false
	})
	return found, err
}

// joinsFrom is whether l, a line at from's position, is from: it has the message the
// file holds, else the reader's sum, else any message.
func (e edges) joinsFrom(l logstore.Line) bool {
	switch {
	case e.held != nil:
		return l.Message == e.held.Message
	case e.from.HasSum:
		return sum(l.Message) == e.from.Sum
	}
	return true
}

// joinsPast is whether l, a line at past's position, is past: it has the message the
// file holds.
func (e edges) joinsPast(l logstore.Line) bool { return l.Message == e.past.Message }

// batcher writes one read's lines a batch at a time, each batch going on with the
// chunk the one before ended.
type batcher struct {
	s *syncer
	h *Handle
	// log is where the read asked for its instance.
	log kubelet.Log
	ret logstore.Retention
	// fill is the batch not yet written, and bytes its messages' size.
	fill  logstore.Fill
	bytes int64
	// first and last are the first and the last line written, nil before the first.
	first, last *logstore.Pos
	// d is the demand the batches are written for (Demand.Saved).
	d Demand
}

// add puts l in the batch. A full batch is written only once the next line comes, so
// a read's last batch is still unwritten when the read ends, and can be marked at-end.
func (b *batcher) add(ctx context.Context, l logstore.Line) error {
	if n := len(b.fill.Lines); n >= b.ret.WriteBatch || n > 0 && b.bytes >= b.ret.WriteBatchBytes {
		if err := b.flush(ctx, false); err != nil {
			return err
		}
	}
	b.fill.Lines = append(b.fill.Lines, l)
	b.bytes += int64(len(l.Message))
	return nil
}

// flush writes the batch if it is worth a write (worthWriting), marked at-end when
// atEnd.
func (b *batcher) flush(ctx context.Context, atEnd bool) error {
	b.fill.AtEnd = atEnd
	n := len(b.fill.Lines)
	if !worthWriting(b.fill) {
		return nil
	}
	if err := b.s.write(ctx, b.h, b.log, b.fill); err != nil {
		return err
	}
	b.d.saved(b.fill)
	if n == 0 {
		return nil
	}
	if b.first == nil {
		b.first = new(b.fill.Lines[0].Pos)
	}
	b.last = new(b.fill.Lines[n-1].Pos)
	b.fill, b.bytes = logstore.Fill{Stream: b.s.row, Prev: b.last, Merge: true}, 0
	return nil
}

// worthWriting is whether f changes the file. It holds a line, or with none it says
// one of three things of the lines at its gap's edges:
//
//   - the line below links to the chunk above;
//   - the log begins at the chunk above;
//   - the instance ends at the line below.
func worthWriting(f logstore.Fill) bool {
	return len(f.Lines) > 0 || f.Next != nil && (f.Prev != nil || f.AtBeginning) || f.AtEnd && f.Prev != nil
}

// errWriteGraceSpent is a write still running WriteGrace after its demand ended.
var errWriteGraceSpent = errors.New("logsync: a write outlived its demand by the write grace")

// outlive is a context with ctx's values that ends grace after ctx ends, not with it.
// The caller owes stop.
func outlive(ctx context.Context, grace time.Duration) (out context.Context, stop func()) {
	out, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	stopAfter := context.AfterFunc(ctx, func() {
		select {
		case <-time.After(grace):
			cancel(errWriteGraceSpent)
		case <-out.Done():
		}
	})
	return out, func() {
		stopAfter()
		cancel(nil)
	}
}

// locate is the registry's Locate of the syncer's instance, for h's caller, nil for a
// follow. It notes an answer that the cluster is on another server for the caller
// (Caller.Move), since the read that asked may not pass it on: answersInstance turns
// any failed locate into false.
func (s *syncer) locate(ctx context.Context, h *Handle) (kubelet.Log, bool, error) {
	log, ok, err := s.reg.locate(ctx, s.inst)
	if h != nil {
		h.caller.Move.Note(err)
	}
	return log, ok, err
}

// locateServed is how the kubelet serves the syncer's instance now, ErrMoved when no
// request serves it: it restarted twice, or its pod is gone or created again under its
// name. The read then sends no GET, and its demand ends Replaced with no edge.
func (s *syncer) locateServed(ctx context.Context, h *Handle) (kubelet.Log, error) {
	log, ok, err := s.locate(ctx, h)
	switch {
	case err != nil:
		return kubelet.Log{}, err
	case !ok:
		return kubelet.Log{}, ErrMoved
	}
	return log, nil
}

// answersInstance is whether a status under 500 that failed a plain GET of log answers
// for the syncer's instance: the mirror shows it served as the GET asked, before and
// after, and its container not waiting to start again. A node says that a waiting
// container is waiting, and a restart under the GET moves the instance to its previous
// log: neither says anything of the instance's log. Nor does an answer the mirror
// cannot bear out.
func (s *syncer) answersInstance(ctx context.Context, h *Handle, log kubelet.Log) bool {
	now, ok, err := s.locate(ctx, h)
	return err == nil && ok && answersFor(log, now)
}

// answersFor is whether a status that failed a plain GET of log answers for its
// instance, which the mirror shows served as now after it (answersInstance).
func answersFor(log, now kubelet.Log) bool {
	return now.Key == log.Key && now.Previous == log.Previous && !log.Waiting && !now.Waiting
}

// deniedInstance is whether a 403 that failed a GET of log denies the syncer's
// instance: unless the mirror shows that a restart moved the instance off log under
// the GET, whose 403 then answered for the next instance, or that no request serves
// it now, which the next try finds (locateServed). A mirror that cannot say bears the
// 403 out, so a later try that works does not clear it.
func (s *syncer) deniedInstance(ctx context.Context, h *Handle, log kubelet.Log) bool {
	now, ok, err := s.locate(ctx, h)
	return deniesFor(log, now, ok, err)
}

// deniesFor is whether a 403 that failed a GET of log denies its instance, which the
// mirror's lookup after it found served as now (ok) or failed to find with err
// (deniedInstance).
func deniesFor(log, now kubelet.Log, ok bool, err error) bool {
	return err != nil || ok && now.Key == log.Key && now.Previous == log.Previous
}

// restartedPast is whether the node restarted the container past the instance whose
// current log a GET of log began to serve. The kubelet names no instance and the mirror
// can lag the node, so the GET may have served the next instance under this one's name.
// Any of three lines tells:
//
//   - in the current log, one past the second a finished instance finished in;
//   - in the previous log, then this instance's, one past the second the instance
//     started in, since the instance before had finished by then, or past the second
//     that one finished in where it is later: a clock set back between the two stamps
//     the earlier one's lines past the later one's start (G14);
//   - in the previous log, the line at from, as joins tells it, which the GET went on
//     from and did not begin at. from is nil for a GET that went on from none.
//
// A restart none of these proves goes unseen, and the previous instance's lines can be
// lost (G25). A waiting container's previous log tells nothing: the node serves its last
// instance as the current log and the previous one alike. A log the node answers it does
// not serve proves no restart. A read that could not tell is an error (logHolds). o
// gives the reads' waits.
func restartedPast(ctx context.Context, b kubelet.Backend, log kubelet.Log, o kubelet.Options, from *logstore.Pos, joins func(logstore.Line) bool) (bool, error) {
	if log.Previous {
		return false, nil
	}
	anyLine := func(logstore.Line) bool { return true }
	if log.FinishedAt != 0 {
		current := o
		current.Since = momentAt(logstore.FinishedBy(log.FinishedAt))
		if found, err := logHolds(ctx, b, log, current, anyLine); found || err != nil {
			return found, err
		}
	}
	if log.Waiting {
		return false, nil
	}
	log.Previous = true
	if log.StartedAt != 0 {
		// From the end of the second the instance started in, or the one the instance
		// before finished in.
		o.Since = momentAt(logstore.FinishedBy(max(log.StartedAt, log.PreviousFinishedAt)))
		if found, err := logHolds(ctx, b, log, o, anyLine); found || err != nil {
			return found, err
		}
	}
	if from == nil {
		return false, nil
	}
	o.Since, o.Until = momentAt(from.TS), momentAt(from.TS)
	return logHolds(ctx, b, log, o, func(l logstore.Line) bool { return l.Pos == *from && joins(l) })
}

// previousMoved is whether the node serves a later instance's log as log, a previous
// log: one that holds a line past the second the instance finished in. A read that
// could not tell is an error (logHolds). o gives the read's waits.
func previousMoved(ctx context.Context, b kubelet.Backend, log kubelet.Log, o kubelet.Options) (bool, error) {
	if log.FinishedAt == 0 {
		return false, nil
	}
	o.Since = momentAt(logstore.FinishedBy(log.FinishedAt))
	return logHolds(ctx, b, log, o, func(logstore.Line) bool { return true })
}

// logHolds is whether a read of log under o returns a line that matches. A read that
// ended short of saying so is an error: ctx's end, which a read ends clean, or any
// failure but the node's answer that it does not serve the log.
func logHolds(ctx context.Context, b kubelet.Backend, log kubelet.Log, o kubelet.Options, matches func(logstore.Line) bool) (bool, error) {
	r := b.Forward(ctx, log, o)
	defer drain(r)
	for it := range r.Lines.Chan() {
		if matches(lineOf(it)) {
			return true, nil
		}
	}
	// The read's ending is set once its lines close.
	switch kind := kubelet.FailureKind(r.Err); {
	case kind == kubelet.FailFatal:
		return false, r.Err
	case ctx.Err() != nil:
		return false, ctx.Err()
	case kind != kubelet.FailNone && kind != kubelet.FailEnded:
		return false, r.Err
	}
	return false, nil
}

// momentAt is the bound at the moment ts, inclusive.
func momentAt(ts int64) logline.Bound {
	return logline.Bound{At: logline.MomentAt(time.Unix(0, ts).UTC()), Inclusive: true}
}

// ErrMoved is a read whose instance the mirror no longer shows where the read asked
// for it. A demand ends Replaced by it, and a probe fails with it.
var ErrMoved = errors.New("logsync: the instance's log moved")

// logMoved is whether err is a write refused because the instance's log moved: by the
// mirror before it, or by the file, which holds the restart (logstore.ErrRestarted).
func logMoved(err error) bool {
	return errors.Is(err, ErrMoved) || errors.Is(err, logstore.ErrRestarted)
}

// servesAsRead is nil while the mirror shows the syncer's instance where read asked
// for it, ErrMoved once it does not.
func (s *syncer) servesAsRead(ctx context.Context, h *Handle, read kubelet.Log) error {
	return s.servesLines(ctx, h, read, nil)
}

// servesLines is servesAsRead for a read about to write lines, and ErrMoved too once
// the mirror shows the instance finished:
//
//   - before the newest of them. A later instance wrote that line: a node that
//     restarted twice before the mirror showed it serves the later instance as the
//     previous log.
//   - and read, a current log, did not say so. The read's look for a restart
//     (restartedPast) could not ask the current log for a line past the finish, so its
//     lines may be the next instance's: the reader asks again, under the finish.
func (s *syncer) servesLines(ctx context.Context, h *Handle, read kubelet.Log, lines []logstore.Line) error {
	log, ok, err := s.locate(ctx, h)
	switch {
	case err != nil:
		return err
	case !ok || log.Key != read.Key || log.Previous != read.Previous:
		return ErrMoved
	case len(lines) == 0 || log.FinishedAt == 0:
		return nil
	case lines[len(lines)-1].TS >= logstore.FinishedBy(log.FinishedAt), !read.Previous && read.FinishedAt == 0:
		return ErrMoved
	}
	return nil
}

// write files f, held for h, once the mirror shows the instance's log where the read
// asked for it, and ErrMoved once it does not: the write is not made. The file
// checks again, for a restart it holds, a read of the current log (Fill.Current). A
// write ctx ended for outliving its demand fails with errWriteGraceSpent.
func (s *syncer) write(ctx context.Context, h *Handle, read kubelet.Log, f logstore.Fill) (err error) {
	defer func() {
		if cause := context.Cause(ctx); err != nil && errors.Is(cause, errWriteGraceSpent) {
			err = cause
		}
	}()
	if err := s.servesLines(ctx, h, read, f.Lines); err != nil {
		return err
	}
	f.Current = !read.Previous
	w, release, err := s.reg.file.WriteHeld(ctx, []logstore.Fill{f})
	if err != nil {
		return err
	}
	h.hold(release)
	if len(w.Skipped) > 0 {
		return errRowGone // coverage:ignore the syncer holds its row for as long as it runs
	}
	return nil
}

// errRowGone is a write the file skipped, its row gone.
var errRowGone = errors.New("logsync: the syncer's row is gone from the file")

// cursorAt is the line cursor of p in log's instance.
func cursorAt(log kubelet.Log, p logstore.Pos) logline.Cursor {
	key := logline.ContainerKey{Namespace: log.Key.Namespace, PodName: log.Key.PodName, ContainerName: log.Key.ContainerName}
	return logline.Cursor{ContainerKey: key, ContainerID: log.Instance, Timestamp: time.Unix(0, p.TS).UTC(), Ordinal: p.Ord}
}

// drain cancels r and waits for its lines to close, so its goroutine has ended and
// its ending is set.
func drain(r *kubelet.Read) {
	r.Cancel()
	for range r.Lines.Chan() { // coverage:ignore whether a line is in flight as the read is cancelled is a race
	}
}
