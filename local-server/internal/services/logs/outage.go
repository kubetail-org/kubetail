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

import (
	"errors"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
)

// holder is who holds an outage's clock, zero while no outage runs.
type holder int

const (
	// followHolds is the follow's tries failing: the clock is its FailingSince.
	followHolds holder = iota + 1
	// demandsHold is the reader's demands failing, with no follow trying: the clock
	// starts at the first that failed.
	demandsHold
)

// outage is a tail's clock for one live reader's instance whose follow fails, or, with
// no follow trying, whose demands fail. The syncer reports; the tail decides. An
// outage starts at its holder's first failed try and ends when a try works or the
// instance is excluded. One that ends in recovery sends nothing. The zero outage is
// none.
type outage struct {
	holder holder
	// expires is the limit after the holder's first failed try.
	expires time.Time
	// connected is whether a try of the follow's is connected, and may yet work.
	// ranOut is whether the outage has run out, the reader waiting for the view's next
	// resolve to exclude it (tail.ranOutBy).
	connected, ranOut bool
	// cause is the holder's last failure.
	cause error
	// retryAt is when the reader's next demand may be sent after one whose tries were
	// spent, whoever holds the clock: zero for at once.
	retryAt time.Time
}

// observe takes the follow's state at now, which holds the clock from here, and
// answers whether the instance is to be excluded: no try has worked for limit. A try
// with no answer yet, or a wait between tries, is cut short then. A try connected for
// less than logsync.Timing.Steady is left to finish it, and the follow's next change
// says whether it worked.
func (o *outage) observe(state logsync.FollowState, limit time.Duration, now time.Time) (exclude bool) {
	if state.Failure == nil {
		o.stop()
		return false
	}
	// The follow's clock, not the tail's: a follow the tail joined may have failed
	// before the tail held it.
	*o = outage{holder: followHolds, expires: state.FailingSince.Add(limit), connected: state.Connected, cause: state.Failure, retryAt: o.retryAt}
	return o.runOut(now)
}

// stop ends the outage's clock. The time the next demand waits for stands: it is the
// server's, or the demand's own pace.
func (o *outage) stop() {
	*o = outage{retryAt: o.retryAt}
}

// demandFailed takes cause, the failure at now of a demand of an instance no follow
// tries for. The demands hold the clock from here: one the follow held starts again,
// since the demands' tries do not go on from the follow's.
func (o *outage) demandFailed(cause error, limit time.Duration, now time.Time) {
	if o.holder != demandsHold {
		*o = outage{holder: demandsHold, expires: now.Add(limit), retryAt: o.retryAt}
	}
	o.cause = cause
}

// retryLater holds the reader's next demand back after one that failed at now by
// cause, its tries spent: for wait, or longer where the server asked for longer
// (kubelet.StatusError.RetryAfter).
func (o *outage) retryLater(cause error, now time.Time, wait time.Duration) {
	if se, ok := errors.AsType[*kubelet.StatusError](cause); ok {
		wait = max(wait, se.RetryAfter)
	}
	o.retryAt = time.Time{}
	if wait > 0 {
		o.retryAt = now.Add(wait)
	}
}

// endDemands ends what the reader's demands set: a demand worked, or met an answer the
// tail waits out. The clock ends where they hold it.
func (o *outage) endDemands() {
	o.retryAt = time.Time{}
	if o.holder == demandsHold {
		*o = outage{}
	}
}

// beforeRetry is whether now is too soon for the instance's next demand (retryAt).
func (o *outage) beforeRetry(now time.Time) bool {
	return now.Before(o.retryAt)
}

// deadline is when the outage runs out, zero while none runs or once it has. It is
// zero too while a try is connected: the follow's next change says whether the try
// worked.
func (o *outage) deadline() time.Time {
	if o.holder == 0 || o.connected || o.ranOut {
		return time.Time{}
	}
	return o.expires
}

