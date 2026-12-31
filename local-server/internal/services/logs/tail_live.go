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

package logs

//lint:file-ignore U1000 the engine's skeleton: a body not built yet is what calls this

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
)

// demandAnswer is how one demand of a tail's reader ended.
type demandAnswer struct {
	reader *tailReader
	// demand is the demand answered, which the reader no longer waits on once it has
	// left the view.
	demand  *logsync.Demand
	outcome logsync.Outcome
	err     error
}

// fatal is the fatal failure a carries, nil with none: a 401, a revoked claim or a
// cluster that answers as another server (kubelet.FatalError). A demand's read hands
// a 401 back already made the unauthorized refusal, which no status underlies.
func (a demandAnswer) fatal() error {
	err := a.err
	if err == nil && (a.outcome.Ending == logsync.Ended || a.outcome.Ending == logsync.Failed) {
		err = a.outcome.Cause
	}
	return fatalOf(err)
}

// walkAndSend walks tr one batch on past the lines it has sent and sends them, each
// message capped as a page's. The walk stops Cut once it has read the turn's bytes, and
// the reader walks on at its next turn. A gap is demanded on a goroutine of its own,
// whose answer comes back to the loop, so a slow demand holds up no other stream. A
// reader that comes to the end of its instance's lines is done (stop), and a hole no
// line will carry is a stream-skipped notice.
func (t *tail) walkAndSend(ctx context.Context, out chan<- TailFrame, tr *tailReader) error {
	res, d, err := t.walkBatch(ctx, tr)
	if err != nil {
		return err
	}
	if err := t.sendRecords(ctx, out, res.records); err != nil {
		return err
	}
	switch {
	case d != nil:
		return t.demand(ctx, tr, *d)
	case res.stop.kind == stopFull, res.stop.kind == stopCut:
		return nil
	}
	// The follow can end as the reader walks its last lines.
	if excluded, err := t.followEnded(ctx, out, tr); excluded || err != nil {
		return err
	}
	t.stop(tr, readerEnded)
	return t.sendHole(ctx, out, tr)
}

// walkBatch walks tr one batch on, within a turn's bytes of its own.
func (t *tail) walkBatch(ctx context.Context, tr *tailReader) (readerResult, *logsync.Demand, error) {
	tr.r.budget = &walkBudget{}
	tr.r.budget.left.Store(t.batchBytes)
	return tr.r.walkOn(ctx, t.batch)
}

// takeTurn has tr, a reader with a walk to make, walk and send (walkAndSend) when its
// container's turn is its own (instances.turn), and holds it when the turn is an
// earlier instance's, until that one stops reading (stop). An excluded reader sends
// what is left of its instance instead (sendLeaving).
func (t *tail) takeTurn(ctx context.Context, out chan<- TailFrame, tr *tailReader) error {
	// The row's ping of a follow's end can come before the follow's own. A reader
	// excluded here is queued for its turn.
	if excluded, err := t.followEnded(ctx, out, tr); excluded || err != nil {
		return err
	}
	switch {
	case t.instancesOf(tr).turn() != tr:
		tr.held = true
		return nil
	case tr.state == readerLeaving:
		return t.sendLeaving(ctx, out, tr, true)
	}
	return t.walkAndSend(ctx, out, tr)
}

// wake has tr walk again where it waits with no demand out.
func (t *tail) wake(tr *tailReader) {
	if tr.idle {
		tr.idle = false
		t.ready = append(t.ready, tr)
	}
}

// walkAgain has tr walk again for news of its instance: now where it waits (wake), or
// once its demand in flight is answered.
func (t *tail) walkAgain(tr *tailReader) {
	if tr.demand != nil {
		tr.woken = true
		return
	}
	t.wake(tr)
}

// holding is whether a reader is held for an earlier instance of its container.
func (t *tail) holding() bool {
	for tr := range t.readers() {
		if tr.held {
			return true
		}
	}
	return false
}

