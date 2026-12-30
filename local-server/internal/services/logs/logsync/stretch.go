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
	"time"

	"github.com/amorey/gobus/conflate"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// errUnsaved is a demand whose follow held lines it did not save within two flush
// intervals.
var errUnsaved = errors.New("logsync: the follow did not save the lines it held")

// errDisconnected is a demand whose follow stayed disconnected through its caller's
// tries, with no failure to name.
var errDisconnected = errors.New("logsync: the follow is not connected")

// errFileClosed is a demand waiting for a commit when the file closed.
var errFileClosed = fmt.Errorf("logsync: the file closed: %w", logstore.ErrClosed)

// since is the place the follow's stretch lies past: Committed, else start before the
// first commit, else the log's beginning. Coverage takes it as its tail, so a follow
// from the beginning has every gap of the row Tailed until it commits.
func (r *followRead) since() logstore.Pos {
	switch c := r.tail.Committed(); {
	case c != nil:
		return *c
	case r.start != nil:
		return *r.start
	}
	return logstore.Oldest
}

// places is the read's two places as of one moment: since, and held, the last line
// the follow has received and not saved, nil when the file holds every line received.
func (r *followRead) places() (since logstore.Pos, held *logstore.Pos) {
	// Received is loaded first, so a commit between the two is not taken for a line
	// still held.
	received := r.received.Load()
	since = r.since()
	if received != nil && received.Compare(since) > 0 {
		held = received
	}
	return since, held
}

// followLook is everything a demand's look at the follow needs, of one view. A read
// whose writer has failed is nil, not connected and holds nothing.
type followLook struct {
	// read is the read the follow writes now.
	read *followRead
	// changed closes when the follow publishes its next view.
	changed <-chan struct{}
	// connected, since and failure are the state's. failure is no error of the look.
	connected bool
	since     logstore.Pos
	failure   error
	// held is the last line received and not saved, nil when the file holds every
	// line received.
	held *logstore.Pos
}

// look is one look at the follow, of its latest view.
func (f *follow) look() followLook {
	for {
		v := f.view.Load()
		since, held := v.read.places()
		// A view published since is looked at instead: no answer joins a connection to
		// a commit that came after it ended.
		if f.view.Load() != v { // coverage:ignore a view published between two loads, which no test can order
			continue
		}
		l := followLook{read: v.read, changed: v.changed, connected: v.state.Connected, since: since, failure: v.state.Failure, held: held}
		select {
		case <-v.read.tail.Failed():
			// The writer saves none of what the read holds, and the follow reads from a
			// new place once it has seen so. Until then it is no read a demand waits on.
			l.read, l.connected, l.held = nil, false, nil
		default:
		}
		return l
	}
}

// followSince is the follow's since, nil with no follow.
func (s *syncer) followSince() *logstore.Pos {
	if f := s.follow.Load(); f != nil {
		return new(f.read().since())
	}
	return nil
}

// FollowSaved is the last line a follow of the instance has saved, nil before the
// first. It moves only as a follow commits, so a caller that waits for the follow
// tells its progress from another read's writes to the row. A follow that ends, or
// starts again, takes none of it back.
func (h *Handle) FollowSaved() *logstore.Pos {
	if f := h.s.follow.Load(); f != nil {
		if c := f.read().tail.Committed(); c != nil {
			return c
		}
	}
	return h.s.saved.Load()
}

// keepSaved keeps the last line r's writer saved, which FollowSaved answers once the
// follow has left r. It is called before the follow leaves, so no caller finds
// neither.
func (s *syncer) keepSaved(r *followRead) {
	if c := r.tail.Committed(); c != nil {
		s.saved.Store(c)
	}
}

// step is what a demand at the follow's stretch does after a look at the follow.
type step int

const (
	// stepAnswer ends the demand, with the outcome or the error.
	stepAnswer step = iota
	// stepAskQueue hands the demand to the queue.
	stepAskQueue
	// stepAwaitCommit waits for the follow to save what it held when the demand came.
	stepAwaitCommit
	// stepAwaitFollow waits for a follow that is not connected.
	stepAwaitFollow
)

// demandLook is one look at the follow by a demand that stood in its stretch when it
// came.
// What the demand does next is a function of it alone (step), so no wait decides
// inside a select.
type demandLook struct {
	dir logline.Direction
	// next is the first place past the demand's At, its way.
	next logstore.Pos
	// follows is whether the demand's handle holds the follow.
	follows bool
	// since is the follow's since, and held the last line it has received and not
	// saved, nil with none.
	since logstore.Pos
	held  *logstore.Pos
	// connected and failure are the follow's state.
	connected bool
	failure   error
	// awaited is the last line the follow's read held when the demand first looked at
	// it, which the demand waits for it to save, nil when it held none the demand reads
	// toward. A demand waits for one line of a read: every line the read receives after
	// lies past it.
	awaited *logstore.Pos
	// unsaved is the commit wait's timer having fired, and disconnected the timer of
	// the wait for a follow that is not connected.
	unsaved, disconnected bool
	// ended is the syncer or the file having ended, nil before.
	ended error
}

