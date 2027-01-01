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
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
)

// follow is an instance's live read: one forward GET from sinceTime that stays open
// as the log grows, shared by every holder. The stretch past what it has committed is
// its own: coverage marks a gap there Tailed, and no demand reads it. What it has
// committed is the file's: a gap the janitor leaves below it is a live gap like any
// other, since the follow will not send those lines again.
type follow struct {
	// move is where the follow's claim notes another server, nil for a claim that
	// notes none.
	move *kubelet.ServerMove
	// view is the follow as of now. run's goroutine alone replaces it (publish), and
	// anyone loads it.
	view atomic.Pointer[followView]
	// holders counts the Followings not yet released, under the registry's mu. Beside
	// it, unheldSince is when the last of them was released, and grace the timer that
	// stops the follow once it has gone Timing.Grace with none, nil with none armed.
	// An armed timer is counted in the registry's running until it is stopped or its
	// call returns, so Close waits for a grace that ran out as it began.
	holders     int
	unheldSince time.Time
	grace       *time.Timer
	// ending is set, under the registry's mu, once the follow's stop is decided, and
	// before the GET's close, which may block. No caller joins it from then on: one
	// waits for done and starts another. A stop for having no holders is decided in
	// the lock section that sets it, since a join would undo that decision.
	ending bool
	stop   context.CancelFunc
	// done closes once run has returned, the chunk closed and the claim given back.
	done chan struct{}

	// The rest is run's alone. next is where the next GET reads on from. handed is
	// the last line of the read handed to its writer, nil before the first. failures
	// counts the failed tries since one worked. stalls counts the reads from now in a
	// row that saved no line before the writer failed them too.
	next     place
	handed   *logstore.Pos
	failures int
	stalls   int
}

// followView is a follow as of one moment. It never changes: the follow publishes
// another in its place and closes changed. Whoever answers from a view and then waits
// on its changed misses no change between the two.
type followView struct {
	// read is the stretch the follow writes now, replaced when it cannot join the
	// line it went on from or the file's writer falls behind.
	read  *followRead
	state FollowState
	// changed closes when the follow publishes its next view. A line received or
	// saved publishes none: those are the read's places, and a commit pings the
	// file's bus.
	changed chan struct{}
}

// followRead is one stretch of a follow's lines in the file, and what the follow has
// received of it. A view names one read, so the three are of one stretch. A follow
// that drops lines it received takes another read over the same writer, so a demand
// that waited on the dropped lines looks again.
type followRead struct {
	// start is where it reads on from, nil for the log's beginning: the later of the
	// newest saved line and the first holder's edge, the end of a moment the follow
	// could not join at, or the moment the writer fell behind.
	start *logstore.Pos
	// tail is its writer, whose Committed is the last line saved. Coverage takes
	// Committed as its tail, or start before the first commit. A follow from the log's
	// beginning has neither until it commits, and coverage then marks the row's every
	// gap Tailed.
	tail *logstore.Tail
	// base is how many commits the instance's follows landed before tail: through the
	// writers this follow replaced, and through the follows before it.
	base uint64
	// received is the last line taken off the wire that the follow holds or has
	// handed to the writer, nil before the first. Between Committed and received the
	// follow holds lines the file does not.
	received atomic.Pointer[logstore.Pos]
	// replaced closes when the follow reads from a new place (cutAt). A read that
	// takes this one's place over the same writer (drop) carries it on.
	replaced chan struct{}

	// The rest is run's alone. fromNow is a read begun where the writer fell behind
	// or failed. settled is its chunk closed, or the close given up on.
	fromNow bool
	settled bool
}

// newFollow is a follow that reads on from next, its first read from next's place
// written by tail. base is the commits of the follows before it.
func newFollow(next place, tail *logstore.Tail, base uint64) *follow {
	f := &follow{next: next, done: make(chan struct{})}
	f.view.Store(&followView{read: &followRead{start: next.at, tail: tail, base: base, replaced: make(chan struct{})}, changed: make(chan struct{})})
	return f
}

// read is the stretch the follow writes now.
func (f *follow) read() *followRead {
	return f.view.Load().read
}

// publish replaces the follow's view with a copy that change has changed, and wakes
// whoever waits on the old one. run's goroutine alone calls it.
func (f *follow) publish(change func(*followView)) {
	old := f.view.Load()
	v := *old
	v.changed = make(chan struct{})
	change(&v)
	f.view.Store(&v)
	close(old.changed)
}

