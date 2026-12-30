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

package logstore

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A hold is counted: the row stays held until every holder lets go, and a release
// called twice lets go once.
func TestAHoldIsCounted(t *testing.T) {
	t.Parallel()
	c := newClock(100_000)
	s := newClockedStore(t, sweepRetention(), c)
	s.m.SetPodsGone(goneAre("uid-gone"))
	gone := podStream(t, s, "gone", "uid-gone")
	first, second := s.Hold(gone), s.Hold(gone)

	first()
	first()
	sweep(t, s)
	assert.Equal(t, []int64{gone}, idsIn(t, s, "streams"))

	second()
	sweep(t, s)
	assert.Empty(t, idsIn(t, s, "streams"))
}

// A hold of rows or chunks on a closed claim holds nothing, and its release does
// nothing.
func TestAHoldOnAClosedClaimHoldsNothing(t *testing.T) {
	t.Parallel()
	m, _ := newTestManager(t)
	s := open(t, m, 1)
	require.NoError(t, s.Close())

	s.Hold(1)()
	s.HoldChunks(1)()
}

// An eviction runs under the holds' lock, so a hold taken meanwhile waits for it and
// the chunk goes before its hold or not at all; a held chunk is left alone.
func TestAnEvictionHoldsOffAHold(t *testing.T) {
	t.Parallel()
	h := holds{n: map[int64]int{}}
	require.NoError(t, h.unlessHeld(1, func() error {
		assert.False(t, h.mu.TryLock(), "a hold waits for the eviction")
		return nil
	}))

	h.hold([]int64{1})
	ran := false
	require.NoError(t, h.unlessHeld(1, func() error {
		ran = true
		return nil
	}))
	assert.False(t, ran, "a held chunk is left alone")
}

// A forced eviction takes a chunk nothing holds before any held one, in the order
// given, and the first of them when every one is held. The pick is under the holds'
// lock, so a release that lands before it counts.
func TestAForcedEvictionTakesAnUnheldChunkFirst(t *testing.T) {
	t.Parallel()
	h := holds{n: map[int64]int{}}
	h.hold([]int64{1})
	release := h.hold([]int64{2})
	h.hold([]int64{3})
	pick := func() (picked int64) {
		require.NoError(t, h.unheldFirst([]int64{1, 2, 3}, func(id int64) error {
			assert.False(t, h.mu.TryLock(), "a hold waits for the eviction")
			picked = id
			return nil
		}))
		return picked
	}
	assert.Equal(t, int64(1), pick(), "every chunk held: the first goes")

	release()
	assert.Equal(t, int64(2), pick(), "the released chunk goes ahead of the older held one")
}
