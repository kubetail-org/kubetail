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

package kubelet

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
)

// Edge is the newest finished line a log holds, as ProbeEdge finds it: Line, or with
// none, Moment alone, that line's time.
type Edge struct {
	Line   *logline.Record
	Moment time.Time
}

// maxProbeLines is the most lines newestFinished asks for in one GET.
const maxProbeLines = 1 << 16

// ProbeEdge is l's edge, the newest finished line its log holds now, false for a log
// with none. newestFinished finds that line's time T, but cannot number it: a
// tailLines read can begin inside a moment, and inside a split message, whose rest it
// stamps with that part's own time. A second GET, from the second before T's, reads
// up to T, and the last line it returns is the edge. It numbers T's moment from its
// top, and returns whole a split message that began in either second. When it
// returns no line, the edge is the moment T: a rotation between the GETs took T's
// lines, or T is the last part of a message stamped over a second apart.
//
// A failure of any GET fails the probe: a read that failed before its first line
// would pass for an edge with no line, and one that failed part way for an older edge.
// So does a cancelled one, which a read ends clean. Each GET keeps o's AnswerWait and
// StallWait.
func ProbeEdge(ctx context.Context, get Getter, l Log, o Options) (Edge, bool, error) {
	r := &reader{ctx: ctx, get: get, Key: l.Key, previous: l.Previous, instance: l.Instance}
	o = Options{AnswerWait: o.AnswerWait, StallWait: o.StallWait}
	newest, ok, err := r.newestFinished(o)
	if !ok || err != nil {
		return Edge{}, false, err
	}
	o.Since = logline.Bound{At: logline.MomentAt(newest.Truncate(time.Second).Add(-time.Second)), Inclusive: true}
	o.Until = logline.Bound{At: logline.MomentAt(newest), Inclusive: true}
	read := readForward(ctx, get, l, o)
	var last *logline.Record
	for item := range read.Lines.Chan() {
		last = &item.Record
	}
	switch {
	case read.Err != nil:
		return Edge{}, false, read.Err
	case ctx.Err() != nil:
		return Edge{}, false, ctx.Err()
	case last == nil:
		return Edge{Moment: newest}, true, nil
	}
	return Edge{Line: last}, true, nil
}

// newestFinished is the time of the log's newest finished line, false when it holds
// none, from GETs with tailLines. A message still being written reaches a GET as its
// parts so far, with no newline; a read drops it, and it belongs to the live part, so
// the edge lies before it. tailLines counts parts, so each GET asks for twice the
// lines the last did, until one returns a finished line, or the log holds none. A body
// with no line at all is an empty log, or a late failure, which may also follow the
// lines.
func (r *reader) newestFinished(o Options) (time.Time, bool, error) {
	for n := 1; n <= maxProbeLines; n *= 2 {
		q := r.query(time.Time{})
		q.Set("tailLines", strconv.Itoa(n))
		data, err := r.getAll(q, o)
		if err != nil {
			return time.Time{}, false, err
		}
		var newest time.Time
		for {
			i := bytes.IndexByte(data, '\n')
			if i < 0 {
				break
			}
			if rec, ok := ParseLine(data[:i]); ok {
				newest = rec.Timestamp
			}
			data = data[i+1:]
		}
		if err := r.lateFailure(data); err != nil {
			return time.Time{}, false, err
		}
		if !newest.IsZero() {
			return newest, true, nil
		}
		if _, ok := ParseLine(data); !ok {
			return time.Time{}, false, nil
		}
		finished, err := r.holdsFinishedLine(o)
		if !finished || err != nil {
			return time.Time{}, false, err
		}
	}
	return time.Time{}, false, fmt.Errorf("no finished line in the last %d lines", maxProbeLines) // coverage:ignore a test would write 65,536 parts of one message
}

// holdsFinishedLine is whether the log holds a finished line, read from its start up
// to its first newline. A log whose body ends first is an unfinished message alone,
// however long, or a late failure. Neither a time nor a prefix can tell: a finished
// line before the message can share its timestamp, and open with its text.
func (r *reader) holdsFinishedLine(o Options) (bool, error) {
	body, err := r.open(r.query(time.Time{}), o)
	if err != nil {
		return false, err
	}
	defer body.Close()
	br := bufio.NewReader(body)
	// head is the body's opening bytes, where a late failure's message is.
	var head []byte
	for {
		chunk, err := br.ReadSlice('\n')
		head = append(head, chunk[:min(len(chunk), maxStatusBody-len(head))]...)
		switch {
		case err == nil:
			return true, nil
		case errors.Is(err, bufio.ErrBufferFull):
		case errors.Is(err, io.EOF):
			return false, r.lateFailure(head)
		default:
			return false, err
		}
	}
}

// getAll is the whole body of one GET of the log with q.
func (r *reader) getAll(q url.Values, o Options) ([]byte, error) {
	body, err := r.open(q, o)
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(body)
	if closeErr := body.Close(); err == nil {
		err = closeErr
	}
	return data, err
}