// place is where a GET reads on from: after at, nil for the log's beginning, or with
// line, from the line at at, whose message is message. The GET joins that line, and
// sends from the line past it.
type place struct {
	at      *logstore.Pos
	line    bool
	message string
}

// FollowState is how a follow's read is going. Connected is a GET open now. A failure
// sets Failure, the last, and FailingSince, the first failed try of the run of
// failures of its kind (kubelet.FailureKind): a wait for a container to start is no
// part of the outage that follows it. A try that has worked clears both. A try has
// worked when it handed the file a line, or kept its connection open for Timing.Steady
// with no error. Ended is the follow having ended: it reads no more, and its state
// changes no more.
//
// EndedBy is the failure that ends the follow, nil for one that ends another way. No
// try mends it: a fatal failure, as the read met it, or a status that refused the
// instance's log (failedGet). A holder acts on it alone, and need not know how the
// instance was served. It is set with Failure, before Ended: the follow's writer may
// still be saving its last lines.
type FollowState struct {
	Connected    bool
	Ended        bool
	EndedBy      error
	FailingSince time.Time
	Failure      error
}

// Following is one holder's hold on its instance's follow. The holder owes Release.
type Following struct {
	f *follow
	h *Handle
	// released makes a second Release do nothing.
	released sync.Once
}

// Follow holds the instance's live read open until the caller releases it, starting it
// if none runs and joining it if one does: a second holder starts no second GET. from
// is the tail's edge, nil for the log's beginning; it stays the tail's delivery
// boundary whatever the follow starts at.
//
// A new follow starts at the later of from and the instance's newest saved line, read
// when it starts: a page may have saved past the edge since the probe. That one place
// is its GET's start (its second, by sinceTime, never tailLines) and the line it joins,
// as a forward read joins; a follow that cannot join leaves the rest of that line's
// moment to a demand. A caller that comes during a start waits for it and joins. One
// that comes as a follow stops waits until its chunk has closed, then starts another.
// Either gives up when ctx ends, with the registry's cause where the registry ended it
// (Registry.callerEnded).
//
// A follow holds the registry's claim until it ends, and pings its row once more when
// it ends, after its syncer has dropped it. A failed try is tried again under Timing's
// backoff from the last line handed to the file. A GET the connection's retirement cuts
// once it has answered is no failure: the follow reads on at once. One no try mends, a
// fatal failure or a status the cluster refuses the instance's log with (failedGet),
// ends the follow, which keeps it (FollowState.EndedBy). A finished instance's follow,
// or one whose instance moved, ends with its chunk closed at its last line. One the
// file's writer cannot keep up with, or whose write fails, closes its chunk and reads
// again from now.
//
// A follow outlives its last holder by Timing.Grace, reading on: a holder that comes
// back inside the grace joins it. With no holder it tries a failed GET again as a
// held one does, and ends where a held one would read again from now. Once the
// registry's close has begun no follow starts and none is joined.
func (h *Handle) Follow(ctx context.Context, from *Edge) (*Following, error) {
	s, reg := h.s, h.s.reg
	select {
	case s.followTurn <- struct{}{}:
	case <-ctx.Done():
		return nil, reg.callerEnded(ctx)
	}
	defer func() { <-s.followTurn }()
	switch f, stopping, err := s.joinFollow(ctx); {
	case err != nil:
		return nil, err
	case f != nil:
		h.holdFollow(f, 1)
		return &Following{f: f, h: h}, nil
	case stopping != nil:
		// A second follow beside a stopping one would race its chunk's close. The turn
		// is kept meanwhile, so no other caller starts one either.
		select {
		case <-stopping:
		case <-ctx.Done():
			return nil, reg.callerEnded(ctx)
		}
	}
	claim, err := reg.open(ctx)
	if err != nil {
		return nil, fmt.Errorf("logsync: claiming the cluster for a follow: %w", err)
	}
	// The follow starts on the syncer's loop, between two requests. A fill the loop is
	// serving sampled since with no follow, and has no bound at a follow's start: one
	// published beside it could commit lines the fill then reads again.
	var f *follow
	if ended := s.turn(ctx, func() { f, err = s.startFollow(ctx, from, claim) }); ended != nil {
		err = ended
	}
	if err != nil {
		claim.Release()
		return nil, err
	}
	h.holdFollow(f, 1)
	return &Following{f: f, h: h}, nil
}