// step is what the demand does. A timer that has fired fails the demand only where
// the look finds nothing else: a close, a commit or a connection that came with the
// timer is the answer.
func (v demandLook) step() (step, Outcome, error) {
	older := v.dir == logline.Older
	awaiting := v.awaited != nil && v.since.Compare(*v.awaited) < 0
	switch {
	case v.ended != nil:
		return stepAnswer, Outcome{}, v.ended
	case awaiting && v.unsaved:
		return stepAnswer, failedAtFollow(errUnsaved), nil
	case awaiting:
		// The wait is for the awaited line, whatever the follow has saved below it.
		return stepAwaitCommit, Outcome{}, nil
	case v.next.Compare(v.since) <= 0:
		// The follow has saved past the demand's place. The file can hold a gap below
		// the follow's first line, which the follow proves nothing of: the queue reads
		// it.
		return stepAskQueue, Outcome{}, nil
	case v.awaited == nil && v.held != nil && (older || v.next.Compare(*v.held) <= 0):
		// A demand waits for the held lines it reads toward. Going newer, those below
		// next lie behind the reader.
		return stepAwaitCommit, Outcome{}, nil
	case v.connected && older:
		// Going older there is no live end. No line lies between since and the demand,
		// as of what the follow had received when the demand came.
		low := v.since.Next()
		if v.since == logstore.Oldest {
			// The walk ends at the log's beginning, as at a gap before it.
			low = v.since
		}
		o := Outcome{Ending: Covered}
		o.prove(low, v.next)
		return stepAnswer, o, nil
	case v.connected, v.follows && !older:
		return stepAnswer, Outcome{Ending: Live}, nil
	case v.disconnected:
		cause := errDisconnected
		if v.failure != nil {
			cause = v.failure
		}
		return stepAnswer, failedAtFollow(cause), nil
	}
	return stepAwaitFollow, Outcome{}, nil
}

// decide is step, and notes the line a commit wait begins for: the one the follow
// holds at this look, whatever it receives before the wait starts.
func (v *demandLook) decide() (step, Outcome, error) {
	st, o, err := v.step()
	if st == stepAwaitCommit && v.awaited == nil {
		v.awaited = v.held
	}
	return st, o, err
}

// atFollow answers d where it stands in the follow's stretch, past the follow's since.
// It is false where d does not, and the queue serves it, and errFollowReplaced where
// another follow, or none, took the stretch while d looked: Cover looks again. It
// sends no request.
//
// It looks at the follow, does what the look says (demandLook.decide), and looks again after
// each wait. A wait for a commit is bounded by two flush intervals: the file's writer
// saves what the follow holds within one. A wait for a follow that is not connected is
// one timer as long as the caller's tries together, however often the follow's state
// changes meanwhile.
func (h *Handle) atFollow(ctx context.Context, d Demand) (Outcome, bool, error) {
	f := h.s.follow.Load()
	if f == nil {
		return Outcome{}, false, nil
	}
	v := demandLook{dir: d.Dir, next: d.At.Next(), follows: h.holds(f)}
	if d.Dir == logline.Older {
		v.next = d.At.Prev()
	}
	if v.next.Compare(f.read().since()) <= 0 {
		return Outcome{}, false, nil
	}
	// A closed file refuses the demand, though its follow is still there.
	file, err := h.s.reg.file.Context()
	if err != nil {
		return Outcome{}, true, err
	}
	// commits is the file's bus, listened to from the first wait on.
	var commits *conflate.Receiver[int64, struct{}]
	var unsaved, disconnected <-chan time.Time
	// read is the follow's read the demand last looked at.
	var read *followRead
	for {
		// A demand whose ctx has ended gets no answer, whatever the follow would give.
		if err := ctx.Err(); err != nil {
			return Outcome{}, true, err
		}
		v.ended = h.ended(file)
		l := f.look()
		v.connected, v.since, v.held, v.failure = l.connected, l.since, l.held, l.failure
		// Checked after the look: a follow takes itself from its syncer before it
		// publishes its last view, so no answer is of an ended follow.
		if h.s.follow.Load() != f {
			// Another follow, or none, has the stretch now.
			return Outcome{}, false, errFollowReplaced
		}
		if l.read != read {
			// The read before dropped the line the demand awaited: it waits afresh.
			read, unsaved = l.read, nil
			v.awaited, v.unsaved = nil, false
		}
		st, o, err := v.decide()
		switch st {
		case stepAnswer:
			return o, true, err
		case stepAskQueue:
			return Outcome{}, false, nil
		}
		if commits == nil {
			// Listening starts before the look a wait follows, so no commit between the
			// two is missed.
			commits, err = h.s.reg.file.ListenForStreamChanges(h.s.row)
			if err != nil { // coverage:ignore the file closed since atFollow found it open, which no test can order
				return Outcome{}, true, err
			}
			defer commits.Close()
			continue
		}
		switch {
		case st == stepAwaitCommit && unsaved == nil:
			unsaved = h.s.reg.after(2 * h.s.reg.timing.Flush)
		case st == stepAwaitFollow && disconnected == nil:
			var tries time.Duration
			for _, w := range h.caller.Tries.Waits {
				tries += w
			}
			disconnected = h.s.reg.after(tries)
		}
		// Each arm wakes the demand to look again, and none decides.
		select {
		case <-l.changed:
		case _, open := <-commits.Chan():
			if !open {
				// A closed bus stays readable. The file's context ends a moment after
				// it closes, and the next look reads the close off that.
				<-file.Done()
			}
		case <-unsaved:
			v.unsaved = true
		case <-disconnected:
			v.disconnected = true
		case <-ctx.Done():
		case <-h.s.done:
		}
	}
}

// ended is the error a demand at the follow's stretch ends with once its syncer or
// its file has, nil before. file is the file's context: it ends as the close begins,
// where the bus's receivers learn of the close some time after.
func (h *Handle) ended(file context.Context) error {
	select {
	case <-h.s.done:
		return errSyncerEnded
	case <-file.Done():
		return errFileClosed
	default:
	}
	return nil
}

// failedAtFollow is a demand at the follow's stretch ending Failed for cause.
func failedAtFollow(cause error) Outcome {
	return Outcome{Ending: Failed, Cause: fmt.Errorf("%w: %w", refusal.New(refusal.CodeReadFailed, "reading this log failed"), cause)}
}
