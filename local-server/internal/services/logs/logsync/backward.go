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
// the saved lines at the gap's edges. Off the log's end, with no line above, the first
// window reads with tailLines; under a line or a bound, it is a window of time ending
// there, sized from the rate of the saved lines above the gap (e.near). The read
// locates the instance before every GET.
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
//   - A read that h's caller's limits or a loud second cut ends Cut (backwardRead.cut).
//     The read spends its limits, and reads one window past them: the one-second
//     window, so a demand whose limits are spent still reads one.
//   - A read that fails drops the window it is in, and answers a failedTry, which
//     tried judges: its edge is the oldest line written, or the start of the empty
//     windows that completed below it, which it proves, and the next try links up
//     over them.
func (s *syncer) backward(ctx context.Context, h *Handle, d Demand, e edges) (Outcome, error) {
	log, err := s.locateServed(ctx)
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
		Limits:     h.caller.Limits,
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
			if err := s.servesAsRead(rctx, log); err != nil {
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
	for it := range r.Lines.Chan() {
		switch {
		case it.WindowCut:
			if err := b.island(rctx, lines, it.CutIn); err != nil {
				return Outcome{}, err
			}
			lines = nil
		case it.WindowEnd:
			if err := b.window(rctx, lines); err != nil {
				return Outcome{}, err
			}
			lines = nil
			answers <- ctx.Err() == nil && b.kept <= d.Want
		default:
			lines = append(lines, lineOf(it))
		}
	}
	// The read's ending is set once its lines close. A window the read ended inside is
	// dropped: the read stops between windows on its own, so only the write grace
	// running out or a failure ends one, and neither leaves a write to make.
	drain(r)
	switch {
	case ctx.Err() != nil:
		return Outcome{}, ctx.Err()
	case errors.Is(r.Err, errMoved):
		panic("not implemented: step 11") // coverage:ignore step 11 builds a read whose log moved
	case errors.Is(r.Err, errCheck):
		return Outcome{}, r.Err
	}
	if err := kubelet.FatalError(r.Err); err != nil {
		return Outcome{}, err
	}
	switch {
	case kubelet.FailureKind(r.Err) == kubelet.FailLimit, r.Err == nil && r.Short:
		return b.cut(r), nil
	case r.Err != nil:
		// The completed windows are written. The window the read failed inside is
		// dropped, so the next try reads it again whole.
		f := &failedTry{error: r.Err, edge: b.oldest, from: passedAt(b.oldest), kept: b.kept, previous: log.Previous}
		if !r.Stop.IsZero() && r.Stop.IsMoment() {
			// Empty windows completed below every line written, from the moment the
			// read stopped at. A read cut before any window completed has no stop.
			start := logstore.Pos{TS: r.Stop.Timestamp.UnixNano()}
			b.out.prove(start, b.top)
			f.edge, f.from, f.up = &start, nil, b.up
		}
		slices.Reverse(b.out.Proved)
		f.proved = b.out.Proved
		return Outcome{}, f
	}

	// bottom is the oldest place the read proved, nil when it proved none below its
	// oldest window.
	var bottom *logstore.Pos
	switch {
	case !r.Whole:
	case e.past != nil:
		if !b.linkedDown {
			panic("not implemented: step 11") // coverage:ignore step 11 builds a read that does not join
		}
		bottom = new(e.past.Pos.Next())
	case d.Far != nil:
		bottom = d.Far
	case r.AtBeginning:
		// With no lower bound, the oldest window's first line is the log's.
		if err := b.write(rctx, logstore.Fill{Stream: s.row, Next: b.up, AtBeginning: true}); err != nil {
			return Outcome{}, err
		}
		bottom = new(logstore.Oldest)
	}
	// A demand that ended during a write ends with its context's error, though the
	// write went through.
	if err := ctx.Err(); err != nil {
		return Outcome{}, err
	}
	if bottom != nil {
		b.out.prove(*bottom, b.top)
	}
	slices.Reverse(b.out.Proved)
	b.out.Ending = Covered
	return b.out, nil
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

// cut is the outcome of r, a read a limit or a loud second cut: Cut, at r's stop. The
// windows that completed are written, the one the read stopped inside dropped.
//
//   - A limit cuts the read between windows. Its edge is the oldest line of the last
//     window to complete, or where that window held no line, the window's start, which
//     Proved holds up to the oldest line written.
//   - A loud second cuts it at the second's top, the edge's: the page is cut there, and
//     the next reads on below it. Proved holds the second up to the oldest line written,
//     though the read left lines there, so the walk to the edge passes over them.
//
// A read cut with no window complete has no edge: the tailLines window off the log's
// end held no whole line.
func (b *backwardRead) cut(r *kubelet.Read) Outcome {
	out := b.out
	out.Ending, out.Cause = Cut, errSpent
	if r.Err != nil {
		out.Cause = r.Err
	}
	switch {
	case r.Stop.IsZero():
	case r.Stop.IsMoment():
		out.Edge = &logstore.Pos{TS: r.Stop.Timestamp.UnixNano()}
		out.prove(*out.Edge, b.top)
	default:
		out.Edge = new(r.Stop.Pos())
	}
	slices.Reverse(out.Proved)
	return out
}

// window writes a completed window's lines, linked up, and counts its kept lines.
func (b *backwardRead) window(ctx context.Context, lines []logstore.Line) error {
	// A window off the end leaves out the moment it began in, so the first may hold
	// no line, and the newest line is then the next window's.
	f := logstore.Fill{Stream: b.s.row, Next: b.up, AtEnd: b.atEnd && b.up == nil}
	if b.windows == 0 && b.e.from != nil {
		n := len(lines)
		if n == 0 || lines[n-1].Pos != b.e.from.Pos || !b.e.joinsFrom(lines[n-1]) {
			panic("not implemented: step 11") // coverage:ignore step 11 builds a read that does not join
		}
		lines = lines[:n-1]
	}
	b.windows++
	if b.e.past != nil && len(lines) > 0 && lines[0].Pos == b.e.past.Pos {
		if !b.e.joinsPast(lines[0]) {
			panic("not implemented: step 11") // coverage:ignore step 11 builds a read that does not join
		}
		lines = lines[1:]
		f.Prev, f.Merge = &b.e.past.Pos, true
		b.linkedDown = true
	}
	f.Lines = lines
	if err := b.write(ctx, f); err != nil {
		return err
	}
	n := len(lines)
	if n == 0 {
		return nil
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
	return nil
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
	return b.s.write(ctx, b.h, b.log, f)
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