// startFollow starts a follow of the syncer's instance over claim and publishes it,
// with one holder. The follow's run gives the claim back; a start that fails leaves it
// to the caller.
func (s *syncer) startFollow(ctx context.Context, from *Edge, claim FollowClaim) (*follow, error) {
	reg := s.reg
	p, prev, err := s.followStart(ctx, from)
	if err != nil {
		if reg.Cause() != nil {
			// The registry's close or the file's failed the read.
			err = reg.endedBy(err)
		}
		return nil, err
	}
	tail, err := reg.file.OpenTail(s.row, prev, p.at == nil)
	if err != nil { // coverage:ignore the file read the start a moment ago, and only its close fails an open
		return nil, err
	}
	f := newFollow(p, tail, s.commits.Load())
	f.move = claim.Move
	f.holders = 1

	reg.mu.Lock()
	defer reg.mu.Unlock()
	// A caller that gave up while the start waited publishes none.
	err = ctx.Err()
	if ended := reg.Cause(); ended != nil {
		err = ended
	}
	if err != nil {
		_ = tail.Close(ctx, nil)
		return nil, err
	}
	runCtx, stop := context.WithCancel(reg.ctx)
	f.stop = stop
	s.follow.Store(f)
	// The follow holds its syncer, and so its row, until it ends: through its grace,
	// whatever handle its holders have released.
	s.holds++
	reg.running.Go(func() {
		// A follow that ends on its own would otherwise stay the registry context's
		// child until the registry closes.
		defer stop()
		// The claim and the syncer are given back before done closes, so the last
		// release returns with neither held.
		defer close(f.done)
		defer s.letGo()
		defer claim.Release()
		f.run(runCtx, s, claim)
	})
	return f, nil
}

// errClosing is a follow asked for, or a read cut, once the registry's close has
// begun.
var errClosing = fmt.Errorf("logsync: the registry is closing: %w", logstore.ErrClosed)

// joinFollow takes a hold on the syncer's running follow and returns it, nil with
// none. It joins no follow that is ending: stopping is then that follow's done, which
// closes once the follow has left its syncer. Once the registry's close has begun, or
// its file has closed, it takes none: either ends that follow. Nor does a caller whose ctx has ended,
// however long it waited for its turn or the lock.
func (s *syncer) joinFollow(ctx context.Context) (f *follow, stopping <-chan struct{}, err error) {
	s.reg.mu.Lock()
	defer s.reg.mu.Unlock()
	f = s.follow.Load()
	ended := s.reg.Cause()
	switch {
	case ended != nil:
		return nil, nil, ended
	case ctx.Err() != nil:
		return nil, nil, ctx.Err()
	case f == nil:
		return nil, nil, nil
	case f.ending:
		return nil, f.done, nil
	}
	f.holders++
	f.stopGrace_UNSAFE(s.reg)
	return f, nil, nil
}

// startGrace_UNSAFE arms the follow's grace: stopUnheld runs once it has gone d with
// no holder. The follow is still its syncer's, so its run is counted in reg.running
// and the count is not at zero.
func (f *follow) startGrace_UNSAFE(s *syncer, d time.Duration) {
	f.stopGrace_UNSAFE(s.reg)
	s.reg.running.Add(1)
	f.grace = time.AfterFunc(d, func() {
		defer s.reg.running.Done()
		f.stopUnheld(s)
	})
}

// stopGrace_UNSAFE stops the follow's grace, if one is armed. A timer that has fired
// gives back its own count.
func (f *follow) stopGrace_UNSAFE(reg *Registry) {
	if f.grace != nil && f.grace.Stop() {
		reg.running.Done()
	}
	f.grace = nil
}

// followStart is where a new follow reads on from: the later of from and the row's
// newest saved line. prev is that saved line where the follow starts at it, whose
// chunk the follow extends.
func (s *syncer) followStart(ctx context.Context, from *Edge) (p place, prev *logstore.Pos, err error) {
	var newest *logstore.Line
	err = s.reg.file.Read(ctx, func(rd logstore.Reader) error {
		chunks, err := rd.Chunks(s.row)
		if err != nil || len(chunks) == 0 {
			return err
		}
		last := chunks[0].To
		for _, c := range chunks[1:] {
			last = logstore.MaxPos(last, c.To)
		}
		newest, err = lineAt(rd, s.row, last)
		return err
	})
	switch {
	case err != nil:
		return place{}, nil, err
	case from != nil && (newest == nil || from.At.Compare(newest.Pos) > 0):
		return place{at: new(from.At), line: !from.Moment, message: from.Message}, nil, nil
	case newest != nil:
		return place{at: &newest.Pos, line: true, message: newest.Message}, &newest.Pos, nil
	}
	return place{}, nil, nil
}

