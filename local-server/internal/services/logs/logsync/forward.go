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
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
)

// forward reads gap newer from d.At for h's caller: one GET from d.At's second, oldest line
// first, written a batch at a time as it arrives and stopped at d.Far.
//
//   - A chunk claims coverage only from the first line the read returned: sinceTime is
//     whole seconds, and the lines before d.At are dropped. Proved holds the range from
//     d.At up to that line.
//   - The read joins the line it went on from when the GET returned a line at that
//     position with the same message: the message the file holds of it, or where the
//     file no longer holds the line, d.From's sum. An empty message is a message. With
//     neither, the position alone joins. Joined, the first batch links down to that
//     line where the file holds it.
//   - Not joined, the read cannot tell which of its lines at that timestamp were
//     delivered: it writes them all in a chunk linked to nothing and marked replaced,
//     in place of every line the file holds at that timestamp. A reader that went on
//     from one of those lines finds the mark, and gives the timestamp again (G47).
//   - The last batch links up only when the read reached the chunk past the gap. A
//     read cut short leaves the rest a live gap.
//   - A read that served every line up to d.Far ends Covered, with Proved the range
//     past its last line: the whole range it read when it returned none.
//   - A read that went on from a saved line and began past that line's second proves
//     the line rotated away: it writes an at-beginning chunk, linked to nothing.
//   - A finished instance read to its last line marks its newest chunk at-end.
//   - A demand whose ctx ends stops the read at the line it is on. What the read
//     received is written, and the rest of the gap stays a live gap.
//
// The read also stops once it has written d.Want lines that d.Keep keeps: the rest of
// the gap stays a live gap.
func (s *syncer) forward(ctx context.Context, h *Handle, d Demand, gap logstore.Gap) (Outcome, error) {
	if d.From != nil || gap.After != nil || gap.Before != nil {
		panic("not implemented: step 6") // coverage:ignore step 6 builds a read beside saved lines
	}
	log, err := s.locateServed(ctx)
	if err != nil {
		return Outcome{}, err
	}
	o := kubelet.Options{Limits: h.caller.Limits}
	if d.At != logstore.Oldest {
		o.Since = logline.Bound{At: cursorAt(log, d.At)}
	}
	if d.Far != nil {
		o.Until = logline.Bound{At: cursorAt(log, *d.Far), Inclusive: true}
	}
	r := h.caller.Backend.Forward(ctx, log, o)
	defer drain(r)

	// A write, and the locate before it, outlives the demand by WriteGrace: what the
	// read received is written though the demand ends meanwhile.
	wctx, stop := outlive(ctx, s.reg.timing.WriteGrace)
	defer stop()
	b := &batcher{
		s: s, h: h, log: log, ret: s.reg.file.Retention(),
		// A read with no lower bound starts at the log's first line.
		fill: logstore.Fill{Stream: s.row, AtBeginning: d.At == logstore.Oldest},
	}
	kept, filled := 0, false
	for it := range r.Lines.Chan() {
		l := logstore.Line{TS: it.Timestamp.UnixNano(), Ord: it.Ordinal, Message: it.Message}
		if err := b.add(wctx, l); err != nil {
			return Outcome{}, err
		}
		if d.Keep(l.TS, l.Message) {
			kept++
		}
		if kept >= d.Want {
			filled = true
			break
		}
		// The read's own stop races its next line.
		if ctx.Err() != nil {
			break
		}
	}
	// The read's ending is set once its lines close.
	drain(r)
	if ctx.Err() != nil {
		// The rest of the gap stays a live gap: the next demand reads it from the
		// file's new edge.
		if err := b.flush(wctx, false); err != nil {
			return Outcome{}, err
		}
		return Outcome{}, ctx.Err()
	}
	if err := kubelet.FatalError(r.Err); err != nil {
		return Outcome{}, err
	}
	switch {
	case filled:
	case r.Err != nil:
		panic("not implemented: step 8") // coverage:ignore step 8 builds a failed read
	case r.Short:
		panic("not implemented: step 9") // coverage:ignore step 9 builds a read cut at a limit
	}
	if err := b.flush(wctx, !filled && r.AtEnd); err != nil {
		return Outcome{}, err
	}
	// A demand that ended during the write ends with its context's error, though the
	// write went through.
	if err := ctx.Err(); err != nil {
		return Outcome{}, err
	}
	out := Outcome{Ending: Covered}
	// The read served every line from d.At: the range before its first line holds none.
	if b.first != nil && d.At.Next().Compare(b.first.Prev()) <= 0 {
		out.Proved = append(out.Proved, Proved{From: d.At.Next(), To: b.first.Prev()})
	}
	if filled {
		return out, nil
	}
	if d.Far == nil {
		if b.last == nil {
			panic("not implemented: step 12") // coverage:ignore step 12 builds a read at the live end
		}
		return out, nil
	}
	// The read served every line up to the far bound: the range past its last line
	// holds none.
	from := d.At.Next()
	if b.last != nil {
		from = b.last.Next()
	}
	if from.Compare(*d.Far) <= 0 {
		out.Proved = append(out.Proved, Proved{From: from, To: *d.Far})
	}
	return out, nil
}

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

// flush writes the batch if it holds a line, marked at-end when atEnd.
func (b *batcher) flush(ctx context.Context, atEnd bool) error {
	n := len(b.fill.Lines)
	if n == 0 {
		return nil
	}
	b.fill.AtEnd = atEnd
	if err := b.s.write(ctx, b.h, b.log, b.fill); err != nil {
		if cause := context.Cause(ctx); errors.Is(cause, errWriteGraceSpent) {
			return cause
		}
		return err
	}
	if b.first == nil {
		b.first = new(b.fill.Lines[0].Pos)
	}
	b.last = new(b.fill.Lines[n-1].Pos)
	b.fill, b.bytes = logstore.Fill{Stream: b.s.row, Prev: b.last, Merge: true}, 0
	return nil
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

// locateServed is how the kubelet serves the syncer's instance now.
func (s *syncer) locateServed(ctx context.Context) (kubelet.Log, error) {
	log, ok, err := s.reg.locate(ctx, s.inst)
	switch {
	case err != nil:
		return kubelet.Log{}, err
	case !ok:
		panic("not implemented: step 11") // coverage:ignore step 11 builds an instance no request serves
	}
	return log, nil
}

// write files f, held for h, once the mirror shows the instance's log where the read
// asked for it.
func (s *syncer) write(ctx context.Context, h *Handle, read kubelet.Log, f logstore.Fill) error {
	log, err := s.locateServed(ctx)
	if err != nil {
		return err
	}
	if log.Key != read.Key || log.Previous != read.Previous {
		panic("not implemented: step 11") // coverage:ignore step 11 builds a read whose log moved
	}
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
