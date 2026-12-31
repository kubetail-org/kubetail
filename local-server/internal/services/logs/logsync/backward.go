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
	"fmt"
	"slices"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
)

// backward reads the gap d stands in older from d.At, for h's caller, in windows: each
// one GET over a stretch of the log, newest window first, its lines oldest first. e is
// the saved lines at the gap's edges, and l the demand's limits. Off the log's end,
// with no line above, the first window reads with tailLines; under a line or a bound,
// it is a window of time ending there, sized from the rate of the saved lines above
// the gap (e.near). The read locates the instance before every GET.
//
//   - A window is written when it completes, and links up to the window newer than it,
//     or to the line the demand goes on from where the file holds it. An empty window
//     writes nothing: the window older than it links up over it.
//   - The first window ends at the line the demand goes on from, which it joins as
//     forward does, by the message the file holds of it, else by d.From's sum.
//   - A window cut part way is an island, linked to nothing: the lines between it and
//     the point were never read.
//   - The read goes on, window by window, until the file holds d.Want kept lines past
//     d.At, plus one, which says more lie older, or until the gap ends. The rest of
//     the gap below stays a live gap.
//   - A whole read (kubelet.Read.Whole) ends at the chunk below the gap, whose last
//     line links down to the oldest window, at d.Far, or at the log's first line,
//     which marks the oldest chunk at-beginning. Proved then holds the range below the
//     oldest line.
//   - A finished instance's newest line, the first a window off the end writes, marks
//     its chunk at-end.
//   - Proved holds each range between two windows' lines, and between the newest
//     line and d.At, which the read served no line in, though a link records it.
//   - A demand whose ctx ends stops the read once the window it is in has ended, and
//     that window is written: a window cut part way is written as an island, and the
//     read sends no GET after. The read and its writes outlive the demand by
//     WriteGrace.
//   - A read that l or a loud second cuts ends Cut (backwardRead.cut). The read
//     spends its limits, and reads one window past them: the one-second window, so a
//     demand whose limits are spent still reads one.
//   - A read the connection's retirement cuts past a completed window ends Cut there,
//     as kubelet.ErrRetired.
//   - A read that fails drops the window it is in, and answers a failedTry, which
//     tried judges: its edge is the oldest line written, or the start of the empty
//     windows that completed below it, which it proves, and the next try links up
//     over them.
//   - A read whose instance moved, at the locate before a GET or before a window's
//     write, stops there: the windows written stay, and it ends Replaced at the oldest
//     line written (backwardRead.replaced).
//   - A window that does not join a saved line stops the read (notJoined). One that
//     holds no line at the timestamp of the line the demand goes on from proves that
//     line rotated away, with every older one: its chunk is marked at-beginning, and
//     the range below is a lost gap. Otherwise a rotation inside the timestamp moved
//     another line to a saved line's position, and the read replaces the timestamp
//     (replace). A whole read that never met the chunk below the gap proves that
//     chunk's last line rotated away the same way, and marks at-beginning the oldest
//     chunk it wrote, or with none, the chunk of the line the demand goes on from.
func (s *syncer) backward(ctx context.Context, h *Handle, d Demand, e edges, l *kubelet.Limits) (Outcome, error) {
	log, err := s.locateServed(ctx, h)
	if errors.Is(err, ErrMoved) {
		return replacedAt(nil), nil
	}
	if err != nil {
		return Outcome{}, err
	}
	rctx, stop := outlive(ctx, s.reg.timing.WriteGrace)
	defer stop()
	b := &backwardRead{s: s, h: h, log: log, d: d, e: e, top: d.At.Prev()}
	switch {
	case e.from != nil:
		b.top = e.from.Pos.Prev()
		if e.held != nil {
			b.up = &e.from.Pos
		}
	case e.up != nil:
		b.up = &e.up.Pos
	}
	// answers holds whether the read may send its next GET, given once a window is
	// written. The read asks before any GET that follows a window, so the answer to
	// the window before has always been taken, and the send never waits: one is left
	// only after the last.
	answers := make(chan bool, 1)
	o := kubelet.Options{
		Limits:     l,
		AnswerWait: h.caller.Tries.AnswerWait,
		StallWait:  h.caller.Tries.StallWait,
		// The file is to hold Want kept lines past d.At, plus one, which says more lie
		// older.
		Batch: int64(d.Want + 1),
		Keep:  func(rec logline.Record) bool { return d.Keep(rec.Timestamp.UnixNano(), rec.Message) },
		Near:  e.near,
		More: func(rctx context.Context) bool {
			select {
			case ok := <-answers:
				return ok
			case <-rctx.Done():
				return false
			}
		},
		Check: func(rctx context.Context) error {
			if err := s.servesAsRead(rctx, h, log); err != nil {
				return fmt.Errorf("%w: %w", errCheck, err)
			}
			// The read replaces a window cut part way without asking More. The demand is
			// looked at after the locate, which may outlast it.
			return ctx.Err()
		},
	}
	switch {
	case e.from != nil:
		o.Until = logline.Bound{At: cursorAt(log, e.from.Pos), Inclusive: true}
	case d.At != logstore.Newest:
		o.Until = logline.Bound{At: cursorAt(log, d.At)}
	}
	switch {
	case e.past != nil:
		o.Since = logline.Bound{At: cursorAt(log, e.past.Pos), Inclusive: true}
	case d.Far != nil:
		o.Since = logline.Bound{At: cursorAt(log, *d.Far), Inclusive: true}
	}
	b.atEnd = log.Finished && o.Until.At.IsZero()
	r := h.caller.Backend.Backward(rctx, log, o)
	defer drain(r)

	var lines []logstore.Line
	// A window that did not join, or a write that failed, stops the read.
	var nj *notJoined
	var werr error
	for it := range r.Lines.Chan() {
		switch {
		case it.WindowCut:
			werr = b.island(rctx, lines, it.CutIn)
			lines = nil
		case it.WindowEnd:
			nj, werr = b.window(rctx, lines)
			lines = nil
			answers <- nj == nil && werr == nil && ctx.Err() == nil && b.kept <= d.Want
		default:
			lines = append(lines, lineOf(it))
		}
		if nj != nil || werr != nil {
			break
		}
	}
	// The read's ending is set once its lines close. A window the read ended inside is
	// dropped: the read stops between windows on its own, so only the write grace
	// running out or a failure ends one, and neither leaves a write to make.
	drain(r)
	fatal := kubelet.FatalError(r.Err)
	switch {
	case werr != nil:
		return b.writeFailed(werr)
	case nj != nil:
		return b.unjoined(ctx, rctx, nj)
	case fatal != nil:
		// Ahead of a cancel: a fatal failure the read met first is still the answer.
		return Outcome{}, fatal
	case ctx.Err() != nil:
		return Outcome{}, ctx.Err()
	case errors.Is(r.Err, ErrMoved):
		return b.replaced(), nil
	case errors.Is(r.Err, errCheck):
		return Outcome{}, r.Err
	}
	switch {
	case kubelet.FailureKind(r.Err) == kubelet.FailLimit, r.Err == nil && r.Short:
		return b.cut(r), nil
	case errors.Is(r.Err, kubelet.ErrRetired) && !r.Stop.IsZero():
		// The connection's retirement cut the read past a completed window: the page
		// ends there. One cut before any window is a failure, which tried reads again.
		return b.cut(r), nil
	case r.Err != nil:
		// The completed windows are written. The window the read failed inside is
		// dropped, so the next try reads it again whole.
		f := &failedTry{error: r.Err, edge: b.oldest, from: passedAt(b.oldest), kept: b.kept, log: log}
		if !r.Stop.IsZero() && r.Stop.IsMoment() {
			// Empty windows completed below every line written, from the moment the
			// read stopped at. A read cut before any window completed has no stop.
			start := logstore.Pos{TS: r.Stop.Timestamp.UnixNano()}
			b.out.prove(start, b.top)
			f.edge, f.from, f.up = &start, nil, b.up
		}
		f.proved = b.finish(Outcome{}).Proved
		return Outcome{}, f
	}

	// bottom is the oldest place the read proved, nil when it proved none below its
	// oldest window. atBeginning is the oldest window's first line being the log's.
	var bottom *logstore.Pos
	atBeginning := false
	switch {
	case !r.Whole:
	case e.past != nil && !b.linkedDown:
		// The log no longer holds the last line of the chunk below the gap: its first
		// line lies above it, and the range between is lost.
		atBeginning = true
	case e.past != nil:
		bottom = new(e.past.Pos.Next())
	case d.Far != nil:
		bottom = d.Far
	case r.AtBeginning:
		// With no lower bound, the oldest window's first line is the log's.
		atBeginning, bottom = true, new(logstore.Oldest)
	}
	if atBeginning && b.up == nil && e.past != nil {
		return s.firstAbove(ctx, h, d, b.finish(Outcome{Ending: Covered}), e, l)
	}
	if atBeginning {
		if err := b.write(rctx, logstore.Fill{Stream: s.row, Next: b.up, AtBeginning: true}); err != nil {
			return b.writeFailed(err)
		}
	}
	// A demand that ended during a write ends with its context's error, though the
	// write went through.
	if err := ctx.Err(); err != nil {
		return Outcome{}, err
	}
	if bottom != nil {
		b.out.prove(*bottom, b.top)
	}
	return b.finish(Outcome{Ending: Covered}), nil
}

