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

package cluster

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/amorey/gochan/watch"
)

// sharedStateWatch reads a value on behalf of every subscriber of a state watch whose reading
// is the same for all of them: once per cadence, and whenever its source says to. The first
// subscriber starts the loop and the last to leave stops it. A join asks for a read, so a
// subscriber's first reading is one begun after it joined, and joiners share that read.
// Readings fan out as a latest value, so a slow subscriber skips to the newest. A reading is
// shared by every subscriber, so none may modify it.
type sharedStateWatch[T any] struct {
	// open makes the source a run reads, paced by cadence.
	open func(cadence time.Duration) stateWatchSource[T]

	mu  sync.Mutex
	run *stateWatchRun[T]
}

// stateWatchSource is what one run of the loop reads, and what tells it when to read again.
type stateWatchSource[T any] interface {
	read(ctx context.Context) (T, error)
	// wait returns when the next read is due, at the latest when wake fires: a join asks for
	// a read. errStateWatchSourceClosed ends the run cleanly; ctx's error ends it.
	wait(ctx context.Context, wake <-chan struct{}) error
	// close releases what the source holds, once its run has ended.
	close()
}

// errStateWatchSourceClosed is a source's word that what it reads has gone, as a clear takes
// a store: the run ends, and each subscriber ends its stream with no error.
var errStateWatchSourceClosed = errors.New("state watch source closed")

// newSharedStateWatch makes a sharedStateWatch that reads through read once per cadence while
// anyone subscribes.
func newSharedStateWatch[T any](read func(context.Context) (T, error)) *sharedStateWatch[T] {
	return newSourcedStateWatch(func(cadence time.Duration) stateWatchSource[T] {
		return cadenceSource[T]{readFn: read, cadence: cadence}
	})
}

// newSourcedStateWatch makes a sharedStateWatch whose every run reads a source of its own,
// made by open.
func newSourcedStateWatch[T any](open func(cadence time.Duration) stateWatchSource[T]) *sharedStateWatch[T] {
	return &sharedStateWatch[T]{open: open}
}

// cadenceSource reads once per cadence, counted from the reading, so a read a join asked
// for is not followed at once by the cadence's.
type cadenceSource[T any] struct {
	readFn  func(context.Context) (T, error)
	cadence time.Duration
}

func (c cadenceSource[T]) read(ctx context.Context) (T, error) { return c.readFn(ctx) }

func (c cadenceSource[T]) wait(ctx context.Context, wake <-chan struct{}) error {
	timer := time.NewTimer(c.cadence)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
	case <-wake:
	}
	return nil
}

func (cadenceSource[T]) close() {}

// stateWatchRun is one life of the loop, from its first subscriber to its last. A read that
// fails, or a source that closes, ends the run: every subscriber gets the error, and the next
// subscriber starts a fresh run.
type stateWatchRun[T any] struct {
	hub  *watch.Hub[stateWatchReading[T]]
	wake chan struct{}
	stop context.CancelFunc
	// Under sharedStateWatch.mu. begun counts the reads started.
	subs  int
	begun uint64
}

// stateWatchReading is one read: a value, or the error that ended the run. seq is the read's
// number, from 1; the hub's seed has 0 and is never returned.
type stateWatchReading[T any] struct {
	seq   uint64
	value T
	err   error
}

// stateWatchSeat is one subscriber's seat on the loop.
type stateWatchSeat[T any] struct {
	shared *sharedStateWatch[T]
	run    *stateWatchRun[T]
	rx     *watch.Receiver[stateWatchReading[T]]
	// joinedAt is how many reads the run had begun when the subscriber joined; those
	// predate it.
	joinedAt uint64
	once     sync.Once
}

// subscribe joins the loop, starting it if no one holds it; cadence paces a loop this
// call starts, so every subscriber passes the same one. Close the subscription when done.
func (g *sharedStateWatch[T]) subscribe(cadence time.Duration) *stateWatchSeat[T] {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.run == nil {
		ctx, stop := context.WithCancel(context.Background())
		g.run = &stateWatchRun[T]{hub: watch.New(stateWatchReading[T]{}), wake: make(chan struct{}, 1), stop: stop}
		go g.loop(ctx, g.run, g.open(cadence))
	} else {
		// Ask for a read begun after this join; one pending wake serves every joiner.
		select {
		case g.run.wake <- struct{}{}:
		default:
		}
	}
	g.run.subs++
	return &stateWatchSeat[T]{shared: g, run: g.run, rx: g.run.hub.Receiver(), joinedAt: g.run.begun}
}

func (g *sharedStateWatch[T]) loop(ctx context.Context, run *stateWatchRun[T], source stateWatchSource[T]) {
	// A failed read ends the loop with subscribers still seated, so the loop releases its
	// own context rather than waiting on the last of them to.
	defer run.stop()
	defer source.close()

	for {
		reading := stateWatchReading[T]{seq: g.begin(run)}
		reading.value, reading.err = source.read(ctx)
		if reading.err != nil {
			g.end(run, reading)
			return
		}
		_ = run.hub.Sender().Send(reading)

		if err := source.wait(ctx, run.wake); err != nil {
			if ctx.Err() == nil {
				g.end(run, stateWatchReading[T]{seq: reading.seq, err: err})
			}
			return
		}
	}
}

// end gives every subscriber the run's last word and closes it to new ones.
func (g *sharedStateWatch[T]) end(run *stateWatchRun[T], last stateWatchReading[T]) {
	g.retire(run)
	_ = run.hub.Sender().Send(last)
	run.hub.Sender().Close()
}

// begin numbers the read about to start and takes any wake asked before it, since this
// read answers it.
func (g *sharedStateWatch[T]) begin(run *stateWatchRun[T]) uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	run.begun++
	select {
	case <-run.wake:
	default:
	}
	return run.begun
}

// idle says no run is going: no one holds the loop, or its last run ended.
func (g *sharedStateWatch[T]) idle() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.run == nil
}

// retire makes run no longer the one a new subscriber joins.
func (g *sharedStateWatch[T]) retire(run *stateWatchRun[T]) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.run == run {
		g.run = nil
	}
}

// Next waits for a reading newer than the last one returned, and never a value from a read
// begun before the subscriber joined. It returns the error that ended the run or ctx's,
// whichever comes first; the run's error is returned even from a read begun before the
// join, since it is the run's last word.
func (s *stateWatchSeat[T]) Next(ctx context.Context) (T, error) {
	for {
		reading, err := s.rx.RecvContext(ctx)
		if err != nil {
			var zero T
			return zero, err
		}
		if reading.seq <= s.joinedAt && reading.err == nil {
			continue
		}
		return reading.value, reading.err
	}
}

// Close leaves the loop, stopping it if no one else holds it. Idempotent.
func (s *stateWatchSeat[T]) Close() {
	s.once.Do(s.leave)
}

func (s *stateWatchSeat[T]) leave() {
	s.rx.Close()

	g := s.shared
	g.mu.Lock()
	defer g.mu.Unlock()
	s.run.subs--
	if s.run.subs > 0 {
		return
	}
	s.run.stop()
	if g.run == s.run {
		g.run = nil
	}
}