// tryEnd is how one GET of a follow ended.
type tryEnd int

const (
	// tryFailed is a GET that failed: the follow tries again after its backoff.
	tryFailed tryEnd = iota
	// tryAgain is a follow that reads again from now: at once, or after a backoff
	// where the read it left saved nothing either.
	tryAgain
	// tryEnded is a follow that ends: its instance finished or moved, its claim
	// failed, its last holder's grace ran out, or its writer fell behind in the grace.
	tryEnded
	// tryRefused is a GET the cluster refused with a status no try mends: the follow
	// ends by it.
	tryRefused
	// tryRetired is a GET the connection's retirement cut once it had answered: the
	// follow reads on at once, over the connection that took its place.
	tryRetired
)

// errFollowEnded is a follow's GET that ended clean while its instance runs on.
var errFollowEnded = errors.New("logsync: the cluster ended the follow of a running container")

// errRestartUnseen is a follow's GET that served an instance the mirror does not show
// yet (restartedPast).
var errRestartUnseen = errors.New("logsync: the cluster serves a restart the mirror does not show")

// run is the follow's read over claim and its tries, until its grace runs out, its writer
// falls behind in the grace, its instance finishes or moves, or a failure is one no try
// mends. Another server the claim met is one, whatever the try made of its GET:
// a wait that ran out or a failed writer can end the try first. An ended follow is the
// syncer's no longer: its stretch is a demand's, and the next caller starts another.
func (f *follow) run(ctx context.Context, s *syncer, claim FollowClaim) {
	defer f.leave(s)
	defer f.closeTail(s)
	defer f.setConnected(false)
	defer f.markEnding(s)
	for {
		end, err := f.try(ctx, s, claim.Backend)
		var wait time.Duration
		switch moved := claim.Move.Err(); {
		case moved != nil:
			f.markEnding(s)
			f.failed(moved, moved)
			return
		case end == tryEnded:
			return
		case end == tryRefused:
			f.failed(err, err)
			return
		case end == tryRetired, end == tryAgain && f.stalls == 0:
			continue
		case end == tryAgain:
			// The read it left saved nothing either: the writer is failing, and a GET
			// for each batch it refuses would hammer the kubelet.
			wait = backoff(s.reg.timing, f.stalls-1)
		default:
			if fatal := kubelet.FatalError(err); fatal != nil {
				// A try whose first locate failed marked nothing: no caller joins the
				// follow once its state says it ended by this.
				f.markEnding(s)
				f.failed(fatal, err)
				if s.reg.afterFatal != nil {
					s.reg.afterFatal()
				}
				return
			}
			wait = backoff(s.reg.timing, f.failures)
			f.failures++
		}
		f.failed(err, nil)
		if f.rest(ctx, s, wait) != nil {
			return
		}
	}
}

// rest waits d before the follow's next try, or answers the error that ends the
// follow: ctx's, or errBehind in its grace. A batch the writer fails meanwhile is cut
// from the follow's stretch at once: no line may come to say so. A writer that fails
// read after read stretches the wait to its own backoff, whatever the GETs before
// handed it.
func (f *follow) rest(ctx context.Context, s *syncer, d time.Duration) error {
	until := time.Now().Add(d)
	t := time.NewTimer(d)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		case <-f.read().tail.Failed():
			if f.markEndingUnheld(s) {
				// No holder waits for the lines from now on.
				return errBehind
			}
			if err := f.readFromNow(s); err != nil {
				return err // coverage:ignore only the registry's close or the file's ends a settle, and ctx ends first
			}
			if f.stalls > 0 {
				if stalled := time.Now().Add(backoff(s.reg.timing, f.stalls-1)); stalled.After(until) {
					until = stalled
					t.Reset(time.Until(until))
				}
			}
		}
	}
}

// markEnding marks the follow ending once its end is decided, whatever decides it: no
// caller joins it as its GET and its chunk close.
func (f *follow) markEnding(s *syncer) {
	s.reg.mu.Lock()
	defer s.reg.mu.Unlock()
	f.ending = true
}

