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

package bash

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
)

// removeWait is how long the end of a run waits for its folders to go. A
// removal still running then keeps its slot until it ends.
const removeWait = time.Second

// makeOwned is makeDirs' answer, made under sandbox.Bounded: the folders sit
// under the cache, which can be a mount that stalls. A caller whose ctx ends
// returns ctx's error at once, while makeDirs keeps its slot until it returns.
// What makeDirs makes once ctx has ended is never the caller's: remove takes it
// in the same slot, and msg is logged if that fails. remove is a plain removal,
// never removeOwned, which would wait for a slot of its own.
func makeOwned[T any](ctx context.Context, makeDirs func() (T, error), remove func(T) error, msg string) (T, error) {
	var (
		mu     sync.Mutex
		gaveUp bool
		done   bool
		value  T
		err    error
	)
	// Bounded can answer ctx's error after makeDirs has returned, so the answer
	// is handed over through done, never through Bounded's return.
	_, _ = sandbox.Bounded(ctx, func() (struct{}, error) {
		v, e := makeDirs()
		mu.Lock()
		orphan := gaveUp || ctx.Err() != nil
		if !orphan {
			value, err, done = v, e, true
		}
		mu.Unlock()
		if orphan && e == nil {
			logRemoval(remove(v), msg)
		}
		return struct{}{}, nil
	})
	mu.Lock()
	defer mu.Unlock()
	if done {
		return value, err
	}
	gaveUp = true
	var zero T
	return zero, ctx.Err()
}

// removeOwned runs remove under sandbox.Bounded and waits for it at most
// wait; removeBounded says what is logged.
func removeOwned(wait time.Duration, remove func() error, msg string) {
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	removeBounded(ctx, remove, msg)
}

// removeBounded runs remove under sandbox.Bounded until ctx ends. A removal
// that has started by then runs to its end in its slot and logs msg if it
// fails. One that has not is called off, even if its slot is already taken,
// and msg is logged: the next start sweeps what it left.
func removeBounded(ctx context.Context, remove func() error, msg string) {
	var (
		mu      sync.Mutex
		started bool
		gaveUp  bool
	)
	// Bounded can answer nil for a worker that called the removal off, so
	// whether it ran is read from started, never from Bounded's return.
	_, _ = sandbox.Bounded(ctx, func() (struct{}, error) {
		mu.Lock()
		started = !gaveUp && ctx.Err() == nil
		mu.Unlock()
		if started {
			logRemoval(remove(), msg)
		}
		return struct{}{}, nil
	})
	mu.Lock()
	ran := started
	gaveUp = true
	mu.Unlock()
	if !ran {
		slog.Warn(msg, "err", ctx.Err())
	}
}

// logRemoval logs msg when a removal failed.
func logRemoval(err error, msg string) {
	if err != nil {
		slog.Warn(msg, "err", err)
	}
}
