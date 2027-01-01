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

package logstest

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// Backend is one container's log in memory, answered request by request as a
// test scripts it: a kubelet with no socket, which a test under testing/synctest
// can read and follow. kubelet.New(b.Get) reads it. It answers each parameter as
// Server does, and records every request.
type Backend struct {
	// Refused builds the error Get answers a denial with. Unset, Get answers the
	// Denial itself.
	Refused func(Denial) error

	mu      sync.Mutex
	part    int
	current *history
	// previous is nil until the container restarts.
	previous *history
	script   []Answer
	requests []url.Values
}

// Answer is how Backend answers one request. The zero Answer is the log, cut by
// the request's parameters.
type Answer struct {
	// Hold, when set, holds the answer until it closes or the request's context
	// ends.
	Hold <-chan struct{}
	// Deny answers with a refusal: a status, or with Late a 200 whose body ends
	// with the message.
	Deny *Denial
	// Cut fails the body with ErrBroken after its first After lines. A follow
	// waits for the lines its first answer lacks.
	Cut   bool
	After int
}

// NewBackend is a backend whose log holds lines, and whose container has not
// restarted: a read of its previous log is refused, as the kubelet refuses it. A
// long message is split every 16 KiB, the runtime's default.
func NewBackend(lines ...string) *Backend {
	return &Backend{part: defaultPart, current: newHistory(defaultPart, lines...)}
}

// Script answers the next requests, one Answer each, after those scripted
// earlier. A request past the script is answered with the log.
func (b *Backend) Script(answers ...Answer) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.script = append(b.script, answers...)
}

// SetPart sets the most bytes of a message one part holds, as Server's Part.
func (b *Backend) SetPart(n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.part = n
}

// Add appends lines to the log, as a running container writes them.
func (b *Backend) Add(lines ...string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.current.add(b.part, lines...)
}

// AddPart appends one part of a message to the log, as Server's AddPart.
func (b *Backend) AddPart(line string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.current.addPart(line)
}

// Rotate drops the log's oldest records from every later read, up to the first
// one written at or after d past 10:00, as a rotation drops the oldest file. A
// follow open across it still sends them.
func (b *Backend) Rotate(d time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.current.rotate(at(d))
}

// Clear empties the log, as Server's Clear.
func (b *Backend) Clear() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.current.start = len(b.current.records)
}

// ClearPrevious empties the previous log, as Server's Clear of it. A container
// that has not restarted has none.
func (b *Backend) ClearPrevious() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.previous != nil {
		b.previous.start = len(b.previous.records)
	}
}

// Restart has the container run its next instance, writing lines: the log it had
// becomes its previous one, and its follows end.
func (b *Backend) Restart(lines ...string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.current.stop()
	b.previous, b.current = b.current, newHistory(b.part, lines...)
}

// Wait has the container stop and wait to start again: its follows end, and its log
// is the previous log too, as the kubelet serves a waiting container's last instance
// for either request.
func (b *Backend) Wait() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.current.stop()
	b.previous = b.current
}

// End ends the log's follows, and any opened after, at what the log holds, as a
// container that stopped.
func (b *Backend) End() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.current.stop()
}

// Requests is every request's query so far, in order.
func (b *Backend) Requests() []url.Values {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.requests)
}

// Get answers one request for the log as the next Answer of the script says. The
// path only names the pod a missing previous log is refused for. With follow=true the body goes on with each line added after the
// request until the instance ends, limitBytes is spent, the body is closed or the
// request's context ends. A body that reaches limitBytes ends clean, a scripted
// cut or not.
func (b *Backend) Get(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
	q = cloneQuery(q)
	b.mu.Lock()
	b.requests = append(b.requests, q)
	var a Answer
	if len(b.script) > 0 {
		a, b.script = b.script[0], b.script[1:]
	}
	b.mu.Unlock()
	if a.Hold != nil {
		select {
		case <-a.Hold:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if a.Deny != nil && !a.Deny.Late {
		return nil, refusal(b.Refused, *a.Deny)
	}

	follow := q.Get("follow") == "true"
	b.mu.Lock()
	h := b.current
	if q.Get("previous") == "true" {
		h = b.previous
	}
	if h == nil {
		b.mu.Unlock()
		return nil, refusal(b.Refused, noPrevious(keyOf(path, q)))
	}
	recs, sent, ended := h.read(follow)
	b.mu.Unlock()
	text, open := cut(recs, q)
	out := &stream{open: open, ctx: ctx, mu: &b.mu, h: h, from: sinceOf(q), n: sent, left: budgetOf(q), cutAfter: -1, closed: make(chan struct{})}
	if !follow || ended {
		out.end = io.EOF
	}
	if a.Cut {
		text = firstLines(text, a.After)
		if out.cutAfter = a.After - strings.Count(text, "\n"); out.cutAfter == 0 || !follow {
			out.end = ErrBroken
		}
	}
	out.buf = out.left.take(text)
	if a.Deny != nil {
		// The kubelet writes its failure past limitBytes, which counts log bytes.
		out.buf, out.end = out.buf+a.Deny.Message, io.EOF
	}
	return out, nil
}

// stream is the body of one answer: what its request answered, then, for a follow,
// each record h is written with past the nth, from sinceTime on, until end says
// how it ended.
type stream struct {
	ctx  context.Context
	mu   *sync.Mutex
	h    *history
	from time.Time
	n    int
	buf  string
	left budget
	// open is whether what the body has sent ends inside a message.
	open bool
	// cutAfter is how many more lines the body carries before it breaks, negative
	// for a body that does not.
	cutAfter int
	// end is how the body ends once buf is read, nil while it goes on. A body
	// that has spent limitBytes ends clean, whatever end says.
	end       error
	closed    chan struct{}
	closeOnce sync.Once
}

func (f *stream) Read(p []byte) (int, error) {
	for {
		select {
		case <-f.closed:
			return 0, http.ErrBodyReadAfterClose
		default:
		}
		if len(p) == 0 {
			return 0, nil
		}
		if f.buf != "" {
			n := copy(p, f.buf)
			f.buf = f.buf[n:]
			return n, nil
		}
		if f.left.spent() {
			return 0, io.EOF
		}
		if f.end != nil {
			return 0, f.end
		}
		recs, ended, changed, err := unread(f.ctx, f.mu, f.h, f.n)
		if err != nil {
			return 0, err
		}
		f.n += len(recs)
		var text string
		text, f.open = write(recs, f.from, f.open)
		if ended {
			f.end = io.EOF
		}
		if f.cutAfter > 0 {
			text = firstLines(text, f.cutAfter)
			if f.cutAfter -= strings.Count(text, "\n"); f.cutAfter == 0 {
				f.end = ErrBroken
			}
		}
		f.buf = f.left.take(text)
		if f.buf != "" || f.end != nil {
			continue
		}
		select {
		case <-changed:
		case <-f.closed:
		case <-f.ctx.Done():
		}
	}
}

// Close ends the body: a read waiting on it returns, and a later one fails.
func (f *stream) Close() error {
	f.closeOnce.Do(func() { close(f.closed) })
	return nil
}