// wakeTurns wakes the reader each held reader waits for. It asks for its instance's
// lines again, so no wake that failed to come holds a later instance for good. It
// drops no line and stops no reader.
func (t *tail) wakeTurns() {
	for _, in := range t.containers {
		if tr := in.turn(); tr != nil && tr.state == readerReading && in.holds() {
			t.wake(tr)
		}
	}
}

// instancesOf is the readers of tr's container.
func (t *tail) instancesOf(tr *tailReader) *instances {
	st := tr.r.st
	return t.containers[podContainer{podUID: st.gen.uid, container: st.key.ContainerName}]
}

// stop has tr send no more, as state: read to its end, excluded, or left the view. It
// is the one way a reader stops once the tail is live. The reader asks the cluster
// nothing more (quiet), and the tail gives back its follow and its handle. A joining
// reader's handle is its ask's answer to give back (followed). The reader keeps its
// place. Then the held reader of its container whose turn has come walks next.
func (t *tail) stop(tr *tailReader, state readerState) {
	handle := tr.syncer
	if tr.state == readerJoining {
		handle = nil
	}
	t.release(t.quiet(tr, state), handle)
	tr.liveState, tr.r.syncer = liveState{}, nil
	if next := t.instancesOf(tr).release(); next != nil {
		t.ready = append(t.ready, next)
	}
}

// quiet has tr, now in state, ask the cluster nothing more: its demand or its ask for
// a follow is cancelled, and it waits for no wake. It answers the reader's follow, nil
// with none, for the caller to give back, and leaves the reader its handle, which an
// excluded reader walks the file with once more. The instances still read share a
// query anew (share).
func (t *tail) quiet(tr *tailReader, state readerState) *logsync.Following {
	if tr.state == readerJoining {
		tr.stopJoin()
	}
	if tr.stopDemand != nil {
		tr.stopDemand()
	}
	tr.unlisten()
	following := tr.following
	t.ready = slices.DeleteFunc(t.ready, func(r *tailReader) bool { return r == tr })
	tr.state, tr.stopJoin = state, nil
	tr.liveState = liveState{syncer: tr.syncer}
	t.share()
	return following
}

// share counts the instances the live part reads from the cluster, whose demands share
// one query's bytes (demandLimits). A previous log the cluster no longer serves is read
// from the file alone, and asks nothing.
func (t *tail) share() {
	reading := int64(0)
	for tr := range t.readers() {
		if tr.state == readerReading && tr.r.unserved == nil {
			reading++
		}
	}
	t.sharing.Store(reading)
}

