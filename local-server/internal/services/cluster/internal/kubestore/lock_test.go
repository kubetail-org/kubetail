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

package kubestore

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLockContextTakesAFreeLock(t *testing.T) {
	l := newLock()
	require.NoError(t, l.LockContext(t.Context()))
	assert.Len(t, l, 1, "the lock is held")
	l.Unlock()
}

func TestLockContextAnswersAnEndedContextAndHoldsNothing(t *testing.T) {
	l := newLock()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	assert.ErrorIs(t, l.LockContext(ctx), context.Canceled)
	assert.Empty(t, l, "nothing was taken")
}

func TestLockContextEndsAWaitWithItsContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLock()
		l.Lock()
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- l.LockContext(ctx) }()
		synctest.Wait() // the waiter is blocked in its select
		cancel()
		assert.ErrorIs(t, <-done, context.Canceled)
		assert.Len(t, l, 1, "the first holder still holds it")
		l.Unlock()
	})
}

// A ctx that ends as the lock is taken gives the lock back: the caller sees its error alone.
func TestLockContextGivesBackALockTakenAsItsContextEnds(t *testing.T) {
	l := newLock()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	assert.ErrorIs(t, l.LockContext(&endsAtSelect{Context: ctx, cancel: cancel}), context.Canceled)
	assert.Empty(t, l, "nothing was taken")
}

// endsAtSelect is a context that is cancelled as LockContext's select reads its Done channel,
// after handing that select a channel that never closes, so the select can only take the
// lock. Every later read of Err or Done sees the cancel.
type endsAtSelect struct {
	context.Context
	cancel context.CancelFunc
	read   bool
}

func (c *endsAtSelect) Done() <-chan struct{} {
	if c.read {
		return c.Context.Done()
	}
	c.read = true
	c.cancel()
	return nil
}

func TestTryLockTakesAFreeLock(t *testing.T) {
	t.Parallel()

	l := newLock()
	require.True(t, l.TryLock())
	assert.False(t, l.TryLock(), "a held lock was taken twice")
	l.Unlock()
	assert.True(t, l.TryLock(), "an unlocked lock stayed held")
}
