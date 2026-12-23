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

// The cancel of one run, and the claim that decides between it and the run's own
// end.
package chat

import (
	"context"

	"github.com/kubetail-org/kubetail/local-server/internal/tools"
)

// outcomeClaim is what fixed how a run ends: the first to claim it. A run's end is
// fixed before its row is written, so the row can say running after it.
type outcomeClaim int

const (
	outcomeOpen outcomeClaim = iota
	// outcomeCancelled is a cancel's: the run ends cancelled, whatever its loop
	// returns.
	outcomeCancelled
	// outcomeEnded is the run's own: a cancel changes nothing.
	outcomeEnded
)

// claimCancelLocked claims the run's outcome for a cancel, and is whether the run
// ends cancelled by one. Under turnsMu.
func (j *runJournal) claimCancelLocked() bool {
	if j.outcome == outcomeOpen {
		j.outcome = outcomeCancelled
	}
	return j.outcome == outcomeCancelled
}

// claimEnd claims the run's outcome for its own end, whose stream error is err, and
// answers the error it ends on: a cancel's when one claimed first, ctx's when
// it ended first. A cancel of ctx is the end, never the error it surfaced as: a
// timeout, or the driver's own "interrupted (9)" from a store read.
func (j *runJournal) claimEnd(ctx context.Context, err error) error {
	j.s.turnsMu.Lock()
	defer j.s.turnsMu.Unlock()
	if j.outcome == outcomeCancelled {
		return context.Canceled
	}
	j.outcome = outcomeEnded
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// claimStart decides a subagent's start, just before its loop launches. launch is
// false when a cancel claimed first. An error is the parent's cancel, which claims
// the outcome for the start's rollback. A launch gives tk its process here, so a
// stop from now on reaches the loop before its first model call.
func (j *runJournal) claimStart(parent context.Context, tk *task, proc tools.Task) (launch bool, err error) {
	j.s.turnsMu.Lock()
	defer j.s.turnsMu.Unlock()
	if j.outcome == outcomeCancelled {
		// Only the user cancels an agent this early. The task may name the app, whose
		// stop alone takes the start back, or nobody, when the start is tried again.
		tk.stoppedBy = stoppedByUser
		return false, nil
	}
	if err := parent.Err(); err != nil {
		j.outcome = outcomeEnded
		return false, err
	}
	tk.setProcLocked(proc)
	return true, nil
}

// CancelRun stops one run of a chat. The row is read first, since a run is held
// before it commits and a monitor's is not the user's to cancel.
func (s *service) CancelRun(ctx context.Context, id RunID) (bool, error) {
	run, err := requireChatRun(ctx, s.store.Stmts(), id)
	if err != nil {
		return false, err
	}
	// A run is held a moment past the write of its end.
	if !run.FinishedAt.IsZero() {
		return false, nil
	}
	s.turnsMu.Lock()
	defer s.turnsMu.Unlock()
	if t := s.turns[run.ChatID]; t != nil && t.runID == id {
		return t.cancelLocked(), nil
	}
	for _, tk := range s.tasks[run.ChatID] {
		if tk.agent != nil && tk.agent.runID == id {
			return s.cancelAgentLocked(tk, stoppedByUser), nil
		}
	}
	return false, nil
}

// cancelLocked cancels the turn, and is whether the cancel decided how its run
// ends. Under turnsMu.
func (t *turn) cancelLocked() bool {
	if !t.claimCancelLocked() {
		return false
	}
	t.cancel()
	return true
}

// cancelAgentLocked stops a subagent's task, recording by, and is whether the stop
// decided how its run ends: false, stopping nothing, when the run claimed its own
// end first. Under turnsMu.
func (s *service) cancelAgentLocked(tk *task, by string) bool {
	if !tk.agent.claimCancelLocked() {
		return false
	}
	s.stopLocked(tk, by, false)
	return true
}