// live is the tail's live part. Every reading reader listens to its row's commits,
// then the loop takes one thing at a time: a reader's wake, a demand's answer, a
// joiner's follow, a follow's change, an excluded reader's settle, an outage's time, a
// ping of the view's watches, the end of their wait, a watch's end, the retry of a view
// that did not resolve, or the turn of the first reader with a walk to make. A reader
// at the live end waits for its wake, and one at a gap for its demand's answer. The
// watches' pings settle: the first of a burst arms one wait of settings.settle, those
// after it share it, and one reconcile follows. While the view is unresolved, no reader
// takes a turn.
//
// A container's readers take their turns in restart order (takeTurn): a later
// instance's is held until the earlier ones stop reading.
//
// The loop holds the clock of each instance whose follow fails (observeFollow), or
// with no follow trying, whose demands fail (outageFailed): one whose tries fail for
// settings.outageLimit is excluded, and the tail goes on with the others.
//
// A turn, an answer, a joiner's follow or a reconcile can leave the view with nothing
// more to give, and the tail ends after it (end). So does a revoked claim, its cluster
// disabled or deleted, and a follow a fatal failure ended (followEnded). The live part
// ends with ctx or with the error that stops the tail, once the goroutines it started
// have ended and its listens are closed.
func (t *tail) live(ctx context.Context, out chan<- TailFrame) error {
	ctx, cancel := context.WithCancel(ctx)
	defer t.running.Wait()
	defer cancel()
	defer func() {
		for tr := range t.readers() {
			tr.unlisten()
		}
	}()
	// Lines of different containers are not sorted against each other, so the readers
	// start in any order. Every reading reader listens, whether it walks now or not, so
	// none is left with nothing to wake it.
	for tr := range t.readers() {
		if tr.state != readerReading {
			continue
		}
		if err := t.listen(ctx, tr); err != nil {
			return err
		}
		tr.pageLimits.Store(nil)
		if tr.ready() {
			t.ready = append(t.ready, tr)
		}
	}
	t.share()
	// settled is the settle in wait, nil with none.
	var settled <-chan time.Time
	// turn is always ready, and taken only while a reader has a walk to make, so
	// turns and events share one select and neither starves the other.
	turn := make(chan struct{})
	close(turn)
	// recheck is the wait to wake the readers that hold others up (wakeTurns), nil
	// while none is held.
	var recheck <-chan time.Time
	// due is the wait for the readers' next wake (nextWake), nil while none asks, and
	// dueAt its time: a pass makes a new wait only when the time moves.
	var dueAt time.Time
	var due <-chan time.Time
	for {
		if recheck == nil && t.holding() {
			recheck = time.After(t.heldWait)
		}
		var turns <-chan struct{}
		if len(t.ready) > 0 && t.retry == nil {
			turns = turn
		}
		if at := t.nextWake(); !at.Equal(dueAt) {
			dueAt, due = at, nil
			if !at.IsZero() {
				due = time.After(time.Until(at))
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case tr := <-t.woke:
			t.walkAgain(tr)
		case a := <-t.answers:
			t.demands--
			// A cancel ends a demand any way, and the tail takes none of them.
			if ctx.Err() != nil { // coverage:ignore a cancel and the answer it forced come together, and the select takes either
				return ctx.Err()
			}
			if err := t.end(ctx, out, t.takeAnswer(ctx, out, a)); err != nil {
				return err
			}
		case a := <-t.follows:
			t.joins--
			if err := t.end(ctx, out, t.takeFollow(ctx, out, a)); err != nil {
				return err
			}
		case tr := <-t.changed:
			if err := t.end(ctx, out, t.followChanged(ctx, out, tr)); err != nil {
				return err
			}
		case tr := <-t.settles:
			t.takeSettle(tr)
			// A fatal failure of the follow the reader still holds ends the tail
			// (followsFailure).
			if err := t.end(ctx, out, nil); err != nil {
				return err
			}
		case <-due:
			dueAt, due = time.Time{}, nil
			t.observeOverdue(time.Now())
		case <-t.claim.Revoked:
			return t.end(ctx, out, kubelet.ErrRevoked)
		case <-t.moved:
			if settled == nil {
				settled = time.After(t.s.set.settle)
			}
		case <-settled:
			settled = nil
			if err := t.end(ctx, out, t.reconcile(ctx, out)); err != nil {
				return err
			}
		case <-t.retry:
			if err := t.end(ctx, out, t.reconcile(ctx, out)); err != nil {
				return err
			}
		case <-recheck:
			recheck = nil
			t.wakeTurns()
		case w := <-t.view.ended:
			return watchEnd(ctx, w)
		case <-turns:
			tr := t.ready[0]
			t.ready = t.ready[1:]
			if err := t.end(ctx, out, t.takeTurn(ctx, out, tr)); err != nil {
				return err
			}
			// A reader with more to send goes to the back of the queue.
			if tr.ready() && !tr.held {
				t.ready = append(t.ready, tr)
			}
		}
	}
}

// listen opens tr's listen on its row's commits before its first live walk, so a
// commit between the two costs one more walk and never a lost line. Each commit wakes
// the reader, until ctx ends or the listen closes, which the loop is told. So does its
// follow reading from a new place: the follow leaves the lines before it to a demand,
// and may commit nothing to say so. A change of its follow's state is told to the loop
// apart (tail.changed), and once as the listen opens: a follow the reader joins may
// be failing already, and one that has ended hands out a channel already closed.
func (t *tail) listen(ctx context.Context, tr *tailReader) error {
	rx, err := tr.r.file.ListenForStreamChanges(tr.r.row)
	if err != nil {
		return err
	}
	tr.changes = rx
	following := tr.following
	replaced := func() <-chan struct{} {
		if following == nil {
			return nil
		}
		return following.ReadReplaced()
	}
	// Taken before the first walk, so a swap after it is not missed.
	next := replaced()
	var change <-chan struct{}
	if following != nil {
		change = following.Changed()
	}
	t.running.Go(func() {
		if following != nil {
			select {
			case t.changed <- tr:
			case <-ctx.Done():
				return
			}
		}
		for {
			to := t.woke
			select {
			case _, ok := <-rx.Chan():
				if !ok {
					return
				}
			case <-next:
				// Taken before the wake, so a swap after the wake's walk is not missed.
				next = replaced()
			case <-change:
				// Taken before the loop reads the state, so no change between the two
				// is missed. An ended follow changes no more, and its channel is closed.
				change, to = following.Changed(), t.changed
				if following.State().Ended {
					change = nil
				}
			case <-ctx.Done():
				return
			}
			select {
			case to <- tr:
			case <-ctx.Done():
				return
			}
		}
	})
	return nil
}

// followChanged takes a change of tr's follow: its end (followEnded), then, unless
// that excluded the reader, its state (observeFollow).
func (t *tail) followChanged(ctx context.Context, out chan<- TailFrame, tr *tailReader) error {
	excluded, err := t.followEnded(ctx, out, tr)
	if err == nil && !excluded {
		t.observeFollow(tr, time.Now())
	}
	return err
}

// followFailure is the fatal failure that ended following, for every tail that holds
// it, nil with none: a 401, a revoked claim or a cluster that answers as another
// server.
func followFailure(following *logsync.Following) error {
	if following == nil {
		return nil
	}
	return kubelet.FatalError(following.State().EndedBy)
}

// followEnded acts on the failure tr's follow ended by (logsync.FollowState.EndedBy),
// and answers whether it excluded the reader. It reads that and never the follow's
// latest failure, which a try that works clears before the loop looks. A fatal one is
// the error that ends the tail. A previous log the cluster no longer serves is named,
// and read from the file once the follow has ended (followUnserved). Any other
// excludes the instance at once (exclude). The tail looks wherever it would let the
// follow go or read past it: when the follow changes, before a walk and before the
// reader's last one ends it, before its demand's answer and before it leaves the view.
func (t *tail) followEnded(ctx context.Context, out chan<- TailFrame, tr *tailReader) (excluded bool, err error) {
	if tr.state != readerReading || tr.following == nil {
		return false, nil
	}
	s := tr.following.State()
	if s.EndedBy == nil {
		return false, nil
	}
	switch failureOf(s.EndedBy) {
	case failureFatal:
		return false, followFailure(tr.following)
	case failureUnserved:
		return false, t.followUnserved(ctx, out, tr, s)
	case failureExcludes, failureRetryable:
		t.exclude(ctx, tr, readExclusion(tr.r.st, s.EndedBy))
		return true, nil
	}
	return false, nil // coverage:ignore a follow ends by no other class of failure (logsync's failedGet)
}

// followUnserved takes s, the state of tr's follow, which ended by the answer that the
// cluster no longer serves its previous log: the file's lines are all there is of it
// (G22). The tail names the log at once, so a reader that ends first leaves it named.
// Once the follow has ended, its lines saved, the reader walks them to the end, its
// every gap lost, so the container's next instance gets its turn.
func (t *tail) followUnserved(ctx context.Context, out chan<- TailFrame, tr *tailReader, s logsync.FollowState) error {
	u := &unservedLog{at: tr.r.at, cause: s.EndedBy}
	if !tr.named {
		tr.named = true
		if err := sendTailFrame(ctx, out, TailFrame{Notice: new(unservedNotice(tr.r.st, u))}); err != nil {
			return err // coverage:ignore only a cancel as the notice is sent
		}
	}
	if !s.Ended {
		// The follow's writer is still saving, and its end wakes the loop again.
		return nil // coverage:ignore only between a follow's last failure and its writer's close
	}
	tr.r.unserved = u
	t.unfollow(tr)
	t.walkAgain(tr)
	return nil
}

// unfollow gives back the follow of tr, whose previous log the cluster no longer
// serves: it would ask for the log again. The gap the reader's first look stopped at
// is lost now, and its first line carries the hole. No try is left to fail, so its
// outage ends, and the reader shares no query (share).
func (t *tail) unfollow(tr *tailReader) {
	t.release(tr.following, nil)
	tr.following, tr.outage, tr.retryAt = nil, outage{}, time.Time{}
	tr.r.lookAgain()
	t.share()
}

// demand sends d, tr's demand, on a goroutine of its own, whose answer comes back to
// the loop. A demand at the place where the one before it ended Covered or Cut is sent
// once more, as a page's is, and a third fails the tail: the reader would never leave
// the gap. Each demand reads under limits of its own (demandLimits). A reader that
// stops cancels it (tailReader.stopDemand). A demand the server asked to wait for is
// not sent (tailReader.beforeRetry): the reader waits at the gap, and the loop wakes it
// when the time has come (observeOverdue).
func (t *tail) demand(ctx context.Context, tr *tailReader, d logsync.Demand) error {
	if tr.outage.ranOut || tr.beforeRetry(time.Now()) {
		tr.idle = true
		return nil
	}
	repeat := tr.covered != nil && *tr.covered == d.At
	if repeat && tr.resent {
		return errNoProgress
	}
	demandCtx, stop := context.WithCancel(ctx)
	done, saved := make(chan struct{}), new(atomic.Bool)
	d.Saved = func() { saved.Store(true) }
	tr.resent, tr.demand, tr.stopDemand, tr.asked = repeat, &d, stop, tr.r.st.ask()
	tr.demandDone, tr.demandSaved = done, saved
	t.demands++
	syncer := tr.r.syncer
	t.running.Go(func() {
		defer stop()
		o, err := syncer.Cover(demandCtx, d)
		// The answer goes before done closes: an exclusion's settle waits for done, so
		// the loop has taken a fatal answer before the reader's turn drains it.
		select {
		case t.answers <- demandAnswer{reader: tr, demand: &d, outcome: o, err: err}:
		case <-ctx.Done():
		}
		close(done)
	})
	return nil
}

// takeAnswer takes a (answered), and queues its reader when it walks again now. An
// answer that the cluster no longer serves the reader's previous log is named at once
// (nameUnserved). The reader looks at its follow's end first (followEnded): a fatal one
// ends the tail and a refusal excludes the reader, whatever the demand answered.
func (t *tail) takeAnswer(ctx context.Context, out chan<- TailFrame, a demandAnswer) error {
	// A fatal failure ends the tail though its reader waits on the demand no more.
	if err := a.fatal(); err != nil {
		return err
	}
	if _, err := t.followEnded(ctx, out, a.reader); err != nil {
		return err
	}
	walk, err := t.answered(ctx, a)
	if err != nil {
		return err
	}
	if err := t.nameUnserved(ctx, out, a.reader); err != nil {
		return err
	}
	if walk {
		t.ready = append(t.ready, a.reader)
	}
	return nil
}

// answered takes a, how a reader's demand ended, and answers whether the reader walks
// again now. The reader keeps what the read proved for its next walk, whatever it does
// next, and a wake that came while the demand ran has it walk at once where it would
// otherwise wait. A demand that worked, or met an answer the tail waits out, ends the
// clock the reader's demands held. A failed demand is classified once (demandFailure).
// An answer to a demand the reader no longer waits on, since it left the view or was
// excluded, is dropped.
func (t *tail) answered(ctx context.Context, a demandAnswer) (walk bool, err error) {
	tr, o := a.reader, a.outcome
	if a.demand != tr.demand {
		return false, nil
	}
	at, woken := tr.demand.At, tr.woken
	tr.demand, tr.woken, tr.stopDemand = nil, false, nil
	if a.err != nil {
		return false, a.err
	}
	switch o.Ending {
	case logsync.Covered, logsync.Cut:
		if o.Ending == logsync.Cut && o.Edge == nil {
			return false, errCutWithNoEdge
		}
		tr.r.proved, tr.covered = o.Proved, &at
		tr.demandsWorked()
		return true, nil
	case logsync.Live:
		tr.covered, tr.idle = nil, !woken
		tr.demandsWorked()
		return woken, nil
	case logsync.Ended, logsync.Failed:
		if o.Cause == nil {
			return false, errUnknownEnding
		}
		// The walk that follows, an exclusion's drain, the next resolve's or the next
		// try's, crosses what the read proved.
		tr.r.proved, tr.covered = o.Proved, nil
		switch demandFailure(o) {
		case failureFatal:
			// A demand at the follow's stretch fails by the follow's own failure.
			return false, kubelet.FatalError(o.Cause) // coverage:ignore takeAnswer ends the tail on a fatal answer before it calls answered
		case failureUnserved:
			tr.r.unserved = unservedBy(o, at)
			t.unfollow(tr)
			return true, nil
		case failureMoved, failureStale:
			tr.demandsWorked()
			return t.awaitView(tr, woken), nil
		case failureRetryable:
			return t.outageFailed(tr, o), nil
		case failureExcludes:
			t.exclude(ctx, tr, readExclusion(tr.r.st, o.Cause))
			return false, nil
		}
	case logsync.Replaced:
		tr.covered = nil
		tr.demandsWorked()
		// The read proved the stretch up to the lines it saved.
		tr.r.proved = o.Proved
		if tr.r.st.ask() != tr.asked {
			// A resolve has shown the instance served another way since the demand was
			// sent: the reader asks again.
			return true, nil
		}
		// No request serves the instance as the read asked. The reader waits for the
		// view's next resolve (stay), which a commit may beat: a deleted pod's then
		// sends what the read saved (drain).
		return t.awaitView(tr, woken), nil
	}
	return false, errUnknownEnding
}

// errUnknownEnding is an answer logsync gives no demand: an ending it does not have,
// or a failure with no cause.
var errUnknownEnding = errors.New("logs: a demand ended as none does")

// outageFailed takes o, the answer to tr's demand whose tries are spent on a failure a
// try may mend, and answers whether the reader walks again now. It walks what the read
// saved, and its next demand of the gap waits (tailReader.retryLater). With its follow
// trying, the follow holds the clock (observeFollow), and the demand waits the
// follow's longest backoff, since a quiet follow may commit nothing to wake the
// reader. With no follow trying, none or one that has ended, the failure holds the
// clock (outage.demandFailed), and the next demand is the next try, sent at once or
// when the server asked. A clock run out sends none (ranOutBy).
func (t *tail) outageFailed(tr *tailReader, o logsync.Outcome) bool {
	now := time.Now()
	wait := t.s.set.timing.RetryCap
	if tr.following == nil || tr.following.State().Ended {
		if tr.demandHasSaved() {
			// It saved a line before it failed: a try that worked, so the failure starts
			// a clock of its own.
			tr.demandsWorked()
		}
		tr.outage.demandFailed(o.Cause, t.s.set.outageLimit, now)
		if tr.outage.overdue(now) {
			t.ranOutBy(tr, o.Cause)
		}
		if tr.outage.ranOut {
			tr.idle = true
			return false
		}
		wait = 0
	}
	tr.retryLater(o.Cause, now, wait)
	return true
}

// awaitView has tr wait for the view's next resolve (stay), which it asks for, and
// answers whether tr walks again now: a commit that came while its demand ran, woken,
// beats the resolve.
func (t *tail) awaitView(tr *tailReader, woken bool) bool {
	tr.replaced, tr.idle = true, !woken
	select {
	case t.moved <- struct{}{}:
	default:
	}
	return woken
}
