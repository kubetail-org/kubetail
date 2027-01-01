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
	// in its grace ends, where a held one reads again from now. Zero or less ends a follow in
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
	// StallWait is how long a log a follow reads to look for a restart may send
	// nothing once it has answered.
	StallWait time.Duration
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
	StallWait:  3 * time.Second,
}

// OpenBackend claims the cluster a log file caches, for a follow: the follow reads over
// the claim for its whole life, its grace included. A follow never reads over a
// caller's claim, which ends with the caller.
type OpenBackend func(ctx context.Context) (FollowClaim, error)

// FollowClaim is a follow's claim on its cluster.
type FollowClaim struct {
	// Backend reads over the claim.
	Backend kubelet.Backend
	// Move is where the claim notes another server, nil for a claim that notes none.
	Move *kubelet.ServerMove
	// Release gives the claim back. The follow owes it.
	Release func()
}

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
	// ctx ends every syncer's read when the registry closes, or when the file under it
	// closes: it is a child of the file's own context. Cause says which.
	ctx    context.Context
	cancel context.CancelCauseFunc
	// mu guards syncers and each syncer's holds.
	mu      sync.Mutex
	syncers map[int64]*syncer
	// running counts the syncers' goroutines, which Close waits for.
	running sync.WaitGroup
	// beforeHold runs between a covered demand's read of the file and its hold, nil
	// outside tests.
	beforeHold func()
	// afterFatal runs once a follow has published the fatal failure it ends by, nil
	// outside tests.
	afterFatal func()
	// after starts each wait of a demand at the follow's stretch (Timing.After).
	after func(time.Duration) <-chan time.Time
}

// NewRegistry is the registry of file's syncers. It takes over file, the caller's
// claim on the log file, and closes it in Close. It owes a Close.
func NewRegistry(file *logstore.Store, locate Locate, open OpenBackend, timing Timing) *Registry {
	// The file closing under the registry, as a cache's clear closes it, ends every
	// syncer, and so every demand waiting on one.
	fileCtx, err := file.Context()
	if err != nil {
		fileCtx = closedContext(errFileClosed)
	}
	ctx, cancel := context.WithCancelCause(fileCtx)
	after := timing.After
	if after == nil {
		after = time.After
	}
	return &Registry{
		file: file, locate: locate, open: open, timing: timing, ctx: ctx, cancel: cancel,
		syncers: map[int64]*syncer{}, after: after,
	}
}

// closedContext is a context that has ended with cause.
func closedContext(cause error) context.Context {
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(cause)
	return ctx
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
// nothing and refuses with the registry's cause, so no goroutine starts behind Close's
// wait.
func (r *Registry) Handle(row int64, inst Instance, caller Caller) (*Handle, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.Cause(); err != nil {
		return nil, err
	}
	s, ok := r.syncers[row]
	if !ok {
		s = newSyncer(r, row, inst)
		r.syncers[row] = s
		r.running.Go(func() { s.run(r.ctx) })
	}
	s.holds++
	return &Handle{s: s, caller: caller}, nil
}

// removeIdle removes s once nothing holds it, and is whether it did.
func (r *Registry) removeIdle(s *syncer) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s.holds > 0 {
		return false
	}
	delete(r.syncers, s.row)
	return true
}

// Stamp stamps chunks read now, so the janitor leaves what a user is looking at.
func (r *Registry) Stamp(ctx context.Context, chunks []logstore.Chunk) error {
	return r.file.Stamp(ctx, chunks)
}

// Context ends once the registry's close has begun, or once the file has closed under
// it: the file is closing or closed under its callers. Cause says which.
func (r *Registry) Context() context.Context {
	return r.ctx
}

// Cause is why the registry has ended, nil while it runs: its close's cause, or
// errFileClosed once the file has closed under it. Once it is set the registry starts
// no syncer and no follow, and lets none be joined.
func (r *Registry) Cause() error {
	cause := context.Cause(r.ctx)
	if cause == logstore.ErrClosed {
		// The file's context ended ctx.
		return errFileClosed
	}
	return cause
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
	// Under mu, so no caller starts a syncer or a follow once it has returned.
	r.mu.Lock()
	r.cancel(cause)
	r.mu.Unlock()
	r.running.Wait()
	return r.file.Close()
}