// firstAbove is the outcome of d, a whole backward read that wrote no line, went on
// from none and never met the chunk below its gap, e's past: the kubelet holds no line
// in the stretch d read. A read newer from past, up to d's start, finds the kubelet's
// first line there, and with past's line rotated away, marks its chunk at-beginning, so
// the range between is a lost gap the reader crosses with a hole. Finding none, it
// proves the range lost. It reads nothing past d's start, which a closed window's
// bound can be. out is what the backward read proved, oldest first.
func (s *syncer) firstAbove(ctx context.Context, h *Handle, d Demand, out Outcome, e edges, l *kubelet.Limits) (Outcome, error) {
	from := &PassedLine{Pos: e.past.Pos}
	fd := Demand{At: e.past.Pos, Dir: logline.Newer, From: from, Far: new(d.At.Prev()), Keep: func(int64, string) bool { return true }}
	o, err := s.forward(ctx, h, fd, edges{from: from, held: e.past}, l)
	if err != nil {
		return Outcome{}, err
	}
	if o.Ending == Replaced {
		return replacedAt(nil), nil
	}
	// The read newer's proof goes first: a walk crosses a range by the first proof
	// that holds it, and only that one says the range is lost.
	out.Proved = append(o.Proved, out.Proved...)
	return out, nil
}