// leave takes the ended follow from its syncer, then wakes whoever waits on it: a
// demand looks again, and finds its stretch another follow's or the queue's. Its last
// view's changed is closed too, so one who loads that view waits on nothing. Then it
// pings the follow's row, as a commit does.
func (f *follow) leave(s *syncer) {
	// Stored before the follow leaves, so FollowCommits never counts without them.
	s.commits.Store(f.read().commits())
	s.reg.mu.Lock()
	s.follow.CompareAndSwap(f, nil)
	f.stopGrace_UNSAFE(s.reg)
	s.reg.mu.Unlock()
	f.publish(func(v *followView) {
		v.state.Ended = true
		close(v.changed)
	})
	// The close may commit nothing, and a reader waiting at the live end walks again
	// only on a ping: its next demand reads past the follow.
	_ = s.reg.file.PingStream(s.row) // an error is the file closed, whose listeners have ended
}

// backoff is the wait before a follow's next try, after failures failed tries in a
// row before the last: Retry, doubled for each, up to RetryCap.
func backoff(t Timing, failures int) time.Duration {
	wait := min(t.Retry, t.RetryCap)
	for range failures {
		wait = min(wait*2, t.RetryCap)
	}
	return wait
}

// try is one GET of the follow, from f.next, until it ends: how it ended, and for a
// failed or a refused one, why. run tells a fatal failure from one to try again.
func (f *follow) try(ctx context.Context, s *syncer, b kubelet.Backend) (end tryEnd, err error) {
	log, err := s.locateServed(ctx, nil)
	switch {
	case errors.Is(err, ErrMoved):
		return tryEnded, nil
	case err != nil:
		return tryFailed, err
	}
	from := f.next
	// answered is set to nil once the loop has taken the answer, so the close is of
	// answer, its own copy.
	answer := make(chan struct{})
	answered := answer
	o := kubelet.Options{Follow: true, AnswerWait: s.reg.timing.AnswerWait, OnAnswer: sync.OnceFunc(func() { close(answer) })}
	if from.at != nil {
		o.Since = logline.Bound{At: cursorAt(log, *from.at), Inclusive: from.line}
	}
	r := b.Forward(ctx, log, o)
	defer func() {
		// The GET's close may take its time: no caller joins the follow meanwhile, nor
		// one that a fatal failure ends.
		if end == tryEnded || end == tryRefused || (end == tryFailed && kubelet.FatalError(err) != nil) {
			f.markEnding(s)
		}
		drain(r)
	}()

	// A hand-over, and the locate before it, outlives the follow's stop by WriteGrace:
	// what the follow received is written though its last holder let go meanwhile.
	wctx, stopWrites := outlive(ctx, s.reg.timing.WriteGrace)
	defer stopWrites()
	ret := s.reg.file.Retention()
	var buf []logstore.Line
	var bytes int64
	// hand gives the writer buf, which holds a line, once the mirror shows the instance
	// where the GET asked for it.
	hand := func() error {
		if err := s.servesLines(wctx, nil, log, buf); err != nil {
			return err
		}
		if err := f.write(wctx, ret.WriteWait, buf); err != nil {
			return err
		}
		last := buf[len(buf)-1]
		f.next, f.handed = place{at: &last.Pos, line: true, message: last.Message}, &last.Pos
		buf, bytes = nil, 0
		f.worked()
		return nil
	}
	// notHanded is how a try ends whose hand-over failed with err. The follow holds
	// buf's lines no longer, and its GET is over.
	notHanded := func(err error) (tryEnd, error) {
		f.drop()
		switch {
		case errors.Is(err, ErrMoved), ctx.Err() != nil:
			return tryEnded, nil
		case errors.Is(err, errBehind) && f.markEndingUnheld(s):
			// No holder waits for the lines from now on.
			return tryEnded, nil
		case errors.Is(err, errBehind):
			if f.readFromNow(s) != nil {
				// The registry is closing.
				return tryEnded, nil
			}
			return tryAgain, err
		}
		// The locate failed: the next try reads on from the last line handed.
		return tryFailed, err
	}
	// first is the read's first line yet to come. skip is the moment whose lines this
	// try leaves to a demand: the one it could not join at.
	first, skip := true, int64(math.MinInt64)
	var steady <-chan time.Time
	// lines is nil once the read's lines have closed.
	lines := r.Lines.Chan()
	for {
		var it kubelet.Item
		var ok bool
		if len(buf) > 0 {
			// A batch takes the lines that come at once, up to its size, then goes to the
			// writer.
			more := false
			if lines != nil && len(buf) < ret.WriteBatch && bytes < ret.WriteBatchBytes {
				select {
				case it, ok = <-lines:
					more = true
				default:
				}
			}
			if !more {
				if err := hand(); err != nil {
					return notHanded(err)
				}
				continue
			}
		} else {
			if lines == nil {
				break
			}
			select {
			case <-answered:
				answered = nil
				steady = time.After(s.reg.timing.Steady)
				f.setConnected(true)
				continue
			case <-steady:
				// A GET sent as the container restarted follows the next instance, and
				// a quiet one hands no line that would say so.
				switch err := s.servesAsRead(ctx, nil, log); {
				case errors.Is(err, ErrMoved):
					return tryEnded, nil
				case kubelet.FatalError(err) != nil:
					// A GET that hands no line makes no other locate, so it would stay
					// open on another server.
					return tryFailed, err
				}
				steady = time.After(s.reg.timing.Steady)
				f.worked()
				continue
			case <-f.read().tail.Failed():
				// The writer took a batch and did not save it: the follow holds lines
				// no commit will bring, with no line to come that would say so.
				return notHanded(fmt.Errorf("%w: %w", errBehind, f.read().tail.Err()))
			case it, ok = <-lines:
			}
		}
		if !ok {
			lines = nil
			continue
		}
		l := lineOf(it)
		if first {
			first = false
			if from.line && l.Pos == *from.at && l.Message == from.message {
				continue
			}
			// The GET stays open meanwhile, and holds its lines.
			switch restarted, err := restartedFrom(ctx, b, log, from, s.reg.timing); {
			case ctx.Err() != nil:
				return tryEnded, nil
			case err != nil:
				// The look told nothing: the next try makes it again, unless the node
				// refused it.
				return s.failedGet(ctx, log, err)
			case restarted:
				// The next try reads the previous log, or ends the follow, once the
				// mirror shows the restart.
				return tryFailed, errRestartUnseen
			}
			if from.line {
				// The line it went on from is gone, or another took its place: the rest
				// of its moment is a demand's, which can replace it.
				skip = from.at.TS
				if f.cutAt(s, logstore.EndOf(skip), false) != nil {
					return tryEnded, nil // coverage:ignore only the registry's close or the file's ends a settle
				}
			}
		}
		if l.TS <= skip {
			continue
		}
		buf = append(buf, l)
		bytes += int64(len(l.Message))
		f.read().received.Store(&l.Pos)
	}
	// The read's ending is set once its lines close.
	drain(r)
	if ctx.Err() != nil {
		return tryEnded, nil
	}
	if errors.Is(r.Err, kubelet.ErrRetired) {
		select {
		case <-answer:
			// The pool replaced the connection under an open GET, which says nothing
			// of the log. One retired before it answered is a failed try, so a pool
			// that keeps replacing its connection is not asked without a wait.
			f.setConnected(false)
			return tryRetired, nil
		default:
		}
	}
	if r.Err != nil {
		return s.failedGet(ctx, log, r.Err)
	}
	// The GET is over, and the mirror may take its time to answer.
	f.setConnected(false)
	// A GET that ended clean ends the follow where its instance finished or moved.
	switch now, ok, err := s.locate(ctx, nil); {
	case err != nil:
		return tryFailed, err
	case !ok || now.Key != log.Key || now.Previous != log.Previous || now.Finished:
		return tryEnded, nil
	}
	return tryFailed, errFollowEnded
}

