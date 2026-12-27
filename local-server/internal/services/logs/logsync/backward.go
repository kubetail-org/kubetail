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

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
)

// backward reads one window of the gap d stands in, older from d.At, for h's caller:
// one GET over a stretch of the log, its lines oldest first. e is the saved lines at
// the gap's edges. Off the log's end, with no line above, the window reads with
// tailLines; under a line or a bound, it is a window of time ending there. The read
// is refused its next GET, and the rest of the gap below the window stays a live gap:
// the reader's next demand reads on from the window's oldest line. It locates the
// instance before every GET.
//
//   - The window ends at the line the demand goes on from, which it joins as forward
//     does, by the message the file holds of it, else by d.From's sum. That line links
//     up to the window's newest where the file holds it.
//   - The window is written once the read ends.
//   - A whole read (kubelet.Read.Whole) ends at the chunk below the gap, whose last
//     line links down to the window's oldest, at d.Far, or at the log's first line,
//     which marks the oldest chunk at-beginning. Proved then holds the range below
//     the window's oldest line.
//   - A finished instance's window off the end marks its newest chunk at-end.
//   - Proved holds the range between the window's newest line and d.At, which the read
//     served no line in, though a link records it.
//   - A demand whose ctx ends writes nothing: the gap stays a live gap.
func (s *syncer) backward(ctx context.Context, h *Handle, d Demand, e edges) (Outcome, error) {
	log, err := s.locateServed(ctx)
	if err != nil {
		return Outcome{}, err
	}
	o := kubelet.Options{
		Limits: h.caller.Limits,
		// The file is to hold Want kept lines past d.At, plus one, which says more lie
		// older.
		Batch: int64(d.Want + 1),
		Keep:  func(rec logline.Record) bool { return d.Keep(rec.Timestamp.UnixNano(), rec.Message) },
		More:  func(context.Context) bool { return false },
		Check: func(ctx context.Context) error {
			if err := s.servesAsRead(ctx, log); err != nil {
				return fmt.Errorf("%w: %w", errCheck, err)
			}
			return nil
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
	r := h.caller.Backend.Backward(ctx, log, o)
	defer drain(r)

	var lines []logstore.Line
	for it := range r.Lines.Chan() {
		switch {
		case it.WindowCut:
			panic("not implemented: step 7") // coverage:ignore step 7 task 4 builds islands
		case it.WindowEnd:
			// The window is whole. More stops the read before the next.
		default:
			lines = append(lines, lineOf(it))
		}
	}
	// The read's ending is set once its lines close.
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
	case r.Err != nil:
		panic("not implemented: step 8") // coverage:ignore step 8 builds a failed read
	case r.Short:
		panic("not implemented: step 9") // coverage:ignore step 9 builds a read cut at a limit
	}

	f := logstore.Fill{Stream: s.row, AtEnd: log.Finished && o.Until.At.IsZero()}
	// top is the newest place the read proved, below the line it goes on from.
	top := d.At.Prev()
	if e.from != nil {
		n := len(lines)
		if n == 0 || lines[n-1].Pos != e.from.Pos || !e.joinsFrom(lines[n-1]) {
			panic("not implemented: step 11") // coverage:ignore step 11 builds a read that does not join
		}
		lines = lines[:n-1]
		top = e.from.Pos.Prev()
		if e.held != nil {
			f.Next = &e.from.Pos
		}
	}
	// bottom is the oldest place the read proved, nil when it proved none below its
	// window.
	var bottom *logstore.Pos
	switch {
	case !r.Whole:
	case e.past != nil:
		if len(lines) == 0 || lines[0].Pos != e.past.Pos || !e.joinsPast(lines[0]) {
			panic("not implemented: step 11") // coverage:ignore step 11 builds a read that does not join
		}
		lines = lines[1:]
		f.Prev, f.Merge = &e.past.Pos, true
		bottom = new(e.past.Pos.Next())
	case d.Far != nil:
		bottom = d.Far
	case r.AtBeginning:
		// With no lower bound, the read's first line is the log's.
		f.AtBeginning = true
		bottom = new(logstore.Oldest)
	}
	if !r.Whole && len(lines) == 0 {
		panic("not implemented: step 7") // coverage:ignore step 7 task 4 builds the empty window
	}
	f.Lines = lines

	if worthWriting(f) {
		// The write, and the locate before it, outlives the demand by WriteGrace.
		wctx, stop := outlive(ctx, s.reg.timing.WriteGrace)
		defer stop()
		if err := s.write(wctx, h, log, f); err != nil {
			return Outcome{}, err
		}
	}
	// A demand that ended during the write ends with its context's error, though the
	// write went through.
	if err := ctx.Err(); err != nil {
		return Outcome{}, err
	}
	out := Outcome{Ending: Covered}
	n := len(lines)
	// under is the newest place below the window's lines: top, with no line.
	under := top
	if n > 0 {
		under = lines[0].Pos.Prev()
	}
	if bottom != nil {
		out.prove(*bottom, under)
	}
	if n > 0 {
		out.prove(lines[n-1].Pos.Next(), top)
	}
	return out, nil
}

// errCheck is a read the check before one of its GETs ended, which could not locate
// the instance: it wraps why.
var errCheck = errors.New("logsync: locating the instance before a GET")