// backwardRead is one backward read's windows as the syncer writes them.
type backwardRead struct {
	s   *syncer
	h   *Handle
	log kubelet.Log
	d   Demand
	e   edges
	// atEnd is whether the read is off a finished instance's end, so its newest line is
	// the instance's last.
	atEnd bool
	// windows counts the windows that completed.
	windows int
	// up is where the next window links up to: the oldest line written, or the line
	// the demand goes on from while none is, nil with neither.
	up *logstore.Pos
	// oldest is the oldest line written, nil before the first.
	oldest *logstore.Pos
	// top is the newest place below every line written, down to which the read has
	// proved.
	top logstore.Pos
	// kept is the kept lines the completed windows wrote.
	kept int
	// linkedDown is whether a window reached the chunk below the gap and linked down to
	// it.
	linkedDown bool
	// out holds what the read proved, newest first.
	out Outcome
}

// finish is out with what the read proved, oldest first: the windows prove newest
// first. Every exit of a read goes through it once.
func (b *backwardRead) finish(out Outcome) Outcome {
	out.Proved = b.out.Proved
	slices.Reverse(out.Proved)
	return out
}

// replaced is the outcome of a read whose instance's log moved: Replaced at the
// oldest line written, with what the windows written proved.
func (b *backwardRead) replaced() Outcome {
	return b.finish(replacedAt(b.oldest))
}

// writeFailed is the outcome of a read whose last write failed with err: Replaced
// where the instance's log moved, else err.
func (b *backwardRead) writeFailed(err error) (Outcome, error) {
	if logMoved(err) {
		return b.replaced(), nil
	}
	return Outcome{}, err
}

// notJoined is a window that did not join a saved line at its edge, which stops the
// read. ts is the timestamp to replace, unless gone: the line the demand goes on from
// is gone from the log, with every line older.
type notJoined struct {
	ts   int64
	gone bool
}

// unjoined is the outcome of a read nj stopped, the windows before it written. A line
// that is gone marks its chunk at-beginning, where the file holds it, and the range
// below it is a lost gap. Otherwise nj's timestamp is replaced.
func (b *backwardRead) unjoined(ctx, rctx context.Context, nj *notJoined) (Outcome, error) {
	out := b.finish(Outcome{Ending: Covered})
	if !nj.gone {
		return b.s.replace(ctx, rctx, b.h, b.log, nj.ts, out.Proved)
	}
	if b.e.held != nil {
		if err := b.write(rctx, logstore.Fill{Stream: b.s.row, Next: &b.e.from.Pos, AtBeginning: true}); err != nil {
			return b.writeFailed(err)
		}
	}
	return out, ctx.Err()
}

// cut is the outcome of r, a read a limit, a loud second or the connection's
// retirement cut: Cut, at r's stop. The windows that completed are written, the one
// the read stopped inside dropped.
//
//   - A limit cuts the read between windows, a retirement inside one. Its edge is the
//     oldest line of the last window to complete, or where that window held no line,
//     the window's start, which Proved holds up to the oldest line written.
//   - A loud second cuts it at the second's top, the edge's: the page is cut there, and
//     the next reads on below it. Proved holds the second up to the oldest line written,
//     though the read left lines there, so the walk to the edge passes over them.
//
// A read cut with no window complete has no edge: the tailLines window off the log's
// end held no whole line.
func (b *backwardRead) cut(r *kubelet.Read) Outcome {
	cause := errSpent
	if r.Err != nil {
		cause = r.Err
	}
	switch {
	case r.Stop.IsZero():
		// The one Cut with no edge, which fails the page (errCutWithNoEdge).
		return b.finish(Outcome{Ending: Cut, Cause: cause})
	case r.Stop.IsMoment():
		edge := logstore.Pos{TS: r.Stop.Timestamp.UnixNano()}
		b.out.prove(edge, b.top)
		return b.finish(cutAt(edge, cause))
	}
	return b.finish(cutAt(r.Stop.Pos(), cause))
}