// restartedFrom is whether the node restarted the container past the instance of log,
// so a GET of it from from that did not begin at from's line is a later instance's
// (restartedPast). timing bounds the looks' waits.
func restartedFrom(ctx context.Context, b kubelet.Backend, log kubelet.Log, from place, timing Timing) (bool, error) {
	var at *logstore.Pos
	if from.line {
		at = from.at
	}
	joins := func(l logstore.Line) bool { return l.Message == from.message }
	o := kubelet.Options{AnswerWait: timing.AnswerWait, StallWait: timing.StallWait}
	return restartedPast(ctx, b, log, o, at, joins)
}

// failedGet is how a try ends whose GET of log failed with err. A 403 is one no try
// mends, however the instance is served: the try is refused. So is another status
// under 500 that answers for the instance: a previous log's as the stream-skipped
// refusal of a log the node removed (unservedCause), a plain one where the mirror
// bears it out (answersFor). Any other failure is run's to end the follow by or try
// again. A fatal failure of the mirror's lookup is the try's, in place of the status:
// the follow ends by a cluster that answers as another server.
func (s *syncer) failedGet(ctx context.Context, log kubelet.Log, err error) (tryEnd, error) {
	switch kind := kubelet.FailureKind(err); {
	case kind == kubelet.FailDenied:
		return tryRefused, err
	case kind == kubelet.FailEnded && log.Previous:
		return tryRefused, unservedCause(err)
	case kind == kubelet.FailEnded:
		now, ok, lerr := s.locate(ctx, nil)
		switch {
		case kubelet.FatalError(lerr) != nil:
			return tryFailed, lerr
		case lerr == nil && ok && answersFor(log, now):
			return tryRefused, err
		}
	}
	return tryFailed, err
}

