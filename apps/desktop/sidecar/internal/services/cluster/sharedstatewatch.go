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

// sharedStateWatch reads a value on behalf of every subscriber of a state watch whose
// reading is the same for all of them: once per cadence, and on each change its source
// signals. The first subscriber starts the loop and the last to leave stops it. A join asks
// for a read, so a subscriber's first reading is one begun after it joined, and joiners share
// that read. Readings fan out as a latest value, so a slow subscriber skips to the newest. A
// reading is shared by every subscriber, so none may modify it.
type sharedStateWatch[T any] struct {
	// open makes a run's source, which the run closes when it ends.
	open func(context.Context) (stateWatchSource[T], error)
	// minInterval is the least time between the starts of a read and of the
	// change-triggered read after it.
	minInterval time.Duration
	// onIdle, when set, runs once the last subscriber has left, outside the lock.
	onIdle func()

	mu  sync.Mutex
	run *stateWatchRun[T]
}

// stateWatchSource is what one run of the loop reads.
type stateWatchSource[T any] interface {
	read(ctx context.Context) (T, error)
	// changes signals that the value may have moved, and closes when the source has gone;
	// the read after a close reports how it ended. Nil for a source with no changes.
	changes() <-chan struct{}
	close()
}

// errStateWatchEnded is a source's report that it has gone: a run that reads it ends
// cleanly, and the next subscriber starts a fresh one.
var errStateWatchEnded = errors.New("state watch source ended")

// readSource is a source read on the cadence alone.
type readSource[T any] func(context.Context) (T, error)

func (r readSource[T]) read(ctx context.Context) (T, error) { return r(ctx) }
func (readSource[T]) changes() <-chan struct{}              { return nil }
func (readSource[T]) close()                                {}

// newSharedStateWatch makes a sharedStateWatch that reads through read while anyone subscribes.
func newSharedStateWatch[T any](read func(context.Context) (T, error)) *sharedStateWatch[T] {
	return newSharedStateWatchFrom(func(context.Context) (stateWatchSource[T], error) {
		return readSource[T](read), nil
	}, 0)
}

// newSharedStateWatchFrom makes a sharedStateWatch over the source open makes for each run,
// reading on its changes no more often than minInterval.
func newSharedStateWatchFrom[T any](open func(context.Context) (stateWatchSource[T], error), minInterval time.Duration) *sharedStateWatch[T] {
	return &sharedStateWatch[T]{open: open, minInterval: minInterval}
}

// nextChangeRead is the soonest a change-triggered read may begin after a read that began at
// began and took took: minInterval later, or five times the read's duration, whichever is
// longer. Reading for changes then takes at most a fifth of a core, at any size.
func nextChangeRead(began time.Time, took, minInterval time.Duration) time.Time {
	return began.Add(max(minInterval, 5*took))
}

// stateWatchRun is one life of the loop, from its first subscriber to its last. A read that
// fails ends the run: every subscriber gets the error, and the next subscriber starts a
// fresh run.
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
		go g.loop(ctx, g.run, cadence)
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

func (g *sharedStateWatch[T]) loop(ctx context.Context, run *stateWatchRun[T], cadence time.Duration) {
	// A failed read ends the loop with subscribers still seated, so the loop releases its
	// own context rather than waiting on the last of them to.
	defer run.stop()
	src, err := g.open(ctx)
	if err != nil {
		g.end(run, stateWatchReading[T]{seq: g.begin(run), err: err})
		return
	}
	defer src.close()
	pacer := newStateWatchPacer(cadence, g.minInterval, run.wake, src.changes())
	defer pacer.stop()

	for {
		reading := stateWatchReading[T]{seq: g.begin(run)}
		began := time.Now()
		reading.value, reading.err = src.read(ctx)
		took := time.Since(began)
		if reading.err != nil {
			g.end(run, reading)
			return
		}
		_ = run.hub.Sender().Send(reading)
		if !pacer.awaitNextRead(ctx, began, took) {
			return
		}
	}
}

// stateWatchPacer says when a run reads next: on the cadence, on a join's wake, and on a
// change its source signals, spaced by nextChangeRead.
type stateWatchPacer struct {
	cadence, minInterval time.Duration
	ticker               *time.Ticker
	// spacing holds a change-triggered read back; it is armed only while one is held.
	spacing *time.Timer
	wake    <-chan struct{}
	// changes is nil for a source with none, and once the source has closed it.
	changes <-chan struct{}
}

func newStateWatchPacer(cadence, minInterval time.Duration, wake, changes <-chan struct{}) *stateWatchPacer {
	spacing := time.NewTimer(cadence)
	spacing.Stop()
	return &stateWatchPacer{
		cadence: cadence, minInterval: minInterval,
		ticker: time.NewTicker(cadence), spacing: spacing,
		wake: wake, changes: changes,
	}
}

func (p *stateWatchPacer) stop() {
	p.ticker.Stop()
	p.spacing.Stop()
}

// awaitNextRead blocks until the read after the one that began at began and took took is
// due, and reports false if ctx ends first.
func (p *stateWatchPacer) awaitNextRead(ctx context.Context, began time.Time, took time.Duration) bool {
	// The cadence counts from the reading, so a read a join asked for is not followed at
	// once by the tick's. A spaced read the last one began after is answered by it.
	p.ticker.Reset(p.cadence)
	p.spacing.Stop()

	spaced := false
	for {
		select {
		case <-ctx.Done():
			return false
		case <-p.ticker.C:
			return true
		case <-p.wake:
			return true
		case <-p.spacing.C:
			return true
		case _, ok := <-p.changes:
			if !ok {
				// The source has gone, and the read says how.
				p.changes = nil
				return true
			}
			if !spaced {
				// A spacing already past fires at once.
				p.spacing.Reset(time.Until(nextChangeRead(began, took, p.minInterval)))
				spaced = true
			}
		}
	}
}

// end makes reading, which carries an error, the run's last word.
func (g *sharedStateWatch[T]) end(run *stateWatchRun[T], reading stateWatchReading[T]) {
	g.retire(run)
	_ = run.hub.Sender().Send(reading)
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
	s.run.subs--
	last := s.run.subs == 0
	if last {
		s.run.stop()
		if g.run == s.run {
			g.run = nil
		}
	}
	g.mu.Unlock()
	if last && g.onIdle != nil {
		g.onIdle()
	}
}

// idle reports whether no loop runs.
func (g *sharedStateWatch[T]) idle() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.run == nil
}
