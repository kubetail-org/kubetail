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
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// Tries is how a caller's read is tried again after a transient failure. The zero
// Tries is one try, whose GETs wait for ever.
type Tries struct {
	// AnswerWait is how long a GET waits for its response to start.
	AnswerWait time.Duration
	// StallWait is how long an open response may send nothing while lines are owed.
	StallWait time.Duration
	// Waits are the waits between tries, one fewer than the tries.
	Waits []time.Duration
}

// PageTries are a page's tries: three, so a page waits at most about 10 seconds on a
// container that sends nothing.
var PageTries = Tries{
	AnswerWait: 3 * time.Second,
	StallWait:  3 * time.Second,
	Waits:      []time.Duration{250 * time.Millisecond, 500 * time.Millisecond},
}

// wait is how long to wait before the next try, once try, counted from 0, has failed
// with err. It is false when no try follows: the tries are spent, or err's
// Retry-After is longer than the waits not yet taken, or ends past ctx's deadline.
// Any other Retry-After replaces the wait.
func (t Tries) wait(ctx context.Context, try int, err error) (time.Duration, bool) {
	if try >= len(t.Waits) {
		return 0, false
	}
	wait := t.Waits[try]
	if se, ok := errors.AsType[*kubelet.StatusError](err); ok && se.RetryAfter > 0 {
		var left time.Duration
		for _, w := range t.Waits[try:] {
			left += w
		}
		deadline, hasDeadline := ctx.Deadline()
		if se.RetryAfter > left || hasDeadline && time.Now().Add(se.RetryAfter).After(deadline) {
			return 0, false
		}
		wait = se.RetryAfter
	}
	return wait, true
}

// failedTry is a read that failed with the error it holds, a failure that is neither
// fatal nor a limit. It saved every line up to edge, the last place it proved, nil
// with none, kept lines that the demand's test keeps, and proved the ranges in proved
// empty, oldest first. from is the line at edge, nil when edge is a moment a backward
// read's empty windows began at, and up then the saved line above them, nil with none.
// log is the log it asked for.
type failedTry struct {
	error
	edge   *logstore.Pos
	from   *PassedLine
	up     *logstore.Pos
	kept   int
	proved []Proved
	log    kubelet.Log
}

// passedAt is the line at p, nil with none.
func passedAt(p *logstore.Pos) *PassedLine {
	if p == nil {
		return nil
	}
	return &PassedLine{Pos: *p}
}

// tried serves d under the tries of h's caller, which share the demand's limits. A
// transient failure is tried again after the next wait, from the last place proved:
// forward the last line written, backward the oldest line of the last window that
// completed, or the start of the empty windows that completed below it, so a window
// that broke is read again whole.
// The tries spent, the demand ends Failed. A failure that is not transient is not
// tried again: a 403 or a gone pod ends Ended, any other status ends Failed at once,
// and a 401 or a revoked claim is an error. On a previous log that other status ends
// Ended, as stream-skipped: the node removed the log, and a retry would not bring it
// back (G22). On a plain one it is Stale where it does not answer for the instance
// (answersInstance), and a 403 ends Failed and Stale where a restart moved the
// instance under its GET (deniedInstance). Ended or Failed, the outcome has the edge
// the reads reached and every range they proved, so the caller reads the lines they
// saved. A read sending lines is not failing, however long it takes: only a GET that
// does not answer, or a body that stalls, fails it.
func (s *syncer) tried(ctx context.Context, h *Handle, d Demand) (Outcome, error) {
	// done is what the failed tries wrote and proved.
	var done Outcome
	l := h.caller.demandLimits()
	for try := 0; ; try++ {
		o, err := s.cover(ctx, h, d, l, try > 0)
		f, failed := errors.AsType[*failedTry](err)
		if !failed {
			if err != nil {
				return Outcome{}, err
			}
			o.Proved = joinProved(d.Dir, done.Proved, o.Proved)
			if o.Ending == Replaced && o.Edge == nil {
				// What the failed tries wrote stays.
				o.Edge = done.Edge
			}
			return o, nil
		}
		done.Proved = joinProved(d.Dir, done.Proved, f.proved)
		if f.edge != nil {
			// The next try goes on from the edge, a line the file holds or a place a try
			// proved: the handle holds what its demand wrote.
			done.Edge = f.edge
			d.At, d.From, d.Up, d.Want = *f.edge, f.from, f.up, max(d.Want-f.kept, 0)
		}
		kind := kubelet.FailureKind(f.error)
		switch {
		case kind == kubelet.FailEnded && f.log.Previous:
			done.Ending = Ended
			done.Cause = unservedCause(f.error)
			return done, nil
		case kind == kubelet.FailEnded:
			done.Stale = !s.answersInstance(ctx, h, f.log)
		case kind == kubelet.FailDenied && s.deniedInstance(ctx, h, f.log):
			done.Ending = Ended
			done.Cause = fmt.Errorf("%w: %w", refusal.New(refusal.CodeDenied, "the cluster refused to show this log"), f.error)
			return done, nil
		case kind == kubelet.FailDenied:
			done.Stale = true
		case kind == kubelet.FailGone:
			done.Ending, done.Cause = Ended, f.error
			return done, nil
		case kind == kubelet.FailTransient:
			if wait, ok := h.caller.Tries.wait(ctx, try, f.error); ok {
				if err := sleep(ctx, wait); err != nil {
					return Outcome{}, err
				}
				continue
			}
		}
		done.Ending = Failed
		done.Cause = fmt.Errorf("%w: %w", refusal.New(refusal.CodeReadFailed, "reading this log failed"), f.error)
		return done, nil
	}
}

// joinProved is the ranges an earlier try proved and those a later one did, oldest
// first: a later try reads on the demand's way.
func joinProved(dir logline.Direction, earlier, later []Proved) []Proved {
	if dir == logline.Older {
		return slices.Concat(later, earlier)
	}
	return slices.Concat(earlier, later)
}

// sleep waits d, or ends with ctx's error.
func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// unservedCause is err, a previous log's read that failed as kubelet.FailEnded, as the
// stream-skipped refusal a caller reads: the node removed the log (G22).
func unservedCause(err error) error {
	return fmt.Errorf("%w: %w", refusal.New(refusal.CodeStreamSkipped, "the cluster no longer serves this previous log"), err)
}