// errBehind is a hand-over the file's writer did not take within Retention.WriteWait,
// refused, or took and did not save.
var errBehind = errors.New("logsync: the file's writer fell behind the follow")

// write hands lines to the follow's writer, waiting at most wait for it to take them.
func (f *follow) write(ctx context.Context, wait time.Duration, lines []logstore.Line) error {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	if err := f.read().tail.Write(ctx, lines); err != nil {
		return fmt.Errorf("%w: %w", errBehind, err)
	}
	return nil
}

// drop is the follow giving up the lines it received and did not hand the writer, as
// its GET ends: one view says both, so no demand finds it connected and holding none.
// The read is another over the same writer, so a demand that waited on a dropped line
// looks again.
func (f *follow) drop() {
	old := f.read()
	r := &followRead{start: old.start, tail: old.tail, base: old.base, replaced: old.replaced, fromNow: old.fromNow}
	r.received.Store(f.handed)
	f.publish(func(v *followView) { v.read, v.state.Connected = r, false })
}

// readFromNow leaves the read the writer fell behind on or failed, and reads from now.
// The stretch from the last line saved to now is a live gap, which a demand reads.
func (f *follow) readFromNow(s *syncer) error {
	old := f.read()
	if err := f.cutAt(s, logstore.Pos{TS: time.Now().UnixNano()}.Prev(), true); err != nil {
		return err
	}
	if old.fromNow && old.tail.Committed() == nil {
		f.stalls++
	} else {
		f.stalls = 0
	}
	return nil
}

// cutAt closes the follow's chunk at the last line the writer saved, and starts a new
// read past start with a writer of its own, whose first chunk links to nothing. It
// holds no line from then on. The new read starts no lower than the old one saved up
// to: a start below, as a node's fast clock gives, would give a demand back lines the
// file holds. An error is the old chunk's close given up on, and the read stays.
func (f *follow) cutAt(s *syncer, start logstore.Pos, fromNow bool) error {
	old := f.read()
	// The old read's stretch is the follow's until its writes have landed or failed.
	if err := f.settle(s, old); err != nil {
		return err
	}
	tail, err := s.reg.file.OpenTail(s.row, nil, false)
	if err != nil {
		return err // coverage:ignore the registry closes its file only once every follow has ended
	}
	start = logstore.MaxPos(start, old.since())
	// The old writer has settled, so it commits no more.
	base := old.commits()
	f.publish(func(v *followView) {
		v.read = &followRead{start: &start, tail: tail, base: base, replaced: make(chan struct{}), fromNow: fromNow}
	})
	close(old.replaced)
	f.next, f.handed = place{at: &start}, nil
	return nil
}

// settle closes r's chunk at the last line handed to its writer, and waits until the
// writer has saved or failed every line of it: until then the stretch is the follow's,
// and no demand reads it. The wait outlasts the follow's holders. Only the registry's
// close ends it, WriteGrace after the writer has taken the close (Tail.Close hands it
// over whatever its ctx says), or the file's: the error then.
func (f *follow) settle(s *syncer, r *followRead) error {
	if r.settled {
		return nil
	}
	r.settled = true
	ctx, stop := outlive(s.reg.ctx, s.reg.timing.WriteGrace)
	defer stop()
	// A failed write is a settled one: a close that fails so leaves the chunk to the
	// janitor's next sweep.
	if err := r.tail.Close(ctx, nil); ctx.Err() != nil || errors.Is(err, logstore.ErrClosed) {
		return fmt.Errorf("logsync: closing the follow's chunk: %w", errors.Join(err, context.Cause(ctx)))
	}
	return nil
}

