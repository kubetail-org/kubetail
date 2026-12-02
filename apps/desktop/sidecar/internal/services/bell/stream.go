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

package bell

import (
	"context"
	"sync/atomic"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/deltafold"
)

// Stream is a watch: its frames, and why they stopped. Frames closes on every
// exit, so Err is what tells a failure from an ordinary teardown. The same shape
// as monitor.Stream.
type Stream[T any] struct {
	Frames <-chan T
	err    atomic.Pointer[error]
}

// Err returns why the stream ended, or nil if it ended cleanly. Read it once
// Frames has closed.
func (s *Stream[T]) Err() error {
	if p := s.err.Load(); p != nil {
		return *p
	}
	return nil
}

// WatchState streams what is new since the bell was last opened: at once, then
// again each time it changes. It reads again on KeyBell and on each source's
// notice. A source's failed read ends it with the error.
func (s *Service) WatchState(ctx context.Context) (*Stream[State], error) {
	if err := s.enter(); err != nil {
		return nil, err
	}
	ch := make(chan State, 1)
	st := &Stream[State]{Frames: ch}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	// Listen, then read: a value read first would miss a change in between.
	wake, wait := s.listen(ctx)
	go func() {
		defer s.wg.Done()
		defer close(ch)
		defer stop()
		defer wait()
		defer cancel()
		if err := s.pump(ctx, wake, ch); err != nil && ctx.Err() == nil {
			st.err.Store(&err)
		}
	}()
	return st, nil
}

// listen merges KeyBell and every source's notices, until ctx ends; wait
// returns once the merge has stopped.
func (s *Service) listen(ctx context.Context) (wake <-chan struct{}, wait func()) {
	others := make([]<-chan struct{}, 0, len(s.sources))
	for _, src := range s.sources {
		others = append(others, src.ListenForBellSectionChanges(ctx))
	}
	return s.db.ListenForNotices(ctx, []string{appdb.KeyBell}, others...)
}

// pump sends the state, then again on each wake that changes it.
func (s *Service) pump(ctx context.Context, wake <-chan struct{}, out chan<- State) error {
	var sent *State
	for {
		state, err := s.state(ctx)
		if err != nil {
			return err
		}
		if sent == nil || state != *sent {
			if !deltafold.Send(ctx, out, state) { // coverage:ignore a consumer gone mid-send races the wait on the next notice, and no seam orders them
				return nil
			}
			sent = &state
		}
		select {
		case <-ctx.Done():
			return nil
		case <-wake:
		}
	}
}

// state reads each source past the mark and takes the highest severity.
func (s *Service) state(ctx context.Context) (State, error) {
	seen, err := mark(ctx, s.set.Stmts())
	if err != nil {
		return State{}, err
	}
	var state State
	for _, src := range s.sources {
		sec, err := src.GetBellSection(ctx, seen)
		if err != nil {
			return State{}, err
		}
		if sec.NewSeverity.rank() > state.NewSeverity.rank() {
			state.NewSeverity = sec.NewSeverity
		}
	}
	return state, nil
}
