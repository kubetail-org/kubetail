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
	"cmp"
	"context"
	"sync"
	"time"

	"github.com/amorey/gobus/conflate"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// Timing is every wait a registry's syncers keep beside a caller's tries, each a field
// so a test sets its own.
type Timing struct {
	// Grace is how long a follow outlives its last holder, so a viewer that closes a
	// tail and opens it again finds it running. A follow the file's writer falls behind
	// in its grace ends, where a held one reads again from now. Zero ends a follow in
	// its last holder's release.
	Grace time.Duration
	// Retry is a failed follow's first wait before it tries again, doubled for each
	// failure in a row up to RetryCap.
	Retry    time.Duration
	RetryCap time.Duration
	// Steady is how long a follow's connection stays open with no error before a try
	// has worked, and the count of failures starts again.
	Steady time.Duration
	// Flush is the file's writer's flush interval (Retention.WriteTick), which bounds
	// a wait for a commit.
	Flush time.Duration
	// WriteGrace is how long a read's writes go on once its demand has ended, so a
	// stalled locate or write cannot hold up the registry's close.
	WriteGrace time.Duration
	// AnswerWait is how long a follow's GET waits for its response to start.
	AnswerWait time.Duration
	// After starts each wait of a demand at the follow's stretch: time.After when nil.
	After func(time.Duration) <-chan time.Time
}

// DefaultTiming is the production setting.
var DefaultTiming = Timing{
	Grace:      30 * time.Second,
	Retry:      time.Second,
	RetryCap:   30 * time.Second,
	Steady:     10 * time.Second,
	Flush:      50 * time.Millisecond,
	WriteGrace: 2 * time.Second,
	AnswerWait: 3 * time.Second,
}

// OpenBackend claims the cluster a log file caches, for a follow: the follow reads over
// it for its whole life, its grace included, and owes release. A follow never reads
// over a caller's claim, which ends with the caller.
type OpenBackend func(ctx context.Context) (b kubelet.Backend, release func(), err error)

// File is the read side of a log file: what a reader in logs walks. It has no method
// that writes, so the compiler holds the rule that only a syncer writes lines and
// chunks.
type File interface {
	Read(ctx context.Context, fn func(logstore.Reader) error) error
	ListenForStreamChanges(ids ...int64) (*conflate.Receiver[int64, struct{}], error)
}

// Registry owns one log file's syncers, by stream row, and every write to the file.
type Registry struct {
	file   *logstore.Store
	locate Locate
	open   OpenBackend
	timing Timing
	// ctx ends every syncer's read when the registry closes, with the close's cause, or
	// when the file under it closes, with errFileClosed. unwatch stops the file's close
	// ending it.
	ctx     context.Context
	cancel  context.CancelCauseFunc
	unwatch func() bool
	// fileCtx is the file's own context. It ends as the file's close begins, and ctx
	// some time after: the watch runs on a goroutine of its own.
	fileCtx context.Context
	// mu guards syncers, each syncer's handles and closed.
	mu      sync.Mutex
	syncers map[int64]*syncer
	// closed is Close having begun.
	closed bool
	// running counts the syncers' goroutines, which Close waits for.
	running sync.WaitGroup
	// beforeHold runs between a covered demand's read of the file and its hold, nil
	// outside tests.
	beforeHold func()
	// after starts each wait of a demand at the follow's stretch (Timing.After).
	after func(time.Duration) <-chan time.Time
}

// NewRegistry is the registry of file's syncers. It takes over file, the caller's
// claim on the log file, and closes it in Close. It owes a Close.
func NewRegistry(file *logstore.Store, locate Locate, open OpenBackend, timing Timing) *Registry {
	ctx, cancel := context.WithCancelCause(context.Background())
	unwatch := func() bool { return false }
	fileCtx, err := file.Context()
	if err != nil {
		cancel(errFileClosed)
		fileCtx = ctx
	} else {
		// The file closing under the registry, as a cache's clear closes it, ends every
		// syncer, and so every demand waiting on one.
		unwatch = context.AfterFunc(fileCtx, func() { cancel(errFileClosed) })
	}
	after := timing.After
	if after == nil {
		after = time.After
	}
	return &Registry{
		file: file, locate: locate, open: open, timing: timing, ctx: ctx, cancel: cancel, unwatch: unwatch, fileCtx: fileCtx,
		syncers: map[int64]*syncer{}, after: after,
	}
}

