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
// second, oldest line first, written a batch at a time as it arrives and stopped at
// d.Far, or at the chunk past the gap where d's range reaches it. e is the saved lines
// at the gap's edges, and l the demand's limits.
//
//   - A chunk claims coverage only from the first line the read returned: sinceTime is
//     whole seconds, and the lines before d.At are dropped. Proved holds the range from
//     d.At up to that line.
//   - The read joins the line it went on from when the GET returned a line at that
//     position with the same message: the message the file holds of it, or where the
//     file no longer holds the line, d.From's sum. An empty message is a message. With
//     neither, the position alone joins. Joined, the first batch links down to that
//     line where the file holds it. A demand that stands past its line, across a
//     range proved empty, reads from d.At and links nothing down.
//   - Not joined, where the GET began at or before that line's timestamp, a rotation
//     inside the timestamp moved another line to its position. The read cannot tell
//     which of the timestamp's lines were delivered: it reads the timestamp whole and
//     writes its lines in place of every line the file holds there (replace), and the
//     demand ends Covered. A reader that went on from one of those lines finds the
//     chunk marked replaced, and gives the timestamp again (G47). The chunk past the
//     gap is replaced the same way where the line at its first position is another.
//   - The last batch links up only when the read reached the chunk past the gap: it
//     returned that chunk's first line, with the message the file holds. A read cut
//     short leaves the rest a live gap. A read that wrote no line links the line it
//     went on from to that chunk, or from the log's first line marks that chunk
//     at-beginning. A read that ended before that chunk's first line, the kubelet no
//     longer serving it, links nothing up.
//   - Proved holds every range the read served no line in, a range a link records
//     included, since the janitor may evict the link's chunk before the caller walks:
//     before its first line, between its last and the chunk past the gap, and up to
//     d.Far. A read that returned none proves the whole range it read.
//   - A read that went on from a saved line and whose GET began past that line's
//     timestamp proves the line rotated away: its first chunk is marked at-beginning,
//     linked to nothing, and the range below it is a lost gap, which Proved leaves
//     out. A GET that returned no line from the line's second on marks the chunk past
//     the gap at-beginning instead, and with none, proves the range up to d.Far lost.
//   - A finished instance read to its last line marks its newest chunk at-end, or
//     with no line written, the chunk of the line it went on from, and proves the
//     range past that line.
//   - A running instance read to its live end, with no far bound and no chunk past
//     the gap, proves the range past its last line too: the log held no line there
//     when the GET ended. The file records none of it, so the next demand reads on
//     from that line.
//   - A demand whose ctx ends stops the read at the line it is on. What the read
//     received is written, and the rest of the gap stays a live gap.
//   - A read that fails writes what it received, linked to nothing above, and answers
//     a failedTry, which tried judges: its edge is the last line written, and it
//     proves the range before the first, as a covered read does.
//   - A read whose instance moved writes nothing more, and ends Replaced at the last
//     line written.
//
// The read also stops once it has written d.Want lines that d.Keep keeps, or the lines
// d.Pad has left: the rest of the gap stays a live gap.
//
// A read that l cuts ends Cut at the last line it wrote, the rest of the gap a live
// gap: the read spends its limits, and is never cut before a line past the one it
// joined, so a demand whose limits are spent still saves one. A loud second ends it
// Cut too, its cause the kubelet.LoudSecond, with the lines of that second it read
// before the limit written: its edge lies past every line of the second, which Proved
// holds from the last line written, though the read left lines there.
//
// The janitor may evict a chunk at either edge during the read. The link to it then
// writes nothing, and the caller's walk crosses what Proved holds of the range.
func (s *syncer) forward(ctx context.Context, h *Handle, d Demand, e edges, limits *kubelet.Limits) (Outcome, error) {
	f := &forwardRead{s: s, h: h, d: d, e: e}
	switch err := f.open(ctx, limits); {
	case errors.Is(err, errMoved):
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
	// kept and padded count the lines written that d.Keep keeps and that lie in d.Pad.
	kept, padded int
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
)

// endOf is how a read whose lines stopped at loop ended, r once drained: a failure, a
// limit or a loud second stands in for a body that ended short of what the demand
// asks.
func endOf(loop forwardEnd, r *kubelet.Read) forwardEnd {
	loud := kubelet.FailureKind(r.Err) == kubelet.FailLimit
	switch {
	case loop == endFilled:
		return endFilled
	case r.Err != nil && !loud:
		return endFailed
	case loop != endReached && r.Short && loud:
		return endLoud
	case loop != endReached && r.Short:
		return endCut
	}
	return loop
}

// open locates the instance, starts the GET and readies the batcher. It answers
// errMoved where no request serves the instance.
func (f *forwardRead) open(ctx context.Context, limits *kubelet.Limits) error {
	log, err := f.s.locateServed(ctx)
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
		s: f.s, h: f.h, log: log, ret: f.s.reg.file.Retention(),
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
	for it := range f.r.Lines.Chan() {
		line := lineOf(it)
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
		if d.Pad != nil && d.Pad.Beyond(line.TS) {
			f.padded++
		}
		if f.kept >= d.Want || d.Pad != nil && f.padded >= d.Pad.Left {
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
		return Outcome{}, ctx.Err()
	}
	if err := kubelet.FatalError(r.Err); err != nil {
		return Outcome{}, err
	}
	f.end = endOf(f.end, r)
	if f.unjoinedAtEnd() {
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
		return Outcome{}, &failedTry{error: r.Err, edge: b.last, from: passedAt(b.last), kept: f.kept, padded: f.padded, proved: out.Proved, previous: f.log.Previous}
	}
	// past is the first place past the last line the read served.
	past := d.At.Next()
	if b.last != nil {
		past = b.last.Next()
	}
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
	case f.end == endCut:
		// The read is never cut before its first line past the one it joined, so it
		// wrote a line.
		proved := out.Proved
		out = cutAt(*b.last, errSpent)
		out.Proved = proved
	case f.end == endPastMoved:
		// The read served every line before the chunk past the gap's timestamp.
		out.prove(past, logstore.Pos{TS: e.past.TS}.Prev())
		return f.s.replace(ctx, wctx, f.h, f.log, e.past.TS, out.Proved)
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
	if err := ctx.Err(); err != nil {
		return Outcome{}, err
	}
	if err := kubelet.FatalError(r.Err); err != nil {
		return Outcome{}, err
	}
	if r.Err != nil {
		return Outcome{}, &failedTry{error: r.Err, proved: proved, previous: log.Previous}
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
	// near is the rate of the saved lines above a gap a demand reads older, nil with
	// none to measure (rateAbove).
	near *kubelet.Rate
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
	if err == nil && older && !gap.Newest() {
		e.near, err = rateAbove(rd, row, d, gap)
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

// locateServed is how the kubelet serves the syncer's instance now, errMoved when no
// request serves it: it restarted twice, or its pod is gone or created again under its
// name. The read then sends no GET, and its demand ends Replaced with no edge.
func (s *syncer) locateServed(ctx context.Context) (kubelet.Log, error) {
	log, ok, err := s.reg.locate(ctx, s.inst)
	switch {
	case err != nil:
		return kubelet.Log{}, err
	case !ok:
		return kubelet.Log{}, errMoved
	}
	return log, nil
}

// errMoved is a read whose instance the mirror no longer shows where the read asked
// for it.
var errMoved = errors.New("logsync: the instance's log moved")

// logMoved is whether err is a write refused because the instance's log moved: by the
// mirror before it, or by the file, which holds the restart (logstore.ErrRestarted).
func logMoved(err error) bool {
	return errors.Is(err, errMoved) || errors.Is(err, logstore.ErrRestarted)
}

// servesAsRead is nil while the mirror shows the syncer's instance where read asked
// for it, errMoved once it does not.
func (s *syncer) servesAsRead(ctx context.Context, read kubelet.Log) error {
	log, ok, err := s.reg.locate(ctx, s.inst)
	switch {
	case err != nil:
		return err
	case !ok || log.Key != read.Key || log.Previous != read.Previous:
		return errMoved
	}
	return nil
}

// write files f, held for h, once the mirror shows the instance's log where the read
// asked for it, and errMoved once it does not: the write is not made. The file
// checks again, for a restart it holds, a read of the current log (Fill.Current). A
// write ctx ended for outliving its demand fails with errWriteGraceSpent.
func (s *syncer) write(ctx context.Context, h *Handle, read kubelet.Log, f logstore.Fill) (err error) {
	defer func() {
		if cause := context.Cause(ctx); err != nil && errors.Is(cause, errWriteGraceSpent) {
			err = cause
		}
	}()
	if err := s.servesAsRead(ctx, read); err != nil {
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