// closeTail closes the follow's chunk at the last line it handed the writer.
func (f *follow) closeTail(s *syncer) {
	_ = f.settle(s, f.read())
}

// setConnected says whether a GET is open now.
func (f *follow) setConnected(on bool) {
	if f.view.Load().state.Connected != on {
		f.publish(func(v *followView) { v.state.Connected = on })
	}
}

// failed reports err as the follow's failure, begun now unless it follows another of
// its kind. endedBy is the failure the follow ends by, nil for one it tries again.
func (f *follow) failed(err, endedBy error) {
	f.publish(func(v *followView) {
		if kubelet.FailureKind(v.state.Failure) != kubelet.FailureKind(err) {
			v.state.FailingSince = time.Now()
		}
		v.state.Connected, v.state.Failure, v.state.EndedBy = false, err, endedBy
	})
}

// worked is a try that handed the writer a line or stayed open for Timing.Steady: it
// clears the failure, and the backoff starts again.
func (f *follow) worked() {
	f.failures = 0
	if f.view.Load().state.Failure != nil {
		f.publish(func(v *followView) { v.state.FailingSince, v.state.Failure = time.Time{}, nil })
	}
}

// State is how the follow's read is going now. The syncer reports; a tail holds the
// outage clock and decides. Another server the follow's claim met is what it ends by
// from then on: the follow publishes it only once its GET has closed.
func (h *Following) State() FollowState {
	s := h.f.view.Load().state
	if moved := h.f.move.Err(); moved != nil && s.EndedBy == nil {
		s.EndedBy = moved
	}
	return s
}

// Changed closes when the follow next changes: its state, the place it reads from or
// its end, and no line it receives or saves. A tail's loop wakes on it to look. A
// caller takes it before it reads State, so it misses no change between the two.
func (h *Following) Changed() <-chan struct{} {
	return h.f.view.Load().changed
}

// ReadReplaced closes when the follow next reads from a new place, leaving the lines
// before it to a demand. A swap may commit nothing, so no ping of the file's bus tells
// of it. A caller takes it before it walks, so it misses no swap between the two.
func (h *Following) ReadReplaced() <-chan struct{} {
	return h.f.read().replaced
}

// Release lets go of the follow. The last holder's release starts its grace
// (Timing.Grace), or with none, zero or less, ends it and waits for its chunk's close. A second
// release does nothing.
func (h *Following) Release() {
	h.released.Do(func() {
		s, f := h.h.s, h.f
		h.h.holdFollow(f, -1)
		grace := s.reg.timing.Grace
		s.reg.mu.Lock()
		f.holders--
		last := f.holders == 0
		if last {
			f.unheldSince = time.Now()
			// A follow that has left its syncer has ended, and has no grace to run out.
			if grace > 0 && s.follow.Load() == f {
				f.startGrace_UNSAFE(s, grace)
			}
		}
		s.reg.mu.Unlock()
		if last && grace <= 0 {
			f.stopUnheld(s)
		}
	})
}

// markEndingUnheld marks the follow ending for want of a holder, and is whether it
// did. With none it is marked in the same lock section, so no caller joins it between
// the two.
func (f *follow) markEndingUnheld(s *syncer) bool {
	s.reg.mu.Lock()
	defer s.reg.mu.Unlock()
	if f.holders > 0 {
		return false
	}
	f.ending = true
	return true
}

// markEndingAfterGrace marks the follow ending for having gone Timing.Grace with no
// holder since its last release, and is whether it did, as markEndingUnheld is.
func (f *follow) markEndingAfterGrace(s *syncer) bool {
	s.reg.mu.Lock()
	defer s.reg.mu.Unlock()
	if f.holders > 0 || time.Since(f.unheldSince) < s.reg.timing.Grace {
		return false
	}
	f.ending = true
	return true
}

// stopUnheld stops the follow and waits for its chunk's close, unless it has a holder
// or had one within the grace: a holder that came back keeps the follow, and one that
// has let go since started a grace of its own. It takes the follow's turn, so a start
// waits for the close and finds every line the follow saved.
func (f *follow) stopUnheld(s *syncer) {
	select {
	case s.followTurn <- struct{}{}:
	case <-f.done: // coverage:ignore a follow that ends while this waits for its turn, or ended before
		return
	}
	defer func() { <-s.followTurn }()
	if !f.markEndingAfterGrace(s) {
		return
	}
	f.stop()
	<-f.done
}