// File is the file for reading.
func (r *Registry) File() File { return r.file }

// Settle answers once every line a follow handed the file's writer before the call is
// saved, or its write failed (logstore.Store.Settle).
func (r *Registry) Settle(ctx context.Context) error { return r.file.Settle(ctx) }

// PutStreams files each row's instance (Store.PutStreams) and answers each row's id,
// in order.
func (r *Registry) PutStreams(ctx context.Context, rows []logstore.Stream) ([]int64, error) {
	return r.file.PutStreams(ctx, rows)
}

// Handle is caller's handle on the syncer of inst, filed at row, starting the syncer
// if none runs. A syncer ends when it has no request, no follow and no handle: once
// its last handle is released it removes itself from the registry under mu, so the
// next caller starts another. Once Close has begun, or the file has closed, it starts
// nothing and refuses with the close's cause (refuses_UNSAFE), so no goroutine starts
// behind Close's wait.
func (r *Registry) Handle(row int64, inst Instance, caller Caller) (*Handle, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.refuses_UNSAFE(); err != nil {
		return nil, err
	}
	s, ok := r.syncers[row]
	if !ok {
		s = newSyncer(r, row, inst)
		r.syncers[row] = s
		r.running.Go(func() { s.run(r.ctx) })
	}
	s.handles++
	return &Handle{s: s, caller: caller}, nil
}

// removeIdle removes s once it has no handle, and is whether it did.
func (r *Registry) removeIdle(s *syncer) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s.handles > 0 {
		return false
	}
	delete(r.syncers, s.row)
	return true
}

// Stamp stamps chunks read now, so the janitor leaves what a user is looking at.
func (r *Registry) Stamp(ctx context.Context, chunks []logstore.Chunk) error {
	return r.file.Stamp(ctx, chunks)
}

// Context ends once the registry's close has begun, with the close's cause, or once the
// file has closed under it, with errFileClosed: the file is closing or closed under its
// callers.
func (r *Registry) Context() context.Context {
	return r.ctx
}

// Cause is why the registry has ended, nil while it runs: its close's cause, or
// errFileClosed once the file has closed under it. It reads the file's own context,
// which ends before ctx does.
func (r *Registry) Cause() error {
	if err := context.Cause(r.ctx); err != nil {
		return err
	}
	if r.fileCtx.Err() != nil {
		return errFileClosed
	}
	return nil
}

// refuses_UNSAFE is why the registry starts no syncer and no follow, and lets none be
// joined, nil while it does: its close's cause once the close has begun, errFileClosed
// once the file has closed under it.
func (r *Registry) refuses_UNSAFE() error {
	if err := r.Cause(); err != nil {
		return err
	}
	if r.closed {
		return errClosing
	}
	return nil
}

// callerEnded is the error of a demand whose ctx has ended: the registry's cause where
// it has ended too, since a tail's ctx ends with its registry, else ctx's own.
func (r *Registry) callerEnded(ctx context.Context) error {
	return cmp.Or(r.Cause(), ctx.Err())
}

// endedBy is the error of a demand the registry's end cut, whose read ended with err,
// nil for a demand that was waiting: the registry's cause. A refusal or a fatal failure
// the read met first (kubelet.FatalError) stays the demand's answer, as it does ahead
// of a caller's cancel.
func (r *Registry) endedBy(err error) error {
	if _, refused := refusal.As(err); refused || kubelet.FatalError(err) != nil {
		return err
	}
	return cmp.Or(r.Cause(), errSyncerEnded)
}

// Close cancels every syncer's read, waits for every goroutine of the registry, then
// closes the file. A waiting demand gets an error. The wait is bounded only where each
// call under a read's write honours its context: Store.WriteHeld behind a sweep, a
// Locate's reopen of the mirror and Tail.Close's closing batch do not.
func (r *Registry) Close() error {
	return r.CloseWith(nil)
}

// CloseWith is Close, with cause as why: what Context ends with, errClosing for nil.
func (r *Registry) CloseWith(cause error) error {
	if cause == nil {
		cause = errClosing
	}
	r.mu.Lock()
	r.closed = true
	// Under mu, so a caller refused for the close finds its cause.
	r.cancel(cause)
	r.mu.Unlock()
	r.unwatch()
	r.running.Wait()
	return r.file.Close()
}
