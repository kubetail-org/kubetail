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

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
)

// exclude takes tr's instance out of the live tail by e. The reader asks the cluster
// nothing more (quiet), so the tail reads the instance no more, even once it works. It
// keeps its handle, and queues for its container's turn, where what is left of it goes
// out (sendLeaving): behind an earlier instance it waits as any reader does, so lines
// stay in restart order and none is lost. Its reads may still be saving lines: it
// queues once they have settled (settle), and the loop goes on with the others
// meanwhile. It keeps its follow until its turn, so a fatal failure the follow meets
// meanwhile still ends the tail: the follow's syncer may try the log again meanwhile,
// at its backoff, and the turn comes once the container's earlier instances have sent.
// A restart of the container is another instance, which the view's next resolve reads
// (G28, G29).
func (t *tail) exclude(ctx context.Context, tr *tailReader, e Exclusion) {
	demandDone := tr.demandDone
	following := t.quiet(tr, readerLeaving)
	tr.exclusion, tr.following = e, following
	if following != nil || demandDone != nil {
		tr.settling = true
		tr.settled = t.settle(ctx, tr, following, demandDone)
		return
	}
	t.ready = append(t.ready, tr)
}

// takeSettle takes the end of tr's settle: a reader with its excluded instance still
// to send (readerLeaving) queues for its turn.
func (t *tail) takeSettle(tr *tailReader) {
	tr.settling = false
	if tr.state == readerLeaving {
		t.ready = append(t.ready, tr)
	}
}

// settle closes the channel it answers once the file holds what tr's reads had to save
// when it was excluded, then hands tr to the loop (tail.settles). Its demand,
// cancelled, has returned. Its follow, where it met the failure it ends by, has ended,
// its last lines handed over. And the file's writer has written every batch a follow
// handed it (logsync.Registry.Settle): a follow another tail shares reads on, so no
// release tells of that. A line a follow that reads on had yet to hand over is past the
// exclusion, as every later one is: settle records the newest line the file held then
// (tailReader.settledAt). It closes the channel when ctx ends too.
func (t *tail) settle(ctx context.Context, tr *tailReader, following *logsync.Following, demandDone <-chan struct{}) <-chan struct{} {
	settled := make(chan struct{})
	t.running.Go(func() {
		t.awaitSaved(ctx, following, demandDone)
		// A follow that reads on, here or in another tail, saves past the exclusion.
		saved, err := t.newestSaved(ctx, tr)
		tr.settledAt, tr.settleErr = &saved.at, err
		close(settled)
		select {
		case t.settles <- tr:
		case <-ctx.Done():
		}
	})
	return settled
}

// awaitSaved waits for what settle waits for, or for ctx's end.
func (t *tail) awaitSaved(ctx context.Context, following *logsync.Following, demandDone <-chan struct{}) {
	if demandDone != nil {
		select {
		case <-demandDone:
		case <-ctx.Done():
			return
		}
	}
	if following == nil {
		return
	}
	for following.State().EndedBy != nil {
		changed := following.Changed()
		if following.State().Ended {
			break
		}
		select { // coverage:ignore only between a follow's last failure and its writer's close
		case <-changed: // coverage:ignore only between a follow's last failure and its writer's close
		case <-ctx.Done(): // coverage:ignore only a tail that ends between a follow's last failure and its writer's close
			return // coverage:ignore only a tail that ends between a follow's last failure and its writer's close
		}
	}
	// A write that failed saved nothing to wait for.
	_ = t.reg.Settle(ctx)
}

// sendLeaving sends what is left of tr, which the live part reads no more
// (readerLeaving): with lines, the lines the file holds of it once its reads have
// settled and a notice for a hole no line carried (drain), then, for an excluded
// instance, the stream-excluded notice, which carries the exclusion since a tail hands
// out no cursor. The notice goes last: a caller drops the instance's lines from it on
// (G32). The reader is then excluded, or left as one whose pod is deleted, and the
// turn passes on.
func (t *tail) sendLeaving(ctx context.Context, out chan<- TailFrame, tr *tailReader, lines bool) error {
	if lines {
		if err := t.waitSettled(ctx, tr); err != nil {
			return err
		}
		to, err := t.drainBound(ctx, tr)
		if err != nil {
			return err
		}
		if err := t.drainTo(ctx, out, tr, to); err != nil {
			return err
		}
	}
	if !tr.excluded() {
		t.leave(tr)
		return nil
	}
	t.stop(tr, readerExcluded)
	return sendTailFrame(ctx, out, TailFrame{Notice: new(excludedNotice(tr.exclusion))})
}

// waitSettled waits for tr's reads to settle, where it was excluded live (settle), and
// answers why settle could not bound its drain (tailReader.settleErr). The reads'
// answers must have been taken first: a demand hands its answer to the loop before it
// is done.
func (t *tail) waitSettled(ctx context.Context, tr *tailReader) error {
	if tr.settled == nil {
		return nil
	}
	select {
	case <-tr.settled:
		return tr.settleErr
	case <-ctx.Done(): // coverage:ignore only a cancel as an excluded reader's lines are saved
		return ctx.Err() // coverage:ignore only a cancel as an excluded reader's lines are saved
	}
}