// runOut is whether the outage has run out at now.
func (o *outage) runOut(now time.Time) bool {
	at := o.deadline()
	return !at.IsZero() && !now.Before(at)
}

// wakeAt is when the loop next looks at the outage, zero for never: when it runs out,
// or before then when its next demand may be sent.
func (o *outage) wakeAt() time.Time {
	at := o.deadline()
	if !o.retryAt.IsZero() && (at.IsZero() || o.retryAt.Before(at)) {
		return o.retryAt
	}
	return at
}

// observeFollow looks at the state of tr's follow at now: at each of its changes
// (followChanged) and once tr's outage has run out (observeOverdue). A failure a try
// may mend runs the outage, which a try that worked ends (ranOutBy). A status that
// does not answer for the instance, as of a container that waits to start, and a pod
// the cluster says is gone run none: the view's next resolve says what they are. Nor
// does the failure a follow ends by, which is followEnded's. With no follow trying,
// none or one that has ended, the reader's demands hold the clock (observeDemands).
// A reader whose outage ran out and no longer has walks again: it asked for nothing
// meanwhile, and a quiet follow may commit nothing to wake it.
func (t *tail) observeFollow(tr *tailReader, now time.Time) {
	if tr.state != readerReading {
		return
	}
	if tr.outage.ranOut {
		defer func() {
			if !tr.outage.ranOut {
				t.wake(tr)
			}
		}()
	}
	if tr.following == nil {
		t.observeDemands(tr, now)
		return
	}
	state := tr.following.State()
	kind := kubelet.FailureKind(state.Failure)
	switch {
	case state.Ended:
		t.observeDemands(tr, now)
	case state.EndedBy != nil, kind == kubelet.FailEnded, kind == kubelet.FailGone:
		tr.outage.stop()
	case tr.outage.observe(state, t.s.set.outageLimit, now):
		t.ranOutBy(tr, state.Failure)
	}
}

// observeDemands looks at the outage of tr, which no follow tries for, at now. A
// clock the follow held ends. One tr's demands hold (outage.demandFailed) ends once the
// demand in flight has saved a line, a try that worked though it reads on, and runs
// out as a follow's does (ranOutBy).
func (t *tail) observeDemands(tr *tailReader, now time.Time) {
	switch o := &tr.outage; {
	case o.holder != demandsHold:
		o.stop()
	case tr.demand != nil && tr.demandHasSaved():
		o.endDemands()
	case o.runOut(now):
		t.ranOutBy(tr, o.cause)
	}
}

// ranOutBy takes tr, whose outage has run out by cause, and asks for the view's next
// resolve, which excludes the instance where it still shows it (reconcile): the view
// alone says whether the pod was deleted meanwhile (G27), and how a mirror that
// cannot answer, or answers for another server, ends. Until then the reader asks for
// nothing more; a demand in flight goes on, and one that works ends the outage.
func (t *tail) ranOutBy(tr *tailReader, cause error) {
	tr.outage.ranOut, tr.outage.cause = true, cause
	select {
	case t.moved <- struct{}{}:
	default:
	}
}

// outageWake is when the loop next looks at its readers' outages (outage.wakeAt),
// zero while none asks.
func (t *tail) outageWake() time.Time {
	var first time.Time
	for tr := range t.readers() {
		if at := tr.outage.wakeAt(); !at.IsZero() && (first.IsZero() || at.Before(first)) {
			first = at
		}
	}
	return first
}

// observeOverdue looks at each reader whose outage has run out at now (observeFollow),
// and wakes each whose next demand may now be sent.
func (t *tail) observeOverdue(now time.Time) {
	for tr := range t.readers() {
		o := &tr.outage
		switch {
		case o.runOut(now):
			t.observeFollow(tr, now)
		case !o.retryAt.IsZero() && !o.beforeRetry(now):
			o.retryAt = time.Time{}
			t.wake(tr)
		}
	}
}
