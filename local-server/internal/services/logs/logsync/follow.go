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

//lint:file-ignore U1000 the engine's skeleton: a body not built yet is what calls this

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
)

// follow is an instance's live read: one forward GET from sinceTime that stays open
// as the log grows, shared by every holder. The stretch past what it has committed is
// its own: coverage marks a gap there Tailed, and no demand reads it. What it has
// committed is the file's: a gap the janitor leaves below it is a live gap like any
// other, since the follow will not send those lines again.
type follow struct {
	// start is where it reads on from: the later of the newest saved line and its
	// first holder's edge, nil for the log's beginning.
	start *logstore.Pos
	// tail is its writer, whose Committed is the last line saved. Coverage takes
	// Committed as its tail, or start before the first commit. A follow from the log's
	// beginning has neither until it commits, and coverage then marks the row's every
	// gap Tailed.
	tail *logstore.Tail
	// received is the last line taken off the wire, nil before the first. Between
	// Committed and received the follow holds lines the file does not.
	received atomic.Pointer[logstore.Pos]
	state    atomic.Pointer[FollowState]
	// changed closes when state changes, and is replaced.
	changed atomic.Pointer[chan struct{}]
	holders int
	stop    context.CancelFunc
	done    chan struct{}
}

// FollowState is how a follow's read is going. Connected is a GET open now. A failure
// sets FailingSince, the first failed try of the run of failures, and Failure, the
// last; a try that has worked clears both. A try has worked when it saved a line, or
// kept its connection open for Timing.Steady with no error.
type FollowState struct {
	Connected    bool
	FailingSince time.Time
	Failure      error
}

// Following is one holder's hold on its instance's follow. The holder owes Release.
type Following struct {
	f *follow
	s *syncer
	// released makes a second Release do nothing.
	released sync.Once
}

// Follow holds the instance's live read open until the caller releases it, starting it
// if none runs. from is the tail's edge, nil for the log's beginning; it stays the
// tail's delivery boundary whatever the follow starts at.
//
// A new follow starts at the later of from and the instance's newest saved line, read
// when it starts: a page may have saved past the edge since the probe. That one place
// is its GET's start (its second, by sinceTime, never tailLines) and the line it joins,
// as a forward read joins, and writes as one where it does not. A follow already
// running is joined: a second holder starts no second GET.
//
// A new follow claims the cluster through the registry's OpenBackend and holds the
// claim until it ends; one it cannot take fails the start. The follow writes in
// batches, each commit pinging the file's bus. A failed GET is tried again under
// Timing's backoff for as long as a holder remains; a revoked claim is a failure no
// try mends. A finished instance's follow ends with its chunk closed at its last
// line. One the file's writer cannot keep up with closes its chunk and reads again
// from now.
func (h *Handle) Follow(ctx context.Context, from *Edge) (*Following, error) {
	panic("not implemented: step 12")
}

// run is the follow's read over b and its tries, until no holder is left and the grace
// has run out, or the instance finishes.
func (f *follow) run(ctx context.Context, s *syncer, b kubelet.Backend) {
	panic("not implemented: step 12")
}

// State is how the follow's read is going now. The syncer reports; a tail holds the
// outage clock and decides.
func (h *Following) State() FollowState {
	panic("not implemented: step 12")
}

// Changed closes when the follow's state next changes, so a tail's loop wakes to look.
func (h *Following) Changed() <-chan struct{} {
	panic("not implemented: step 12")
}

// Release lets go of the follow. The last holder's release leaves it running for
// Timing.Grace. A second release does nothing.
func (h *Following) Release() {
	panic("not implemented: step 12")
}