// window writes a completed window's lines, linked up, and counts its kept lines. A
// window that does not join a saved line at its edge answers a notJoined: the first
// writes nothing, and one that met the chunk below the gap writes its lines above that
// chunk's timestamp.
func (b *backwardRead) window(ctx context.Context, lines []logstore.Line) (*notJoined, error) {
	// A window off the end leaves out the moment it began in, so the first may hold
	// no line, and the newest line is then the next window's.
	f := logstore.Fill{Stream: b.s.row, Next: b.up, AtEnd: b.atEnd && b.up == nil}
	if b.windows == 0 && b.e.from != nil {
		n := len(lines)
		if n == 0 || lines[n-1].Pos != b.e.from.Pos || !b.e.joinsFrom(lines[n-1]) {
			ts := b.e.from.Pos.TS
			return &notJoined{ts: ts, gone: !slices.ContainsFunc(lines, func(l logstore.Line) bool { return l.TS == ts })}, nil
		}
		lines = lines[:n-1]
	}
	b.windows++
	var stop *notJoined
	if b.e.past != nil && len(lines) > 0 && lines[0].Pos == b.e.past.Pos {
		if b.e.joinsPast(lines[0]) {
			lines = lines[1:]
			f.Prev, f.Merge = &b.e.past.Pos, true
			b.linkedDown = true
		} else {
			ts := b.e.past.TS
			lines = slices.DeleteFunc(lines, func(l logstore.Line) bool { return l.TS == ts })
			stop = &notJoined{ts: ts}
		}
	}
	f.Lines = lines
	if err := b.write(ctx, f); err != nil {
		return nil, err
	}
	n := len(lines)
	if n == 0 {
		return stop, nil
	}
	b.out.prove(lines[n-1].Pos.Next(), b.top)
	b.top = lines[0].Pos.Prev()
	b.up = new(lines[0].Pos)
	b.oldest = b.up
	for _, l := range lines {
		if b.d.Keep(l.TS, l.Message) {
			b.kept++
		}
	}
	return stop, nil
}

// island writes the lines of a window cut part way in the second cutIn, linked to
// nothing. A line at either edge of the gap stays the chunk's that holds it. The
// lines of cutIn are left out: a later window reads that second whole, or the read
// stops there as too loud, and a read going older saves no line of a loud second
// (G23).
func (b *backwardRead) island(ctx context.Context, lines []logstore.Line, cutIn time.Time) error {
	lines = slices.DeleteFunc(lines, func(l logstore.Line) bool {
		return b.e.past != nil && l.Pos.Compare(b.e.past.Pos) <= 0 || b.e.from != nil && l.Pos.Compare(b.e.from.Pos) >= 0 ||
			l.TS >= cutIn.UnixNano()
	})
	return b.write(ctx, logstore.Fill{Stream: b.s.row, Lines: lines})
}

// write files f, if it is worth a write (worthWriting).
func (b *backwardRead) write(ctx context.Context, f logstore.Fill) error {
	if !worthWriting(f) {
		return nil
	}
	if err := b.s.write(ctx, b.h, b.log, f); err != nil {
		return err
	}
	b.d.saved(f)
	return nil
}

// rateAbove is the rate of row's saved lines above gap in rd, sampled oldest first from
// the first line of the chunk the gap ends at, the test of a line d's: what a backward
// read sizes its first window of time from. It is nil with too few lines to measure.
func rateAbove(rd logstore.Reader, row int64, d Demand, gap logstore.Gap) (*kubelet.Rate, error) {
	need := int64(d.Want + 1)
	var sample kubelet.Sample
	err := rd.Lines(row, gap.Before.Prev(), logstore.Newest, func(l logstore.Line) bool {
		ts := time.Unix(0, l.TS)
		sample.Add(ts, kubelet.WireBytes(ts, l.Message), d.Keep(l.TS, l.Message))
		return sample.Short(need)
	})
	rate, ok := sample.Rate()
	if err != nil || !ok {
		return nil, err
	}
	return &rate, nil
}

// errCheck is a read the check before one of its GETs ended, which could not locate
// the instance: it wraps why.
var errCheck = errors.New("logsync: locating the instance before a GET")
